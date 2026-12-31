//go:build dbtest

// Package relworld is the shared dbtest world of the one-hop relationship
// reads (the Related card and the drill-downs): accounts A, B (aws), L
// (aliyun), G (gcp, project p-1), G2 (gcp, project p-2) and D (aws,
// soft-deleted with live rows), every supported edge seeded with explicit
// expected membership in both directions, the 20/21 truncation boundaries,
// the scope-before-truncation sources, the evidence fixtures in dedicated
// locations and the named grants. Its oracles (oracle.go) are hand-written
// SQL plus Go that share no code with the query package.
//
// Every row sets each reference column explicitly (” or '{}'); NULL appears
// only in the evidence and precedence fixtures.
package relworld

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Regions. r1 is the members' region on every regional provider; r2 holds
// the other-region controls.
const (
	AWSR1    = "eu-west-1"
	AWSR2    = "us-east-1"
	AliyunR1 = "cn-hangzhou"
	AliyunR2 = "cn-shanghai"
	GCPR1    = "us-east1"
	GCPR2    = "us-central1"

	// ProjectG and ProjectG2 are the internal project IDs of G and G2.
	ProjectG  = "p-1"
	ProjectG2 = "p-2"

	// PrecedenceRegion holds the AWS instance with NULL firewall_refs used
	// by the precedence cases; no firewall lives there.
	PrecedenceRegion = "ap-prec-1"
)

// EvidenceColumns lists the evidence columns of the unknown-candidate
// rule, in the order of the evidence test.
var EvidenceColumns = []string{
	"aws_instances.firewall_refs",
	"aliyun_instances.firewall_refs",
	"aws_databases.network_ref",
	"aws_databases.subnet_refs",
	"aws_databases.firewall_refs",
	"aliyun_databases.network_ref",
	"aliyun_databases.subnet_refs",
	"gcp_databases.network_ref",
}

// Evidence describes the fixture of one evidence column: the reverse
// source, its group, the forward group of the candidates, the NULL and the
// observed-none candidate names, and the grant that reads the source
// family unconditionally plus the candidate family under {env=prod}.
type Evidence struct {
	Column       string
	Source       string // reverse source name
	SourceFamily string
	Group        string // reverse group whose unknown candidates are counted
	Forward      string // the candidates' own forward group
	TargetFamily string // the candidates' family
	Null         string // a readable NULL candidate (forward not_collected)
	None         string // a row with an observed none ('' or '{}')
	Grant        string
}

// World is the seeded database and its layout facts.
type World struct {
	DB       *gorm.DB
	Accounts map[string]uint64
	// Keys maps every seeded row name (unique across the world) to its
	// asset key.
	Keys map[string]string

	env      *assetstest.Env
	clock    time.Time
	rows     map[string]seeded
	variants []string // names varied by SetVariant
}

type seeded struct {
	family string
	spec   R
	id     uint64
}

// R is one seeded row. Provider and table follow from Acct and the family.
type R struct {
	Acct, Region, Name string
	// Native is the native ID column; empty means Name. AWS databases use
	// Name as their db_instance_id.
	Native string
	// Ref is a VPC's join reference: aws vpc_id (Native is ignored), aliyun
	// and gcp native_ref.
	Ref string
	// Net is the parent network reference: subnet and firewall network,
	// aws instance vpc_id, database network_ref.
	Net string
	// Sub is the aws instance subnet_id.
	Sub string
	// NICs are the aliyun and gcp instance network interfaces.
	NICs []NIC
	// Refs are firewall_refs (instances, aws databases); SubRefs are
	// database subnet_refs. Nil stores '{}' unless the Null flag is set.
	Refs, SubRefs              []string
	NullNet, NullRefs, NullSub bool
	// NetTags are the gcp instance network tags.
	NetTags []string
	// In and Out are gcp firewall rule arrays (JSON); empty means [].
	In, Out string
	// Tags default to {"env":"prod"}; NoEvidence leaves tags_observed_at
	// NULL.
	Tags       map[string]string
	NoEvidence bool
	Deleted    bool
}

// NIC is one stored network interface reference pair.
type NIC struct{ Network, Subnet string }

var accountProvider = map[string]string{"A": "aws", "B": "aws", "D": "aws", "L": "aliyun", "G": "gcp", "G2": "gcp"}

var tables = map[string]map[string]string{
	"instance": {"aws": "aws_instances", "aliyun": "aliyun_instances", "gcp": "gcp_instances"},
	"vpc":      {"aws": "aws_vpcs", "aliyun": "aliyun_vpcs", "gcp": "gcp_networks"},
	"subnet":   {"aws": "aws_subnets", "aliyun": "aliyun_vswitches", "gcp": "gcp_subnets"},
	"firewall": {"aws": "aws_security_groups", "aliyun": "aliyun_security_groups", "gcp": "gcp_firewalls"},
	"database": {"aws": "aws_databases", "aliyun": "aliyun_databases", "gcp": "gcp_databases"},
}

var nativeColumns = map[string]string{
	"aws_instances": "instance_id", "aws_vpcs": "vpc_id", "aws_subnets": "subnet_id", "aws_security_groups": "group_id", "aws_databases": "db_instance_id",
	"aliyun_instances": "instance_id", "aliyun_vpcs": "network_id", "aliyun_vswitches": "subnet_id", "aliyun_security_groups": "firewall_id", "aliyun_databases": "database_id",
	"gcp_instances": "instance_id", "gcp_networks": "network_id", "gcp_subnets": "subnet_id", "gcp_firewalls": "firewall_id", "gcp_databases": "database_id",
}

// Tables without tags_observed_at.
var noEvidenceColumn = map[string]bool{"gcp_networks": true, "gcp_subnets": true, "gcp_firewalls": true}

// TableOf returns the base table of a provider and public family.
func TableOf(provider, family string) string { return tables[family][provider] }

// NetRef is the join reference of a network named name on provider: the
// aws vpc_id, the aliyun native_ref or the gcp canonical path in project
// p-1.
func NetRef(provider, name string) string {
	switch provider {
	case "aws":
		return "vpc-" + name
	case "aliyun":
		return "vpc-" + name
	}
	return "projects/" + ProjectG + "/global/networks/" + name
}

