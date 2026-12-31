package query

import (
	"errors"
	"slices"
	"strings"
	"testing"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func groupIDs(gs []EdgeGroup) []string {
	ids := make([]string, len(gs))
	for i, g := range gs {
		ids[i] = g.ID
	}
	return ids
}

func TestGroupsForOrder(t *testing.T) {
	want := map[string]map[string][]string{
		"instance": {
			"aws":    {"R1", "R2", "R3"},
			"aliyun": {"R1", "R2", "R3"},
			"gcp":    {"R1", "R2", "R3.declared", "R3.service_accounts"},
		},
		"vpc":      {"*": {"R9.rev", "R1.rev", "R5.rev", "R8.rev"}},
		"subnet":   {"*": {"R9", "R2.rev", "R6.rev"}},
		"firewall": {"*": {"R8", "R3.rev", "R7.rev"}},
		"database": {"*": {"R5", "R6", "R7"}},
	}
	for family, byProvider := range want {
		for _, provider := range []string{"aws", "aliyun", "gcp"} {
			ids, ok := byProvider[provider]
			if !ok {
				ids = byProvider["*"]
			}
			if got := groupIDs(GroupsFor(family, provider)); !slices.Equal(got, ids) {
				t.Errorf("GroupsFor(%q, %q) = %v, want %v", family, provider, got, ids)
			}
		}
	}
	if got := GroupsFor("eip", "aws"); len(got) != 0 {
		t.Errorf("GroupsFor(eip) = %v, want none", got)
	}
	if got := GroupsFor("instance", "azure"); len(got) != 0 {
		t.Errorf("GroupsFor(instance, azure) = %v, want none", got)
	}

	// The GCP database keeps all three forward groups; only R6 and R7 are
	// not applicable.
	caps := map[string]resource.RelCapability{}
	for _, g := range GroupsFor("database", "gcp") {
		caps[g.ID] = resource.RelCap("gcp", g.Edge)
	}
	if caps["R5"] != resource.RelSupported || caps["R6"] != resource.RelNotApplicable || caps["R7"] != resource.RelNotApplicable {
		t.Errorf("gcp database capabilities = %v", caps)
	}
}

func TestEdgeGroupShape(t *testing.T) {
	want := map[string]EdgeGroup{
		"R1":                  {"R1", "R1", "vpc", "instance", "vpc", "forward", "source_owned", "instance.vpc"},
		"R2":                  {"R2", "R2", "subnet", "instance", "subnet", "forward", "source_owned", "instance.subnet"},
		"R3":                  {"R3", "R3", "firewall", "instance", "firewall", "forward", "source_owned", "instance.firewall"},
		"R3.declared":         {"R3.declared", "R3", "firewall_declared_targets", "instance", "firewall", "forward", "inferred", "instance.firewall"},
		"R3.service_accounts": {"R3.service_accounts", "R3", "firewall_service_accounts", "instance", "firewall", "forward", "inferred", "instance.firewall"},
		"R9.rev":              {"R9.rev", "R9", "subnets", "vpc", "subnet", "reverse", "reverse", "subnet.vpc"},
		"R1.rev":              {"R1.rev", "R1", "instances", "vpc", "instance", "reverse", "reverse", "instance.vpc"},
		"R5.rev":              {"R5.rev", "R5", "databases", "vpc", "database", "reverse", "reverse", "database.vpc"},
		"R8.rev":              {"R8.rev", "R8", "firewalls", "vpc", "firewall", "reverse", "reverse", "firewall.vpc"},
		"R9":                  {"R9", "R9", "vpc", "subnet", "vpc", "forward", "source_owned", "subnet.vpc"},
		"R2.rev":              {"R2.rev", "R2", "instances", "subnet", "instance", "reverse", "reverse", "instance.subnet"},
		"R6.rev":              {"R6.rev", "R6", "databases", "subnet", "database", "reverse", "reverse", "database.subnet"},
		"R8":                  {"R8", "R8", "vpc", "firewall", "vpc", "forward", "source_owned", "firewall.vpc"},
		"R3.rev":              {"R3.rev", "R3", "instances", "firewall", "instance", "reverse", "reverse", "instance.firewall"},
		"R7.rev":              {"R7.rev", "R7", "databases", "firewall", "database", "reverse", "reverse", "database.firewall"},
		"R5":                  {"R5", "R5", "vpc", "database", "vpc", "forward", "source_owned", "database.vpc"},
		"R6":                  {"R6", "R6", "subnet", "database", "subnet", "forward", "source_owned", "database.subnet"},
		"R7":                  {"R7", "R7", "firewall", "database", "firewall", "forward", "source_owned", "database.firewall"},
	}
	seen := map[string]bool{}
	for _, family := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		for _, provider := range []string{"aws", "aliyun", "gcp"} {
			for _, g := range GroupsFor(family, provider) {
				if g != want[g.ID] {
					t.Errorf("group %s = %+v, want %+v", g.ID, g, want[g.ID])
				}
				seen[g.ID] = true
			}
		}
	}
	if len(seen) != len(want) {
		t.Errorf("registry has %d groups, want %d", len(seen), len(want))
	}

	// Callers cannot mutate the registry through a returned slice.
	gs := GroupsFor("vpc", "aws")
	gs[0].Name = "mutated"
	if GroupsFor("vpc", "aws")[0].Name != "subnets" {
		t.Error("GroupsFor returned the registry's backing array")
	}
}

