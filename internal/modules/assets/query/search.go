package query

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// SearchMatch is the resolved meaning of a search request, echoed to the
// caller. It is never a request input.
type SearchMatch string

const (
	MatchText     SearchMatch = "text"
	MatchIP       SearchMatch = "ip"
	MatchCIDR     SearchMatch = "cidr"
	MatchAssetKey SearchMatch = "asset_key"
	MatchTagPair  SearchMatch = "tag_pair"
	MatchFilters  SearchMatch = "filters"
)

// SearchCriteria is one validated search over one public family. Filter
// carries the structured filters (provider, account, project, region, tags)
// and paging; its Q is ignored, the primary criterion lives in the fields.
// For MatchAssetKey, KeyID is zero when the key names another family.
type SearchCriteria struct {
	Family       string
	Match        SearchMatch
	Text         string
	IP           string
	CIDR         string
	TagPairKey   string
	TagPairValue string
	KeyProvider  string
	KeyID        uint64
	Filter       Filter
}

// SearchRow is one search hit. Subnets add the parent network reference.
type SearchRow struct {
	Base
	Family     string `json:"family"`
	NetworkRef string `json:"network_ref,omitempty"`
}

type addressKind int

const (
	addressNone addressKind = iota
	addressHosts
	addressBlocks
)

// searchFamily is the static description of one public family for search.
type searchFamily struct {
	sources    map[string]string
	kind       addressKind
	addresses  string
	cidrs      string
	networkRef string
}

// jsonArray yields expr when it is a JSON array, else an empty array, so a
// malformed optional stored value never fails a search.
func jsonArray(expr string) string {
	return "CASE WHEN jsonb_typeof(" + expr + ") = 'array' THEN " + expr + " ELSE '[]'::jsonb END"
}

// canonicalHost renders a valid inet text as its host address, with
// IPv4-mapped IPv6 unmapped, matching the list IP filter.
func canonicalHost(v string) string {
	return "CASE WHEN " + v + "::inet <<= '::ffff:0:0/96'::inet THEN substring(host(" + v + "::inet) from 8) ELSE host(" + v + "::inet) END"
}

// Derived address arrays. Only entries that are valid inet survive, so
// database hostname endpoints are skipped.
var (
	instanceAddresses = "COALESCE((SELECT jsonb_agg(" + canonicalHost("address.value") + ") FROM jsonb_array_elements(" + jsonArray("facts->'network_interfaces'") + ") nic" +
		" CROSS JOIN LATERAL (SELECT * FROM jsonb_array_elements_text(" + jsonArray("nic->'private_ipv4'") + ") UNION ALL SELECT * FROM jsonb_array_elements_text(" + jsonArray("nic->'private_ipv6'") + ")" +
		" UNION ALL SELECT * FROM jsonb_array_elements_text(" + jsonArray("nic->'public_ipv4'") + ") UNION ALL SELECT * FROM jsonb_array_elements_text(" + jsonArray("nic->'public_ipv6'") + ")) address(value)" +
		" WHERE pg_input_is_valid(address.value, 'inet')), '[]'::jsonb)"
	databaseAddresses = "COALESCE((SELECT jsonb_agg(" + canonicalHost("(ep->>'address')") + ") FROM jsonb_array_elements(" + jsonArray("facts->'endpoints'") + ") ep" +
		" WHERE jsonb_typeof(ep) = 'object' AND pg_input_is_valid(ep->>'address', 'inet')), '[]'::jsonb)"
	blockCIDRs = "COALESCE((SELECT jsonb_agg(block.value) FROM jsonb_array_elements_text(" + jsonArray("facts->'cidr_blocks'") + ") block(value)" +
		" WHERE pg_input_is_valid(block.value, 'inet')), '[]'::jsonb)"
)

var searchFamilies = map[string]searchFamily{
	"instance": {sources: instanceSources, kind: addressHosts, addresses: instanceAddresses, cidrs: "'[]'::jsonb", networkRef: "''"},
	"database": {sources: databaseSources, kind: addressHosts, addresses: databaseAddresses, cidrs: "'[]'::jsonb", networkRef: "''"},
	"vpc":      {sources: vpcSources, kind: addressBlocks, addresses: "'[]'::jsonb", cidrs: blockCIDRs, networkRef: "''"},
	"subnet":   {sources: subnetSources, kind: addressBlocks, addresses: "'[]'::jsonb", cidrs: blockCIDRs, networkRef: "COALESCE(facts->>'network_ref','')"},
	"firewall": {sources: firewallSources, kind: addressNone, addresses: "'[]'::jsonb", cidrs: "'[]'::jsonb", networkRef: "''"},
}

// relation narrows the family projection to the search columns. Every
// fragment is static; facts never leave this relation.
func (s searchFamily) relation(provider string) string {
	return "SELECT id, provider, cloud_account_id, cloud_account_name, project_id, region, zone, location_type, location, native_id, native_status, name, tags, tags_observed_at, last_seen_at, deleted_at, " +
		s.addresses + " AS addresses, " + s.cidrs + " AS cidrs, " + s.networkRef + "::text AS network_ref FROM (" + union(s.sources, provider) + ") src"
}

// escapeLike escapes the LIKE metacharacters for ESCAPE '\'.
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}