// SubnetKey is the reference an instance or database stores for the subnet
// named name with native ID native in region (gcp: the canonical path in
// project p-1).
func SubnetKey(provider, region, name, native string) string {
	if provider == "gcp" {
		return "projects/" + ProjectG + "/regions/" + region + "/subnetworks/" + name
	}
	return native
}

func regionsOf(provider string) (string, string) {
	switch provider {
	case "aws":
		return AWSR1, AWSR2
	case "aliyun":
		return AliyunR1, AliyunR2
	}
	return GCPR1, GCPR2
}

var prefixes = map[string]string{"aws": "aw", "aliyun": "al", "gcp": "gc"}

var homeAccount = map[string]string{"aws": "A", "aliyun": "L", "gcp": "G"}

// newWorld starts the database and the accounts.
func newWorld(t *testing.T) *World {
	t.Helper()
	env := assetstest.NewEnv(t, "aws", AWSR1, AWSR2)
	w := &World{
		DB: env.DB, env: env, Accounts: map[string]uint64{"A": env.Account.ID}, Keys: map[string]string{},
		rows:  map[string]seeded{},
		clock: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	w.Accounts["B"] = env.AddAccount(t, "aws", AWSR1, AWSR2).ID
	w.Accounts["L"] = env.AddAccount(t, "aliyun", AliyunR1, AliyunR2).ID
	w.Accounts["G"] = env.AddAccount(t, "gcp", GCPR1, GCPR2).ID
	w.Accounts["G2"] = env.AddAccount(t, "gcp", GCPR1, GCPR2).ID
	w.Accounts["D"] = env.AddAccount(t, "aws", AWSR1, AWSR2).ID
	require.NoError(t, w.DB.Exec("UPDATE cloud_accounts SET project_id = ? WHERE id = ?", ProjectG, w.Accounts["G"]).Error)
	require.NoError(t, w.DB.Exec("UPDATE cloud_accounts SET project_id = ? WHERE id = ?", ProjectG2, w.Accounts["G2"]).Error)
	return w
}

func (w *World) deleteAccountD(t *testing.T) {
	t.Helper()
	require.NoError(t, w.DB.Exec("UPDATE cloud_accounts SET deleted_at = ? WHERE id = ?", w.clock, w.Accounts["D"]).Error)
}

// Add seeds one row of a public family and returns its asset key.
func (w *World) Add(t *testing.T, family string, r R) string {
	t.Helper()
	_, dup := w.Keys[r.Name]
	require.False(t, dup, "relworld: duplicate name %q", r.Name)
	id := w.insert(t, family, r, 0)
	provider := accountProvider[r.Acct]
	key := resource.AssetKey{Provider: provider, Family: family, ID: id}.String()
	w.Keys[r.Name] = key
	w.rows[r.Name] = seeded{family: family, spec: r, id: id}
	return key
}

func strArray(values []string, null bool) any {
	if null {
		return models.StringArray(nil)
	}
	out := slices.Clone(values)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return models.StringArray(slices.Compact(out))
}

func nullable(v string, null bool) any {
	if null {
		return (*string)(nil)
	}
	return v
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// insert writes the row (with an explicit id when id != 0) and returns its
// id. Every row gets its own last_seen_at, one second after the previous.
func (w *World) insert(t *testing.T, family string, r R, id uint64) uint64 {
	t.Helper()
	provider, ok := accountProvider[r.Acct]
	require.True(t, ok, "relworld: unknown account %q", r.Acct)
	table := tables[family][provider]
	require.NotEmpty(t, table)
	native := r.Native
	if native == "" {
		native = r.Name
	}
	region := r.Region
	if provider == "gcp" && (family == "vpc" || family == "firewall") {
		region = ""
	}
	tags := r.Tags
	if tags == nil {
		tags = map[string]string{"env": "prod"}
	}
	w.clock = w.clock.Add(time.Second)
	names := []string{"cloud_account_id", "region", "tags", "last_seen_at"}
	args := []any{w.Accounts[r.Acct], region, mustJSON(t, tags), w.clock}
	add := func(name string, v any) { names, args = append(names, name), append(args, v) }
	if id != 0 {
		add("id", id)
	}
	if table != "aws_databases" {
		add("name", r.Name)
	}
	if !noEvidenceColumn[table] && !r.NoEvidence {
		add("tags_observed_at", w.clock)
	}
	if r.Deleted {
		add("deleted_at", w.clock)
	}
	nics := func() string {
		out := make([]map[string]string, len(r.NICs))
		for i, n := range r.NICs {
			out[i] = map[string]string{"network_ref": n.Network, "subnet_ref": n.Subnet}
		}
		return mustJSON(t, out)
	}
	rules := func(s string) string {
		if s == "" {
			return "[]"
		}
		return s
	}
	switch family {
	case "vpc":
		if provider == "aws" {
			add("vpc_id", r.Ref)
		} else {
			add(nativeColumns[table], native)
			add("native_ref", r.Ref)
		}
	case "subnet":
		add(nativeColumns[table], native)
		if provider == "aws" {
			add("vpc_id", r.Net)
		} else {
			add("network_ref", r.Net)
		}
	case "firewall":
		add(nativeColumns[table], native)
		switch provider {
		case "aws":
			add("vpc_id", r.Net)
			add("group_name", r.Name)
		case "aliyun":
			add("network_ref", r.Net)
		case "gcp":
			add("network_ref", r.Net)
			add("inbound_rules", rules(r.In))
			add("outbound_rules", rules(r.Out))
		}
	case "instance":
		add(nativeColumns[table], native)
		switch provider {
		case "aws":
			add("vpc_id", r.Net)
			add("subnet_id", r.Sub)
			add("firewall_refs", strArray(r.Refs, r.NullRefs))
		case "aliyun":
			add("network_interfaces", nics())
			add("firewall_refs", strArray(r.Refs, r.NullRefs))
		case "gcp":
			add("zone", r.Region+"-b")
			add("network_interfaces", nics())
			tagsList := r.NetTags
			if tagsList == nil {
				tagsList = []string{}
			}
			add("native_details", mustJSON(t, map[string]any{"network_tags": tagsList}))
		}
	case "database":
		if provider == "aws" {
			add("db_instance_id", r.Name)
		} else {
			add(nativeColumns[table], native)
		}
		add("network_ref", nullable(r.Net, r.NullNet))
		if provider != "gcp" {
			add("subnet_refs", strArray(r.SubRefs, r.NullSub))
		}
		if provider == "aws" {
			add("firewall_refs", strArray(r.Refs, r.NullRefs))
		}
	default:
		t.Fatalf("relworld: unknown family %q", family)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", ")
	var out uint64
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING id", table, strings.Join(names, ", "), marks)
	require.NoError(t, w.DB.Raw(q, args...).Scan(&out).Error, "relworld: insert %s %q", table, r.Name)
	return out
}

// Key returns the asset key of a seeded row name.
func (w *World) Key(t *testing.T, name string) string {
	t.Helper()
	k, ok := w.Keys[name]
	require.True(t, ok, "relworld: no row %q", name)
	return k
}

// Grants returns a named grant set (see the package grant table).
func (w *World) Grants(name string) scope.Grants {
	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	acc := func(a string, fams ...scope.Family) scope.ReadGrant {
		return scope.ReadGrant{PolicyID: 1, AccountID: w.Accounts[a], Families: fams}
	}
	prod := map[string]string{"env": "prod"}
	read := func(rs ...scope.ReadGrant) scope.Grants {
		for i := range rs {
			rs[i].PolicyID = uint64(i + 1)
		}
		return scope.Grants{Read: rs}
	}
	manageA := scope.ActionGrant{PolicyID: 90, AccountID: w.Accounts["A"], Action: scope.ActionManage}
	switch name {
	case "system":
		return scope.System()
	case "zero":
		return scope.Grants{}
	case "all":
		return read(scope.ReadGrant{AllAccounts: true, Families: all})
	case "instance-only":
		return read(scope.ReadGrant{AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}})
	case "database-only":
		return read(scope.ReadGrant{AllAccounts: true, Families: []scope.Family{scope.FamilyDatabase}})
	case "gcp-firewall-only":
		return read(acc("G", scope.FamilyFirewall))
	case "aws-hidden-fwd":
		return read(acc("A", scope.FamilyInstance, scope.FamilyDatabase), acc("B", scope.FamilyFirewall, scope.FamilyNetwork))
	case "aliyun-hidden-fwd":
		return read(acc("L", scope.FamilyDatabase), acc("B", scope.FamilyNetwork))
	case "gcp-hidden-fwd":
		return read(acc("G", scope.FamilyDatabase), acc("B", scope.FamilyNetwork))
	case "gcp-hidden-inferred":
		return read(acc("G", scope.FamilyInstance), acc("B", scope.FamilyFirewall))
	case "a-conditional-reverse":
		i := acc("A", scope.FamilyInstance)
		i.Regions, i.TagExact = []string{AWSR1}, prod
		d := acc("A", scope.FamilyDatabase)
		d.Regions, d.TagExact = []string{AWSR1}, prod
		return read(acc("A", scope.FamilyNetwork, scope.FamilyFirewall), i, d)
	case "two-disjoint":
		i1 := acc("A", scope.FamilyInstance)
		i1.Regions, i1.TagExact = []string{AWSR1}, prod
		i2 := acc("A", scope.FamilyInstance)
		i2.Regions, i2.NamePattern = []string{AWSR2}, "web-*"
		return read(acc("A", scope.FamilyNetwork), i1, i2)
	case "aliyun-db-tag":
		d := acc("L", scope.FamilyDatabase)
		d.TagExact = prod
		return read(acc("L", scope.FamilyNetwork), d)
	case "gcp-conditional-r2":
		i := acc("G", scope.FamilyInstance)
		i.Regions = []string{GCPR1}
		return read(acc("G", scope.FamilyNetwork), i)
	case "gcp-ref-limited":
		// G {database, network} without account detail: the database (and
		// instance) grants carry a condition.
		d := acc("G", scope.FamilyDatabase)
		d.TagExact = prod
		i := acc("G", scope.FamilyInstance)
		i.TagExact = prod
		return read(acc("G", scope.FamilyNetwork), d, i)
	case "a-name-glob":
		i := acc("A", scope.FamilyInstance)
		i.Regions, i.NamePattern = []string{AWSR1}, "app-*"
		return read(acc("A", scope.FamilyNetwork), i)
	case "manager-only":
		return scope.Grants{Actions: []scope.ActionGrant{manageA}}
	case "manage-plus-read":
		g := read(acc("A", scope.FamilyNetwork, scope.FamilyInstance))
		g.Actions = []scope.ActionGrant{manageA}
		return g
	case "a-read":
		return read(acc("A", scope.FamilyNetwork, scope.FamilyInstance))
	}
	if col, ok := strings.CutPrefix(name, "evidence-"); ok {
		ev := w.Evidence(col)
		srcFam, _ := scope.FamilyOf(ev.SourceFamily)
		candFam, _ := scope.FamilyOf(ev.TargetFamily)
		c := acc(ev.account(), candFam)
		c.TagExact = prod
		return read(acc(ev.account(), srcFam), c)
	}
	panic("relworld: unknown grant " + name)
}

func (e Evidence) account() string {
	switch {
	case strings.HasPrefix(e.Column, "aws_"):
		return "A"
	case strings.HasPrefix(e.Column, "aliyun_"):
		return "L"
	}
	return "G2"
}

// Evidence returns the fixture of an evidence column.
func (w *World) Evidence(column string) Evidence {
	switch column {
	case "aws_instances.firewall_refs":
		return Evidence{column, "aw-ev1-sg", "firewall", "R3.rev", "R3", "instance", "aw-ev1-n1", "aw-ev1-none", "evidence-" + column}
	case "aliyun_instances.firewall_refs":
		return Evidence{column, "al-ev1-sg", "firewall", "R3.rev", "R3", "instance", "al-ev1-n1", "al-ev1-none", "evidence-" + column}
	case "aws_databases.network_ref":
		return Evidence{column, "aw-ev2-vpc", "vpc", "R5.rev", "R5", "database", "aw-ev2-n1", "aw-ev2-none", "evidence-" + column}
	case "aws_databases.subnet_refs":
		return Evidence{column, "aw-ev3-sub", "subnet", "R6.rev", "R6", "database", "aw-ev3-n1", "aw-ev3-none", "evidence-" + column}
	case "aws_databases.firewall_refs":
		return Evidence{column, "aw-ev4-sg", "firewall", "R7.rev", "R7", "database", "aw-ev4-n1", "aw-ev4-none", "evidence-" + column}
	case "aliyun_databases.network_ref":
		return Evidence{column, "al-ev2-vpc", "vpc", "R5.rev", "R5", "database", "al-ev2-n1", "al-ev2-none", "evidence-" + column}
	case "aliyun_databases.subnet_refs":
		return Evidence{column, "al-ev3-sub", "subnet", "R6.rev", "R6", "database", "al-ev3-n1", "al-ev3-none", "evidence-" + column}
	case "gcp_databases.network_ref":
		return Evidence{column, "gc2-ev-net", "vpc", "R5.rev", "R5", "database", "gc2-ev-n1", "gc2-ev-none", "evidence-" + column}
	}
	panic("relworld: unknown evidence column " + column)
}

// Boundary names the 20- and 21-member sources of a drillable group on a
// provider.
type Boundary struct {
	Group, Provider string
	Source20        string
	Source21        string
}

// Boundaries lists every drillable group and provider with its own
// 20/21-member sources.
func Boundaries() []Boundary {
	var out []Boundary
	for _, p := range []string{"aws", "aliyun", "gcp"} {
		pre := prefixes[p]
		for _, g := range []string{"R9.rev", "R1.rev", "R5.rev", "R8.rev"} {
			out = append(out, Boundary{g, p, pre + "-v20", pre + "-v21"})
		}
		out = append(out, Boundary{"R2.rev", p, pre + "-s20", pre + "-s21"})
		if p != "gcp" {
			out = append(out, Boundary{"R6.rev", p, pre + "-s20", pre + "-s21"})
			out = append(out, Boundary{"R3.rev", p, pre + "-f20", pre + "-f21"})
		}
	}
	out = append(out,
		Boundary{"R7.rev", "aws", "aw-f20", "aw-f21"},
		Boundary{"R3.rev", "gcp", "gc-gf20", "gc-gf21"},
		Boundary{"R3.declared", "gcp", "gc-gi20", "gc-gi21"},
		Boundary{"R3.service_accounts", "gcp", "gc-gi20", "gc-gi21"},
	)
	return out
}

// ConditionalSources maps the scope-before-truncation sources to their
// groups: each group has 21 env=prod r1 members plus three early-sorting
// aaa-… env=dev members (instances and databases only).
var ConditionalSources = map[string][]string{
	"aw-v21c": {"R1.rev", "R5.rev"},
	"aw-s21c": {"R2.rev", "R6.rev"},
	"aw-f21c": {"R3.rev", "R7.rev"},
}

// New seeds the main world.
func New(t *testing.T) *World {
	t.Helper()
	w := newWorld(t)
	for _, p := range []string{"aws", "aliyun", "gcp"} {
		w.seedProvider(t, p)
	}
	w.seedGCPTargets(t)
	w.seedControls(t)
	w.seedConditional(t)
	w.seedEvidence(t)
	w.seedMatrix(t)
	w.seedDeletedAccount(t)
	return w
}

// decoyAccount is where the same-ref decoys of a provider live: another
// region of the home account (aws, aliyun) or G2 (gcp networks are global).
func decoyAccount(p string) string {
	if p == "gcp" {
		return "G2"
	}
	return homeAccount[p]
}

// instance builds an instance row on network net and subnet sub (sub is the
// stored subnet reference) with firewall refs.
func instance(p, acct, region, name, net, sub string, refs []string) R {
	r := R{Acct: acct, Region: region, Name: name, Refs: refs}
	if p == "aws" {
		r.Net, r.Sub = net, sub
	} else {
		r.NICs = []NIC{{net, sub}}
	}
	return r
}

func (w *World) seedProvider(t *testing.T, p string) {
	t.Helper()
	acct, pre := homeAccount[p], prefixes[p]
	r1, r2 := regionsOf(p)
	dAcct, dRegion := decoyAccount(p), r2
	if p == "gcp" {
		dRegion = r1
	}
	// The misc network VM holds the subnet and firewall member sets.
	vm := NetRef(p, pre+"-vm")
	w.Add(t, "vpc", R{Acct: acct, Region: r1, Name: pre + "-vm", Ref: vm})
	vmSub := pre + "-vm-sub"
	w.Add(t, "subnet", R{Acct: acct, Region: r1, Name: vmSub, Native: "sn-" + vmSub, Net: vm})
	vmSubRef := SubnetKey(p, r1, vmSub, "sn-"+vmSub)

	for _, n := range []int{20, 21} {
		v := fmt.Sprintf("%s-v%d", pre, n)
		ref := NetRef(p, v)
		w.Add(t, "vpc", R{Acct: acct, Region: r1, Name: v, Ref: ref})
		firstSub := SubnetKey(p, r1, v+"-s01", "sn-"+v+"-s01")
		for i := 1; i <= n; i++ {
			s := fmt.Sprintf("%s-s%02d", v, i)
			w.Add(t, "subnet", R{Acct: acct, Region: r1, Name: s, Native: "sn-" + s, Net: ref})
			w.Add(t, "instance", instance(p, acct, r1, fmt.Sprintf("%s-i%02d", v, i), ref, firstSub, nil))
			w.Add(t, "database", R{Acct: acct, Region: r1, Name: fmt.Sprintf("%s-d%02d", v, i), Net: ref})
			w.Add(t, "firewall", R{Acct: acct, Region: r1, Name: fmt.Sprintf("%s-f%02d", v, i), Native: fmt.Sprintf("sg-%s-f%02d", v, i), Net: ref})
		}
		// Same-ref decoys in another region (aws, aliyun) or account (gcp).
		w.Add(t, "subnet", R{Acct: dAcct, Region: dRegion, Name: v + "-xs", Native: "sn-" + v + "-xs", Net: ref})
		w.Add(t, "instance", instance(p, dAcct, dRegion, v+"-xi", ref, "", nil))
		w.Add(t, "database", R{Acct: dAcct, Region: dRegion, Name: v + "-xd", Net: ref})
		w.Add(t, "firewall", R{Acct: dAcct, Region: dRegion, Name: v + "-xf", Native: "sg-" + v + "-xf", Net: ref})
	}

	// Subnet sources S20/S21 on VM.
	for _, n := range []int{20, 21} {
		s := fmt.Sprintf("%s-s%d", pre, n)
		native := "sn-" + s
		w.Add(t, "subnet", R{Acct: acct, Region: r1, Name: s, Native: native, Net: vm})
		key := SubnetKey(p, r1, s, native)
		for i := 1; i <= n; i++ {
			w.Add(t, "instance", instance(p, acct, r1, fmt.Sprintf("%s-i%02d", s, i), vm, key, nil))
			if p != "gcp" {
				w.Add(t, "database", R{Acct: acct, Region: r1, Name: fmt.Sprintf("%s-d%02d", s, i), Net: vm, SubRefs: []string{native}})
			}
		}
		w.Add(t, "instance", instance(p, dAcct, dRegion, s+"-xi", vm, key, nil))
		if p != "gcp" {
			w.Add(t, "database", R{Acct: dAcct, Region: dRegion, Name: s + "-xd", Net: vm, SubRefs: []string{native}})
		}
	}

	// Firewall sources.
	if p != "gcp" {
		for _, n := range []int{20, 21} {
			f := fmt.Sprintf("%s-f%d", pre, n)
			native := "sg-" + f
			w.Add(t, "firewall", R{Acct: acct, Region: r1, Name: f, Native: native, Net: vm})
			for i := 1; i <= n; i++ {
				w.Add(t, "instance", instance(p, acct, r1, fmt.Sprintf("%s-i%02d", f, i), vm, vmSubRef, []string{native}))
				if p == "aws" {
					w.Add(t, "database", R{Acct: acct, Region: r1, Name: fmt.Sprintf("%s-d%02d", f, i), Net: vm, Refs: []string{native}})
				}
			}
			w.Add(t, "instance", instance(p, dAcct, dRegion, f+"-xi", vm, "", []string{native}))
			if p == "aws" {
				w.Add(t, "database", R{Acct: dAcct, Region: dRegion, Name: f + "-xd", Net: vm, Refs: []string{native}})
			}
		}
		return
	}
	// GCP no-target firewalls GF20/GF21, each alone on its own network.
	for _, n := range []int{20, 21} {
		f := fmt.Sprintf("gc-gf%d", n)
		net := NetRef(p, f+"-net")
		w.Add(t, "vpc", R{Acct: acct, Name: f + "-net", Ref: net})
		w.Add(t, "firewall", R{Acct: acct, Name: f, Net: net})
		for i := 1; i <= n; i++ {
			w.Add(t, "instance", instance(p, acct, r1, fmt.Sprintf("%s-i%02d", f, i), net, "", nil))
		}
		w.Add(t, "instance", instance(p, dAcct, dRegion, f+"-xi", net, "", nil))
	}
	// GCP instances GI20/GI21: two NICs on one network, n declared-target
	// and n service-account firewalls with duplicate rule-element matches.
	for _, n := range []int{20, 21} {
		gi := fmt.Sprintf("gc-gi%d", n)
		net := NetRef(p, gi+"-net")
		w.Add(t, "vpc", R{Acct: acct, Name: gi + "-net", Ref: net})
		w.Add(t, "instance", R{Acct: acct, Region: r1, Name: gi, NICs: []NIC{{net, ""}, {net, ""}}, NetTags: []string{"web"}})
		for i := 1; i <= n; i++ {
			fw := R{Acct: acct, Name: fmt.Sprintf("%s-dt%02d", gi, i), Net: net}
			switch i % 4 {
			case 0: // no rules at all
			case 1:
				fw.In = `[{"protocol":"tcp"}]`
			case 2:
				fw.In, fw.Out = `[{"target_network_tags":["web"]}]`, `[{"target_network_tags":["web"]}]`
			case 3:
				fw.In = `[{"target_network_tags":["db"]},{"target_network_tags":["web","api"]}]`
			}
			w.Add(t, "firewall", fw)
			sa := R{Acct: acct, Name: fmt.Sprintf("%s-sa%02d", gi, i), Net: net, In: `[{"target_service_accounts":["sa@p-1.iam"]}]`}
			if i%2 == 0 {
				sa.Out = `[{"target_service_accounts":["sa@p-1.iam"],"target_network_tags":["web"]}]`
			}
			w.Add(t, "firewall", sa)
		}
		// Decoys: a db-target firewall on the network, a web-target one on
		// another network, and a same-ref firewall in G2.
		w.Add(t, "firewall", R{Acct: acct, Name: gi + "-xdb", Net: net, In: `[{"target_network_tags":["db"]}]`})
		w.Add(t, "firewall", R{Acct: acct, Name: gi + "-xweb", Net: vm, In: `[{"target_network_tags":["web"]}]`})
		w.Add(t, "firewall", R{Acct: "G2", Name: gi + "-xacct", Net: net})
	}
}

// seedGCPTargets seeds the declared-target world of TestRelatedGCPFirewallTargets.
func (w *World) seedGCPTargets(t *testing.T) {
	t.Helper()
	net, other := NetRef("gcp", "gc-tgt"), NetRef("gcp", "gc-tgt-other")
	w.Add(t, "vpc", R{Acct: "G", Name: "gc-tgt", Ref: net})
	w.Add(t, "vpc", R{Acct: "G", Name: "gc-tgt-other", Ref: other})
	w.Add(t, "instance", R{Acct: "G", Region: GCPR1, Name: "gc-tgt-web", NICs: []NIC{{net, ""}}, NetTags: []string{"web"}})
	for _, f := range []R{
		{Name: "gc-tgt-nt", Net: net},
		{Name: "gc-tgt-web-in", Net: net, In: `[{"target_network_tags":["web"]}]`},
		{Name: "gc-tgt-web-out", Net: net, Out: `[{"target_network_tags":["web"]}]`},
		{Name: "gc-tgt-web-multi", Net: net, In: `[{"target_network_tags":["db"]},{"target_network_tags":["web","x"]}]`},
		{Name: "gc-tgt-db", Net: net, In: `[{"target_network_tags":["db"]}]`},
		{Name: "gc-tgt-missing", Net: net, In: `[{"protocol":"tcp"}]`},
		{Name: "gc-tgt-null", Net: net, In: `[{"target_network_tags":null,"target_service_accounts":null}]`},
		{Name: "gc-tgt-sa", Net: net, In: `[{"target_network_tags":[],"target_service_accounts":["sa@p-1.iam"]}]`},
		{Name: "gc-tgt-web-other", Net: other, In: `[{"target_network_tags":["web"]}]`},
	} {
		f.Acct = "G"
		w.Add(t, "firewall", f)
	}
}

// seedControls seeds the region and account controls, I25, the placeholder
// instance, the reference-contract rows, the precedence instance and the
// soft-deleted source.
func (w *World) seedControls(t *testing.T) {
	t.Helper()
	vm := NetRef("aws", "aw-vm")
	// The same vpc-1 in two regions of A; the other-region row gets the
	// lower ID, so a join that ignored the region would pick it first.
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR2, Name: "aw-vpc1-r2", Ref: "vpc-1"})
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR1, Name: "aw-vpc1-r1", Ref: "vpc-1"})
	w.Add(t, "instance", instance("aws", "A", AWSR1, "aw-ivpc1", "vpc-1", "", nil))
	w.Add(t, "instance", instance("aws", "A", AWSR2, "aw-ivpc1-r2", "vpc-1", "", nil))
	// sg-shared in A and B.
	w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: "aw-sgsh-a", Native: "sg-shared", Net: vm})
	w.Add(t, "firewall", R{Acct: "B", Region: AWSR1, Name: "aw-sgsh-b", Native: "sg-shared", Net: "vpc-b"})
	w.Add(t, "instance", instance("aws", "A", AWSR1, "aw-ish-a", vm, "", []string{"sg-shared"}))
	w.Add(t, "instance", instance("aws", "B", AWSR1, "aw-ish-b", "vpc-b", "", []string{"sg-shared"}))
	// I25: 25 stored firewall refs, 10 of them existing A groups.
	refs := make([]string, 25)
	for i := range refs {
		refs[i] = fmt.Sprintf("sg-i25-%02d", i+1)
		if i < 10 {
			w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: fmt.Sprintf("aw-i25-sg%02d", i+1), Native: refs[i], Net: vm})
		}
	}
	w.Add(t, "instance", instance("aws", "A", AWSR1, "aw-i25", vm, "", refs))
	// Placeholder instance: absent, deleted, other-account and visible refs.
	w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: "aw-sg-deleted", Native: "sg-deleted", Net: vm, Deleted: true})
	w.Add(t, "firewall", R{Acct: "B", Region: AWSR1, Name: "aw-sg-other", Native: "sg-other", Net: "vpc-b"})
	w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: "aw-sg-visible", Native: "sg-visible", Net: vm})
	w.Add(t, "instance", instance("aws", "A", AWSR1, "aw-iph", vm, "", []string{"sg-absent", "sg-deleted", "sg-other", "sg-visible"}))
	// Reference contract: an unresolved Shared VPC network.
	w.Add(t, "database", R{Acct: "G", Region: GCPR1, Name: "gc-shr-db1", Net: "projects/host-9/global/networks/shared"})
	w.Add(t, "database", R{Acct: "G", Region: GCPR1, Name: "gc-shr-db2", Net: "projects/host-8/global/networks/shared"})
	w.Add(t, "instance", R{Acct: "G", Region: GCPR1, Name: "gc-shr-i", NICs: []NIC{{"projects/host-9/global/networks/shared", "projects/host-9/regions/us-east1/subnetworks/shared"}}})
	// Precedence: an AWS instance with NULL firewall_refs where no firewall
	// lives.
	w.Add(t, "instance", R{Acct: "A", Region: PrecedenceRegion, Name: "aw-prec", Net: "vpc-prec", NullRefs: true})
	// A soft-deleted source.
	del := instance("aws", "A", AWSR1, "aw-del-src", vm, "", nil)
	del.Deleted = true
	w.Add(t, "instance", del)
}