// drillDownMatrix is the Global Constraints tuple matrix, written out
// literally so the registry-derived validation is checked against it.
var drillDownMatrix = []struct {
	group, target, source string
	providers             []string
}{
	{"R1.rev", "instance", "vpc", []string{"aws", "aliyun", "gcp"}},
	{"R2.rev", "instance", "subnet", []string{"aws", "aliyun", "gcp"}},
	{"R3.rev", "instance", "firewall", []string{"aws", "aliyun", "gcp"}},
	{"R5.rev", "database", "vpc", []string{"aws", "aliyun", "gcp"}},
	{"R6.rev", "database", "subnet", []string{"aws", "aliyun"}},
	{"R7.rev", "database", "firewall", []string{"aws"}},
	{"R9.rev", "subnet", "vpc", []string{"aws", "aliyun", "gcp"}},
	{"R8.rev", "firewall", "vpc", []string{"aws", "aliyun", "gcp"}},
	{"R3.declared", "firewall", "instance", []string{"gcp"}},
	{"R3.service_accounts", "firewall", "instance", []string{"gcp"}},
}

func requireValidation(t *testing.T, err error, args ...string) {
	t.Helper()
	var biz *apperr.BizError
	if !errors.As(err, &biz) || biz.Code != apperr.CodeValidation || biz.MessageKey != "common.validation" {
		t.Errorf("DrillDownGroup%v error = %#v, want 40002", args, err)
	}
}

func TestDrillDownGroup(t *testing.T) {
	families := []string{"instance", "vpc", "subnet", "firewall", "database", "eip", ""}
	providers := []string{"aws", "aliyun", "gcp", "azure", ""}
	allowed := map[[4]string]bool{}
	for _, row := range drillDownMatrix {
		for _, p := range row.providers {
			allowed[[4]string{row.target, row.group, row.source, p}] = true
		}
	}
	ids := []string{"unknown", ""}
	for _, f := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		for _, g := range GroupsFor(f, "gcp") {
			ids = append(ids, g.ID)
		}
	}
	ids = append(ids, "R3")
	// The literal matrix stands alone as the oracle: its groups are always
	// under test, even if the registry lost one.
	for _, row := range drillDownMatrix {
		if !slices.Contains(ids, row.group) {
			ids = append(ids, row.group)
		}
	}
	// Exhaustive: every combination is accepted exactly when it is a matrix tuple.
	for _, target := range families {
		for _, id := range ids {
			for _, source := range families {
				for _, provider := range providers {
					tuple := [4]string{target, id, source, provider}
					g, err := DrillDownGroup(target, id, source, provider)
					if allowed[tuple] {
						if err != nil {
							t.Errorf("DrillDownGroup%v = %v, want accepted", tuple, err)
							continue
						}
						if g.ID != id || g.Target != target || g.Source != source {
							t.Errorf("DrillDownGroup%v = %+v", tuple, g)
						}
						continue
					}
					if err == nil {
						t.Errorf("DrillDownGroup%v accepted, want 40002", tuple)
						continue
					}
					requireValidation(t, err, tuple[:]...)
				}
			}
		}
	}

	for _, c := range [][4]string{
		{"instance", "R1.rev", "vpc", "aws"},
		{"firewall", "R3.declared", "instance", "gcp"},
		{"database", "R6.rev", "subnet", "aliyun"},
	} {
		if _, err := DrillDownGroup(c[0], c[1], c[2], c[3]); err != nil {
			t.Errorf("DrillDownGroup%v = %v, want accepted", c, err)
		}
	}
	for _, c := range [][4]string{
		{"firewall", "R1.rev", "vpc", "aws"},
		{"instance", "R1.rev", "subnet", "aws"},
		{"instance", "R1", "instance", "aws"},
		{"firewall", "R3.declared", "instance", "aws"},
		{"database", "R6.rev", "subnet", "gcp"},
		{"database", "R7.rev", "firewall", "aliyun"},
		{"vpc", "R9", "subnet", "aws"},
		{"instance", "R42.rev", "vpc", "aws"},
	} {
		g, err := DrillDownGroup(c[0], c[1], c[2], c[3])
		if g != (EdgeGroup{}) {
			t.Errorf("DrillDownGroup%v group = %+v, want zero", c, g)
		}
		requireValidation(t, err, c[:]...)
	}
}

