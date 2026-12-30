package changes

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

func TestProjectionVersion(t *testing.T) {
	require.Equal(t, int16(1), ProjectionVersion)
}

func TestProjectInstance(t *testing.T) {
	aws := Project("instance", Raw{Status: "running", HostAddrs: []string{"10.0.0.5", "54.1.2.3"}})
	require.Equal(t, Projection{"status": "running", "addresses": []string{"10.0.0.5", "54.1.2.3"}}, aws)

	gcp := Project("instance", Raw{Status: "RUNNING", NICs: []byte(`[
		{"private_ipv4":["10.0.0.9"],"public_ipv4":["34.1.1.1"],"private_ipv6":[],"public_ipv6":["2001:db8::9"]},
		{"private_ipv4":["10.1.0.2"],"private_ipv6":["fd00::2"],"public_ipv4":[],"public_ipv6":[]}
	]`)})
	require.Equal(t, Projection{
		"status":    "RUNNING",
		"addresses": []string{"10.0.0.9", "10.1.0.2", "2001:db8::9", "34.1.1.1", "fd00::2"},
	}, gcp)
}

func TestProjectInstanceNoAddressesIsEmptyList(t *testing.T) {
	p := Project("instance", Raw{Status: "stopped"})
	require.Equal(t, []string{}, p["addresses"])
}

func TestProjectDatabase(t *testing.T) {
	p := Project("database", Raw{Status: "available", EngineVersion: "8.0.35", NICs: []byte(`[{"private_ipv4":["10.0.0.1"]}]`)})
	require.Equal(t, Projection{"publicly_accessible": nil, "engine_version": "8.0.35"}, p)
	v, ok := p["publicly_accessible"]
	require.True(t, ok)
	require.Nil(t, v)

	known := Project("database", Raw{PubliclyAccessible: boolPtr(true), EngineVersion: "15.4"})
	require.Equal(t, Projection{"publicly_accessible": true, "engine_version": "15.4"}, known)
}

func TestProjectLifecycleFamiliesNil(t *testing.T) {
	for _, family := range []string{"vpc", "subnet", "firewall"} {
		require.Nil(t, Project(family, Raw{Status: "available", EngineVersion: "x"}), family)
	}
}

// Review Focus 1: address order across NICs and duplicates never count as a change.
func TestDiffAddressesOrderAndDuplicateInsensitive(t *testing.T) {
	before := Project("instance", Raw{Status: "running", NICs: []byte(`[
		{"private_ipv4":["10.0.0.1"],"public_ipv4":["54.0.0.1"]},
		{"private_ipv4":["10.0.0.2"]}
	]`)})
	after := Project("instance", Raw{Status: "running", NICs: []byte(`[
		{"private_ipv4":["10.0.0.2","10.0.0.2"]},
		{"public_ipv4":["54.0.0.1"],"private_ipv4":["10.0.0.1"]}
	]`)})
	require.Empty(t, Diff(before, after))
}

// Review Focus 2: malformed network_interfaces documents project to no addresses.
func TestProjectMalformedNetworkInterfacesStable(t *testing.T) {
	for _, nics := range []string{`null`, `{}`, `[{"private_ipv4":"x"}]`, `[1]`, `[{"private_ipv4":{}}]`, ``, `not json`} {
		require.NotPanics(t, func() {
			p := Project("instance", Raw{Status: "running", NICs: []byte(nics)})
			require.Equal(t, []string{}, p["addresses"], nics)
		})
	}
}

// I7: a malformed element, field or NIC is skipped alone; valid siblings stay.
func TestProjectMixedMalformedKeepsValidSiblings(t *testing.T) {
	cases := []struct {
		name string
		nics string
		want []string
	}{
		{"object element beside a valid address", `[{"private_ipv4":["10.0.0.5",{}]}]`, []string{"10.0.0.5"}},
		{"number element, null field, array element in another NIC", `[{"private_ipv4":[1,"10.0.0.6"],"public_ipv4":null},{"public_ipv4":["54.1.2.3",[]]}]`, []string{"10.0.0.6", "54.1.2.3"}},
		{"number NIC beside a valid NIC", `[7,{"private_ipv6":["2001:db8::1",true]}]`, []string{"2001:db8::1"}},
		{"string field instead of array", `[{"private_ipv4":"10.0.0.9"}]`, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Project("instance", Raw{Status: "running", NICs: []byte(tc.nics)})
			require.Equal(t, tc.want, p["addresses"])
		})
	}
}