// seedConditional seeds V21c, S21c and F21c: per group 21 env=prod r1
// members plus three aaa-… env=dev members (instances and databases only).
func (w *World) seedConditional(t *testing.T) {
	t.Helper()
	vm := NetRef("aws", "aw-vm")
	dev := map[string]string{"env": "dev"}
	v := NetRef("aws", "aw-v21c")
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR1, Name: "aw-v21c", Ref: v})
	w.Add(t, "subnet", R{Acct: "A", Region: AWSR1, Name: "aw-s21c", Native: "sn-aw-s21c", Net: vm})
	w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: "aw-f21c", Native: "sg-aw-f21c", Net: vm})
	members := func(prefix string, i, d func(name string, tags map[string]string)) {
		for k := 1; k <= 21; k++ {
			i(fmt.Sprintf("%s-i%02d", prefix, k), nil)
			d(fmt.Sprintf("%s-d%02d", prefix, k), nil)
		}
		for k := 1; k <= 3; k++ {
			i(fmt.Sprintf("aaa-%s-i%d", prefix, k), dev)
			d(fmt.Sprintf("aaa-%s-d%d", prefix, k), dev)
		}
	}
	members("v21c",
		func(n string, tags map[string]string) {
			r := instance("aws", "A", AWSR1, n, v, "", nil)
			r.Tags = tags
			w.Add(t, "instance", r)
		},
		func(n string, tags map[string]string) {
			w.Add(t, "database", R{Acct: "A", Region: AWSR1, Name: n, Net: v, Tags: tags})
		})
	members("s21c",
		func(n string, tags map[string]string) {
			r := instance("aws", "A", AWSR1, n, vm, "sn-aw-s21c", nil)
			r.Tags = tags
			w.Add(t, "instance", r)
		},
		func(n string, tags map[string]string) {
			w.Add(t, "database", R{Acct: "A", Region: AWSR1, Name: n, Net: vm, SubRefs: []string{"sn-aw-s21c"}, Tags: tags})
		})
	members("f21c",
		func(n string, tags map[string]string) {
			r := instance("aws", "A", AWSR1, n, vm, "", []string{"sg-aw-f21c"})
			r.Tags = tags
			w.Add(t, "instance", r)
		},
		func(n string, tags map[string]string) {
			w.Add(t, "database", R{Acct: "A", Region: AWSR1, Name: n, Net: vm, Refs: []string{"sg-aw-f21c"}, Tags: tags})
		})
}

