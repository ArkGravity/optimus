package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// NewProviderEngine receives an immutable registry assembled by composition.
// Providers own planning, fresh SDK clients and typed snapshot publishers.
func NewProviderEngine(db *gorm.DB, runRepo *runs.Repo, registry *Registry, consumer CloudKeyConsumer, requestTimeout, accountTimeout time.Duration) *Engine {
	if registry == nil {
		registry = &Registry{}
	}
	if requestTimeout <= 0 {
		requestTimeout = defaultRequestTimeout
	}
	return &Engine{db: db, runs: runRepo, registry: registry, consumer: consumer, timeout: requestTimeout, accountTimeout: normalizeAccountTimeout(accountTimeout)}
}

func normalizeAccountTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return DefaultAccountTimeout
	}
	return timeout
}

// errSimulatedCrash is returned only by test failpoints: the engine returns at
// once, as if the process stopped, with no finalisation and no closure.
var errSimulatedCrash = errors.New("simulated process stop")

// roundFailpoint is a test seam, nil in production. "after_pin" runs inside
// the pin + planning-success transaction right after PinIdentityTx.
var roundFailpoint func(stage string) error

// headObserved is a test seam, nil in production, called with the inserted
// head before the round deadline is computed.
var headObserved func(*runs.Head)

// roundDeadline converts the head's DB lifetime into a host deadline without
// comparing host and DB clocks: only the DB duration expires_at - started_at
// is used, measured from the host instant the head was returned.
func roundDeadline(hostNow time.Time, head runs.Head) time.Time {
	return hostNow.Add(head.ExpiresAt.Sub(head.StartedAt) - runs.ExpiryMargin)
}

func (e *Engine) runScopedAccount(ctx context.Context, row models.CloudAccount, trigger string, actor *uint64) error {
	started := time.Now()
	captured := account.CaptureScope(row)
	head, err := e.runs.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: captured.AccountID, Provider: captured.Provider, ScopeRevision: captured.Revision, Trigger: trigger, TriggeredByUserID: actor, Timeout: e.accountTimeout})
	if err != nil {
		return safeDatabaseError()
	}
	hostNow := time.Now()
	if headObserved != nil {
		headObserved(&head)
	}
	headDeadline := roundDeadline(hostNow, head)
	planning := failTarget{runID: head.ID, planning: true}
	provider, err := e.registry.Lookup(row.Provider)
	if err != nil {
		return e.finishScopedFailure(ctx, planning, err)
	}
	if !row.Enabled || row.CloudKeyID == 0 || (row.Provider == "gcp" && row.ProjectID == "") {
		return e.finishScopedFailure(ctx, planning, planConfigError())
	}
	planCtx, cancel := context.WithTimeout(ctx, e.planningTimeout(provider))
	plan, err := e.providerPlan(planCtx, provider, row, trigger, actor == nil)
	if err == nil {
		err = planCtx.Err()
	}
	cancel()
	if err == nil {
		err = validatePlan(row, plan)
	}
	if err == nil {
		specs := make([]unitspec.Unit, len(plan.Units))
		for i, unit := range plan.Units {
			specs[i] = unitspec.Unit{Provider: row.Provider, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone}
		}
		planned := unitspec.SortedElements(specs)
		// The identity pin and the planning success with its plan commit
		// together, so a round never has a plan without the pin or vice versa.
		var pinned *models.CloudAccount
		err = e.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			updated, pinErr := account.NewRepo(e.db).PinIdentityTx(ctx, tx, account.CaptureScope(row), plan.ExternalAccountID)
			if pinErr != nil {
				return pinErr
			}
			if roundFailpoint != nil {
				if fpErr := roundFailpoint("after_pin"); fpErr != nil {
					return fpErr
				}
			}
			if finishErr := e.runs.FinishPlanningSuccessTx(ctx, tx, head.ID, planned); finishErr != nil {
				return finishErr
			}
			pinned = updated
			return nil
		})
		if err == nil {
			// First pin changes ExternalAccountID. Every unit must capture the
			// returned row so publication compares the newly verified identity.
			row = *pinned
		}
	}
	if errors.Is(err, errSimulatedCrash) {
		return err
	}
	if err != nil {
		return e.finishScopedFailure(ctx, planning, err)
	}
	for i := range plan.Units {
		plan.Units[i].Scope = account.CaptureScope(row)
	}
	// The inherited account deadline accounts for time already spent planning.
	// Saturation bounds even a very large provider plan without duration
	// overflow. The round deadline keeps every unit inside the head's DB expiry.
	deadline := started.Add(boundedPlanBudget(plan, e.accountTimeout))
	if headDeadline.Before(deadline) {
		deadline = headDeadline
	}
	ctx, cancelUnits := context.WithDeadline(ctx, deadline)
	defer cancelUnits()
	var failures []error
	for _, unit := range plan.Units {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := e.runUnit(ctx, provider, head.ID, unit, trigger, actor); err != nil {
			failures = append(failures, err)
			if errors.Is(err, ErrIdentityVerification) || errors.Is(err, runs.ErrAdmissionRefused) {
				break
			}
			if biz, ok := apperr.AsBiz(err); ok && biz.Code == errs.CodeAssetsIdentityMismatch {
				break
			}
		}
	}
	return errors.Join(failures...)
}

