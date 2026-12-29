//go:build dbtest

package query

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// parityFixture is one stored row and the canonical address set both the
// search SQL and the Go normaliser must derive from it.
type parityFixture struct {
	name     string
	doc      string  // Aliyun/GCP network_interfaces or endpoints JSON
	private  *string // AWS instance private_ip inet text
	public   *string // AWS instance public_ip inet text
	endpoint string  // AWS database endpoint
	want     []string
}

func inetText(s string) *string { return &s }

var instanceDocFixtures = []parityFixture{
	{name: "malformed-element", doc: `[{"private_ipv4":["10.0.0.5",{}]},"nic",7]`, want: []string{"10.0.0.5"}},
	{name: "mixed-siblings", doc: `[{"private_ipv4":["10.0.0.5",{}],"public_ipv4":["54.1.2.3",[]]},{"private_ipv6":[true,"fd00::5"]}]`, want: []string{"10.0.0.5", "54.1.2.3", "fd00::5"}},
	{name: "ipv4-mapped", doc: `[{"private_ipv6":["::ffff:192.0.2.1"]}]`, want: []string{"192.0.2.1"}},
	{name: "duplicate", doc: `[{"private_ipv4":["10.0.0.7","10.0.0.7"],"public_ipv4":["10.0.0.7"]},{"private_ipv4":["10.0.0.7"]}]`, want: []string{"10.0.0.7"}},
	{name: "hostname", doc: `[{"public_ipv4":["host.example.com","10.0.0.8"]}]`, want: []string{"10.0.0.8"}},
	{name: "multi-nic", doc: `[{"private_ipv4":["10.0.1.2"]},{"private_ipv4":["10.0.0.2"],"public_ipv4":["34.1.1.1"]}]`, want: []string{"10.0.0.2", "10.0.1.2", "34.1.1.1"}},
	{name: "ipv6", doc: `[{"public_ipv6":["2001:DB8::1"],"private_ipv6":["fd00::1/64"]}]`, want: []string{"2001:db8::1", "fd00::1"}},
	{name: "masked-inet", doc: `[{"private_ipv4":["10.0.0.9/24"]}]`, want: []string{"10.0.0.9"}},
	{name: "string-field", doc: `[{"private_ipv4":"10.0.0.9"}]`, want: []string{}},
	{name: "numbers", doc: `[{"private_ipv4":[1,10,"10.0.0.3"]}]`, want: []string{"10.0.0.3"}},
	{name: "inet-edges", doc: `[{"private_ipv4":["010.0.0.1","10.0.0.1/024"," 10.0.0.4"],"private_ipv6":["::1.2.3.4","::ffff:0:0/64","fe80::1%eth0","::ffff:1.2.3.4%eth0","::ffff:1.2.3.4/96"]}]`, want: []string{"1.2.3.4", "10.0.0.1", "::1.2.3.4", "::ffff:0.0.0.0"}},
}

var awsInstanceFixtures = []parityFixture{
	{name: "aws-ipv4-mapped", private: inetText("::ffff:192.0.2.1"), want: []string{"192.0.2.1"}},
	{name: "aws-duplicate", private: inetText("10.0.0.7"), public: inetText("10.0.0.7"), want: []string{"10.0.0.7"}},
	{name: "aws-masked-inet", private: inetText("10.0.0.9/24"), public: inetText("2001:db8::9/64"), want: []string{"10.0.0.9", "2001:db8::9"}},
	{name: "aws-ipv6", private: inetText("10.0.0.1"), public: inetText("2001:DB8::1"), want: []string{"10.0.0.1", "2001:db8::1"}},
	{name: "aws-ipv4-compatible", private: inetText("::1.2.3.4"), want: []string{"::1.2.3.4"}},
	{name: "aws-none", want: []string{}},
}

var databaseDocFixtures = []parityFixture{
	{name: "malformed-element", doc: `[1,{"address":{}},{"address":"10.1.0.7"},null,"10.1.0.8"]`, want: []string{"10.1.0.7"}},
	{name: "ipv4-mapped", doc: `[{"address":"::ffff:10.1.0.6","port":5432}]`, want: []string{"10.1.0.6"}},
	{name: "duplicate", doc: `[{"address":"10.1.0.5","type":"private"},{"address":"10.1.0.5","type":"public"}]`, want: []string{"10.1.0.5"}},
	{name: "hostname", doc: `[{"address":"db.internal"},{"address":"34.2.2.2"}]`, want: []string{"34.2.2.2"}},
	{name: "multi-endpoint", doc: `[{"address":"34.2.2.3"},{"address":"10.1.0.9"}]`, want: []string{"10.1.0.9", "34.2.2.3"}},
	{name: "ipv6", doc: `[{"address":"2001:DB8::4"}]`, want: []string{"2001:db8::4"}},
	{name: "masked-inet", doc: `[{"address":"10.1.0.5/24"}]`, want: []string{"10.1.0.5"}},
	{name: "non-string-address", doc: `[{"address":10},{"address":true},{"address":["10.1.0.2"]},{"port":1}]`, want: []string{}},
	{name: "inet-edges", doc: `[{"address":"010.1.0.1"},{"address":"::1.2.3.4"},{"address":"fe80::1%eth0"},{"address":"::ffff:10.1.0.3%eth0"}]`, want: []string{"10.1.0.1", "::1.2.3.4"}},
}

