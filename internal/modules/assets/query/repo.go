// Package query provides provider-neutral, read-only asset projections.
package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/netip"
	"strings"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type Repo struct{ db *gorm.DB }

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

// Filter is shared by the family reads. NetworkRef is always the full native reference.
type Filter struct {
	Provider       string
	AccountID      uint64
	ProjectID      string
	Region         string
	Zone           string
	Q              string
	IncludeDeleted bool
	Page           int
	Size           int
	State          string
	Status         string
	Engine         string
	NetworkRef     string
	IP             string
	PrivateIPOnly  bool
	TagKey         string
	// TagOp is "" (legacy matching), "exists", "equals", "empty" or "missing".
	TagOp    string
	TagValue string
	// Related is a parsed drill-down (ParseRelationParams); nil means none.
	// It always reads live targets: IncludeDeleted is ignored.
	Related *RelatedFilter
}

// Tag filter operators. The absent operator keeps the legacy matching:
// an empty value tests key existence, otherwise the exact pair.
const (
	TagOpExists  = "exists"
	TagOpEquals  = "equals"
	TagOpEmpty   = "empty"
	TagOpMissing = "missing"
)

func (f Filter) Validate() error {
	if f.Provider != "" && f.Provider != "aws" && f.Provider != "aliyun" && f.Provider != "gcp" {
		return invalid("invalid asset provider")
	}
	if f.AccountID > math.MaxInt64 {
		return invalid("account_id exceeds database range")
	}
	if f.Page < 1 || f.Size < 1 || f.Size > 200 {
		return invalid("page must be positive and size must be between 1 and 200")
	}
	if f.Page-1 > math.MaxInt/f.Size {
		return invalid("pagination offset exceeds supported range")
	}
	if err := f.validateTag(); err != nil {
		return err
	}
	if f.IP != "" {
		if address, err := netip.ParseAddr(f.IP); err != nil || address.Zone() != "" {
			return invalid("invalid IP address")
		}
	}
	return nil
}

// validateTag applies the operator value rules. Values arrive trimmed from
// the services; the absent operator adds no new rule (no length limit).
func (f Filter) validateTag() error {
	if (f.TagValue != "" || f.TagOp != "") && f.TagKey == "" {
		return invalid("tag_op and tag_value require tag_key")
	}
	switch f.TagOp {
	case "":
	case TagOpEquals:
		if strings.TrimSpace(f.TagValue) == "" {
			return invalid("tag_op equals requires tag_value")
		}
	case TagOpExists, TagOpEmpty, TagOpMissing:
		if f.TagValue != "" {
			return invalid("tag_op " + f.TagOp + " does not accept tag_value")
		}
	default:
		return invalid("invalid tag_op")
	}
	return nil
}

func invalid(message string) error {
	return apperr.New(apperr.CodeValidation, "common.validation", message)
}

type Base struct {
	ID               uint64            `json:"id"`
	AssetKey         string            `json:"asset_key"`
	Provider         string            `json:"provider"`
	CloudAccountID   uint64            `json:"cloud_account_id"`
	CloudAccountName string            `json:"cloud_account_name,omitempty"`
	ProjectID        string            `json:"project_id"`
	LocationType     string            `json:"location_type"`
	Location         string            `json:"location"`
	Region           string            `json:"region"`
	Zone             string            `json:"zone"`
	NativeID         string            `json:"native_id"`
	NativeStatus     string            `json:"native_status"`
	Name             string            `json:"name"`
	Tags             map[string]string `json:"tags"`
	TagsObservedAt   *time.Time        `json:"tags_observed_at" extensions:"x-nullable"` // When the collector last read this row's tags; null means no tag evidence for the current snapshot (stored tags may be historical).
	TagStatus        string            `json:"tag_status" enums:"observed,unknown,not_collected,not_applicable"`
	LastSeenAt       time.Time         `json:"last_seen_at"`
	Deleted          bool              `json:"deleted"`
}