func (e *Engine) providerPlan(ctx context.Context, provider Provider, row models.CloudAccount, trigger string, system bool) (Plan, error) {
	key, err := e.consumer.GetCloudKey(ctx, row.CloudKeyID, providerSyncPurpose(row.ID, row.Provider, "planning", trigger, system))
	defer credentials.Wipe(key)
	if err != nil {
		return Plan{}, err
	}
	if err := validateProviderKey(row.Provider, key); err != nil {
		return Plan{}, err
	}
	return provider.Plan(ctx, row, key)
}

func (e *Engine) runUnit(ctx context.Context, provider Provider, parentRunID uint64, unit Unit, trigger string, actor *uint64) error {
	run, err := e.runs.InsertUnit(ctx, runs.UnitRequest{ParentRunID: parentRunID, CloudAccountID: unit.Scope.AccountID, Provider: unit.Scope.Provider, ScopeRevision: unit.Scope.Revision, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone, Trigger: trigger, TriggeredByUserID: actor})
	if err != nil {
		if errors.Is(err, runs.ErrAdmissionRefused) {
			// No run row exists; the refusal stops the round.
			return errors.Join(safeDatabaseError(), runs.ErrAdmissionRefused)
		}
		return safeDatabaseError()
	}
	runID := run.ID
	target := failTarget{runID: run.ID, attempt: run.Attempt}
	// The DB token and DB sweep time travel with the unit into the provider's
	// publisher; the host clock never decides the prune boundary.
	unit.Attempt, unit.SweepAt = run.Attempt, run.StartedAt
	settlement := Settlement{RunID: run.ID, Attempt: run.Attempt, SweepAt: run.StartedAt}
	unitCtx, cancel := context.WithTimeout(ctx, unit.Budget)
	defer cancel()
	snapshot, err := e.providerFetch(unitCtx, provider, unit, trigger, actor == nil)
	if err == nil {
		err = unitCtx.Err()
	}
	if err != nil {
		finished := e.finishScopedFailure(unitCtx, target, err)
		if errors.Is(err, ErrIdentityVerification) {
			return errors.Join(finished, ErrIdentityVerification)
		}
		return finished
	}
	stats, err := PublishSnapshot(unitCtx, e.db, PublishDeps{}, unit, snapshot, settlement)
	if err != nil {
		return e.finishScopedFailure(unitCtx, target, err)
	}
	// The degraded data is committed; a rolled-back publish never reaches here.
	e.logUnitWarnings(runID, snapshot.Warnings)
	return e.finishRun(unitCtx, runID, runs.FinishRequest{Status: "success", ItemsSeen: saturatingInt32(stats.Seen), ItemsSoftDeleted: saturatingInt32(stats.SoftDeleted)})
}