var awsDatabaseFixtures = []parityFixture{
	{name: "aws-ipv4", endpoint: "10.1.0.4", want: []string{"10.1.0.4"}},
	{name: "aws-hostname", endpoint: "db.example.com", want: []string{}},
	{name: "aws-ipv4-mapped", endpoint: "::ffff:10.1.0.6", want: []string{"10.1.0.6"}},
	{name: "aws-masked-inet", endpoint: "10.1.0.5/24", want: []string{"10.1.0.5"}},
	{name: "aws-ipv6", endpoint: "2001:DB8::4", want: []string{"2001:db8::4"}},
	{name: "aws-empty", endpoint: "", want: []string{}},
	{name: "aws-leading-zero", endpoint: "010.1.0.7", want: []string{"10.1.0.7"}},
}

// sqlAddressSets returns name -> canonical set of the search SQL address
// expression over one provider's family projection, as a sorted text slice.
func sqlAddressSets(t *testing.T, gdb *gorm.DB, sources map[string]string, provider, expr string) map[string][]string {
	t.Helper()
	var rows []struct {
		Name string
		Set  string
	}
	require.NoError(t, gdb.Raw(`SELECT src.name, COALESCE((SELECT string_agg(DISTINCT a.value, ',' ORDER BY a.value)
		FROM jsonb_array_elements_text(`+expr+`) a(value)), '') AS set FROM (`+union(sources, provider)+`) src`).Scan(&rows).Error)
	out := map[string][]string{}
	for _, r := range rows {
		set := []string{}
		if r.Set != "" {
			set = strings.Split(r.Set, ",")
		}
		sort.Strings(set)
		out[r.Name] = set
	}
	return out
}

func requireParity(t *testing.T, source string, fixtures []parityFixture, sqlSets, goSets map[string][]string) {
	t.Helper()
	require.Len(t, sqlSets, len(fixtures), source)
	for _, f := range fixtures {
		want := append([]string{}, f.want...)
		sort.Strings(want)
		require.Equal(t, want, sqlSets[f.name], "%s/%s: search SQL", source, f.name)
		require.Equal(t, want, goSets[f.name], "%s/%s: Go normaliser", source, f.name)
	}
}

// TestAddressNormaliserMatchesSearchSQL: for all six instance/database
// sources, the Go normaliser over the stored columns derives exactly the
// canonical set (deduplicated, sorted) the search SQL derives (spec M3).
func TestAddressNormaliserMatchesSearchSQL(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "parity-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "parity", "us-east-1").ID
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	empty := datatypes.JSON(`{}`)

	for _, f := range instanceDocFixtures {
		nics := datatypes.JSON(f.doc)
		require.NoError(t, gdb.Create(&models.AliyunInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: f.name, Name: f.name, NetworkInterfaces: nics, NativeDetails: empty, LastSeenAt: now}).Error)
		require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: acct, Region: "us-east-1", Zone: "us-east-1-a", InstanceID: f.name, Name: f.name, NetworkInterfaces: nics, NativeDetails: empty, LastSeenAt: now}).Error)
	}
	for _, f := range awsInstanceFixtures {
		row := models.AWSInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: f.name, Name: f.name, LastSeenAt: now}
		require.NoError(t, gdb.Create(&row).Error)
		require.NoError(t, gdb.Exec(`UPDATE aws_instances SET private_ip = ?::inet, public_ip = ?::inet WHERE id = ?`, f.private, f.public, row.ID).Error)
	}
	for _, f := range databaseDocFixtures {
		eps := datatypes.JSON(f.doc)
		require.NoError(t, gdb.Create(&models.AliyunDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: f.name, Name: f.name, Endpoints: eps, NativeDetails: empty, LastSeenAt: now}).Error)
		require.NoError(t, gdb.Create(&models.GCPDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: f.name, Name: f.name, Endpoints: eps, NativeDetails: empty, LastSeenAt: now}).Error)
	}
	for _, f := range awsDatabaseFixtures {
		require.NoError(t, gdb.Create(&models.AWSDatabase{CloudAccountID: acct, Region: "us-east-1", DBInstanceID: f.name, Endpoint: f.endpoint, LastSeenAt: now}).Error)
	}

	type stored struct {
		Name     string
		Doc      string
		Private  string
		Public   string
		Endpoint string
	}
	goSets := func(query string, derive func(stored) []string) map[string][]string {
		var rows []stored
		require.NoError(t, gdb.Raw(query).Scan(&rows).Error)
		out := map[string][]string{}
		for _, r := range rows {
			out[r.Name] = derive(r)
		}
		return out
	}
	fromNICs := func(r stored) []string { return changes.InstanceAddresses([]byte(r.Doc)) }
	fromEndpoints := func(r stored) []string { return changes.DatabaseAddresses([]byte(r.Doc), "") }

	for _, provider := range []string{"aliyun", "gcp"} {
		requireParity(t, provider+"_instances", instanceDocFixtures,
			sqlAddressSets(t, gdb, instanceSources, provider, instanceAddresses),
			goSets(`SELECT name, network_interfaces::text AS doc FROM `+provider+`_instances`, fromNICs))
		requireParity(t, provider+"_databases", databaseDocFixtures,
			sqlAddressSets(t, gdb, databaseSources, provider, databaseAddresses),
			goSets(`SELECT name, endpoints::text AS doc FROM `+provider+`_databases`, fromEndpoints))
	}
	requireParity(t, "aws_instances", awsInstanceFixtures,
		sqlAddressSets(t, gdb, instanceSources, "aws", instanceAddresses),
		goSets(`SELECT name, COALESCE(host(private_ip),'') AS private, COALESCE(host(public_ip),'') AS public FROM aws_instances`,
			func(r stored) []string { return changes.InstanceAddresses(nil, r.Private, r.Public) }))
	requireParity(t, "aws_databases", awsDatabaseFixtures,
		sqlAddressSets(t, gdb, databaseSources, "aws", databaseAddresses),
		goSets(`SELECT db_instance_id AS name, endpoint FROM aws_databases`,
			func(r stored) []string { return changes.DatabaseAddresses(nil, r.Endpoint) }))
}