type projectionRow struct {
	ID               uint64
	Provider         string
	CloudAccountID   uint64
	CloudAccountName string
	ProjectID        string
	Region           string
	Zone             string
	LocationType     string
	Location         string
	NativeID         string
	NativeStatus     string
	Name             string
	Tags             datatypes.JSON
	TagsObservedAt   *time.Time
	LastSeenAt       time.Time
	DeletedAt        *time.Time
	Facts            datatypes.JSON
	NativeDetails    datatypes.JSON
	// identityHidden is set after the scan when the caller lacks detail
	// access to the row's account; projections then blank account
	// identifiers such as the AWS owner ID.
	identityHidden bool
}

func (row projectionRow) base(family string) Base {
	tags := map[string]string{}
	_ = json.Unmarshal(row.Tags, &tags)
	if tags == nil {
		tags = map[string]string{}
	}
	return Base{ID: row.ID, AssetKey: (resource.AssetKey{Provider: row.Provider, Family: family, ID: row.ID}).String(), Provider: row.Provider, CloudAccountID: row.CloudAccountID, CloudAccountName: row.CloudAccountName, ProjectID: row.ProjectID, LocationType: row.LocationType, Location: row.Location, Region: row.Region, Zone: row.Zone, NativeID: row.NativeID, NativeStatus: row.NativeStatus, Name: row.Name, Tags: tags, TagsObservedAt: row.TagsObservedAt, TagStatus: string(resource.RowTagStatus(row.Provider, family, row.TagsObservedAt)), LastSeenAt: row.LastSeenAt, Deleted: row.DeletedAt != nil}
}

// Tag evidence expressions for projection: tables with the tags_observed_at
// column, and the sources whose tags are not applicable (no column).
const (
	tagsObserved   = "r.tags_observed_at"
	noTagsObserved = "NULL::timestamptz"
)

// All arguments here originate in static family definitions, never in request input.
// Rows of a soft-deleted account are excluded for every caller, System() included.
func projection(provider, table, nativeID, name, status, zone, locationScope, facts, details, observed string) string {
	locationType, location := "'region'", "r.region"
	if locationScope == "global" {
		locationType, location = "'global'", "'global'"
	}
	if locationScope == "zone" {
		locationType, location = "'zone'", zone
	}
	return "SELECT r.id, '" + provider + "'::text AS provider, r.cloud_account_id, COALESCE(a.name,'') AS cloud_account_name, COALESCE(a.project_id,'') AS project_id, r.region::text, " + zone + "::text AS zone, " + locationType + "::text AS location_type, " + location + "::text AS location, " + nativeID + "::text AS native_id, " + status + "::text AS native_status, " + name + "::text AS name, r.tags, " + observed + " AS tags_observed_at, r.last_seen_at, r.deleted_at, " + facts + " AS facts, " + details + " AS native_details FROM " + table + " r LEFT JOIN cloud_accounts a ON a.id = r.cloud_account_id WHERE a.deleted_at IS NULL"
}

func union(sources map[string]string, provider string) string {
	if provider != "" {
		return sources[provider]
	}
	return sources["aws"] + " UNION ALL " + sources["aliyun"] + " UNION ALL " + sources["gcp"]
}