func (e *Engine) providerFetch(ctx context.Context, provider Provider, unit Unit, trigger string, system bool) (Snapshot, error) {
	key, err := e.consumer.GetCloudKey(ctx, unit.Scope.CloudKeyID, providerSyncPurpose(unit.Scope.AccountID, unit.Scope.Provider, unit.Key, trigger, system))
	defer credentials.Wipe(key)
	if err != nil {
		return Snapshot{}, err
	}
	if err := validateProviderKey(unit.Scope.Provider, key); err != nil {
		return Snapshot{}, err
	}
	return provider.Fetch(ctx, unit, key)
}

func validateProviderKey(provider string, key *credentials.CloudKey) error {
	if key == nil || key.Provider != provider {
		return planConfigError()
	}
	switch provider {
	case "aws", "aliyun":
		if key.AuthType == "access_key" && key.AccessKeyID != "" && key.SecretAccessKey != "" && len(key.ServiceAccountJSON) == 0 {
			return nil
		}
	case "gcp":
		if key.AuthType == "service_account_json" && len(key.ServiceAccountJSON) > 0 && key.AccessKeyID == "" && key.SecretAccessKey == "" {
			return nil
		}
	}
	return planConfigError()
}

func providerSyncPurpose(accountID uint64, provider, unit, trigger string, system bool) string {
	prefix := ""
	if system {
		prefix = "system:"
	}
	return fmt.Sprintf("%sassets.sync.%s.account-%d.%s.%s", prefix, trigger, accountID, provider, unit)
}

// failTarget names the run a failure finalises: a unit attempt, or a
// planning head.
type failTarget struct {
	runID    uint64
	attempt  int64
	planning bool
}

// finishScopedFailure stores the safe failure under the expiry precedence. An
// expired run stores the interruption instead and the interruption is
// returned; a run that is already final or belongs to another attempt is
// left unchanged and only logged.
func (e *Engine) finishScopedFailure(ctx context.Context, target failTarget, cause error) error {
	safe := safeProviderError(cause)
	e.logUnitFailure(target.runID, safe, cause)
	request := runs.FinishRequest{Status: "failed", Error: safe.Message, ErrorCode: saturatingInt32(int64(safe.Code))}
	outcome, finishErr := e.finalise(ctx, target.runID, func(finishCtx context.Context) (runs.Outcome, error) {
		if target.planning {
			return e.runs.FinishPlanningFailed(finishCtx, target.runID, request)
		}
		return e.runs.FinishUnitFailed(finishCtx, target.runID, target.attempt, request)
	})
	var result error = safe
	if finishErr == nil && outcome == runs.OutcomeInterrupted {
		result = interruptedError()
	}
	var canceled error
	if errors.Is(cause, context.Canceled) {
		canceled = context.Canceled
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		canceled = context.DeadlineExceeded
	}
	return errors.Join(result, finishErr, canceled)
}

func interruptedError() *apperr.BizError {
	return apperr.New(errs.CodeAssetsInterrupted, errs.KeyInterrupted, "sync run interrupted")
}

// logUnitFailure writes the safe code plus any payload-free provider diagnosis
// (validating source site, filtered native SDK code, HTTP status). The cause's
// own text is never logged.
func (e *Engine) logUnitFailure(runID uint64, safe *apperr.BizError, cause error) {
	if e.logger == nil {
		return
	}
	attrs := []any{"run_id", runID, "code", int(safe.Code)}
	if diagnosis, ok := errs.DiagnosisOf(cause); ok {
		if diagnosis.Site != "" {
			attrs = append(attrs, "site", diagnosis.Site)
		}
		if diagnosis.NativeCode != "" {
			attrs = append(attrs, "native_code", diagnosis.NativeCode)
		}
		if diagnosis.Status != 0 {
			attrs = append(attrs, "status", diagnosis.Status)
		}
	}
	e.logger.Warn("assets.sync.unit.failed", attrs...)
}