// searchPredicate compiles the primary criterion over the search relation.
// ok is false when the criterion can match no row in this family, so the
// caller skips SQL. Every user value is bound.
func searchPredicate(s searchFamily, c SearchCriteria) (string, []any, bool) {
	switch c.Match {
	case MatchFilters:
		return "", nil, true
	case MatchAssetKey:
		if c.KeyID == 0 || c.KeyProvider == "" {
			return "", nil, false
		}
		return "provider = ? AND id = ?", []any{c.KeyProvider, c.KeyID}, true
	case MatchTagPair:
		raw, _ := json.Marshal(map[string]string{c.TagPairKey: c.TagPairValue})
		return "tags @> ?::jsonb", []any{string(raw)}, true
	case MatchText:
		like := "%" + escapeLike(c.Text) + "%"
		return `name ILIKE ? ESCAPE '\' OR native_id ILIKE ? ESCAPE '\' OR region = lower(?) OR zone = lower(?) OR location = lower(?)` +
				` OR EXISTS (SELECT 1 FROM jsonb_each_text(tags) tag WHERE tag.key ILIKE ? ESCAPE '\' OR tag.value ILIKE ? ESCAPE '\')`,
			[]any{like, like, c.Text, c.Text, c.Text, like, like}, true
	case MatchIP:
		switch s.kind {
		case addressHosts:
			return "EXISTS (SELECT 1 FROM jsonb_array_elements_text(addresses) a(value) WHERE a.value::inet = ?::inet)", []any{c.IP}, true
		case addressBlocks:
			return "EXISTS (SELECT 1 FROM jsonb_array_elements_text(cidrs) b(value) WHERE ?::inet <<= b.value::inet)", []any{c.IP}, true
		}
	case MatchCIDR:
		switch s.kind {
		case addressHosts:
			return "EXISTS (SELECT 1 FROM jsonb_array_elements_text(addresses) a(value) WHERE a.value::inet <<= ?::cidr)", []any{c.CIDR}, true
		case addressBlocks:
			return "EXISTS (SELECT 1 FROM jsonb_array_elements_text(cidrs) b(value) WHERE b.value::inet <<= ?::cidr)", []any{c.CIDR}, true
		}
	}
	return "", nil, false
}

// searchRow is the narrow scan target of the search relation.
type searchRow struct {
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
	NetworkRef       string
}

// searchColumns are the searchRow columns. The page selects only these, so
// the derived addresses and cidrs arrays are not built for returned rows.
const searchColumns = "id, provider, cloud_account_id, cloud_account_name, project_id, region, zone, location_type, location, native_id, native_status, name, tags, tags_observed_at, last_seen_at, deleted_at, network_ref"

func (row *searchRow) accountID() uint64 { return row.CloudAccountID }
func (row *searchRow) hideIdentity()     { row.ProjectID = "" }

func (row searchRow) item(family string) SearchRow {
	base := projectionRow{ID: row.ID, Provider: row.Provider, CloudAccountID: row.CloudAccountID, CloudAccountName: row.CloudAccountName, ProjectID: row.ProjectID, Region: row.Region, Zone: row.Zone, LocationType: row.LocationType, Location: row.Location, NativeID: row.NativeID, NativeStatus: row.NativeStatus, Name: row.Name, Tags: row.Tags, TagsObservedAt: row.TagsObservedAt, LastSeenAt: row.LastSeenAt, DeletedAt: row.DeletedAt}.base(family)
	return SearchRow{Base: base, Family: family, NetworkRef: row.NetworkRef}
}

// Search returns one page of one family's active rows matching the
// criterion and every structured filter, within the caller's data scope.
// Families outside the scope, and criteria that cannot match the family,
// run no SQL.
func (r *Repo) Search(ctx context.Context, g scope.Grants, c SearchCriteria) ([]SearchRow, int64, error) {
	spec, ok := searchFamilies[c.Family]
	fam, famOK := scope.FamilyOf(c.Family)
	if !ok || !famOK {
		return nil, 0, invalid("invalid asset family")
	}
	f := c.Filter
	f.Q = ""
	f.IncludeDeleted = false
	if err := f.Validate(); err != nil {
		return nil, 0, err
	}
	extra, extraArgs, ok := searchPredicate(spec, c)
	if !ok {
		return []SearchRow{}, 0, nil
	}
	where, args, ok := scopedWhere(g, fam, f, extra, extraArgs)
	if !ok {
		return []SearchRow{}, 0, nil
	}
	var rows []searchRow
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The derived address expressions inflate cost estimates past the JIT
		// thresholds; compiling them costs far more than these short scans.
		if err := tx.Exec("SET LOCAL jit = off").Error; err != nil {
			return err
		}
		base := " FROM (" + spec.relation(f.Provider) + ") assets WHERE " + where
		if err := tx.Raw("SELECT count(*)"+base, args...).Scan(&total).Error; err != nil {
			return err
		}
		pageArgs := append(append([]any{}, args...), f.Size, (f.Page-1)*f.Size)
		return tx.Raw("SELECT "+searchColumns+base+" ORDER BY "+stableOrder+" LIMIT ? OFFSET ?", pageArgs...).Scan(&rows).Error
	}, readTxOptions)
	if err != nil {
		return nil, 0, err
	}
	hideAccountIdentity(g, rows)
	items := make([]SearchRow, len(rows))
	for i, row := range rows {
		items[i] = row.item(c.Family)
	}
	return items, total, nil
}
