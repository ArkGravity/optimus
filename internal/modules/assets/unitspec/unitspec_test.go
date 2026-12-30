package unitspec

import (
	"errors"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	allProviders     = []string{"aws", "aliyun", "gcp"}
	allResourceTypes = []string{"instance", "network", "database", "security_group", "subnet", "firewall", "planning"}
	allLocationTypes = []string{"region", "zone", "global"}
)

// expectedMatrix restates the spec matrix independently of the implementation.
var expectedMatrix = map[[3]string]bool{
	{"aws", "instance", "region"}:          true,
	{"aws", "network", "region"}:           true,
	{"aws", "database", "region"}:          true,
	{"aws", "security_group", "region"}:    true,
	{"aliyun", "instance", "region"}:       true,
	{"aliyun", "network", "region"}:        true,
	{"aliyun", "database", "region"}:       true,
	{"aliyun", "security_group", "region"}: true,
	{"gcp", "network", "global"}:           true,
	{"gcp", "firewall", "global"}:          true,
	{"gcp", "subnet", "region"}:            true,
	{"gcp", "database", "region"}:          true,
	{"gcp", "instance", "zone"}:            true,
}

func sampleUnit(provider, resourceType, locationType string) Unit {
	u := Unit{Provider: provider, ResourceType: resourceType, LocationType: locationType}
	switch locationType {
	case "region":
		u.Location, u.Region = "us-central1", "us-central1"
	case "zone":
		u.Location, u.Region, u.Zone = "us-central1-a", "us-central1", "us-central1-a"
	case "global":
		u.Location = "global"
	}
	return u
}

func validUnits() []Unit {
	var out []Unit
	for _, p := range allProviders {
		for _, rt := range allResourceTypes {
			for _, lt := range allLocationTypes {
				if expectedMatrix[[3]string{p, rt, lt}] {
					out = append(out, sampleUnit(p, rt, lt))
				}
			}
		}
	}
	return out
}