// seedEvidence seeds one dedicated location per evidence column: the
// reverse source, three readable NULL candidates (env=prod), excluded NULL
// rows (env=dev; for aliyun databases also env=prod without tag evidence)
// and one observed-none row.
func (w *World) seedEvidence(t *testing.T) {
	t.Helper()
	dev := map[string]string{"env": "dev"}
	// Instances' firewall_refs.
	for _, c := range []struct{ acct, region, pre string }{{"A", "ap-ev-1", "aw-ev1"}, {"L", "cn-ev-1", "al-ev1"}} {
		p := accountProvider[c.acct]
		w.Add(t, "firewall", R{Acct: c.acct, Region: c.region, Name: c.pre + "-sg", Native: "sg-" + c.pre, Net: ""})
		for k := 1; k <= 3; k++ {
			r := instance(p, c.acct, c.region, fmt.Sprintf("%s-n%d", c.pre, k), "", "", nil)
			r.NullRefs = true
			w.Add(t, "instance", r)
		}
		x := instance(p, c.acct, c.region, c.pre+"-x1", "", "", nil)
		x.NullRefs, x.Tags = true, dev
		w.Add(t, "instance", x)
		w.Add(t, "instance", instance(p, c.acct, c.region, c.pre+"-none", "", "", []string{}))
	}
	// Databases.
	type dbCase struct {
		acct, region, pre, family string
		null                      func(*R)
		none                      func(*R)
	}
	for _, c := range []dbCase{
		{"A", "ap-ev-2", "aw-ev2", "vpc", func(r *R) { r.NullNet = true }, func(r *R) { r.Net = "" }},
		{"A", "ap-ev-3", "aw-ev3", "subnet", func(r *R) { r.NullSub = true }, func(r *R) { r.SubRefs = []string{} }},
		{"A", "ap-ev-4", "aw-ev4", "firewall", func(r *R) { r.NullRefs = true }, func(r *R) { r.Refs = []string{} }},
		{"L", "cn-ev-2", "al-ev2", "vpc", func(r *R) { r.NullNet = true }, func(r *R) { r.Net = "" }},
		{"L", "cn-ev-3", "al-ev3", "subnet", func(r *R) { r.NullSub = true }, func(r *R) { r.SubRefs = []string{} }},
		{"G2", GCPR1, "gc2-ev", "vpc", func(r *R) { r.NullNet = true }, func(r *R) { r.Net = "" }},
	} {
		p := accountProvider[c.acct]
		switch c.family {
		case "vpc":
			suffix := "-vpc"
			if p == "gcp" {
				suffix = "-net"
			}
			ref := NetRef(p, c.pre)
			if p == "gcp" {
				ref = "projects/" + ProjectG2 + "/global/networks/" + c.pre
			}
			w.Add(t, "vpc", R{Acct: c.acct, Region: c.region, Name: c.pre + suffix, Ref: ref})
		case "subnet":
			w.Add(t, "subnet", R{Acct: c.acct, Region: c.region, Name: c.pre + "-sub", Native: "sn-" + c.pre, Net: ""})
		case "firewall":
			w.Add(t, "firewall", R{Acct: c.acct, Region: c.region, Name: c.pre + "-sg", Native: "sg-" + c.pre, Net: ""})
		}
		for k := 1; k <= 3; k++ {
			r := R{Acct: c.acct, Region: c.region, Name: fmt.Sprintf("%s-n%d", c.pre, k)}
			c.null(&r)
			w.Add(t, "database", r)
		}
		x := R{Acct: c.acct, Region: c.region, Name: c.pre + "-x1", Tags: dev}
		c.null(&x)
		w.Add(t, "database", x)
		if p == "aliyun" {
			ne := R{Acct: c.acct, Region: c.region, Name: c.pre + "-x2", NoEvidence: true}
			c.null(&ne)
			w.Add(t, "database", ne)
		}
		none := R{Acct: c.acct, Region: c.region, Name: c.pre + "-none"}
		c.none(&none)
		w.Add(t, "database", none)
	}
}

