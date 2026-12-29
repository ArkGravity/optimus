package account

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/advisorylock"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

type CloudKeyConsumer interface {
	GetCloudKey(ctx context.Context, id uint64, purpose string) (*credentials.CloudKey, error)
}

// AuditRecorder is the shared audit recorder; WithTx binds it to a
// transaction so an event commits or rolls back with the change.
type AuditRecorder interface {
	Record(ctx context.Context, event audit.Event) error
	WithTx(tx *gorm.DB) *audit.Recorder
}

// nameUnavailableMessage stays generic: it must not describe the conflicting
// account, which the caller may not be able to see.
const nameUnavailableMessage = "cloud account name unavailable"

type Service struct {
	repo      *Repo
	audit     AuditRecorder
	consumer  CloudKeyConsumer
	catalogs  map[string]RegionCatalog
	lastRound LastRoundReader
	changes   CascadeRecorder
}

// CascadeRecorder records the exits of an account cascade inside the
// account transaction (changes.Recorder).
type CascadeRecorder interface {
	RecordCascadeTx(ctx context.Context, tx *gorm.DB, cc changes.CascadeContext, rows []changes.ExitRow) error
}

// SetChangeRecorder wires the change recorder shared with the sync engine.
// Without it cascades record nothing (unit tests only).
func (s *Service) SetChangeRecorder(r CascadeRecorder) { s.changes = r }

// cascadeTx soft-deletes the account's resources (regions nil = all) and
// records their exits with cc; a recorder failure rolls the caller back.
func (s *Service) cascadeTx(ctx context.Context, tx *gorm.DB, cc changes.CascadeContext) (int64, error) {
	res, err := s.repo.CascadeSoftDeleteResourcesReturning(ctx, tx, cc.AccountID, cc.Regions)
	if err != nil {
		return 0, err
	}
	if s.changes != nil {
		cc.Now = res.Now
		if err := s.changes.RecordCascadeTx(ctx, tx, cc, res.Rows); err != nil {
			return 0, err
		}
	}
	return res.Total, nil
}

// LastRoundReader returns the latest non-skipped round per account through
// db (the pool or a write transaction), restricted in SQL to live accounts g
// reads whole. Accounts without a visible round are absent.
type LastRoundReader func(ctx context.Context, db *gorm.DB, g scope.Grants, accountIDs []uint64) (map[uint64]LastRound, error)

// SetLastRoundReader wires the sync rounds read used for last_round. Without
// it last_round is never set.
func (s *Service) SetLastRoundReader(r LastRoundReader) { s.lastRound = r }

func NewService(repo *Repo, recorder AuditRecorder, consumer CloudKeyConsumer) *Service {
	return &Service{repo: repo, audit: recorder, consumer: consumer}
}

// authorizeAction runs before any name, key or state lookup: an account no
// grant covers is not-found, a visible one without the action is denied.
func authorizeAction(g scope.Grants, id uint64, action scope.Action) error {
	if !g.CanSeeAccount(id) {
		return accountNotFoundError()
	}
	if !g.Can(action, id) {
		return permissionDeniedError()
	}
	return nil
}

// AuthorizeAction checks the request scope in ctx for action on the account.
func AuthorizeAction(ctx context.Context, id uint64, action scope.Action) error {
	return authorizeAction(scope.FromContext(ctx), id, action)
}

// CanReadDetail reports whether g may read the full account detail: a
// whole-account read grant or manage on the account.
func CanReadDetail(g scope.Grants, id uint64) bool {
	return g.ReadsAccountDetail(id)
}

// setFlags computes the per-account capability flags; list and detail share it.
func setFlags(s *Summary, g scope.Grants) {
	s.CanSync = g.Can(scope.ActionOperate, s.ID)
	s.CanManage = g.Can(scope.ActionManage, s.ID)
	s.CanViewSyncHistory = g.WholeAccountRead(s.ID)
}

// WriteOption tunes the response of a write, list or detail read.
type WriteOption func(*writeOptions)

type writeOptions struct {
	idOnly       bool
	syncRead     bool
	resourceRead bool
}

// WithRoundAccess passes the caller's assets:sync:read and
// assets:resource:read function codes; last_round needs both.
func WithRoundAccess(syncRead, resourceRead bool) WriteOption {
	return func(o *writeOptions) { o.syncRead, o.resourceRead = syncRead, resourceRead }
}

// IDOnlyResponse tells a write that its caller receives only {id}: the
// detail is not read, so a failing detail read cannot roll the write back.
// Handlers decide this before the write from the caller's read permission.
func IDOnlyResponse() WriteOption { return func(o *writeOptions) { o.idOnly = true } }