func TestGroupMemberIDs(t *testing.T) {
	src := sourceRefs{family: "vpc", provider: "aws", account: 7, region: "eu-west-1", joinKey: "vpc-1"}
	r1rev := GroupsFor("vpc", "aws")[1]
	if r1rev.ID != "R1.rev" {
		t.Fatalf("unexpected group %s", r1rev.ID)
	}

	// No grant on the target family: no SQL at all.
	firewallOnly := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: []scope.Family{scope.FamilyFirewall}}}}
	if q, args, ok := groupMemberIDs(firewallOnly, r1rev, src); ok || q != "" || args != nil {
		t.Fatalf("FALSE target predicate: got %q %v %v", q, args, ok)
	}

	// A conditional grant: the projection, base join, scope, liveness and
	// membership, with the scope arguments before the membership ones.
	cond := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: 7, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"eu-west-1"}}}}
	q, args, ok := groupMemberIDs(cond, r1rev, src)
	if !ok {
		t.Fatal("conditional grant must evaluate")
	}
	for _, want := range []string{"SELECT p.id FROM (", ") p JOIN aws_instances t ON t.id = p.id WHERE ", "p.cloud_account_id = ?", "p.deleted_at IS NULL", "t.cloud_account_id = ?", "t.region = ?", "t.vpc_id = ?"} {
		if !strings.Contains(q, want) {
			t.Errorf("missing %q in %s", want, q)
		}
	}
	if !strings.HasPrefix(q, "SELECT p.id FROM (") {
		t.Errorf("not a one-column ID select: %s", q)
	}
	if len(args) != 5 || args[0] != uint64(7) || args[2] != uint64(7) || args[3] != "eu-west-1" || args[4] != "vpc-1" {
		t.Errorf("args = %v", args)
	}

	// A source without a join value matches nothing.
	empty := src
	empty.joinKey = ""
	if q, _, ok := groupMemberIDs(scope.System(), r1rev, empty); !ok || !strings.HasSuffix(q, "AND FALSE)") {
		t.Errorf("empty join key: %s", q)
	}
}

func TestGroupEligible(t *testing.T) {
	r3rev := GroupsFor("firewall", "gcp")[1]
	r8 := GroupsFor("firewall", "gcp")[0]
	sa := sourceRefs{family: "firewall", provider: "gcp", targetServiceAccounts: []string{"sa@p.iam"}}
	tags := sourceRefs{family: "firewall", provider: "gcp", targetTags: []string{"web"}}
	aws := sourceRefs{family: "firewall", provider: "aws", targetServiceAccounts: []string{"sa@p.iam"}}
	switch {
	case groupEligible(r3rev, sa):
		t.Error("R3.rev on a service-account firewall must be ineligible")
	case !groupEligible(r8, sa):
		t.Error("R8 stays eligible")
	case !groupEligible(r3rev, tags):
		t.Error("tag-targeting firewall stays eligible")
	case !groupEligible(GroupsFor("firewall", "aws")[1], aws):
		t.Error("only GCP firewalls are ineligible")
	}
}
