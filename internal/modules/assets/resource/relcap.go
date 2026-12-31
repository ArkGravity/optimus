package resource

// RelCapability states whether a provider collects the references behind a
// relationship edge. It is static: per-row evidence never changes it.
type RelCapability string

const (
	// RelSupported: the edge is collected or computed for the provider.
	RelSupported RelCapability = "supported"
	// RelNotCollected: the provider has the relationship but the collector
	// does not read it.
	RelNotCollected RelCapability = "not_collected"
	// RelNotApplicable: the provider has no such relationship.
	RelNotApplicable RelCapability = "not_applicable"
)

type relPair struct{ provider, edge string }

// relCapabilities is the PR 3 capability table keyed by provider and edge key
// ("<source family>.<target family>" of the forward edge). A reverse group
// shares the capability of its forward edge. Pairs absent from the table are
// not applicable.
var relCapabilities = map[relPair]RelCapability{
	{"aws", "instance.vpc"}:      RelSupported,
	{"aws", "instance.subnet"}:   RelSupported,
	{"aws", "instance.firewall"}: RelSupported,
	{"aws", "database.vpc"}:      RelSupported,
	{"aws", "database.subnet"}:   RelSupported,
	{"aws", "database.firewall"}: RelSupported,
	{"aws", "firewall.vpc"}:      RelSupported,
	{"aws", "subnet.vpc"}:        RelSupported,

	{"aliyun", "instance.vpc"}:      RelSupported,
	{"aliyun", "instance.subnet"}:   RelSupported,
	{"aliyun", "instance.firewall"}: RelSupported,
	{"aliyun", "database.vpc"}:      RelSupported,
	{"aliyun", "database.subnet"}:   RelSupported,
	{"aliyun", "database.firewall"}: RelNotCollected,
	{"aliyun", "firewall.vpc"}:      RelSupported,
	{"aliyun", "subnet.vpc"}:        RelSupported,

	// GCP instance.firewall is computed from firewall targets, not stored.
	// Cloud SQL has no subnet and no firewall attachment.
	{"gcp", "instance.vpc"}:      RelSupported,
	{"gcp", "instance.subnet"}:   RelSupported,
	{"gcp", "instance.firewall"}: RelSupported,
	{"gcp", "database.vpc"}:      RelSupported,
	{"gcp", "database.subnet"}:   RelNotApplicable,
	{"gcp", "database.firewall"}: RelNotApplicable,
	{"gcp", "firewall.vpc"}:      RelSupported,
	{"gcp", "subnet.vpc"}:        RelSupported,
}

// RelCap returns the capability of a provider and edge key ("instance.vpc",
// "instance.subnet", "instance.firewall", "database.vpc", "database.subnet",
// "database.firewall", "firewall.vpc", "subnet.vpc"); unknown pairs are not
// applicable.
func RelCap(provider, edge string) RelCapability {
	if c, ok := relCapabilities[relPair{provider, edge}]; ok {
		return c
	}
	return RelNotApplicable
}
