package datapolicy

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
)

// AccountLocker locks and returns one live cloud account inside tx
// (account.Repo.FindByIDForUpdate). A missing or deleted account returns an
// error.
type AccountLocker interface {
	FindByIDForUpdate(ctx context.Context, tx *gorm.DB, id uint64) (*models.CloudAccount, error)
	FindByID(ctx context.Context, id uint64) (*models.CloudAccount, error)
}

// Counter counts active assets of a family matching every grant set
// (query.Repo.Count).
type Counter interface {
	Count(ctx context.Context, fam scope.Family, gs ...scope.Grants) (int64, error)
}

// GrantsResolver resolves a user's current grants (scope.Resolver).
type GrantsResolver interface {
	Resolve(ctx context.Context, db *gorm.DB, userID uint64) (scope.Grants, error)
}

// Service administers asset data policies. Every mutation writes its audit
// event through the shared recorder in the same transaction. Grants are
// resolved per request, so no cache is invalidated here.
type Service struct {
	repo     *Repo
	accounts AccountLocker
	resolver GrantsResolver
	counter  Counter
	audit    *audit.Recorder
}

func NewService(repo *Repo, accounts AccountLocker, resolver GrantsResolver, counter Counter, rec *audit.Recorder) *Service {
	return &Service{repo: repo, accounts: accounts, resolver: resolver, counter: counter, audit: rec}
}

const targetType = "data_policy"

// WriteOption tunes the response of a write.
type WriteOption func(*writeOptions)

type writeOptions struct{ idOnly bool }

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

// view is the write response: {id} only when the caller cannot read
// policies, otherwise the view read inside the write transaction.
func (o writeOptions) view(tx *gorm.DB, id uint64) (*PolicyView, error) {
	if o.idOnly {
		return &PolicyView{ID: id}, nil
	}
	return viewOf(tx, id)
}

// maxUpdateAttempts bounds retries when a policy's target changes between
// reading it and locking it.
const maxUpdateAttempts = 3

var errTargetMoved = errors.New("datapolicy: policy target changed while locking")

func errNotFound() error {
	return apperr.New(apperr.CodeNotFound, "common.not_found", "data policy not found")
}

func errTargetInvalid() error {
	return apperr.New(apperr.CodeDataPolicyTargetInvalid, "data_policy.target_invalid", "cloud account does not exist")
}

func errVersionConflict() error {
	return apperr.New(apperr.CodeDataPolicyVersionConflict, "data_policy.version_conflict",
		"data policy changed since it was opened; reload and review")
}

// sameVersion compares updated_at values at the microsecond precision
// PostgreSQL stores.
func sameVersion(stored, expected time.Time) bool {
	return stored.Truncate(time.Microsecond).Equal(expected.Truncate(time.Microsecond))
}

func errSubjectInvalid() error {
	return apperr.New(apperr.CodeDataPolicySubjectInvalid, "data_policy.subject_invalid", "subject does not exist")
}

func mapNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errNotFound()
	}
	return err
}

// mapAccountErr turns the account repository's not-found into 46101.
func mapAccountErr(err error) error {
	if be, ok := apperr.AsBiz(err); ok && be.Code == apperr.CodeAssetsCloudAccountNotFound {
		return errTargetInvalid()
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errTargetInvalid()
	}
	return err
}

