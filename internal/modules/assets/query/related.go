package query

import (
	"context"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Related group statuses (D4, §Evidence completeness).
const (
	RelatedStatusOK            = "ok"
	RelatedStatusEmpty         = "empty"
	RelatedStatusPartial       = "partial"
	RelatedStatusNotCollected  = "not_collected"
	RelatedStatusNotApplicable = "not_applicable"
	RelatedStatusOutOfScope    = "out_of_scope"
)

// relatedItemLimit caps the items of reverse and inferred groups;
// source-owned forward groups list every stored reference.
const relatedItemLimit = 20

// RelatedItem is one neighbour. A placeholder (a stored reference whose
// live target the caller cannot read) carries only Ref.
type RelatedItem struct {
	Visible                                             bool
	AssetKey, Ref, Name, Provider, Region, NativeStatus string
	LastSeenAt                                          *time.Time // nil on placeholders
}

// RelatedGroup is one evaluated (or skipped) relationship group.
type RelatedGroup struct {
	EdgeGroup
	Capability        resource.RelCapability
	Status            string // ok|empty|partial|not_collected|not_applicable|out_of_scope
	Total             *int64
	UnknownCandidates *int64
	Items             []RelatedItem // never nil
	DrillDown         bool          // reverse or inferred and *Total > 20
}

// sourceRefs is the resolved live source and its internal join values. It
// is never emitted: the project ID and raw references stay server-side.
type sourceRefs struct {
	family, provider, assetKey string
	id, account                uint64
	region, projectID          string
	lastSeenAt                 time.Time
	// joinKey is the source's own join key: the VPC reference (aws vpc_id,
	// aliyun/gcp native_ref), the subnet key (aws/aliyun subnet_id, gcp
	// canonical path) or the firewall ID (aws group_id, aliyun firewall_id).
	joinKey string
	// networkRef and subnetRef are the stored parent references (nil means
	// NULL); firewallRefs and subnetRefs the stored arrays (nil means NULL).
	networkRef, subnetRef    *string
	firewallRefs, subnetRefs []string
	// nicNetworks and nicSubnets are the distinct NIC references.
	nicNetworks, nicSubnets []string
	// networkTags are the GCP instance network tags; targetTags and
	// targetServiceAccounts the GCP firewall's declared target unions.
	networkTags, targetTags, targetServiceAccounts []string
}

// forwardRefs returns the distinct non-empty stored references of a
// source-owned group in byte order; collected is false when the source
// column is NULL.
func (s sourceRefs) forwardRefs(grp EdgeGroup) (refs []string, collected bool) {
	one := func(v *string) ([]string, bool) {
		if v == nil {
			return nil, false
		}
		return canonical([]string{*v}), true
	}
	many := func(v []string) ([]string, bool) {
		if v == nil {
			return nil, false
		}
		return canonical(v), true
	}
	switch grp.ID {
	case "R1":
		if s.provider == "aws" {
			return one(s.networkRef)
		}
		return canonical(s.nicNetworks), true
	case "R2":
		if s.provider == "aws" {
			return one(s.subnetRef)
		}
		return canonical(s.nicSubnets), true
	case "R3", "R7":
		return many(s.firewallRefs)
	case "R5", "R8", "R9":
		return one(s.networkRef)
	case "R6":
		return many(s.subnetRefs)
	}
	return nil, false
}

// canonical drops empty values, sorts in byte order and de-duplicates; the
// result is never nil.
func canonical(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sourceColumns are the internal identity expressions over t (base table)
// and a (account) per source family and provider; absent entries are NULL.
type sourceColumns struct {
	joinKey, networkRef, subnetRef, firewallRefs, subnetRefs, nicNetworks, nicSubnets, networkTags, targetTags, targetServiceAccounts string
}

func nicRefs(field string) string {
	return "ARRAY(SELECT DISTINCT n->>'" + field + "' FROM jsonb_array_elements(t.network_interfaces) n WHERE COALESCE(n->>'" + field + "', '') <> '')"
}

var sourceIdentity = map[string]map[string]sourceColumns{
	"instance": {
		"aws":    {networkRef: "t.vpc_id", subnetRef: "t.subnet_id", firewallRefs: "t.firewall_refs"},
		"aliyun": {nicNetworks: nicRefs("network_ref"), nicSubnets: nicRefs("subnet_ref"), firewallRefs: "t.firewall_refs"},
		"gcp":    {nicNetworks: nicRefs("network_ref"), nicSubnets: nicRefs("subnet_ref"), networkTags: "ARRAY(" + instanceNetworkTags + ")"},
	},
	"vpc": {
		"aws":    {joinKey: "t.vpc_id"},
		"aliyun": {joinKey: "t.native_ref"},
		"gcp":    {joinKey: "t.native_ref"},
	},
	"subnet": {
		"aws":    {joinKey: "t.subnet_id", networkRef: "t.vpc_id"},
		"aliyun": {joinKey: "t.subnet_id", networkRef: "t.network_ref"},
		"gcp":    {joinKey: "'projects/' || a.project_id || '/regions/' || t.region || '/subnetworks/' || t.name", networkRef: "t.network_ref"},
	},
	"firewall": {
		"aws":    {joinKey: "t.group_id", networkRef: "t.vpc_id"},
		"aliyun": {joinKey: "t.firewall_id", networkRef: "t.network_ref"},
		"gcp": {networkRef: "t.network_ref",
			targetTags:            "ARRAY(" + ruleTargets("target_network_tags") + ")",
			targetServiceAccounts: "ARRAY(" + ruleTargets("target_service_accounts") + ")"},
	},
	"database": {
		"aws":    {networkRef: "t.network_ref", subnetRefs: "t.subnet_refs", firewallRefs: "t.firewall_refs"},
		"aliyun": {networkRef: "t.network_ref", subnetRefs: "t.subnet_refs"},
		"gcp":    {networkRef: "t.network_ref"},
	},
}

func orNull(expr, typ string) string {
	if expr == "" {
		return "NULL::" + typ
	}
	return expr
}

type sourceRow struct {
	ID, Account                uint64
	Region, ProjectID, JoinKey string
	LastSeenAt                 time.Time
	NetworkRef, SubnetRef      *string
	FirewallRefs               models.StringArray `gorm:"type:text[]"`
	SubnetRefs                 models.StringArray `gorm:"type:text[]"`
	NicNetworks                models.StringArray `gorm:"type:text[]"`
	NicSubnets                 models.StringArray `gorm:"type:text[]"`
	NetworkTags                models.StringArray `gorm:"type:text[]"`
	TargetTags                 models.StringArray `gorm:"type:text[]"`
	TargetServiceAccounts      models.StringArray `gorm:"type:text[]"`
}

// findSource resolves the live source through its family detail.
func findSource(ctx context.Context, repo *Repo, g scope.Grants, family, key string) (Base, error) {
	switch family {
	case "instance":
		item, err := repo.FindInstance(ctx, g, key, false)
		if err != nil {
			return Base{}, err
		}
		return item.Base, nil
	case "vpc":
		item, err := repo.FindVPC(ctx, g, key, false)
		if err != nil {
			return Base{}, err
		}
		return item.Base, nil
	case "subnet":
		item, err := repo.FindSubnet(ctx, g, key, false)
		if err != nil {
			return Base{}, err
		}
		return item.Base, nil
	case "firewall":
		item, err := repo.FindFirewall(ctx, g, key, false)
		if err != nil {
			return Base{}, err
		}
		return item.Base, nil
	case "database":
		item, err := repo.FindDatabase(ctx, g, key, false)
		if err != nil {
			return Base{}, err
		}
		return item.Base, nil
	}
	return Base{}, invalid("invalid asset key")
}

// resolveSource resolves family/key live exactly like the family detail
// (FindX with includeDeleted=false on NewRepo(tx); malformed or wrong-family
// keys are the typed 40002, hidden, absent or deleted sources
// gorm.ErrRecordNotFound, and a denied scope runs no statement), then reads
// the internal identity of that authorized source ID only. Related and the
// drill-downs share it.
func resolveSource(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (sourceRefs, error) {
	base, err := findSource(ctx, NewRepo(tx), g, family, key)
	if err != nil {
		return sourceRefs{}, err
	}
	cols, ok := sourceIdentity[family][base.Provider]
	table := baseTables[family][base.Provider]
	if !ok || table == "" {
		return sourceRefs{}, gorm.ErrRecordNotFound
	}
	q := "SELECT t.id, t.cloud_account_id AS account, t.region, t.last_seen_at, a.project_id, " +
		"COALESCE(" + orNull(cols.joinKey, "text") + ", '') AS join_key, " +
		orNull(cols.networkRef, "text") + " AS network_ref, " +
		orNull(cols.subnetRef, "text") + " AS subnet_ref, " +
		orNull(cols.firewallRefs, "text[]") + " AS firewall_refs, " +
		orNull(cols.subnetRefs, "text[]") + " AS subnet_refs, " +
		orNull(cols.nicNetworks, "text[]") + " AS nic_networks, " +
		orNull(cols.nicSubnets, "text[]") + " AS nic_subnets, " +
		orNull(cols.networkTags, "text[]") + " AS network_tags, " +
		orNull(cols.targetTags, "text[]") + " AS target_tags, " +
		orNull(cols.targetServiceAccounts, "text[]") + " AS target_service_accounts " +
		"FROM " + table + " t JOIN cloud_accounts a ON a.id = t.cloud_account_id AND a.deleted_at IS NULL " +
		"WHERE t.id = ? AND t.deleted_at IS NULL"
	var rows []sourceRow
	if err := tx.WithContext(ctx).Raw(q, base.ID).Scan(&rows).Error; err != nil {
		return sourceRefs{}, err
	}
	if len(rows) == 0 {
		return sourceRefs{}, gorm.ErrRecordNotFound
	}
	row := rows[0]
	return sourceRefs{
		family: family, provider: base.Provider, assetKey: base.AssetKey,
		id: row.ID, account: row.Account, region: row.Region, projectID: row.ProjectID, lastSeenAt: row.LastSeenAt,
		joinKey: row.JoinKey, networkRef: row.NetworkRef, subnetRef: row.SubnetRef,
		firewallRefs: row.FirewallRefs, subnetRefs: row.SubnetRefs,
		nicNetworks: canonical(row.NicNetworks), nicSubnets: canonical(row.NicSubnets),
		networkTags: canonical(row.NetworkTags), targetTags: canonical(row.TargetTags), targetServiceAccounts: canonical(row.TargetServiceAccounts),
	}, nil
}

// RelatedTx resolves family/key live (FindX with includeDeleted=false on
// query.NewRepo(tx)), loads sourceRefs for that authorized ID, and
// evaluates GroupsFor(family, provider) in order. Malformed or wrong-family
// keys are the typed 40002; hidden, absent or deleted sources are
// gorm.ErrRecordNotFound. Each evaluated group runs exactly one statement
// starting with "/* related:<group> */"; skipped groups (precedence cases
// 1–3, ineligible) run none.
func (r *Repo) RelatedTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (assetKey string, groups []RelatedGroup, err error) {
	src, err := resolveSource(ctx, tx, g, family, key)
	if err != nil {
		return "", nil, err
	}
	for _, grp := range GroupsFor(family, src.provider) {
		out, err := evaluateGroup(ctx, tx, g, grp, src)
		if err != nil {
			return "", nil, err
		}
		groups = append(groups, out)
	}
	return src.assetKey, groups, nil
}

// evaluateGroup applies the status precedence (resolution 8), first match
// wins: out_of_scope; capability not_applicable, then not_collected; a NULL
// source column of a source-owned group; an ineligible group (resolution
// 7); otherwise the group statement.
func evaluateGroup(ctx context.Context, tx *gorm.DB, g scope.Grants, grp EdgeGroup, src sourceRefs) (RelatedGroup, error) {
	out := RelatedGroup{EdgeGroup: grp, Capability: resource.RelCap(src.provider, grp.Edge), Items: []RelatedItem{}}
	fam, _ := scope.FamilyOf(grp.Target)
	if pred, _ := g.PredicateCols(fam, relationColumns); pred == "FALSE" {
		out.Status = RelatedStatusOutOfScope
		return out, nil
	}
	switch out.Capability {
	case resource.RelNotApplicable:
		out.Status = RelatedStatusNotApplicable
		return out, nil
	case resource.RelNotCollected:
		out.Status = RelatedStatusNotCollected
		return out, nil
	}
	if grp.Class == ClassSourceOwned {
		refs, collected := src.forwardRefs(grp)
		if !collected {
			out.Status = RelatedStatusNotCollected
			return out, nil
		}
		return forwardGroup(ctx, tx, g, grp, src, refs, out)
	}
	if !groupEligible(grp, src) {
		out.Status = RelatedStatusNotCollected
		return out, nil
	}
	return reverseGroup(ctx, tx, g, grp, src, out)
}

type forwardRow struct {
	Ref, NativeID, Name, Provider, Region, NativeStatus string
	ID                                                  uint64
}

// forwardGroup lists every stored reference in byte order: the readable
// live target (one per reference) or a placeholder. Visible items carry
// the source row's last_seen_at.
func forwardGroup(ctx context.Context, tx *gorm.DB, g scope.Grants, grp EdgeGroup, src sourceRefs, refs []string, out RelatedGroup) (RelatedGroup, error) {
	members, args := groupMembers(grp, src)
	rel, relArgs, ok := targetRelation(g, grp, src, members, args)
	if !ok {
		out.Status = RelatedStatusOutOfScope
		return out, nil
	}
	var rows []forwardRow
	// A target without a join column resolves nothing: every reference is
	// a placeholder and no statement is built.
	if key := targetKeys[grp.Target][src.provider]; key != "" {
		q := "/* related:" + grp.ID + " */ SELECT DISTINCT ON (ref) " + key + " AS ref, p.id, p.native_id, p.name, p.provider, p.region, p.native_status " + rel + " ORDER BY ref, p.id"
		if err := tx.WithContext(ctx).Raw(q, relArgs...).Scan(&rows).Error; err != nil {
			return out, err
		}
	}
	byRef := make(map[string]forwardRow, len(rows))
	for _, row := range rows {
		byRef[row.Ref] = row
	}
	readsDetail := g.ReadsAccountDetail(src.account)
	for _, ref := range refs {
		row, visible := byRef[ref]
		if !visible {
			out.Items = append(out.Items, RelatedItem{Ref: placeholderRef(grp, src, ref, readsDetail)})
			continue
		}
		seen := src.lastSeenAt
		out.Items = append(out.Items, RelatedItem{
			Visible: true, AssetKey: resource.AssetKey{Provider: row.Provider, Family: grp.Target, ID: row.ID}.String(),
			Ref: row.NativeID, Name: row.Name, Provider: row.Provider, Region: row.Region, NativeStatus: row.NativeStatus,
			LastSeenAt: &seen,
		})
	}
	total, unknown := int64(len(refs)), int64(0)
	out.Total, out.UnknownCandidates = &total, &unknown
	out.Status = RelatedStatusOK
	if total == 0 {
		out.Status = RelatedStatusEmpty
	}
	return out, nil
}

// placeholderRef is the public form of an unresolved stored reference:
// only the PR 3 field gcp_databases.network_ref (the GCP database R5
// placeholder) goes through the reference policy; existing fields are
// echoed as the source row returns them.
func placeholderRef(grp EdgeGroup, src sourceRefs, ref string, readsDetail bool) string {
	if grp.ID == "R5" && src.family == "database" && src.provider == "gcp" {
		return resource.PublicRef(resource.RefGCPPath, ref, readsDetail)
	}
	return ref
}

// reverseRow is one row of the group statement: the counts repeat on every
// row, and the item columns are NULL on the single row of an empty group.
type reverseRow struct {
	Total, Unknown                                 *int64
	ID                                             *uint64
	NativeID, Name, Provider, Region, NativeStatus *string
	LastSeenAt                                     *time.Time
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// reverseGroup runs one CTE over the target relation: the target predicate
// applies before counting, ordering and limiting; it yields the readable
// count, the first 20 members by name COLLATE "C", id, and the
// unknown-candidate count over the evidence family under its predicate.
func reverseGroup(ctx context.Context, tx *gorm.DB, g scope.Grants, grp EdgeGroup, src sourceRefs, out RelatedGroup) (RelatedGroup, error) {
	members, args := groupMembers(grp, src)
	rel, relArgs, ok := targetRelation(g, grp, src, members, args)
	if !ok {
		out.Status = RelatedStatusOutOfScope
		return out, nil
	}
	unknown := "0::bigint"
	if cond, condArgs, has := groupUnknown(grp, src); has {
		urel, urelArgs, uok := targetRelation(g, grp, src, cond, condArgs)
		if uok {
			unknown = "(SELECT count(*) " + urel + ")"
			relArgs = append(relArgs, urelArgs...)
		}
	}
	q := "/* related:" + grp.ID + " */ WITH m AS (SELECT p.id, p.native_id, p.name, p.provider, p.region, p.native_status, p.last_seen_at " + rel + ")" +
		" SELECT c.total, c.unknown, x.id, x.native_id, x.name, x.provider, x.region, x.native_status, x.last_seen_at" +
		" FROM (SELECT (SELECT count(*) FROM m) AS total, " + unknown + " AS unknown) c" +
		" LEFT JOIN LATERAL (SELECT * FROM m ORDER BY m.name COLLATE \"C\", m.id LIMIT ?) x ON TRUE" +
		" ORDER BY x.name COLLATE \"C\", x.id"
	var rows []reverseRow
	if err := tx.WithContext(ctx).Raw(q, append(relArgs, relatedItemLimit)...).Scan(&rows).Error; err != nil {
		return out, err
	}
	var total, unknownCount int64
	for _, row := range rows {
		if row.Total != nil {
			total = *row.Total
		}
		if row.Unknown != nil {
			unknownCount = *row.Unknown
		}
		if row.ID == nil {
			continue
		}
		out.Items = append(out.Items, RelatedItem{
			Visible: true, AssetKey: resource.AssetKey{Provider: deref(row.Provider), Family: grp.Target, ID: *row.ID}.String(),
			Ref: deref(row.NativeID), Name: deref(row.Name), Provider: deref(row.Provider), Region: deref(row.Region), NativeStatus: deref(row.NativeStatus),
			LastSeenAt: row.LastSeenAt,
		})
	}
	out.Total, out.UnknownCandidates = &total, &unknownCount
	switch {
	case unknownCount > 0:
		out.Status = RelatedStatusPartial
	case total == 0:
		out.Status = RelatedStatusEmpty
	default:
		out.Status = RelatedStatusOK
	}
	out.DrillDown = total > relatedItemLimit
	return out, nil
}