func TestValidateMatrix(t *testing.T) {
	for _, p := range allProviders {
		for _, rt := range allResourceTypes {
			for _, lt := range allLocationTypes {
				u := sampleUnit(p, rt, lt)
				err := Validate(u)
				if expectedMatrix[[3]string{p, rt, lt}] {
					require.NoError(t, err, "%+v", u)
				} else {
					require.ErrorIs(t, err, ErrInvalid, "%+v", u)
				}
			}
		}
	}
	for _, rt := range []string{"subnet", "firewall"} {
		for _, p := range []string{"aws", "aliyun"} {
			require.ErrorIs(t, Validate(sampleUnit(p, rt, "region")), ErrInvalid)
		}
	}
	require.ErrorIs(t, Validate(sampleUnit("gcp", "instance", "region")), ErrInvalid)
	require.ErrorIs(t, Validate(sampleUnit("gcp", "network", "region")), ErrInvalid)
	require.ErrorIs(t, Validate(sampleUnit("other", "instance", "region")), ErrInvalid)

	zone := func(z, region string) Unit {
		return Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: z, Region: region, Zone: z}
	}
	require.NoError(t, Validate(zone("us-central1-a", "us-central1")))
	for _, z := range []string{"us-central1-a-b", "us-central1-", "europe-west1-b", "us-central1"} {
		require.ErrorIs(t, Validate(zone(z, "us-central1")), ErrInvalid, z)
	}
	mismatched := zone("us-central1-a", "us-central1")
	mismatched.Location = "us-central1-b"
	require.ErrorIs(t, Validate(mismatched), ErrInvalid)

	for _, bad := range []Unit{
		{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-west-2"},
		{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "", Region: ""},
		{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-east-1", Zone: "us-east-1a"},
		{Provider: "gcp", ResourceType: "network", LocationType: "global", Location: "global", Region: "us-central1"},
		{Provider: "gcp", ResourceType: "network", LocationType: "global", Location: "other"},
	} {
		require.ErrorIs(t, Validate(bad), ErrInvalid, "%+v", bad)
	}
}

func TestElementRoundTrip(t *testing.T) {
	for _, u := range validUnits() {
		parsed, err := ParseElement(Element(u))
		require.NoError(t, err, Element(u))
		want := u
		want.Provider = ""
		require.Equal(t, want, parsed)
		if u.LocationType == "zone" {
			require.Equal(t, parsed.Location, parsed.Zone)
		} else {
			require.Empty(t, parsed.Zone)
		}
		require.Equal(t, u.ResourceType+"/"+u.LocationType+"/"+u.Location, Identity(u))
	}
	require.Equal(t, "network/global/global/", Element(sampleUnit("gcp", "network", "global")))
	require.Equal(t, "instance/zone/us-central1-a/us-central1", Element(sampleUnit("gcp", "instance", "zone")))

	slash := []Unit{
		{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us/east", Region: "us/east"},
		{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: "us/c1-a", Region: "us/c1", Zone: "us/c1-a"},
		{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "", Region: ""},
	}
	for _, u := range slash {
		require.ErrorIs(t, Validate(u), ErrInvalid, "%+v", u)
		_, err := ParseElement(Element(u))
		require.True(t, errors.Is(err, ErrInvalid), Element(u))
	}
	for _, raw := range []string{"", "instance/region/us-east-1", "instance/region/us-east-1/us-east-1/x", "instance/region/us-east-1/", "instance/zone/us-central1-a/", "network/global/global/us-central1", "bucket/region/us-east-1/us-east-1", "instance/region/us-east-1/us-west-2"} {
		_, err := ParseElement(raw)
		require.ErrorIs(t, err, ErrInvalid, raw)
	}

	elements := SortedElements(validUnits())
	require.Len(t, elements, len(validUnits()))
	require.True(t, sort.StringsAreSorted(elements))
	require.Contains(t, elements, "network/global/global/")
}

func TestDescriptorsExact(t *testing.T) {
	cases := []struct {
		provider, resourceType string
		want                   []Descriptor
	}{
		{"aws", "instance", []Descriptor{{"aws_instances", "instance", "instance_id", false}}},
		{"aws", "network", []Descriptor{{"aws_vpcs", "vpc", "vpc_id", false}, {"aws_subnets", "subnet", "subnet_id", false}}},
		{"aws", "database", []Descriptor{{"aws_databases", "database", "db_instance_id", false}}},
		{"aws", "security_group", []Descriptor{{"aws_security_groups", "firewall", "group_id", false}}},
		{"aliyun", "instance", []Descriptor{{"aliyun_instances", "instance", "instance_id", false}}},
		{"aliyun", "network", []Descriptor{{"aliyun_vpcs", "vpc", "network_id", false}, {"aliyun_vswitches", "subnet", "subnet_id", false}}},
		{"aliyun", "database", []Descriptor{{"aliyun_databases", "database", "database_id", false}}},
		{"aliyun", "security_group", []Descriptor{{"aliyun_security_groups", "firewall", "firewall_id", false}}},
		{"gcp", "network", []Descriptor{{"gcp_networks", "vpc", "network_id", true}}},
		{"gcp", "firewall", []Descriptor{{"gcp_firewalls", "firewall", "firewall_id", true}}},
		{"gcp", "subnet", []Descriptor{{"gcp_subnets", "subnet", "subnet_id", false}}},
		{"gcp", "database", []Descriptor{{"gcp_databases", "database", "database_id", false}}},
		{"gcp", "instance", []Descriptor{{"gcp_instances", "instance", "instance_id", false}}},
	}
	require.Len(t, cases, len(expectedMatrix))
	var union []string
	for _, c := range cases {
		require.Equal(t, c.want, Descriptors(c.provider, c.resourceType), "%s/%s", c.provider, c.resourceType)
		for _, d := range c.want {
			union = append(union, d.Table)
		}
	}
	require.Nil(t, Descriptors("aws", "subnet"))
	require.Nil(t, Descriptors("gcp", "security_group"))
	require.Nil(t, Descriptors("aws", "planning"))
	slices.Sort(union)
	tables := slices.Clone(Tables())
	slices.Sort(tables)
	require.Equal(t, union, tables)
	require.Len(t, tables, 15)

	region := sampleUnit("aws", "instance", "region")
	sql, args, err := LocationPredicate(Descriptors("aws", "instance")[0], 7, region)
	require.NoError(t, err)
	require.Equal(t, "cloud_account_id = ? AND region = ?", sql)
	require.Equal(t, []any{uint64(7), "us-central1"}, args)

	zone := sampleUnit("gcp", "instance", "zone")
	sql, args, err = LocationPredicate(Descriptors("gcp", "instance")[0], 8, zone)
	require.NoError(t, err)
	require.Equal(t, "cloud_account_id = ? AND zone = ?", sql)
	require.Equal(t, []any{uint64(8), "us-central1-a"}, args)

	global := sampleUnit("gcp", "network", "global")
	sql, args, err = LocationPredicate(Descriptors("gcp", "network")[0], 9, global)
	require.NoError(t, err)
	require.Equal(t, "cloud_account_id = ?", sql)
	require.Equal(t, []any{uint64(9)}, args)

	// Descriptor and unit must agree (T2 minor 2).
	for name, c := range map[string]struct {
		d Descriptor
		u Unit
	}{
		"regional table, global unit": {Descriptors("aws", "instance")[0], global},
		"global table, regional unit": {Descriptors("gcp", "network")[0], region},
		"zone unit without zone":      {Descriptors("gcp", "instance")[0], Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: "x", Region: "us-central1"}},
		"region unit without region":  {Descriptors("aws", "instance")[0], Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "x"}},
	} {
		_, _, err := LocationPredicate(c.d, 1, c.u)
		require.ErrorIs(t, err, ErrInvalid, name)
	}
}