func commonWhere(f Filter) (string, []any) {
	clauses := []string{"TRUE"}
	args := []any{}
	if !f.IncludeDeleted {
		clauses = append(clauses, "deleted_at IS NULL")
	}
	add := func(condition string, value any) { clauses = append(clauses, condition); args = append(args, value) }
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.AccountID != 0 {
		add("cloud_account_id = ?", f.AccountID)
	}
	if f.ProjectID != "" {
		add("project_id = ?", f.ProjectID)
	}
	if f.Region != "" {
		add("region = ?", f.Region)
	}
	if f.Zone != "" {
		add("zone = ?", f.Zone)
	}
	if f.Q != "" {
		term := "%" + f.Q + "%"
		clauses = append(clauses, `(name ILIKE ? OR native_id ILIKE ? OR facts->>'private_ip' ILIKE ? OR facts->>'group_name' ILIKE ? OR facts->>'description' ILIKE ? OR EXISTS (SELECT 1 FROM jsonb_each_text(tags) tag WHERE tag.value ILIKE ?) OR EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(facts->'endpoints','[]'::jsonb)) ep WHERE ep->>'address' ILIKE ?))`)
		args = append(args, term, term, term, term, term, term, term)
	}
	if f.TagKey != "" {
		pair := func(value string) string {
			raw, _ := json.Marshal(map[string]string{f.TagKey: value})
			return string(raw)
		}
		switch f.TagOp {
		case TagOpExists:
			add("jsonb_exists(tags, ?)", f.TagKey)
		case TagOpEquals:
			add("tags @> ?::jsonb", pair(f.TagValue))
		case TagOpEmpty:
			// Governance operators need evidence: rows whose tags were never
			// observed, or whose provider has no tags (NULL), never match.
			add("(tags_observed_at IS NOT NULL AND tags @> ?::jsonb)", pair(""))
		case TagOpMissing:
			add("(tags_observed_at IS NOT NULL AND NOT jsonb_exists(tags, ?))", f.TagKey)
		default:
			// Legacy matching, unchanged.
			if f.TagValue == "" {
				add("jsonb_exists(tags, ?)", f.TagKey)
			} else {
				add("tags @> ?::jsonb", pair(f.TagValue))
			}
		}
	}
	return strings.Join(clauses, " AND "), args
}

const stableOrder = "(deleted_at IS NOT NULL) ASC, last_seen_at DESC, provider ASC, id DESC"

// scopedWhere ANDs the data scope with the client filters. ok is false when the
// scope can match no row, so callers skip the query entirely. include_deleted
// reveals deleted rows only on accounts the caller reads whole.
func scopedWhere(g scope.Grants, fam scope.Family, f Filter, extra string, extraArgs []any) (string, []any, bool) {
	pred, args := g.Predicate(fam)
	if pred == "FALSE" {
		return "", nil, false
	}
	where, filterArgs := commonWhere(f)
	where = pred + " AND " + where
	args = append(args, filterArgs...)
	if f.IncludeDeleted {
		whole, wholeArgs := g.WholeAccountReadPredicate("cloud_account_id")
		switch whole {
		case "TRUE":
		case "FALSE":
			where += " AND deleted_at IS NULL"
		default:
			where += " AND (deleted_at IS NULL OR " + whole + ")"
			args = append(args, wholeArgs...)
		}
	}
	if f.ProjectID != "" {
		// The project ID is an account identifier: filtering by it must not
		// confirm a project the caller may not read.
		detail, detailArgs := g.AccountDetailPredicate("cloud_account_id")
		switch detail {
		case "TRUE":
		case "FALSE":
			return "", nil, false
		default:
			where += " AND " + detail
			args = append(args, detailArgs...)
		}
	}
	if extra != "" {
		where += " AND (" + extra + ")"
		args = append(args, extraArgs...)
	}
	return where, args, true
}

// accountIdentity is a scanned row that carries account identifiers.
type accountIdentity interface {
	accountID() uint64
	hideIdentity()
}

func (row *projectionRow) accountID() uint64 { return row.CloudAccountID }
func (row *projectionRow) hideIdentity() {
	row.ProjectID = ""
	row.identityHidden = true
}

// hideAccountIdentity blanks the account identifiers of rows whose account
// the caller cannot read in detail, matching the limited account rows. It is
// the one rule for every scanned row type (family reads and search).
func hideAccountIdentity[T any, P interface {
	*T
	accountIdentity
}](g scope.Grants, rows []T) {
	for i := range rows {
		row := P(&rows[i])
		if !g.ReadsAccountDetail(row.accountID()) {
			row.hideIdentity()
		}
	}
}

