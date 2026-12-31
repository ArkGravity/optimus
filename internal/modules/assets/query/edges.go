package query

import (
	"slices"
	"strings"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Edge group directions and classes.
const (
	DirectionForward = "forward"
	DirectionReverse = "reverse"

	ClassSourceOwned = "source_owned"
	ClassInferred    = "inferred"
	ClassReverse     = "reverse"
)

// EdgeGroup is one relationship group of a source family, as listed by the
// registry. Its capability is resource.RelCap(provider, Edge).
type EdgeGroup struct {
	ID, Relation, Name string // "R3.rev", "R3", "instances"
	Source, Target     string // public families
	Direction, Class   string // "forward"|"reverse"; "source_owned"|"inferred"|"reverse"
	Edge               string // relcap edge key, e.g. "firewall.vpc" for R8 and R8.rev
}

// Drillable reports whether the group has a target-list drill-down: reverse
// and inferred groups do, source-owned forward groups do not.
func (g EdgeGroup) Drillable() bool { return g.Class != ClassSourceOwned }

// registeredGroup scopes a group to the providers whose source family lists
// it; nil providers means every provider.
type registeredGroup struct {
	EdgeGroup
	providers []string
}

var (
	allProviders = []string{"aws", "aliyun", "gcp"}
	nativeOnly   = []string{"aws", "aliyun"}
	gcpOnly      = []string{"gcp"}
)

func forward(id, name, source, target string, providers []string) registeredGroup {
	return registeredGroup{EdgeGroup{
		ID: id, Relation: id, Name: name, Source: source, Target: target,
		Direction: DirectionForward, Class: ClassSourceOwned, Edge: source + "." + target,
	}, providers}
}

func inferred(id, relation, name, source, target string, providers []string) registeredGroup {
	return registeredGroup{EdgeGroup{
		ID: id, Relation: relation, Name: name, Source: source, Target: target,
		Direction: DirectionForward, Class: ClassInferred, Edge: source + "." + target,
	}, providers}
}

// reverse lists the targets that reference source through the forward edge
// relation; it shares that edge's capability.
func reverse(relation, name, source, target string) registeredGroup {
	return registeredGroup{EdgeGroup{
		ID: relation + ".rev", Relation: relation, Name: name, Source: source, Target: target,
		Direction: DirectionReverse, Class: ClassReverse, Edge: target + "." + source,
	}, allProviders}
}

// registry lists every group in response order per source family. Group IDs
// are unique across source families.
var registry = []registeredGroup{
	forward("R1", "vpc", "instance", "vpc", allProviders),
	forward("R2", "subnet", "instance", "subnet", allProviders),
	forward("R3", "firewall", "instance", "firewall", nativeOnly),
	inferred("R3.declared", "R3", "firewall_declared_targets", "instance", "firewall", gcpOnly),
	inferred("R3.service_accounts", "R3", "firewall_service_accounts", "instance", "firewall", gcpOnly),

	reverse("R9", "subnets", "vpc", "subnet"),
	reverse("R1", "instances", "vpc", "instance"),
	reverse("R5", "databases", "vpc", "database"),
	reverse("R8", "firewalls", "vpc", "firewall"),

	forward("R9", "vpc", "subnet", "vpc", allProviders),
	reverse("R2", "instances", "subnet", "instance"),
	reverse("R6", "databases", "subnet", "database"),

	forward("R8", "vpc", "firewall", "vpc", allProviders),
	reverse("R3", "instances", "firewall", "instance"),
	reverse("R7", "databases", "firewall", "database"),

	forward("R5", "vpc", "database", "vpc", allProviders),
	forward("R6", "subnet", "database", "subnet", allProviders),
	forward("R7", "firewall", "database", "firewall", allProviders),
}

// GroupsFor returns the groups of a source family and provider in response
// order (the Global Constraints order). Groups whose capability is not
// supported are still listed; unknown families or providers yield none.
func GroupsFor(sourceFamily, provider string) []EdgeGroup {
	var out []EdgeGroup
	for _, g := range registry {
		if g.Source == sourceFamily && slices.Contains(g.providers, provider) {
			out = append(out, g.EdgeGroup)
		}
	}
	return out
}

// DrillDownGroup validates a drill-down against the Global Constraints
// tuple matrix (target list family, group, source family, source provider);
// every failure is the typed 40002 invalid(...).
//
// The matrix is derived from the registry: the group must be drillable,
// target the list's family, belong to the source family, be listed for the
// source provider and have a supported capability there.
func DrillDownGroup(targetFamily, groupID, sourceFamily, sourceProvider string) (EdgeGroup, error) {
	i := slices.IndexFunc(registry, func(g registeredGroup) bool { return g.ID == groupID })
	if i < 0 {
		return EdgeGroup{}, invalid("unknown relation")
	}
	g := registry[i]
	switch {
	case !g.Drillable():
		return EdgeGroup{}, invalid("relation does not support drill-down")
	case g.Target != targetFamily:
		return EdgeGroup{}, invalid("relation does not target this list")
	case g.Source != sourceFamily:
		return EdgeGroup{}, invalid("related_to is not of the relation's source family")
	case !slices.Contains(g.providers, sourceProvider),
		resource.RelCap(sourceProvider, g.Edge) != resource.RelSupported:
		return EdgeGroup{}, invalid("relation is not supported for the source provider")
	}
	return g.EdgeGroup, nil
}

// baseTables name the raw tables a group joins to the family projection
// (publicSources) for its join columns.
var baseTables = map[string]map[string]string{
	"instance": {"aws": "aws_instances", "aliyun": "aliyun_instances", "gcp": "gcp_instances"},
	"vpc":      {"aws": "aws_vpcs", "aliyun": "aliyun_vpcs", "gcp": "gcp_networks"},
	"subnet":   {"aws": "aws_subnets", "aliyun": "aliyun_vswitches", "gcp": "gcp_subnets"},
	"firewall": {"aws": "aws_security_groups", "aliyun": "aliyun_security_groups", "gcp": "gcp_firewalls"},
	"database": {"aws": "aws_databases", "aliyun": "aliyun_databases", "gcp": "gcp_databases"},
}

// targetKeys is the expression over p/t that a stored forward reference
// equals, per target family and provider (Global Constraints "Joins"). The
// GCP subnet path uses the target account's internal project, which is the
// source's: joins never leave the account.
var targetKeys = map[string]map[string]string{
	"vpc":      {"aws": "t.vpc_id", "aliyun": "t.native_ref", "gcp": "t.native_ref"},
	"subnet":   {"aws": "t.subnet_id", "aliyun": "t.subnet_id", "gcp": "'projects/' || p.project_id || '/regions/' || t.region || '/subnetworks/' || t.name"},
	"firewall": {"aws": "t.group_id", "aliyun": "t.firewall_id"},
}

// nicHas matches rows of t with a network interface whose field equals the
// bound value (the existing GIN containment form).
func nicHas(field string) string {
	return "t.network_interfaces @> jsonb_build_array(jsonb_build_object('" + field + "', ?::text))"
}

// ruleTargets selects the union of one declared target list over every
// element of a GCP firewall's inbound and outbound rules (alias x, column
// tag). A missing key or a JSON null list is empty; elements that are not
// objects contribute nothing.
func ruleTargets(key string) string {
	return "SELECT x.tag FROM jsonb_array_elements(t.inbound_rules || t.outbound_rules) e" +
		" CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(e->'" + key + "') = 'array' THEN e->'" + key + "' ELSE '[]'::jsonb END) AS x(tag)"
}

// instanceNetworkTags selects a GCP instance's network tags (alias n,
// column tag); a missing or non-array value is empty.
const instanceNetworkTags = "SELECT n.tag FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.native_details->'network_tags') = 'array' THEN t.native_details->'network_tags' ELSE '[]'::jsonb END) AS n(tag)"

// groupMembers returns the Boolean membership predicate over aliases p
// (target projection) and t (target base table): account, location, join
// key and subgroup of grp for the resolved source. A source without a join
// value matches nothing.
func groupMembers(grp EdgeGroup, src sourceRefs) (string, []any) {
	clauses := []string{"t.cloud_account_id = ?"}
	args := []any{src.account}
	// Regional AWS and Aliyun families also match the region; GCP networks
	// and firewalls are global and the subnet path carries its region.
	if src.provider != "gcp" {
		clauses = append(clauses, "t.region = ?")
		args = append(args, src.region)
	}
	join, joinArgs := memberJoin(grp, src)
	clauses = append(clauses, join)
	return strings.Join(clauses, " AND "), append(args, joinArgs...)
}

// memberJoin is the join-key and subgroup part of groupMembers.
func memberJoin(grp EdgeGroup, src sourceRefs) (string, []any) {
	if grp.Class == ClassSourceOwned {
		refs, _ := src.forwardRefs(grp)
		key := targetKeys[grp.Target][src.provider]
		if key == "" {
			return "FALSE", nil
		}
		return key + " = ANY(?::text[])", []any{models.StringArray(refs)}
	}
	aws, gcp := src.provider == "aws", src.provider == "gcp"
	// bind returns cond with v bound, or FALSE when the source has no join
	// value (an empty key must never match empty target columns).
	bind := func(cond, v string) (string, []any) {
		if v == "" {
			return "FALSE", nil
		}
		return cond, []any{v}
	}
	network := "t.network_ref = ?"
	if aws {
		network = "t.vpc_id = ?"
	}
	switch grp.ID {
	case "R9.rev", "R8.rev":
		return bind(network, src.joinKey)
	case "R5.rev":
		return bind("t.network_ref = ?", src.joinKey)
	case "R1.rev":
		if aws {
			return bind("t.vpc_id = ?", src.joinKey)
		}
		return bind(nicHas("network_ref"), src.joinKey)
	case "R2.rev":
		if aws {
			return bind("t.subnet_id = ?", src.joinKey)
		}
		return bind(nicHas("subnet_ref"), src.joinKey)
	case "R6.rev":
		return bind("t.subnet_refs @> ARRAY[?]::text[]", src.joinKey)
	case "R7.rev":
		return bind("t.firewall_refs @> ARRAY[?]::text[]", src.joinKey)
	case "R3.rev":
		if !gcp {
			return bind("t.firewall_refs @> ARRAY[?]::text[]", src.joinKey)
		}
		// GCP: instances on the firewall's network whose network tags meet
		// its declared target tags (none declared: every instance). Only
		// eligible firewalls (no target service accounts) reach here.
		fwNetwork := ""
		if src.networkRef != nil {
			fwNetwork = *src.networkRef
		}
		cond, args := bind(nicHas("network_ref"), fwNetwork)
		if len(src.targetTags) == 0 || cond == "FALSE" {
			return cond, args
		}
		return cond + " AND EXISTS (" + instanceNetworkTags + " WHERE n.tag = ANY(?::text[]))", append(args, models.StringArray(src.targetTags))
	case "R3.declared", "R3.service_accounts":
		if len(src.nicNetworks) == 0 {
			return "FALSE", nil
		}
		cond := "t.network_ref = ANY(?::text[]) AND "
		args := []any{models.StringArray(src.nicNetworks)}
		hasSA := "EXISTS (" + ruleTargets("target_service_accounts") + ")"
		if grp.ID == "R3.service_accounts" {
			return cond + hasSA, args
		}
		// Declared targets: no target service accounts, and either no
		// target tags or a shared network tag.
		return cond + "NOT " + hasSA + " AND (NOT EXISTS (" + ruleTargets("target_network_tags") + ") OR EXISTS (" +
			ruleTargets("target_network_tags") + " WHERE x.tag = ANY(?::text[])))", append(args, models.StringArray(src.networkTags))
	}
	return "FALSE", nil
}

// groupUnknown returns the unknown-candidate predicate over p/t of the
// evidence family (the group's target family): live, same account (and
// region where noted) rows whose reference column is NULL. ok is false for
// groups without evidence.
func groupUnknown(grp EdgeGroup, src sourceRefs) (string, []any, bool) {
	var column string
	regional := src.provider != "gcp"
	switch {
	case grp.ID == "R5.rev":
		column = "t.network_ref"
	case grp.ID == "R6.rev" && src.provider != "gcp":
		column = "t.subnet_refs"
	case grp.ID == "R3.rev" && src.provider != "gcp":
		column = "t.firewall_refs"
	case grp.ID == "R7.rev" && src.provider == "aws":
		column = "t.firewall_refs"
	default:
		return "", nil, false
	}
	where, args := "t.cloud_account_id = ?", []any{src.account}
	if regional {
		where += " AND t.region = ?"
		args = append(args, src.region)
	}
	return where + " AND " + column + " IS NULL", args, true
}

// targetRelation returns "FROM (<target projection>) p JOIN <base> t ON
// t.id = p.id WHERE <target scope> AND p.deleted_at IS NULL AND (<cond>)"
// for the group's target family on the source provider; ok is false when
// the target predicate is FALSE.
func targetRelation(g scope.Grants, grp EdgeGroup, src sourceRefs, cond string, condArgs []any) (string, []any, bool) {
	fam, ok := scope.FamilyOf(grp.Target)
	if !ok {
		return "", nil, false
	}
	proj, base := publicSources[grp.Target][src.provider], baseTables[grp.Target][src.provider]
	if proj == "" || base == "" {
		return "", nil, false
	}
	// relationColumns (history.go) map every policy column to p.
	pred, args := g.PredicateCols(fam, relationColumns)
	if pred == "FALSE" {
		return "", nil, false
	}
	rel := "FROM (" + proj + ") p JOIN " + base + " t ON t.id = p.id WHERE " + pred + " AND p.deleted_at IS NULL AND (" + cond + ")"
	return rel, append(append([]any{}, args...), condArgs...), true
}

// groupMemberIDs returns "SELECT p.id FROM (<target projection for
// src.provider>) p JOIN <base> t ON t.id = p.id WHERE <target scope> AND
// p.deleted_at IS NULL AND <groupMembers>" and its args; ok is false when
// the target predicate is FALSE. Task 7 binds it as assets.id IN (…).
func groupMemberIDs(g scope.Grants, grp EdgeGroup, src sourceRefs) (string, []any, bool) {
	members, args := groupMembers(grp, src)
	rel, relArgs, ok := targetRelation(g, grp, src, members, args)
	if !ok {
		return "", nil, false
	}
	return "SELECT p.id " + rel, relArgs, true
}

// groupEligible is the one post-resolution check shared by Related and
// drill-downs: false for R3.rev on a service-account-targeting GCP
// firewall (resolution 7), whose instance membership cannot be evaluated
// because instance service accounts are not collected.
func groupEligible(grp EdgeGroup, src sourceRefs) bool {
	return !(grp.ID == "R3.rev" && src.provider == "gcp" && len(src.targetServiceAccounts) > 0)
}
