package scope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/models"
)

// Resolver loads a user's grants from the database. Grants are not cached.
type Resolver struct {
	db *gorm.DB
}

// NewResolver returns a Resolver that falls back to db when Resolve is called
// without a transaction.
func NewResolver(db *gorm.DB) *Resolver { return &Resolver{db: db} }

// resolveSQL loads, in one statement (one snapshot), every policy whose subject
// is the user, a live group the user belongs to, or a live role the user holds,
// together with its target account's enabled regions. The EXISTS guard yields
// no rows when the user is missing, deleted or not enabled.
const resolveSQL = `
SELECT p.id, p.kind, p.account_mode, p.cloud_account_id, p.families, p.regions,
       p.name_pattern, p.tag_exact::text AS tag_exact, p.tag_present, p.action,
       num_nonnulls(p.user_id, p.group_id, p.role_id) AS subject_count,
       (a.id IS NOT NULL) AS account_live,
       COALESCE(a.enabled_regions, '{}') AS account_regions
FROM asset_access_policies p
LEFT JOIN cloud_accounts a ON a.id = p.cloud_account_id AND a.deleted_at IS NULL
WHERE EXISTS (SELECT 1 FROM users u WHERE u.id = @uid AND u.deleted_at IS NULL AND u.status = 'enabled')
  AND (
    p.user_id = @uid
    OR p.group_id IN (
      SELECT m.group_id FROM user_group_members m
      JOIN user_groups g ON g.id = m.group_id AND g.deleted_at IS NULL
      WHERE m.user_id = @uid)
    OR p.role_id IN (
      SELECT ur.role_id FROM user_roles ur
      JOIN roles r ON r.id = ur.role_id AND r.deleted_at IS NULL
      WHERE ur.user_id = @uid)
  )
ORDER BY p.id`

type policyRow struct {
	ID             uint64
	Kind           string
	AccountMode    string
	CloudAccountID *uint64
	Families       models.StringArray `gorm:"type:text[]"`
	Regions        models.StringArray `gorm:"type:text[]"`
	NamePattern    *string
	TagExact       string
	TagPresent     models.StringArray `gorm:"type:text[]"`
	Action         *string
	SubjectCount   int
	AccountLive    bool
	AccountRegions models.StringArray `gorm:"type:text[]"`
}

// Resolve returns the user's effective grants, read through db (the caller's
// transaction) or the resolver's handle when db is nil. Any row that fails to
// decode is an error; callers must deny on error.
func (r *Resolver) Resolve(ctx context.Context, db *gorm.DB, userID uint64) (Grants, error) {
	if db == nil {
		db = r.db
	}
	if userID == 0 {
		return Grants{}, nil
	}
	var rows []policyRow
	if err := db.WithContext(ctx).Raw(resolveSQL, map[string]any{"uid": userID}).Scan(&rows).Error; err != nil {
		return Grants{}, fmt.Errorf("scope: load policies: %w", err)
	}
	var g Grants
	for _, row := range rows {
		if err := g.add(row); err != nil {
			return Grants{}, err
		}
	}
	return g, nil
}

// PolicyGrants evaluates one policy alone, through the same decoder and
// validation Resolve uses, as a one-policy Grants: policy previews evaluate a
// draft, and effective-grant listings use it to drop exactly the policies
// Resolve drops (deleted account, every region removed) and to report the
// regions still in effect. accountLive and accountRegions describe the
// policy's target account; they are ignored for all-accounts policies. The
// subject columns are not checked (a draft may not have a subject yet). A
// malformed policy is an error; an empty result means the policy grants
// nothing.
func PolicyGrants(p models.AssetAccessPolicy, accountLive bool, accountRegions []string) (Grants, error) {
	row := policyRow{
		ID: p.ID, Kind: p.Kind, AccountMode: p.AccountMode, CloudAccountID: p.CloudAccountID,
		Families: p.Families, Regions: p.Regions, NamePattern: p.NamePattern,
		TagExact: string(p.TagExact), TagPresent: p.TagPresent, Action: p.Action,
		SubjectCount: 1, AccountLive: accountLive, AccountRegions: accountRegions,
	}
	var g Grants
	if err := g.add(row); err != nil {
		return Grants{}, err
	}
	return g, nil
}