// seedMatrix seeds the authorization matrix sources and their decoys.
func (w *World) seedMatrix(t *testing.T) {
	t.Helper()
	dev := map[string]string{"env": "dev"}
	// two-disjoint.
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR1, Name: "aw-tdj1", Ref: "vpc-tdj1"})
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR2, Name: "aw-tdj2", Ref: "vpc-tdj2"})
	add := func(region, name, vpc string, tags map[string]string) {
		r := instance("aws", "A", region, name, vpc, "", nil)
		r.Tags = tags
		w.Add(t, "instance", r)
	}
	add(AWSR1, "aw-tdj1-p1", "vpc-tdj1", nil)
	add(AWSR1, "aw-tdj1-p2", "vpc-tdj1", nil)
	add(AWSR1, "web-x", "vpc-tdj1", dev)
	add(AWSR2, "web-tdj2-1", "vpc-tdj2", dev)
	add(AWSR2, "web-tdj2-2", "vpc-tdj2", dev)
	add(AWSR2, "db-x", "vpc-tdj2", nil)
	// aliyun-db-tag.
	ref := NetRef("aliyun", "al-dbt")
	w.Add(t, "vpc", R{Acct: "L", Region: AliyunR1, Name: "al-dbt", Ref: ref})
	w.Add(t, "database", R{Acct: "L", Region: AliyunR1, Name: "al-dbt-p1", Net: ref})
	w.Add(t, "database", R{Acct: "L", Region: AliyunR1, Name: "al-dbt-p2", Net: ref})
	w.Add(t, "database", R{Acct: "L", Region: AliyunR1, Name: "al-dbt-noev", Net: ref, NoEvidence: true})
	w.Add(t, "database", R{Acct: "L", Region: AliyunR1, Name: "al-dbt-dev", Net: ref, Tags: dev})
	// gcp-conditional-r2.
	vm := NetRef("gcp", "gc-vm")
	w.Add(t, "subnet", R{Acct: "G", Region: GCPR1, Name: "gc-cr2", Native: "sn-gc-cr2", Net: vm})
	sub := SubnetKey("gcp", GCPR1, "gc-cr2", "")
	w.Add(t, "instance", instance("gcp", "G", GCPR1, "gc-cr2-i1", vm, sub, nil))
	w.Add(t, "instance", instance("gcp", "G", GCPR1, "gc-cr2-i2", vm, sub, nil))
	w.Add(t, "instance", instance("gcp", "G", GCPR2, "gc-cr2-x", vm, sub, nil))
	// a-name-glob.
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR1, Name: "aw-glob", Ref: "vpc-glob"})
	add(AWSR1, "app-1", "vpc-glob", nil)
	add(AWSR1, "app-2", "vpc-glob", nil)
	add(AWSR1, "web-glob", "vpc-glob", nil)
}