func (s *Service) List(ctx context.Context, q ListQuery) ([]PolicyView, error) {
	if q.SubjectType != "" {
		if _, ok := subjectColumn(q.SubjectType); !ok {
			return nil, invalid("subject_type_invalid", "subject type must be user, group or role")
		}
	} else if q.SubjectID != 0 {
		return nil, invalid("subject_type_required", "subject_id requires subject_type")
	}
	if !validID(q.SubjectID) || !validID(q.AccountID) {
		return nil, invalid("id_out_of_range", "ID is out of range")
	}
	if q.Kind != "" && q.Kind != kindResourceRead && q.Kind != kindAccountAction {
		return nil, invalid("kind_invalid", "kind must be resource_read or account_action")
	}
	rows, err := s.repo.List(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyView, 0, len(rows))
	for _, r := range rows {
		v, err := toView(r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uint64) (*PolicyView, error) {
	if !validID(id) {
		return nil, errNotFound()
	}
	return viewOf(s.repo.DB().WithContext(ctx), id)
}

// viewOf reads one policy view through db (inside a write transaction, so a
// delete committed right after the write cannot turn success into 404).
func viewOf(db *gorm.DB, id uint64) (*PolicyView, error) {
	row, err := getView(db, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	v, err := toView(*row)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// lockTargets locks the policy's subject FOR SHARE, then the target accounts
// FOR UPDATE in ascending ID order (the old target too when it differs), and
// re-checks that the subject and the new account are live. It returns the new
// account (nil for all-accounts policies). Subject before account matches
// every other writer: account deletion locks only the account, subject
// deletion only the subject, and both then delete policy rows.
func (s *Service) lockTargets(ctx context.Context, tx *gorm.DB, n *normalized, oldAccount *uint64) (*models.CloudAccount, error) {
	if _, err := LockSubjectTx(tx, n.subjectType, n.subjectID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errSubjectInvalid()
		}
		return nil, err
	}
	newID := uint64(0)
	if n.policy.CloudAccountID != nil {
		newID = *n.policy.CloudAccountID
	}
	oldID := uint64(0)
	if oldAccount != nil && *oldAccount != newID {
		oldID = *oldAccount
	}
	lockNew := func() (*models.CloudAccount, error) {
		if newID == 0 {
			return nil, nil
		}
		acc, err := s.accounts.FindByIDForUpdate(ctx, tx, newID)
		if err != nil {
			return nil, mapAccountErr(err)
		}
		return acc, nil
	}
	var acc *models.CloudAccount
	var err error
	if oldID != 0 && oldID < newID {
		if err := LockAccountRowTx(tx, oldID); err != nil {
			return nil, err
		}
		oldID = 0
	}
	if acc, err = lockNew(); err != nil {
		return nil, err
	}
	if oldID != 0 {
		if err := LockAccountRowTx(tx, oldID); err != nil {
			return nil, err
		}
	}
	if acc != nil {
		if err := checkRegions(n.policy.Regions, acc.EnabledRegions); err != nil {
			return nil, err
		}
	}
	return acc, nil
}

func (s *Service) Create(ctx context.Context, actorID uint64, ip, ua string, in PolicyInput, opts ...WriteOption) (*PolicyView, error) {
	o := applyWriteOptions(opts)
	n, err := validate(in, true)
	if err != nil {
		return nil, err
	}
	p := n.policy
	if actorID != 0 {
		p.CreatedBy = &actorID
	}
	var view *PolicyView
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := s.lockTargets(ctx, tx, n, nil); err != nil {
			return err
		}
		if err := CreateTx(tx, &p); err != nil {
			return err
		}
		if err := s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: actorOrNil(actorID), Action: "data_policy.create", TargetType: targetType, TargetID: idStr(p.ID),
			Payload: summaryOf(p.ID, &p),
			IP:      ip, UserAgent: ua,
		}); err != nil {
			return err
		}
		view, err = o.view(tx, p.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}

// Update replaces the policy. Retargeting (a new subject or account) takes
// the same locks as Create, plus the old account's row lock. The input must
// carry the updated_at of the version the editor opened; once the policy row
// is locked a different stored value fails with 46103 (optimistic
// concurrency), so a full save never reverts another editor's change.
func (s *Service) Update(ctx context.Context, actorID uint64, ip, ua string, id uint64, in PolicyInput, opts ...WriteOption) (*PolicyView, error) {
	o := applyWriteOptions(opts)
	if !validID(id) {
		return nil, errNotFound()
	}
	n, err := validate(in, true)
	if err != nil {
		return nil, err
	}
	if in.ExpectedUpdatedAt == nil {
		return nil, invalid("version_required", "expected_updated_at is required")
	}
	expected := *in.ExpectedUpdatedAt
	var view *PolicyView
	for attempt := 0; ; attempt++ {
		err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Read the old target first so the account locks are taken
			// before the policy row lock (account and subject deletion take
			// their row lock, then delete policy rows).
			cur, err := ReadTargetTx(tx, id)
			if err != nil {
				return err
			}
			if _, err := s.lockTargets(ctx, tx, n, cur.CloudAccountID); err != nil {
				return err
			}
			locked, err := LockTargetTx(tx, id)
			if err != nil {
				return err
			}
			if !sameID(locked.CloudAccountID, cur.CloudAccountID) {
				return errTargetMoved
			}
			if !sameVersion(locked.UpdatedAt, expected) {
				return errVersionConflict()
			}
			if err := UpdateTx(tx, id, &n.policy); err != nil {
				return err
			}
			if err := s.audit.WithTx(tx).Record(ctx, audit.Event{
				UserID: actorOrNil(actorID), Action: "data_policy.update", TargetType: targetType, TargetID: idStr(id),
				Payload: map[string]any{
					"before": targetSummary(locked),
					"after":  summaryOf(id, &n.policy),
				},
				IP: ip, UserAgent: ua,
			}); err != nil {
				return err
			}
			view, err = o.view(tx, id)
			return err
		})
		if errors.Is(err, errTargetMoved) && attempt+1 < maxUpdateAttempts {
			continue
		}
		break
	}
	if errors.Is(err, errTargetMoved) {
		return nil, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "data policy changed concurrently; retry")
	}
	if err != nil {
		return nil, mapNotFound(err)
	}
	return view, nil
}

