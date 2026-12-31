package query

import (
	"slices"

	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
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
