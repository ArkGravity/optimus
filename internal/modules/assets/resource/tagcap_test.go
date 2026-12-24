package resource

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCapabilityMatrix(t *testing.T) {
	want := map[string]map[string]TagCapability{
		"aws": {
			"instance": TagSupported, "vpc": TagSupported, "subnet": TagSupported,
			"firewall": TagSupported, "database": TagSupported,
		},
		"aliyun": {
			"instance": TagSupported, "vpc": TagSupported, "subnet": TagSupported,
			"firewall": TagSupported, "database": TagSupported,
		},
		"gcp": {
			"instance": TagSupported, "vpc": TagNotApplicable, "subnet": TagNotApplicable,
			"firewall": TagNotApplicable, "database": TagSupported,
		},
	}
	cells := 0
	for provider, families := range want {
		for family, capability := range families {
			cells++
			require.Equal(t, capability, Capability(provider, family), provider+"/"+family)
			require.Equal(t, provider == "aliyun" && family == "database", RequiresEvidence(provider, family), provider+"/"+family)
		}
	}
	require.Equal(t, 15, cells)
	require.Equal(t, TagNotApplicable, Capability("azure", "instance"))
	require.Equal(t, TagNotApplicable, Capability("aws", "bucket"))
	require.False(t, RequiresEvidence("azure", "database"))
}

func TestRowTagStatus(t *testing.T) {
	seen := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	require.Equal(t, TagStatus("not_applicable"), RowTagStatus("gcp", "vpc", nil))
	require.Equal(t, TagStatus("not_applicable"), RowTagStatus("gcp", "firewall", &seen))
	require.Equal(t, TagStatus("unknown"), RowTagStatus("aws", "instance", nil))
	require.Equal(t, TagStatus("observed"), RowTagStatus("aws", "instance", &seen))
	require.Equal(t, TagStatus("unknown"), RowTagStatus("aliyun", "database", nil))
	require.Equal(t, TagStatus("observed"), RowTagStatus("aliyun", "database", &seen))
}

func TestTagProviders(t *testing.T) {
	require.Equal(t, []string{"aliyun", "aws", "gcp"}, TagProviders())
}