// ParseElement accepts only resource/location pairs of some provider matrix
// (T2 minor 1).
func TestParseElementRejectsPairsOutsideEveryMatrix(t *testing.T) {
	for _, e := range []string{"network/zone/us-central1-a/us-central1", "instance/global/global/", "security_group/global/global/", "firewall/region/us-east-1/us-east-1"} {
		_, err := ParseElement(e)
		require.ErrorIs(t, err, ErrInvalid, e)
	}
	for _, e := range []string{"network/global/global/", "network/region/us-east-1/us-east-1", "instance/zone/us-central1-a/us-central1", "subnet/region/us-central1/us-central1"} {
		_, err := ParseElement(e)
		require.NoError(t, err, e)
	}
}

func TestDescriptorByTable(t *testing.T) {
	provider, d, ok := DescriptorByTable("aws_subnets")
	require.True(t, ok)
	require.Equal(t, "aws", provider)
	require.Equal(t, Descriptor{Table: "aws_subnets", Family: "subnet", NativeIDColumn: "subnet_id"}, d)

	provider, d, ok = DescriptorByTable("gcp_networks")
	require.True(t, ok)
	require.Equal(t, "gcp", provider)
	require.Equal(t, Descriptor{Table: "gcp_networks", Family: "vpc", NativeIDColumn: "network_id", Global: true}, d)

	_, _, ok = DescriptorByTable("nope")
	require.False(t, ok)
	for _, table := range Tables() {
		_, d, ok := DescriptorByTable(table)
		require.True(t, ok, table)
		require.Equal(t, table, d.Table)
	}
}

// UnitFor inverts every descriptor. Regional rows also carry a non-empty
// zone, which a regional unit must drop to stay canonical.
func TestUnitForInvertsEveryDescriptor(t *testing.T) {
	const region, zone = "r1-x", "r1-x-a"
	checked := 0
	for _, p := range allProviders {
		for _, rt := range allResourceTypes {
			for _, d := range Descriptors(p, rt) {
				table, ok := TableOf(p, d.Family)
				require.True(t, ok, "%s/%s", p, d.Family)
				require.Equal(t, d.Table, table)

				u, err := UnitFor(p, d.Table, region, zone)
				require.NoError(t, err, d.Table)
				require.Equal(t, p, u.Provider)
				require.Equal(t, rt, u.ResourceType, d.Table)
				require.NoError(t, Validate(u), d.Table)
				_, _, err = LocationPredicate(d, 1, u)
				require.NoError(t, err, d.Table)
				switch u.LocationType {
				case "global":
					require.Equal(t, Unit{Provider: p, ResourceType: rt, LocationType: "global", Location: "global"}, u, d.Table)
				case "region":
					require.Equal(t, Unit{Provider: p, ResourceType: rt, LocationType: "region", Location: region, Region: region}, u, d.Table)
				case "zone":
					require.Equal(t, Unit{Provider: p, ResourceType: rt, LocationType: "zone", Location: zone, Region: region, Zone: zone}, u, d.Table)
				default:
					t.Fatalf("unexpected location type %q", u.LocationType)
				}
				checked++
			}
		}
	}
	require.Equal(t, len(Tables()), checked)
}

func TestUnitForRejects(t *testing.T) {
	for name, c := range map[string][4]string{
		"unknown table":           {"aws", "aws_route_tables", "r1-x", ""},
		"table of other provider": {"gcp", "aws_instances", "r1-x", ""},
		"zone table without zone": {"gcp", "gcp_instances", "r1-x", ""},
		"regional without region": {"aws", "aws_instances", "", ""},
	} {
		_, err := UnitFor(c[0], c[1], c[2], c[3])
		require.ErrorIs(t, err, ErrInvalid, name)
	}
}

func TestTableOfUnknown(t *testing.T) {
	_, ok := TableOf("aws", "route_table")
	require.False(t, ok)
	_, ok = TableOf("azure", "instance")
	require.False(t, ok)
}
