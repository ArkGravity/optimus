package resource

import (
	"slices"
	"time"
)

// TagCapability states whether a provider collects normalized key-value tags
// for a public resource family.
type TagCapability string

const (
	// TagSupported: the collector reads tags for this pair.
	TagSupported TagCapability = "supported"
	// TagNotCollected: the provider has tags but the collector does not read
	// them. No pair uses it today; kept for the tag_status contract.
	TagNotCollected TagCapability = "not_collected"
	// TagNotApplicable: the provider exposes no normalized key-value tags.
	TagNotApplicable TagCapability = "not_applicable"
)

// TagStatus is the per-row tag status: "observed", "unknown" or a capability
// other than supported.
type TagStatus string

const (
	TagObserved TagStatus = "observed"
	TagUnknown  TagStatus = "unknown"
)

type tagPair struct{ provider, family string }

// tagCapabilities is the static capability table for every provider and public
// family. Pairs absent from the table are not applicable.
var tagCapabilities = map[tagPair]TagCapability{
	{"aws", "instance"}: TagSupported,
	{"aws", "vpc"}:      TagSupported,
	{"aws", "subnet"}:   TagSupported,
	{"aws", "firewall"}: TagSupported,
	{"aws", "database"}: TagSupported,

	{"aliyun", "instance"}: TagSupported,
	{"aliyun", "vpc"}:      TagSupported,
	{"aliyun", "subnet"}:   TagSupported,
	{"aliyun", "firewall"}: TagSupported,
	{"aliyun", "database"}: TagSupported,

	// Compute v1 exposes no labels on networks, subnetworks or firewalls.
	{"gcp", "instance"}: TagSupported,
	{"gcp", "vpc"}:      TagNotApplicable,
	{"gcp", "subnet"}:   TagNotApplicable,
	{"gcp", "firewall"}: TagNotApplicable,
	{"gcp", "database"}: TagSupported,
}

// evidenceRequired lists the supported pairs whose rows match tag grants only
// once tags_observed_at is set: pairs whose collection started after rows
// already existed, so a stored empty map may mean "never read".
var evidenceRequired = map[tagPair]bool{
	{"aliyun", "database"}: true,
}

// Capability returns the tag capability of a provider and public family.
// Unknown pairs are not applicable.
func Capability(provider, publicFamily string) TagCapability {
	if c, ok := tagCapabilities[tagPair{provider, publicFamily}]; ok {
		return c
	}
	return TagNotApplicable
}

// RequiresEvidence reports whether tag grants on the pair must also require
// tags_observed_at.
func RequiresEvidence(provider, publicFamily string) bool {
	return evidenceRequired[tagPair{provider, publicFamily}] && Capability(provider, publicFamily) == TagSupported
}

// RowTagStatus derives a row's tag status: the capability when it is not
// supported, else observed when tags_observed_at is set, otherwise unknown.
func RowTagStatus(provider, publicFamily string, observedAt *time.Time) TagStatus {
	if c := Capability(provider, publicFamily); c != TagSupported {
		return TagStatus(c)
	}
	if observedAt != nil {
		return TagObserved
	}
	return TagUnknown
}

// TagProviders lists the providers in the capability table in byte order.
func TagProviders() []string {
	var out []string
	for p := range tagCapabilities {
		if !slices.Contains(out, p.provider) {
			out = append(out, p.provider)
		}
	}
	slices.Sort(out)
	return out
}