// inetEdges are inputs where net/netip and PostgreSQL inet disagree by
// default. want is the explicit canonical value; "" means invalid inet.
var inetEdges = []struct{ in, want string }{
	{"010.0.0.1", "10.0.0.1"},
	{"10.0.0.001", "10.0.0.1"},
	{"10.0.0.1/024", "10.0.0.1"},
	{"10.0.0.1/0024", "10.0.0.1"},
	{"255.255.255.0255", "255.255.255.255"},
	{"1.2.3.4/0", "1.2.3.4"},
	{"::1.2.3.4", "::1.2.3.4"},
	{"::1.2.3.4/96", "::1.2.3.4"},
	{"0:0:0:0:0:0:1.2.3.4", "::1.2.3.4"},
	{"::0.1.0.0", "::0.1.0.0"},
	{"::ffff:0:0/64", "::ffff:0.0.0.0"},
	{"::ffff:10.0.0.1/64", "::ffff:10.0.0.1"},
	{"::ffff:1.2.3.4/95", "::ffff:1.2.3.4"},
	{"::ffff:1.2.3.4/96", "1.2.3.4"},
	{"::ffff:192.0.2.1", "192.0.2.1"},
	{"::FFFF:10.0.0.1", "10.0.0.1"},
	{"::ffff:c000:0201", "192.0.2.1"},
	{"0:0:0:0:0:ffff:1.2.3.4", "1.2.3.4"},
	{"::1", "::1"},
	{"::", "::"},
	{"0.0.0.0", "0.0.0.0"},
	{"2001:DB8::1", "2001:db8::1"},
	{"2001:db8:0:0:0:0:0:1", "2001:db8::1"},
	{"2001:db8::0001", "2001:db8::1"},
	{"2001:db8::1/64", "2001:db8::1"},
	{"1:2:3:4:5:6:1.2.3.4", "1:2:3:4:5:6:102:304"},
	{"10.0.0.1/32", "10.0.0.1"},
	{"", ""},
	{" 10.0.0.1", ""},
	{"10.0.0.1 ", ""},
	{"10.1", ""},
	{"1.2.3", ""},
	{"10", ""},
	{"1", ""},
	{"999.1.1.1", ""},
	{"1.2.3.4/33", ""},
	{"1.2.3.4/", ""},
	{"::ffff:010.0.0.1", ""},
	{"2001:db8::1/064", ""},
	{"02001:db8::1", ""},
	{"fe80::1%eth0", ""},
	{"::ffff:1.2.3.4%eth0", ""},
	{"fe80::1%eth0/64", ""},
	{"db.example.com", ""},
	{"true", ""},
	{"{}", ""},
}

// TestCanonicalHostEdgesMatchSearchSQL: for every edge input,
// pg_input_is_valid plus the real search canonicalHost SQL, the Go
// normaliser and the explicit expected value agree.
func TestCanonicalHostEdgesMatchSearchSQL(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	for _, tc := range inetEdges {
		var got struct {
			Valid bool
			Host  *string
		}
		require.NoError(t, gdb.Raw(`SELECT pg_input_is_valid(v, 'inet') AS valid,
			CASE WHEN pg_input_is_valid(v, 'inet') THEN `+canonicalHost("v")+` END AS host
			FROM (SELECT ?::text AS v) s`, tc.in).Scan(&got).Error)
		sqlSet := []string{}
		if got.Host != nil {
			sqlSet = []string{*got.Host}
		}
		want := []string{}
		if tc.want != "" {
			want = []string{tc.want}
		}
		require.Equal(t, tc.want != "", got.Valid, "%q: pg_input_is_valid", tc.in)
		require.Equal(t, want, sqlSet, "%q: search SQL", tc.in)
		require.Equal(t, want, changes.CanonicalAddresses([]string{tc.in}), "%q: Go normaliser", tc.in)
	}
}