// seedDeletedAccount seeds D's live rows, colliding with A's references,
// then soft-deletes D.
func (w *World) seedDeletedAccount(t *testing.T) {
	t.Helper()
	w.Add(t, "firewall", R{Acct: "D", Region: AWSR1, Name: "aw-d-sgsh", Native: "sg-shared", Net: "vpc-1"})
	w.Add(t, "vpc", R{Acct: "D", Region: AWSR1, Name: "aw-d-vpc1", Ref: "vpc-1"})
	w.Add(t, "instance", instance("aws", "D", AWSR1, "aw-d-ish", "vpc-1", "", []string{"sg-shared"}))
	w.Add(t, "instance", instance("aws", "D", AWSR1, "aw-d-iv20", NetRef("aws", "aw-v20"), "", nil))
	w.Add(t, "instance", R{Acct: "D", Region: AWSR1, Name: "aw-d-inull", Net: "vpc-1", NullRefs: true})
	w.Add(t, "database", R{Acct: "D", Region: AWSR1, Name: "aw-d-dnull", NullNet: true, NullSub: true, NullRefs: true})
	w.deleteAccountD(t)
}

// Variant is a state of the varied targets of the variant world.
type Variant string

const (
	VariantLive    Variant = "live"
	VariantDeleted Variant = "deleted"
	VariantAbsent  Variant = "absent"
)