// I7: two separately projected documents, one with malformed noise added.
func TestDiffCleanVersusMalformedProjection(t *testing.T) {
	clean := Project("instance", Raw{Status: "running", NICs: []byte(`[
		{"private_ipv4":["10.0.0.5"],"public_ipv4":["54.1.2.3"],"private_ipv6":["fd00::5"],"public_ipv6":["2001:db8::5"]}
	]`)})
	dirty := Project("instance", Raw{Status: "running", NICs: []byte(`[
		{"private_ipv4":["10.0.0.5",{}],"public_ipv4":[1,"54.1.2.3"],"private_ipv6":[null,"fd00::5",[]],"public_ipv6":["2001:db8::5",true,"host.example"]},
		"nic",
		{"private_ipv4":{"x":1}}
	]`)})
	require.Equal(t, clean["addresses"], dirty["addresses"])
	require.Equal(t, []string{"10.0.0.5", "2001:db8::5", "54.1.2.3", "fd00::5"}, dirty["addresses"])
	require.Empty(t, Diff(clean, dirty))
}

func TestDiffUnknownToKnown(t *testing.T) {
	require.Equal(t, []string{"publicly_accessible"},
		Diff(Projection{"publicly_accessible": nil}, Projection{"publicly_accessible": false}))
	require.Equal(t, []string{"publicly_accessible"},
		Diff(Projection{"publicly_accessible": true}, Projection{"publicly_accessible": nil}))
}

// A missing key never equals an explicit null: both directions count as changed.
func TestDiffMissingKeyVersusNull(t *testing.T) {
	require.Equal(t, []string{"publicly_accessible"}, Diff(Projection{}, Projection{"publicly_accessible": nil}))
	require.Equal(t, []string{"publicly_accessible"}, Diff(Projection{"publicly_accessible": nil}, Projection{}))
}

func TestDiffStatusAndEngine(t *testing.T) {
	db := Diff(
		Project("database", Raw{Status: "available", EngineVersion: "8.0.35", PubliclyAccessible: boolPtr(false)}),
		Project("database", Raw{Status: "backing-up", EngineVersion: "8.0.36", PubliclyAccessible: boolPtr(false)}),
	)
	require.Equal(t, []string{"engine_version"}, db)

	inst := Diff(
		Project("instance", Raw{Status: "running", HostAddrs: []string{"10.0.0.1"}}),
		Project("instance", Raw{Status: "stopped", HostAddrs: []string{"10.0.0.1"}}),
	)
	require.Equal(t, []string{"status"}, inst)

	both := Diff(
		Project("instance", Raw{Status: "running", HostAddrs: []string{"10.0.0.1"}}),
		Project("instance", Raw{Status: "stopped", HostAddrs: []string{"10.0.0.2"}}),
	)
	require.Equal(t, []string{"addresses", "status"}, both)
}

func TestDiffNilProjectionsEmpty(t *testing.T) {
	require.Empty(t, Diff(nil, nil))
	require.Empty(t, Diff(Project("vpc", Raw{}), Project("vpc", Raw{})))
}

// Fields lists exactly the keys Project emits, sorted; lifecycle-only
// families have none.
func TestFieldsMatchProjection(t *testing.T) {
	want := map[string][]string{
		"instance": {"addresses", "status"},
		"database": {"engine_version", "publicly_accessible"},
		"vpc":      nil,
		"subnet":   nil,
		"firewall": nil,
	}
	for family, fields := range want {
		require.Equal(t, fields, Fields(family), family)
		var keys []string
		for k := range Project(family, Raw{}) {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		require.Equal(t, keys, Fields(family), family)
	}
}