// add decodes and validates one row, appending its grant unless the grant can
// no longer match anything (deleted account, all regions removed). The row is
// validated in full before it may be dropped, so a malformed row always fails
// the whole Resolve.
func (g *Grants) add(row policyRow) error {
	bad := func(reason string) error {
		return fmt.Errorf("scope: policy %d malformed: %s", row.ID, reason)
	}
	// The subject branches are ORed in SQL; a row with several subjects
	// would grant every one of them, so it is rejected rather than filtered.
	if row.SubjectCount != 1 {
		return bad("policy must have exactly one subject")
	}
	var all bool
	var accountID uint64
	switch row.AccountMode {
	case "all":
		if row.CloudAccountID != nil {
			return bad("all-accounts policy has an account")
		}
		all = true
	case "one":
		if row.CloudAccountID == nil || *row.CloudAccountID == 0 {
			return bad("single-account policy without account")
		}
		accountID = *row.CloudAccountID
	default:
		return bad("unknown account mode")
	}
	// A policy on a soft-deleted account grants nothing (after validation).
	dead := !all && !row.AccountLive

	switch row.Kind {
	case "account_action":
		if row.Action == nil {
			return bad("action missing")
		}
		a := Action(*row.Action)
		if a != ActionOperate && a != ActionManage {
			return bad("unknown action")
		}
		tagExact, err := decodeTagExact(row.TagExact)
		if err != nil {
			return bad(err.Error())
		}
		if len(row.Families) > 0 || len(row.Regions) > 0 || row.NamePattern != nil ||
			len(row.TagPresent) > 0 || len(tagExact) > 0 {
			return bad("account action with read columns")
		}
		if dead {
			return nil
		}
		g.Actions = append(g.Actions, ActionGrant{PolicyID: row.ID, AllAccounts: all, AccountID: accountID, Action: a})
		return nil
	case "resource_read":
	default:
		return bad("unknown kind")
	}

	if row.Action != nil {
		return bad("resource read with action")
	}
	if len(row.Families) == 0 {
		return bad("no families")
	}
	families := make([]Family, 0, len(row.Families))
	conditionsAllowed := true
	for _, s := range row.Families {
		f := Family(s)
		if !validFamily(f) || slices.Contains(families, f) {
			return bad("invalid or duplicate family")
		}
		if !conditionFamilies[f] {
			conditionsAllowed = false
		}
		families = append(families, f)
	}
	slices.Sort(families)

	tagExact, err := decodeTagExact(row.TagExact)
	if err != nil {
		return bad(err.Error())
	}
	var pattern string
	if row.NamePattern != nil {
		if *row.NamePattern == "" {
			return bad("empty name pattern")
		}
		pattern = *row.NamePattern
	}
	for _, k := range row.TagPresent {
		if k == "" {
			return bad("empty tag key")
		}
	}
	for _, reg := range row.Regions {
		if reg == "" {
			return bad("empty region")
		}
	}
	hasConditions := len(row.Regions) > 0 || pattern != "" || len(tagExact) > 0 || len(row.TagPresent) > 0
	if hasConditions && !conditionsAllowed {
		return bad("conditions on a family that does not allow them")
	}
	if len(row.Regions) > 0 && all {
		return bad("regions on an all-accounts policy")
	}

	if dead {
		return nil
	}
	var regions []string
	if len(row.Regions) > 0 {
		// Keep only regions still enabled on the account; a region-limited
		// policy left with none matches nothing and is dropped (never widened
		// to all regions).
		for _, reg := range row.Regions {
			if slices.Contains(row.AccountRegions, reg) {
				regions = append(regions, reg)
			}
		}
		if len(regions) == 0 {
			return nil
		}
	}
	var tagPresent []string
	if len(row.TagPresent) > 0 {
		tagPresent = slices.Clone([]string(row.TagPresent))
	}
	g.Read = append(g.Read, ReadGrant{
		PolicyID: row.ID, AllAccounts: all, AccountID: accountID, Families: families,
		Regions: regions, NamePattern: pattern, TagExact: tagExact, TagPresent: tagPresent,
	})
	return nil
}

// Limits mirrored from the schema CHECKs (aap_valid_tag_exact).
const (
	maxTagPairs  = 10
	maxTagLength = 128
)

// decodeTagExact strictly decodes tag_exact: the top level must be a JSON
// object (not null), every key non-empty, every value a JSON string (null is
// rejected, "" is allowed), within the pair and length limits. An empty
// object decodes to a nil map.
func decodeTagExact(raw string) (map[string]string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, errors.New("tag_exact is not a JSON object")
	}
	if obj == nil {
		return nil, errors.New("tag_exact is null")
	}
	if len(obj) > maxTagPairs {
		return nil, errors.New("tag_exact has too many pairs")
	}
	if len(obj) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		if k == "" || utf8.RuneCountInString(k) > maxTagLength {
			return nil, errors.New("tag_exact key empty or too long")
		}
		v = bytes.TrimSpace(v)
		if len(v) == 0 || v[0] != '"' {
			return nil, errors.New("tag_exact value is not a string")
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			return nil, errors.New("tag_exact value is not a string")
		}
		if utf8.RuneCountInString(str) > maxTagLength {
			return nil, errors.New("tag_exact value too long")
		}
		out[k] = str
	}
	return out, nil
}

type ctxKey struct{}

// WithGrants stores the scope in ctx.
func WithGrants(ctx context.Context, g Grants) context.Context {
	return context.WithValue(ctx, ctxKey{}, g)
}

// FromContext returns the scope stored in ctx; absent means the zero (deny)
// scope.
func FromContext(ctx context.Context) Grants {
	g, _ := ctx.Value(ctxKey{}).(Grants)
	return g
}

// Middleware resolves the authenticated user's grants and stores them in the
// request context. It must run after JWTAuth. A resolve failure aborts with
// CodeInternal; the request never continues with an empty or unrestricted
// scope after an error.
func Middleware(r *Resolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetUint64(middleware.CtxKeyUserID)
		if uid == 0 {
			response.Error(c, apperr.New(apperr.CodeTokenInvalid, "auth.unauthenticated", "authentication required"))
			c.Abort()
			return
		}
		ctx := c.Request.Context()
		g, err := r.Resolve(ctx, r.db, uid)
		if err != nil {
			response.Error(c, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "data scope lookup failed"))
			c.Abort()
			return
		}
		c.Request = c.Request.WithContext(WithGrants(ctx, g))
		c.Next()
	}
}