func (s *Service) Delete(ctx context.Context, actorID uint64, ip, ua string, id uint64) error {
	if !validID(id) {
		return errNotFound()
	}
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		t, err := DeleteTx(tx, id)
		if err != nil {
			return err
		}
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: actorOrNil(actorID), Action: "data_policy.delete", TargetType: targetType, TargetID: idStr(id),
			Payload: targetSummary(t),
			IP:      ip, UserAgent: ua,
		})
	})
	return mapNotFound(err)
}

// AccountOptions lists every live cloud account for the policy form. It is
// deliberately unscoped: only data-policy administrators reach it.
func (s *Service) AccountOptions(ctx context.Context) ([]AccountOption, error) {
	rows, err := s.repo.AccountOptions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AccountOption, 0, len(rows))
	for _, r := range rows {
		regions := []string(r.EnabledRegions)
		if regions == nil {
			regions = []string{}
		}
		out = append(out, AccountOption{ID: r.ID, Name: r.Name, Provider: r.Provider, EnabledRegions: regions})
	}
	return out, nil
}

func (s *Service) SubjectOptions(ctx context.Context, subjectType, q string) ([]SubjectOption, error) {
	if len(q) > maxNameLen*4 || !cleanText(q, maxNameLen) {
		return nil, invalid("query_invalid", "search text is invalid or too long")
	}
	return s.repo.SubjectOptions(ctx, subjectType, q)
}

// Preview counts, per family of the candidate, the active assets it would
// match intersected with the editor's own read grants, resolved now (no
// cache). Any resolve failure fails closed with an error. canReadAssets is
// whether the editor holds assets:resource:read; without it every requested
// family counts zero and no count runs, so the preview reveals no asset
// information beyond the editor's function permissions. A single target
// account is checked (live, regions enabled) for every kind, as on save.
func (s *Service) Preview(ctx context.Context, editorID uint64, in PolicyInput, canReadAssets bool) (*PreviewResult, error) {
	n, err := validate(in, false)
	if err != nil {
		return nil, err
	}
	var regions []string
	if n.policy.CloudAccountID != nil {
		acc, err := s.accounts.FindByID(ctx, *n.policy.CloudAccountID)
		if err != nil {
			return nil, mapAccountErr(err)
		}
		if err := checkRegions(n.policy.Regions, acc.EnabledRegions); err != nil {
			return nil, err
		}
		regions = acc.EnabledRegions
	}
	res := &PreviewResult{}
	if n.policy.Kind != kindResourceRead {
		return res, nil
	}
	if !canReadAssets {
		for _, f := range n.policy.Families {
			res.Counts.set(scope.Family(f), 0)
		}
		return res, nil
	}
	candidate, err := scope.PolicyGrants(n.policy, true, regions)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeValidation, "data_policy.invalid", "policy is invalid")
	}
	editor, err := s.resolver.Resolve(ctx, nil, editorID)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "data scope lookup failed")
	}
	for _, f := range n.policy.Families {
		fam := scope.Family(f)
		c, err := s.counter.Count(ctx, fam, candidate, editor)
		if err != nil {
			return nil, err
		}
		res.Counts.set(fam, c)
	}
	return res, nil
}

func (c *PreviewCounts) set(fam scope.Family, n int64) {
	switch fam {
	case scope.FamilyInstance:
		c.Instance = &n
	case scope.FamilyNetwork:
		c.Network = &n
	case scope.FamilyFirewall:
		c.Firewall = &n
	case scope.FamilyDatabase:
		c.Database = &n
	}
}