// readTxOptions are the transaction options of every count-plus-page read:
// the count and the page observe one snapshot.
var readTxOptions = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}

// page reads one count-plus-page of a family list. fam is the policy
// family and family the public one. A drill-down (f.Related) is live only:
// IncludeDeleted is normalized before the target predicate is built, the
// source is re-resolved in the read transaction, and a gone or ineligible
// source returns an empty page with no target statement.
func (r *Repo) page(ctx context.Context, g scope.Grants, fam scope.Family, family string, sources map[string]string, f Filter, extra string, extraArgs []any) ([]projectionRow, int64, error) {
	if err := f.Validate(); err != nil {
		return nil, 0, err
	}
	if f.Related != nil {
		if f.Related.Group.Target != family {
			return nil, 0, invalid("relation does not target this list")
		}
		f.IncludeDeleted = false
	}
	where, args, ok := scopedWhere(g, fam, f, extra, extraArgs)
	if !ok {
		return []projectionRow{}, 0, nil
	}
	relation := union(sources, f.Provider)
	rows := []projectionRow{}
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		where, args := where, args
		if f.Related != nil {
			clause, clauseArgs, live, err := drillDownWhere(ctx, tx, g, *f.Related)
			if err != nil || !live {
				return err
			}
			where += " AND " + clause
			args = append(append([]any{}, args...), clauseArgs...)
		}
		base := " FROM (" + relation + ") assets WHERE " + where
		if err := tx.Raw("SELECT count(*)"+base, args...).Scan(&total).Error; err != nil {
			return err
		}
		pageArgs := append(append([]any{}, args...), f.Size, (f.Page-1)*f.Size)
		return tx.Raw("SELECT *"+base+" ORDER BY "+stableOrder+" LIMIT ? OFFSET ?", pageArgs...).Scan(&rows).Error
	}, readTxOptions)
	if err != nil {
		return nil, 0, err
	}
	hideAccountIdentity(g, rows)
	return rows, total, nil
}

func (r *Repo) find(ctx context.Context, g scope.Grants, fam scope.Family, sources map[string]string, key, family string, includeDeleted bool) (*projectionRow, error) {
	parsed, err := resource.ParseAssetKey(key, family)
	if err != nil {
		return nil, invalid("invalid asset key")
	}
	rows, _, err := r.page(ctx, g, fam, family, sources, Filter{Provider: parsed.Provider, IncludeDeleted: includeDeleted, Page: 1, Size: 1}, "id = ?", []any{parsed.ID})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &rows[0], nil
}

// familySources lists the projection sources of each policy family.
var familySources = map[scope.Family][]map[string]string{
	scope.FamilyInstance: {instanceSources},
	scope.FamilyNetwork:  {vpcSources, subnetSources},
	scope.FamilyFirewall: {firewallSources},
	scope.FamilyDatabase: {databaseSources},
}

// Count returns the active rows of a policy family that match every given
// grant set. No grant set, or any set that matches nothing, counts zero.
func (r *Repo) Count(ctx context.Context, fam scope.Family, gs ...scope.Grants) (int64, error) {
	sources, ok := familySources[fam]
	if !ok {
		return 0, invalid("invalid asset family")
	}
	if len(gs) == 0 {
		return 0, nil
	}
	clauses := []string{"deleted_at IS NULL"}
	var args []any
	for _, g := range gs {
		pred, predArgs := g.Predicate(fam)
		if pred == "FALSE" {
			return 0, nil
		}
		clauses = append(clauses, pred)
		args = append(args, predArgs...)
	}
	relations := make([]string, len(sources))
	for i, s := range sources {
		relations[i] = union(s, "")
	}
	var total int64
	err := r.db.WithContext(ctx).Raw("SELECT count(*) FROM ("+strings.Join(relations, " UNION ALL ")+") assets WHERE "+strings.Join(clauses, " AND "), args...).Scan(&total).Error
	return total, err
}
