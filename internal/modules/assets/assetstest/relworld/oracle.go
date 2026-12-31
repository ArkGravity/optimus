//go:build dbtest

package relworld

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// The oracles below are hand-written per provider. They share no code with
// the query package: membership is plain SQL over the base tables (or Go
// over loaded rule JSON), and readability is evaluated in Go, one grant at
// a time, from the exported grant fields.

// candidate is one live target row of a live account.
type candidate struct {
	ID         uint64
	Name       string
	Account    uint64
	Region     string
	Tags       string
	Observed   *time.Time
	LastSeenAt time.Time
	// GCP firewall rule arrays and instance details, when loaded.
	Inbound, Outbound, Details string
}

func (w *World) parse(t *testing.T, key, family string) (provider string, id uint64) {
	t.Helper()
	k, err := resource.ParseAssetKey(key, family)
	require.NoError(t, err, "relworld: key %q of %s", key, family)
	return k.Provider, k.ID
}

// selectFrom returns the candidate columns of table aliased x.
func selectFrom(table string) string {
	name := "x.name"
	if table == "aws_databases" {
		name = "x.db_instance_id"
	}
	observed := "x.tags_observed_at"
	if noEvidenceColumn[table] {
		observed = "NULL::timestamptz"
	}
	return "SELECT x.id, " + name + " AS name, x.cloud_account_id AS account, x.region, x.tags::text AS tags, " + observed + " AS observed, x.last_seen_at"
}

// liveTarget joins the target's account and keeps live rows of live
// accounts in the source's account.
const liveTarget = " JOIN cloud_accounts xa ON xa.id = x.cloud_account_id AND xa.deleted_at IS NULL WHERE x.deleted_at IS NULL AND x.cloud_account_id = s.cloud_account_id"

// regional is the same-region condition of the regional providers.
func regional(provider string) string {
	if provider == "gcp" {
		return ""
	}
	return " AND x.region = s.region"
}