func applyWriteOptions(opts []WriteOption) writeOptions {
	var o writeOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// detailFor is the write response: the detail read through tx when the
// caller receives it (no IDOnlyResponse and a detail grant on the account),
// otherwise {id} without any read.
func (s *Service) detailFor(ctx context.Context, tx *gorm.DB, o writeOptions, id uint64) (*Detail, error) {
	if o.idOnly || !CanReadDetail(scope.FromContext(ctx), id) {
		return &Detail{Summary: Summary{ID: id}}, nil
	}
	return s.detailTx(ctx, tx, id, o)
}

// attachLastRounds sets last_round on the rows that qualify: both function
// codes, a full (non-limited) row and a whole-account read grant. When no row
// qualifies the reader is not called. It reads through db, so inside a write
// transaction a failing read rolls the write back.
func (s *Service) attachLastRounds(ctx context.Context, db *gorm.DB, o writeOptions, rows []*Summary) error {
	if s.lastRound == nil || !o.syncRead || !o.resourceRead {
		return nil
	}
	g := scope.FromContext(ctx)
	ids := make([]uint64, 0, len(rows))
	for _, row := range rows {
		if !row.Limited && g.WholeAccountRead(row.ID) {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rounds, err := s.lastRound(ctx, db, g, ids)
	if err != nil {
		return apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	for _, row := range rows {
		if round, ok := rounds[row.ID]; ok && !row.Limited && g.WholeAccountRead(row.ID) {
			round := round
			row.LastRound = &round
		}
	}
	return nil
}

func permissionDeniedError() error {
	return apperr.New(apperr.CodePermissionDenied, "auth.permission_denied", "permission denied")
}

func (s *Service) Create(ctx context.Context, actorID uint64, ip, userAgent string, req CreateRequest, opts ...WriteOption) (*Detail, error) {
	o := applyWriteOptions(opts)
	if !scope.FromContext(ctx).CanCreateAccount() {
		return nil, permissionDeniedError()
	}
	name, err := normalizeName(req.Name)
	if err != nil {
		return nil, err
	}
	if err := validateTarget(req.Provider, req.ProjectID); err != nil {
		return nil, err
	}
	regions, err := normalizeRegions(req.Provider, req.EnabledRegions)
	if err != nil {
		return nil, err
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	row := &models.CloudAccount{
		Name:           name,
		Provider:       req.Provider,
		ProjectID:      req.ProjectID,
		ScopeRevision:  1,
		CloudKeyID:     req.CloudKeyID,
		EnabledRegions: models.StringArray(regions),
		Enabled:        enabled,
		Description:    req.Description,
	}
	var out *Detail
	if err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		if err := advisorylock.LockCloudKey(ctx, tx, req.CloudKeyID); err != nil {
			return err
		}
		if err := s.repo.ValidateCloudKeyTx(ctx, tx, req.CloudKeyID, req.Provider); err != nil {
			return err
		}
		conflict, err := s.repo.FindNameAliveTx(ctx, tx, name, 0)
		if err != nil {
			return err
		}
		if conflict {
			return apperr.New(errs.CodeAssetsCloudAccountNameConflict, errs.KeyCloudAccountNameConflict, nameUnavailableMessage)
		}
		if err := s.repo.CreateTx(ctx, tx, row); err != nil {
			return err
		}
		// Read the response inside the transaction: a failed read rolls the
		// create back instead of reporting a committed account as failed.
		out, err = s.detailFor(ctx, tx, o, row.ID)
		return err
	}); err != nil {
		return nil, err
	}
	s.writeAudit(ctx, actorIDOrNil(actorID), "assets.cloud_account.create", row.ID, ip, userAgent, map[string]any{
		"name":        row.Name,
		"provider":    row.Provider,
		"cloudkey_id": row.CloudKeyID,
		"regions":     []string(row.EnabledRegions),
	})
	return out, nil
}

// Get returns the full detail when the request scope may read it; otherwise
// the account is reported as not found.
func (s *Service) Get(ctx context.Context, id uint64, opts ...WriteOption) (*Detail, error) {
	if !CanReadDetail(scope.FromContext(ctx), id) {
		return nil, accountNotFoundError()
	}
	return s.detailTx(ctx, s.repo.DB(), id, applyWriteOptions(opts))
}

// GetForSync loads the account for the manual sync trigger without a scope
// check; the caller must authorize ActionOperate first. The result is never
// serialised to the caller. It reads only the live account row: no key name
// and no sync history, which an operate-only caller may not see.
func (s *Service) GetForSync(ctx context.Context, id uint64) (*Detail, error) {
	row, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	detail := toDetail(*row, "", nil, "")
	return &detail, nil
}

func (s *Service) Update(ctx context.Context, actorID uint64, ip, userAgent string, id uint64, req UpdateRequest, opts ...WriteOption) (*Detail, error) {
	o := applyWriteOptions(opts)
	if err := AuthorizeAction(ctx, id, scope.ActionManage); err != nil {
		return nil, err
	}
	// Reject any submitted binding field without comparing it with the stored
	// value, so the answer never confirms a hidden value.
	if req.Provider != nil || req.ProjectID != nil || req.CloudKeyID != nil {
		return nil, configError("provider, target project and cloud key binding are immutable")
	}
	if req.Name != nil {
		name, err := normalizeName(*req.Name)
		if err != nil {
			return nil, err
		}
		req.Name = &name
	}
	fields := make(map[string]any)
	changed := make([]string, 0, 4)
	removedRegions := make([]string, 0)
	regionsChanged := false
	var out *Detail
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		row, err := s.repo.FindByIDForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if req.EnabledRegions != nil {
			regions, err := normalizeRegions(row.Provider, req.EnabledRegions)
			if err != nil {
				return err
			}
			req.EnabledRegions = regions
		}
		if req.Name != nil && *req.Name != row.Name {
			conflict, err := s.repo.FindNameAliveTx(ctx, tx, *req.Name, row.ID)
			if err != nil {
				return err
			}
			if conflict {
				return apperr.New(errs.CodeAssetsCloudAccountNameConflict, errs.KeyCloudAccountNameConflict, nameUnavailableMessage)
			}
			fields["name"] = *req.Name
			changed = append(changed, "name")
		}
		oldRegions := append([]string(nil), row.EnabledRegions...)
		slices.Sort(oldRegions)
		oldRegions = slices.Compact(oldRegions)
		regionsChanged = req.EnabledRegions != nil && !slices.Equal(req.EnabledRegions, oldRegions)
		if regionsChanged {
			newRegions := make(map[string]struct{}, len(req.EnabledRegions))
			for _, region := range req.EnabledRegions {
				newRegions[region] = struct{}{}
			}
			for _, region := range row.EnabledRegions {
				if _, ok := newRegions[region]; !ok {
					removedRegions = append(removedRegions, region)
				}
			}
			fields["enabled_regions"] = models.StringArray(req.EnabledRegions)
			fields["scope_revision"] = row.ScopeRevision + 1
			changed = append(changed, "enabled_regions")
		}
		if req.Enabled != nil && *req.Enabled != row.Enabled {
			fields["enabled"] = *req.Enabled
			changed = append(changed, "enabled")
		}
		if req.Description != nil && *req.Description != row.Description {
			fields["description"] = *req.Description
			changed = append(changed, "description")
		}
		if len(fields) > 0 {
			rows, err := s.repo.UpdateTx(ctx, tx, id, fields)
			if err != nil {
				return err
			}
			if rows != 1 {
				return accountNotFoundError()
			}
			if len(removedRegions) > 0 {
				// Exits carry the new revision and the editor.
				if _, err := s.cascadeTx(ctx, tx, changes.CascadeContext{
					AccountID: id, Source: changes.SourceScopeChange, ScopeRevision: row.ScopeRevision + 1,
					ActorID: actorIDOrNil(actorID), Regions: removedRegions,
				}); err != nil {
					return err
				}
			}
		}
		// Read the response inside the transaction (see Create).
		out, err = s.detailFor(ctx, tx, o, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return out, nil
	}
	sort.Strings(changed)
	sort.Strings(removedRegions)
	payload := map[string]any{"changed_fields": changed}
	if regionsChanged {
		payload["regions"] = append([]string(nil), req.EnabledRegions...)
		payload["regions_removed"] = removedRegions
	}
	s.writeAudit(ctx, actorIDOrNil(actorID), "assets.cloud_account.update", id, ip, userAgent, payload)
	return out, nil
}

// Delete locks the account, cascades its resources, removes the policies
// that name it, soft-deletes it and records the audit event in one
// transaction; an audit failure rolls everything back.
func (s *Service) Delete(ctx context.Context, actorID uint64, ip, userAgent string, id uint64) (int64, error) {
	if err := AuthorizeAction(ctx, id, scope.ActionManage); err != nil {
		return 0, err
	}
	var cascaded int64
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		row, err := s.repo.FindByIDForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		// Exits carry the locked account's revision and the deleter.
		count, err := s.cascadeTx(ctx, tx, changes.CascadeContext{
			AccountID: id, Source: changes.SourceAccountDelete, ScopeRevision: row.ScopeRevision, ActorID: actorIDOrNil(actorID),
		})
		if err != nil {
			return err
		}
		cascaded = count
		policyIDs, err := s.repo.DeletePoliciesForAccountTx(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := s.repo.SoftDeleteTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if rows != 1 {
			return accountNotFoundError()
		}
		return s.recordTx(ctx, tx, s.auditEvent(actorIDOrNil(actorID), "assets.cloud_account.delete", id, ip, userAgent, map[string]any{
			"name":                     row.Name,
			"cascaded_resources_count": cascaded,
			"deleted_policy_ids":       policyIDs,
		}))
	})
	if err != nil {
		return 0, err
	}
	return cascaded, nil
}

func accountNotFoundError() error {
	return apperr.New(errs.CodeAssetsCloudAccountNotFound, errs.KeyCloudAccountNotFound, "cloud account not found")
}

func (s *Service) List(ctx context.Context, query ListQuery, opts ...WriteOption) (*ListResponse, error) {
	grants := scope.FromContext(ctx)
	items, total, err := s.repo.List(ctx, query, grants)
	if err != nil {
		return nil, err
	}
	cloudKeyIDs := make([]uint64, 0, len(items))
	for i := range items {
		setFlags(&items[i], grants)
		if !CanReadDetail(grants, items[i].ID) {
			items[i].limit()
			continue
		}
		cloudKeyIDs = append(cloudKeyIDs, items[i].CloudKeyID)
	}
	names, err := s.repo.CloudKeyNames(ctx, cloudKeyIDs)
	if err != nil {
		return nil, err
	}
	rows := make([]*Summary, 0, len(items))
	for i := range items {
		if !items[i].Limited {
			items[i].CloudKeyName = names[items[i].CloudKeyID]
		}
		rows = append(rows, &items[i])
	}
	if err := s.attachLastRounds(ctx, s.repo.DB(), applyWriteOptions(opts), rows); err != nil {
		return nil, err
	}
	return &ListResponse{Items: items, Total: total}, nil
}

func (s *Service) RecordSyncTrigger(ctx context.Context, actor *uint64, ip, userAgent string, accountID uint64) {
	row, _ := s.repo.FindByID(ctx, accountID)
	regions := []string{}
	if row != nil {
		regions = append(regions, row.EnabledRegions...)
	}
	s.writeAudit(ctx, actor, "assets.cloud_account.sync_trigger", accountID, ip, userAgent, map[string]any{
		"regions": regions,
		"trigger": "manual",
	})
}

// detailTx reads the account detail through db (a write transaction or the
// pool), including last_round when o and the grants allow it.
func (s *Service) detailTx(ctx context.Context, db *gorm.DB, id uint64, o writeOptions) (*Detail, error) {
	row, err := findByID(ctx, db, id)
	if err != nil {
		return nil, err
	}
	names, err := cloudKeyNames(ctx, db, []uint64{row.CloudKeyID})
	if err != nil {
		return nil, err
	}
	latest, err := latestSyncRuns(ctx, db, []uint64{id})
	if err != nil {
		return nil, err
	}
	sync := latest[id]
	detail := toDetail(*row, names[row.CloudKeyID], sync.startedAt, sync.status)
	setFlags(&detail.Summary, scope.FromContext(ctx))
	if err := s.attachLastRounds(ctx, db, o, []*Summary{&detail.Summary}); err != nil {
		return nil, err
	}
	return &detail, nil
}

func normalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", apperr.New(apperr.CodeValidation, "common.validation", "name is required")
	}
	return name, nil
}

func (s *Service) auditEvent(actor *uint64, action string, id uint64, ip, userAgent string, payload map[string]any) audit.Event {
	return audit.Event{
		UserID: actor, Action: action, TargetType: "cloud_account",
		TargetID: strconv.FormatUint(id, 10), Payload: payload,
		IP: ip, UserAgent: userAgent,
	}
}

// writeAudit records after commit and ignores errors (create, update, sync
// trigger). Delete records inside its transaction through recordTx.
func (s *Service) writeAudit(ctx context.Context, actor *uint64, action string, id uint64, ip, userAgent string, payload map[string]any) {
	_ = s.audit.Record(ctx, s.auditEvent(actor, action, id, ip, userAgent, payload))
}

// recordTx records through the shared recorder bound to tx; its error rolls
// the transaction back.
func (s *Service) recordTx(ctx context.Context, tx *gorm.DB, event audit.Event) error {
	return s.audit.WithTx(tx).Record(ctx, event)
}

func actorIDOrNil(id uint64) *uint64 {
	if id == 0 {
		return nil
	}
	return &id
}