// Effective lists the policies that currently apply to a live user, with
// their source. A disabled user has none. Each policy is evaluated with
// scope.PolicyGrants against its account's liveness and enabled regions
// (read in the same statement), so exactly the policies Resolve drops are
// skipped and Regions shows only the regions still in effect. A malformed
// policy fails the whole listing, as it fails Resolve.
func (s *Service) Effective(ctx context.Context, userID uint64) ([]EffectiveGrant, error) {
	if !validID(userID) {
		return nil, apperr.New(apperr.CodeNotFound, "common.not_found", "user not found")
	}
	live, err := s.repo.UserLive(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !live {
		return nil, apperr.New(apperr.CodeNotFound, "common.not_found", "user not found")
	}
	rows, err := s.repo.Effective(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]EffectiveGrant, 0, len(rows))
	for _, r := range rows {
		v, err := toView(r)
		if err != nil {
			return nil, err
		}
		g, err := scope.PolicyGrants(policyOf(r), r.AccountLive, r.AccountRegions)
		if err != nil {
			return nil, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "stored data policy is malformed")
		}
		switch {
		case len(g.Read) == 1:
			v.Regions = nonNil(g.Read[0].Regions)
		case len(g.Actions) == 1:
		default:
			continue // grants nothing (deleted account, every region removed)
		}
		out = append(out, EffectiveGrant{Policy: v, Source: r.Source, SourceName: r.SubjectName})
	}
	return out, nil
}

// summaryOf is the audit summary of a policy: identity, kind, families,
// action, subject and target. Condition values (regions, name pattern, tags)
// are never recorded.
func summaryOf(id uint64, p *models.AssetAccessPolicy) map[string]any {
	return targetSummary(&PolicyTarget{
		ID: id, Kind: p.Kind, UserID: p.UserID, GroupID: p.GroupID, RoleID: p.RoleID,
		AccountMode: p.AccountMode, CloudAccountID: p.CloudAccountID, Action: p.Action, Families: p.Families,
	})
}

func targetSummary(t *PolicyTarget) map[string]any {
	subjectType, subjectID := subjectOf(t.UserID, t.GroupID, t.RoleID)
	out := map[string]any{
		"policy_id": t.ID,
		"kind":      t.Kind,
		"subject":   map[string]any{"type": subjectType, "id": subjectID},
		"target":    map[string]any{"account_mode": t.AccountMode, "cloud_account_id": t.CloudAccountID},
	}
	if t.Kind == kindResourceRead {
		families := []string(t.Families)
		if families == nil {
			families = []string{}
		}
		out["families"] = families
	}
	if t.Action != nil {
		out["action"] = *t.Action
	}
	return out
}

func subjectOf(userID, groupID, roleID *uint64) (string, uint64) {
	switch {
	case userID != nil:
		return SubjectUser, *userID
	case groupID != nil:
		return SubjectGroup, *groupID
	case roleID != nil:
		return SubjectRole, *roleID
	}
	return "", 0
}

func toView(r ViewRow) (PolicyView, error) {
	subjectType, subjectID := subjectOf(r.UserID, r.GroupID, r.RoleID)
	tags := map[string]string{}
	if r.TagExact != "" {
		if err := json.Unmarshal([]byte(r.TagExact), &tags); err != nil {
			return PolicyView{}, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "stored data policy is malformed")
		}
	}
	v := PolicyView{
		ID: r.ID, Name: r.Name, Description: r.Description,
		SubjectType: subjectType, SubjectID: subjectID, SubjectName: r.SubjectName,
		Kind: r.Kind, AccountMode: r.AccountMode, CloudAccountID: r.CloudAccountID, AccountName: r.AccountName,
		Families: nonNil(r.Families), Regions: nonNil(r.Regions), TagExact: tags, TagPresent: nonNil(r.TagPresent),
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.NamePattern != nil {
		v.NamePattern = *r.NamePattern
	}
	if r.Action != nil {
		v.Action = *r.Action
	}
	return v, nil
}

// policyOf rebuilds the stored policy from a view row for scope evaluation.
func policyOf(r ViewRow) models.AssetAccessPolicy {
	return models.AssetAccessPolicy{
		ID: r.ID, UserID: r.UserID, GroupID: r.GroupID, RoleID: r.RoleID, Kind: r.Kind,
		AccountMode: r.AccountMode, CloudAccountID: r.CloudAccountID, Families: r.Families,
		Regions: r.Regions, TagPresent: r.TagPresent, NamePattern: r.NamePattern,
		TagExact: datatypes.JSON(r.TagExact), Action: r.Action,
	}
}

func nonNil(a []string) []string {
	if a == nil {
		return []string{}
	}
	return []string(a)
}

func sameID(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func actorOrNil(id uint64) *uint64 {
	if id == 0 {
		return nil
	}
	return &id
}

func idStr(id uint64) string { return strconv.FormatUint(id, 10) }
