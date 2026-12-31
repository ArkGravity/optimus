package resource

import "testing"

// TestRelCapTable pins every cell of the PR 3 capability table.
func TestRelCapTable(t *testing.T) {
	want := map[string][3]RelCapability{ // aws, aliyun, gcp
		"instance.vpc":      {RelSupported, RelSupported, RelSupported},
		"instance.subnet":   {RelSupported, RelSupported, RelSupported},
		"instance.firewall": {RelSupported, RelSupported, RelSupported},
		"database.vpc":      {RelSupported, RelSupported, RelSupported},
		"database.subnet":   {RelSupported, RelSupported, RelNotApplicable},
		"database.firewall": {RelSupported, RelNotCollected, RelNotApplicable},
		"firewall.vpc":      {RelSupported, RelSupported, RelSupported},
		"subnet.vpc":        {RelSupported, RelSupported, RelSupported},
	}
	for edge, caps := range want {
		for i, provider := range []string{"aws", "aliyun", "gcp"} {
			if got := RelCap(provider, edge); got != caps[i] {
				t.Errorf("RelCap(%q, %q) = %q, want %q", provider, edge, got, caps[i])
			}
		}
	}
	for _, c := range []struct{ provider, edge string }{
		{"gcp", "instance.eip"}, {"azure", "instance.vpc"}, {"aws", ""}, {"", "instance.vpc"},
	} {
		if got := RelCap(c.provider, c.edge); got != RelNotApplicable {
			t.Errorf("RelCap(%q, %q) = %q, want not_applicable", c.provider, c.edge, got)
		}
	}
}