// logUnitWarnings writes one payload-free record per degraded read of a
// committed unit. Warnings carry no tag keys, values or response bodies.
func (e *Engine) logUnitWarnings(runID uint64, warnings []SafeWarning) {
	if e.logger == nil {
		return
	}
	for _, warning := range warnings {
		e.logger.Warn("assets.sync.unit.tags_unavailable", "message", "tag read denied", "run_id", runID, "code", warning.Code, "native_code", warning.NativeCode, "site", warning.Site)
	}
}

func safeProviderError(cause error) *apperr.BizError {
	if errors.Is(cause, runs.ErrRunInterrupted) {
		return interruptedError()
	}
	if errors.Is(cause, runs.ErrRunNotRunning) {
		return apperr.New(apperr.CodeDBError, "common.database_error", "asset persistence failed")
	}
	if errors.Is(cause, ErrStaleAttempt) {
		return apperr.New(errs.CodeAssetsSyncBusy, errs.KeySyncBusy, "a newer sync of this unit already committed")
	}
	if errors.Is(cause, ErrIncompleteSnapshot) {
		return apperr.New(errs.CodeAssetsPartial, errs.KeyPartial, "asset snapshot is incomplete")
	}
	if errors.Is(cause, account.ErrScopeIneligible) {
		return apperr.New(errs.CodeAssetsConfig, errs.KeyConfig, "asset collection scope changed")
	}
	if biz, ok := apperr.AsBiz(cause); ok {
		switch biz.Code {
		case errs.CodeAssetsUnauthorized, errs.CodeAssetsForbidden, errs.CodeAssetsUnreachable, errs.CodeAssetsThrottled, errs.CodeAssetsAPIDisabled, errs.CodeAssetsUnexpectedResponse:
			return errs.ProviderError(biz.Code)
		case errs.CodeAssetsConfig:
			return planConfigError()
		case errs.CodeAssetsPartial:
			return apperr.New(errs.CodeAssetsPartial, errs.KeyPartial, "asset snapshot is incomplete")
		case errs.CodeAssetsIdentityMismatch:
			return apperr.New(errs.CodeAssetsIdentityMismatch, errs.KeyIdentityMismatch, "verified provider identity does not match this cloud account")
		case errs.CodeAssetsProviderUnsupported:
			return apperr.New(errs.CodeAssetsProviderUnsupported, errs.KeyProviderUnsupported, "cloud provider not supported")
		case apperr.CodeDBError:
			return apperr.New(apperr.CodeDBError, "common.database_error", "asset persistence failed")
		case errs.CodeAssetsAWSUnauthorized, errs.CodeAssetsAWSForbidden, errs.CodeAssetsAWSUnreachable, errs.CodeAssetsAWSThrottled, errs.CodeAssetsAWSOther, errs.CodeAssetsAWSConfig:
			code, message := safeSyncRunError(cause)
			keys := map[apperr.Code]string{errs.CodeAssetsAWSUnauthorized: errs.KeyAWSUnauthorized, errs.CodeAssetsAWSForbidden: errs.KeyAWSForbidden, errs.CodeAssetsAWSUnreachable: errs.KeyAWSUnreachable, errs.CodeAssetsAWSThrottled: errs.KeyAWSThrottled, errs.CodeAssetsAWSOther: errs.KeyAWSOther, errs.CodeAssetsAWSConfig: errs.KeyAWSConfig}
			return apperr.New(code, keys[code], message)
		}
	}
	return apperr.New(errs.CodeAssetsOther, errs.KeyOther, "asset collection failed")
}

// planningTimeout lets adapters preserve provider-specific request overrides
// without coupling the shared engine to any provider package.
func (e *Engine) planningTimeout(provider Provider) time.Duration {
	if timed, ok := provider.(interface{ RequestTimeout() time.Duration }); ok && timed.RequestTimeout() > 0 {
		return timed.RequestTimeout()
	}
	return e.timeout
}