// Variants lists the three target states of the equality gate.
var Variants = []Variant{VariantLive, VariantDeleted, VariantAbsent}

// NewVariants seeds the hidden-equals-absent world, separate from the
// populated 21+ cases. Sources, refs and grants are fixed; only the varied
// targets change through SetVariant (initially live). Its sources:
//   - h-aw-i: A instance, vpc_id vpc-h, firewall_refs {sg-h} (aws-hidden-fwd;
//     varied h-aw-vpc, h-aw-sg);
//   - h-al-d: L database, subnet_refs {vsw-h} (aliyun-hidden-fwd; varied
//     h-al-vsw);
//   - h-gc-d: G database on projects/p-1/global/networks/h-net
//     (gcp-hidden-fwd; varied h-gc-net);
//   - h-gc-i: G instance on h-inet (gcp-hidden-inferred; varied
//     h-gc-fw-nt, h-gc-fw-sa);
//   - h-aw-cv1 (r1 VPC), h-aw-csg (r1 SG), h-aw-cv2 (r2 VPC)
//     (a-conditional-reverse; varied h-aw-ci1 env=dev, h-aw-ci2 env=dev,
//     h-aw-ci3 r2 env=prod).
func NewVariants(t *testing.T) *World {
	t.Helper()
	w := newWorld(t)
	dev := map[string]string{"env": "dev"}
	hnet, inet := NetRef("gcp", "h-net"), NetRef("gcp", "h-inet")
	w.Add(t, "instance", instance("aws", "A", AWSR1, "h-aw-i", "vpc-h", "", []string{"sg-h"}))
	w.Add(t, "database", R{Acct: "L", Region: AliyunR1, Name: "h-al-d", SubRefs: []string{"vsw-h"}})
	w.Add(t, "database", R{Acct: "G", Region: GCPR1, Name: "h-gc-d", Net: hnet})
	w.Add(t, "instance", R{Acct: "G", Region: GCPR1, Name: "h-gc-i", NICs: []NIC{{inet, ""}}, NetTags: []string{"web"}})
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR1, Name: "h-aw-cv1", Ref: "vpc-hc1"})
	w.Add(t, "firewall", R{Acct: "A", Region: AWSR1, Name: "h-aw-csg", Native: "sg-hc", Net: "vpc-hc1"})
	w.Add(t, "vpc", R{Acct: "A", Region: AWSR2, Name: "h-aw-cv2", Ref: "vpc-hc2"})
	varied := []struct {
		family string
		r      R
	}{
		{"vpc", R{Acct: "A", Region: AWSR1, Name: "h-aw-vpc", Ref: "vpc-h"}},
		{"firewall", R{Acct: "A", Region: AWSR1, Name: "h-aw-sg", Native: "sg-h", Net: "vpc-h"}},
		{"subnet", R{Acct: "L", Region: AliyunR1, Name: "h-al-vsw", Native: "vsw-h", Net: ""}},
		{"vpc", R{Acct: "G", Name: "h-gc-net", Ref: hnet}},
		{"firewall", R{Acct: "G", Name: "h-gc-fw-nt", Net: inet}},
		{"firewall", R{Acct: "G", Name: "h-gc-fw-sa", Net: inet, In: `[{"target_service_accounts":["sa@p-1.iam"]}]`}},
		{"instance", R{Acct: "A", Region: AWSR1, Name: "h-aw-ci1", Net: "vpc-hc1", Tags: dev, Refs: []string{}}},
		{"instance", R{Acct: "A", Region: AWSR1, Name: "h-aw-ci2", Net: "vpc-hx", Tags: dev, Refs: []string{"sg-hc"}}},
		{"instance", R{Acct: "A", Region: AWSR2, Name: "h-aw-ci3", Net: "vpc-hc2", Refs: []string{}}},
	}
	for _, v := range varied {
		w.Add(t, v.family, v.r)
		w.variants = append(w.variants, v.r.Name)
	}
	return w
}

// SetVariant puts every varied target of the variant world in state v,
// keeping its row ID (live and deleted re-insert the same row).
func (w *World) SetVariant(t *testing.T, v Variant) {
	t.Helper()
	require.NotEmpty(t, w.variants, "relworld: SetVariant needs NewVariants")
	for _, name := range w.variants {
		s := w.rows[name]
		provider := accountProvider[s.spec.Acct]
		table := tables[s.family][provider]
		require.NoError(t, w.DB.Exec("DELETE FROM "+table+" WHERE id = ?", s.id).Error)
		if v == VariantAbsent {
			continue
		}
		spec := s.spec
		spec.Deleted = v == VariantDeleted
		w.insert(t, s.family, spec, s.id)
	}
}