// memberQueries maps a reverse group and provider to the target table and
// the hand-written membership condition over x (target) and s (source,
// bound to the source id). A nil entry means the group is computed in Go.
var memberQueries = map[string]map[string][2]string{
	"R9.rev": {
		"aws":    {"aws_subnets", "x.vpc_id = s.vpc_id AND s.vpc_id <> ''"},
		"aliyun": {"aliyun_vswitches", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
		"gcp":    {"gcp_subnets", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
	},
	"R1.rev": {
		"aws":    {"aws_instances", "x.vpc_id = s.vpc_id AND s.vpc_id <> ''"},
		"aliyun": {"aliyun_instances", "s.native_ref <> '' AND EXISTS (SELECT 1 FROM jsonb_array_elements(x.network_interfaces) n WHERE n->>'network_ref' = s.native_ref)"},
		"gcp":    {"gcp_instances", "s.native_ref <> '' AND EXISTS (SELECT 1 FROM jsonb_array_elements(x.network_interfaces) n WHERE n->>'network_ref' = s.native_ref)"},
	},
	"R5.rev": {
		"aws":    {"aws_databases", "x.network_ref = s.vpc_id AND s.vpc_id <> ''"},
		"aliyun": {"aliyun_databases", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
		"gcp":    {"gcp_databases", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
	},
	"R8.rev": {
		"aws":    {"aws_security_groups", "x.vpc_id = s.vpc_id AND s.vpc_id <> ''"},
		"aliyun": {"aliyun_security_groups", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
		"gcp":    {"gcp_firewalls", "x.network_ref = s.native_ref AND s.native_ref <> ''"},
	},
	"R2.rev": {
		"aws":    {"aws_instances", "x.subnet_id = s.subnet_id AND s.subnet_id <> ''"},
		"aliyun": {"aliyun_instances", "s.subnet_id <> '' AND EXISTS (SELECT 1 FROM jsonb_array_elements(x.network_interfaces) n WHERE n->>'subnet_ref' = s.subnet_id)"},
		"gcp": {"gcp_instances", "EXISTS (SELECT 1 FROM cloud_accounts sa, jsonb_array_elements(x.network_interfaces) n WHERE sa.id = s.cloud_account_id AND " +
			"n->>'subnet_ref' = 'projects/' || sa.project_id || '/regions/' || s.region || '/subnetworks/' || s.name)"},
	},
	"R6.rev": {
		"aws":    {"aws_databases", "s.subnet_id = ANY(x.subnet_refs)"},
		"aliyun": {"aliyun_databases", "s.subnet_id = ANY(x.subnet_refs)"},
	},
	"R3.rev": {
		"aws":    {"aws_instances", "s.group_id = ANY(x.firewall_refs)"},
		"aliyun": {"aliyun_instances", "s.firewall_id = ANY(x.firewall_refs)"},
	},
	"R7.rev": {
		"aws": {"aws_databases", "s.group_id = ANY(x.firewall_refs)"},
	},
}

// groupSource returns the source family and target family of a group ID.
var groupFamilies = map[string][2]string{
	"R1": {"instance", "vpc"}, "R2": {"instance", "subnet"}, "R3": {"instance", "firewall"},
	"R3.declared": {"instance", "firewall"}, "R3.service_accounts": {"instance", "firewall"},
	"R9.rev": {"vpc", "subnet"}, "R1.rev": {"vpc", "instance"}, "R5.rev": {"vpc", "database"}, "R8.rev": {"vpc", "firewall"},
	"R9": {"subnet", "vpc"}, "R2.rev": {"subnet", "instance"}, "R6.rev": {"subnet", "database"},
	"R8": {"firewall", "vpc"}, "R3.rev": {"firewall", "instance"}, "R7.rev": {"firewall", "database"},
	"R5": {"database", "vpc"}, "R6": {"database", "subnet"}, "R7": {"database", "firewall"},
}

// Members returns the readable live member keys of a reverse or inferred
// group, distinct, ordered by name (byte order, as COLLATE "C") then id.
func (w *World) Members(t *testing.T, group, sourceKey string, g scope.Grants) []string {
	t.Helper()
	fams, ok := groupFamilies[group]
	require.True(t, ok, "relworld: unknown group %q", group)
	provider, id := w.parse(t, sourceKey, fams[0])
	var rows []candidate
	switch {
	case group == "R3.declared" || group == "R3.service_accounts":
		rows = w.gcpInstanceFirewalls(t, id, group == "R3.service_accounts")
	case group == "R3.rev" && provider == "gcp":
		rows = w.gcpFirewallInstances(t, id)
	default:
		q, ok := memberQueries[group][provider]
		require.True(t, ok, "relworld: no member query for %s on %s", group, provider)
		sql := selectFrom(q[0]) + " FROM " + q[0] + " x JOIN " + TableOf(provider, fams[0]) + " s ON s.id = ?" + liveTarget + regional(provider) + " AND " + q[1]
		require.NoError(t, w.DB.Raw(sql, id).Scan(&rows).Error)
	}
	var kept []candidate
	seen := map[uint64]bool{}
	for _, c := range rows {
		if !seen[c.ID] && readable(g, fams[1], provider, c) {
			seen[c.ID] = true
			kept = append(kept, c)
		}
	}
	slices.SortFunc(kept, func(a, b candidate) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		}
		return 0
	})
	out := make([]string, len(kept))
	for i, c := range kept {
		out[i] = resource.AssetKey{Provider: provider, Family: fams[1], ID: c.ID}.String()
	}
	return out
}

// ruleTargets is the union of one target list over every rule element of
// a GCP firewall; a missing key or a JSON null list is empty.
func ruleTargets(t *testing.T, inbound, outbound, key string) []string {
	t.Helper()
	var out []string
	for _, raw := range []string{inbound, outbound} {
		var elems []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(raw), &elems))
		for _, e := range elems {
			var list []string
			if v, ok := e[key]; ok {
				_ = json.Unmarshal(v, &list) // null leaves the list empty
			}
			out = append(out, list...)
		}
	}
	return out
}

// gcpInstanceFirewalls loads the firewalls on the instance's NIC networks
// and keeps the declared-target or the service-account subgroup in Go.
func (w *World) gcpInstanceFirewalls(t *testing.T, instanceID uint64, serviceAccounts bool) []candidate {
	t.Helper()
	var src struct {
		Account uint64
		Nics    string
		Details string
	}
	require.NoError(t, w.DB.Raw("SELECT cloud_account_id AS account, network_interfaces::text AS nics, native_details::text AS details FROM gcp_instances WHERE id = ?", instanceID).Scan(&src).Error)
	var nics []struct {
		NetworkRef string `json:"network_ref"`
	}
	require.NoError(t, json.Unmarshal([]byte(src.Nics), &nics))
	var details struct {
		NetworkTags []string `json:"network_tags"`
	}
	_ = json.Unmarshal([]byte(src.Details), &details)
	networks := []string{}
	for _, n := range nics {
		if n.NetworkRef != "" {
			networks = append(networks, n.NetworkRef)
		}
	}
	var fws []candidate
	require.NoError(t, w.DB.Raw(selectFrom("gcp_firewalls")+", x.inbound_rules::text AS inbound, x.outbound_rules::text AS outbound FROM gcp_firewalls x"+
		" JOIN cloud_accounts xa ON xa.id = x.cloud_account_id AND xa.deleted_at IS NULL WHERE x.deleted_at IS NULL AND x.cloud_account_id = ? AND x.network_ref = ANY(?::text[])",
		src.Account, models.StringArray(networks)).Scan(&fws).Error)
	var out []candidate
	for _, f := range fws {
		sas := ruleTargets(t, f.Inbound, f.Outbound, "target_service_accounts")
		tags := ruleTargets(t, f.Inbound, f.Outbound, "target_network_tags")
		if serviceAccounts {
			if len(sas) > 0 {
				out = append(out, f)
			}
			continue
		}
		if len(sas) > 0 {
			continue
		}
		hit := len(tags) == 0
		for _, tag := range tags {
			if slices.Contains(details.NetworkTags, tag) {
				hit = true
			}
		}
		if hit {
			out = append(out, f)
		}
	}
	return out
}

// gcpFirewallInstances loads the instances with a NIC on a (non
// service-account) GCP firewall's network and keeps the declared targets.
func (w *World) gcpFirewallInstances(t *testing.T, firewallID uint64) []candidate {
	t.Helper()
	var fw struct {
		Account           uint64
		NetworkRef        string
		Inbound, Outbound string
	}
	require.NoError(t, w.DB.Raw("SELECT cloud_account_id AS account, network_ref, inbound_rules::text AS inbound, outbound_rules::text AS outbound FROM gcp_firewalls WHERE id = ?", firewallID).Scan(&fw).Error)
	if len(ruleTargets(t, fw.Inbound, fw.Outbound, "target_service_accounts")) > 0 {
		t.Fatalf("relworld: R3.rev of a service-account firewall is not evaluated")
	}
	tags := ruleTargets(t, fw.Inbound, fw.Outbound, "target_network_tags")
	var rows []candidate
	require.NoError(t, w.DB.Raw(selectFrom("gcp_instances")+", x.native_details::text AS details FROM gcp_instances x"+
		" JOIN cloud_accounts xa ON xa.id = x.cloud_account_id AND xa.deleted_at IS NULL WHERE x.deleted_at IS NULL AND x.cloud_account_id = ? AND ? <> ''"+
		" AND EXISTS (SELECT 1 FROM jsonb_array_elements(x.network_interfaces) n WHERE n->>'network_ref' = ?)", fw.Account, fw.NetworkRef, fw.NetworkRef).Scan(&rows).Error)
	if len(tags) == 0 {
		return rows
	}
	var out []candidate
	for _, r := range rows {
		var details struct {
			NetworkTags []string `json:"network_tags"`
		}
		_ = json.Unmarshal([]byte(r.Details), &details)
		for _, tag := range tags {
			if slices.Contains(details.NetworkTags, tag) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// forwardColumns maps a source-owned group and provider to the stored
// reference expression of the source row s (a text or text[] column, or a
// NIC field).
var forwardColumns = map[string]map[string]string{
	"R1": {"aws": "s.vpc_id", "aliyun": "nic:network_ref", "gcp": "nic:network_ref"},
	"R2": {"aws": "s.subnet_id", "aliyun": "nic:subnet_ref", "gcp": "nic:subnet_ref"},
	"R3": {"aws": "s.firewall_refs", "aliyun": "s.firewall_refs"},
	"R9": {"aws": "s.vpc_id", "aliyun": "s.network_ref", "gcp": "s.network_ref"},
	"R8": {"aws": "s.vpc_id", "aliyun": "s.network_ref", "gcp": "s.network_ref"},
	"R5": {"aws": "s.network_ref", "aliyun": "s.network_ref", "gcp": "s.network_ref"},
	"R6": {"aws": "s.subnet_refs", "aliyun": "s.subnet_refs"},
	"R7": {"aws": "s.firewall_refs"},
}

var arrayColumns = map[string]bool{"s.firewall_refs": true, "s.subnet_refs": true}

// ForwardRefs returns the source's distinct non-empty stored references of
// a source-owned group, sorted in byte order (NULL gives none).
func (w *World) ForwardRefs(t *testing.T, group, sourceKey string) []string {
	t.Helper()
	fams := groupFamilies[group]
	provider, id := w.parse(t, sourceKey, fams[0])
	col, ok := forwardColumns[group][provider]
	require.True(t, ok, "relworld: no forward column for %s on %s", group, provider)
	table := TableOf(provider, fams[0])
	var sql string
	switch {
	case strings.HasPrefix(col, "nic:"):
		sql = "SELECT n->>'" + strings.TrimPrefix(col, "nic:") + "' FROM " + table + " s, jsonb_array_elements(s.network_interfaces) n WHERE s.id = ?"
	case arrayColumns[col]:
		sql = "SELECT unnest(" + col + ") FROM " + table + " s WHERE s.id = ?"
	default:
		sql = "SELECT " + col + " FROM " + table + " s WHERE s.id = ?"
	}
	var raw []*string
	require.NoError(t, w.DB.Raw(sql, id).Scan(&raw).Error)
	out := []string{}
	for _, r := range raw {
		if r != nil && *r != "" && !slices.Contains(out, *r) {
			out = append(out, *r)
		}
	}
	slices.Sort(out)
	return out
}

// targetColumns maps a target family and provider to the target table and
// the expression of x a stored reference equals.
var targetColumns = map[string]map[string][2]string{
	"vpc":      {"aws": {"aws_vpcs", "x.vpc_id"}, "aliyun": {"aliyun_vpcs", "x.native_ref"}, "gcp": {"gcp_networks", "x.native_ref"}},
	"subnet":   {"aws": {"aws_subnets", "x.subnet_id"}, "aliyun": {"aliyun_vswitches", "x.subnet_id"}, "gcp": {"gcp_subnets", "'projects/' || xa.project_id || '/regions/' || x.region || '/subnetworks/' || x.name"}},
	"firewall": {"aws": {"aws_security_groups", "x.group_id"}, "aliyun": {"aliyun_security_groups", "x.firewall_id"}},
}

// VisibleTarget returns the readable live target key of one stored
// reference of a source-owned group (same account, same region where
// regional), or "".
func (w *World) VisibleTarget(t *testing.T, group, sourceKey, ref string, g scope.Grants) string {
	t.Helper()
	fams := groupFamilies[group]
	provider, id := w.parse(t, sourceKey, fams[0])
	tc, ok := targetColumns[fams[1]][provider]
	require.True(t, ok, "relworld: no target column for %s on %s", fams[1], provider)
	var rows []candidate
	sql := selectFrom(tc[0]) + " FROM " + tc[0] + " x JOIN " + TableOf(provider, fams[0]) + " s ON s.id = ?" + liveTarget + regional(provider) + " AND " + tc[1] + " = ? ORDER BY x.id"
	require.NoError(t, w.DB.Raw(sql, id, ref).Scan(&rows).Error)
	for _, c := range rows {
		if readable(g, fams[1], provider, c) {
			return resource.AssetKey{Provider: provider, Family: fams[1], ID: c.ID}.String()
		}
	}
	return ""
}

// readable evaluates the grants against one row, one grant at a time:
// System() (a read scope without read grants) reads everything; otherwise
// one grant must cover the policy family and account and satisfy all of
// its own region, name and tag conditions.
func readable(g scope.Grants, publicFamily, provider string, c candidate) bool {
	if len(g.Read) == 0 {
		return g.HasRead()
	}
	fam, _ := scope.FamilyOf(publicFamily)
	for _, rg := range g.Read {
		if !slices.Contains(rg.Families, fam) {
			continue
		}
		if !rg.AllAccounts && (rg.AccountID == 0 || rg.AccountID != c.Account) {
			continue
		}
		if len(rg.Regions) > 0 && (c.Region == "" || !slices.Contains(rg.Regions, c.Region)) {
			continue
		}
		if rg.NamePattern != "" && !globMatch(rg.NamePattern, c.Name) {
			continue
		}
		if len(rg.TagExact) > 0 || len(rg.TagPresent) > 0 {
			// GCP networks, subnets and firewalls carry no tags; Aliyun
			// databases need tag evidence.
			if provider == "gcp" && (fam == scope.FamilyNetwork || fam == scope.FamilyFirewall) {
				continue
			}
			if provider == "aliyun" && publicFamily == "database" && c.Observed == nil {
				continue
			}
			tags := map[string]string{}
			_ = json.Unmarshal([]byte(c.Tags), &tags)
			match := true
			for k, v := range rg.TagExact {
				if got, ok := tags[k]; !ok || got != v {
					match = false
				}
			}
			for _, k := range rg.TagPresent {
				if _, ok := tags[k]; !ok {
					match = false
				}
			}
			if !match {
				continue
			}
		}
		return true
	}
	return false
}

// globMatch is a case-insensitive match where only * is a wildcard.
func globMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile("(?is)^" + strings.Join(parts, ".*") + "$").MatchString(name)
}

// LastSeen returns a seeded row's stored last_seen_at.
func (w *World) LastSeen(t *testing.T, key string) time.Time {
	t.Helper()
	k := w.keyOf(t, key)
	var out time.Time
	require.NoError(t, w.DB.Raw("SELECT last_seen_at FROM "+TableOf(k.Provider, k.Family)+" WHERE id = ?", k.ID).Scan(&out).Error)
	return out
}

// NativeID returns a seeded row's public native ID.
func (w *World) NativeID(t *testing.T, key string) string {
	t.Helper()
	k := w.keyOf(t, key)
	table := TableOf(k.Provider, k.Family)
	var out string
	require.NoError(t, w.DB.Raw("SELECT "+nativeColumns[table]+" FROM "+table+" WHERE id = ?", k.ID).Scan(&out).Error)
	return out
}

func (w *World) keyOf(t *testing.T, key string) resource.AssetKey {
	t.Helper()
	for _, fam := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		if k, err := resource.ParseAssetKey(key, fam); err == nil {
			return k
		}
	}
	t.Fatalf("relworld: bad key %q", key)
	return resource.AssetKey{}
}

// Names maps asset keys back to seeded names (for readable failures and
// exact key-set assertions).
func (w *World) Names(keys []string) []string {
	byKey := make(map[string]string, len(w.Keys))
	for n, k := range w.Keys {
		byKey[k] = n
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		if n, ok := byKey[k]; ok {
			out[i] = n
		} else {
			out[i] = k
		}
	}
	return out
}
