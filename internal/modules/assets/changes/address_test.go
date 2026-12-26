package changes

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCanonicalAddresses(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"sorted and deduplicated", []string{"10.0.0.2", "10.0.0.1", "10.0.0.1"}, []string{"10.0.0.1", "10.0.0.2"}},
		{"ipv4-mapped unmapped", []string{"::ffff:192.0.2.1"}, []string{"192.0.2.1"}},
		{"inet text with mask", []string{"10.0.0.1/24"}, []string{"10.0.0.1"}},
		{"hostname skipped", []string{"db.example.com"}, []string{}},
		{"empty skipped", []string{""}, []string{}},
		{"zone skipped", []string{"fe80::1%eth0"}, []string{}},
		{"out of range skipped", []string{"999.1.1.1"}, []string{}},
		{"ipv6 lowercased", []string{"2001:DB8::1"}, []string{"2001:db8::1"}},
		{"nil input", nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, CanonicalAddresses(tc.in))
		})
	}
}

func TestInstanceAddressesUnionsNICsAndHosts(t *testing.T) {
	nics := []byte(`[{"private_ipv4":["10.0.0.5"]}]`)
	require.Equal(t, []string{"10.0.0.5", "54.1.2.3"}, InstanceAddresses(nics, "54.1.2.3", ""))
}

func TestDatabaseAddresses(t *testing.T) {
	cases := []struct {
		name      string
		endpoints string
		endpoint  string
		want      []string
	}{
		{"aws endpoint column", ``, "10.1.0.4", []string{"10.1.0.4"}},
		{"aws hostname endpoint", ``, "db.example.com", []string{}},
		{"endpoint array", `[{"address":"10.1.0.5","port":3306},{"address":"db.internal"},{"address":"::ffff:10.1.0.6"}]`, "", []string{"10.1.0.5", "10.1.0.6"}},
		{"malformed elements skipped alone", `[1,{"address":{}},{"address":"10.1.0.7"},null,"10.1.0.8"]`, "", []string{"10.1.0.7"}},
		{"not an array", `{"address":"10.1.0.9"}`, "", []string{}},
		{"null", `null`, "", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, DatabaseAddresses([]byte(tc.endpoints), tc.endpoint))
		})
	}
}

// postgresInetEdges are inputs where net/netip and PostgreSQL inet disagree
// by default. want is PostgreSQL's canonicalHost result; "" means PostgreSQL
// rejects the input. query/address_parity_dbtest_test.go runs every entry
// through the real search SQL.
var postgresInetEdges = []struct{ in, want string }{
	{"010.0.0.1", "10.0.0.1"},
	{"10.0.0.1/024", "10.0.0.1"},
	{"255.255.255.0255", "255.255.255.255"},
	{"::1.2.3.4", "::1.2.3.4"},
	{"::0.1.0.0", "::0.1.0.0"},
	{"::ffff:0:0/64", "::ffff:0.0.0.0"},
	{"::ffff:1.2.3.4/96", "1.2.3.4"},
	{"::ffff:c000:0201", "192.0.2.1"},
	{"::1", "::1"},
	{"::", "::"},
	{"1:2:3:4:5:6:1.2.3.4", "1:2:3:4:5:6:102:304"},
	{" 10.0.0.1", ""},
	{"10.0.0.1 ", ""},
	{"10.1", ""},
	{"10", ""},
	{"1", ""},
	{"1.2.3.4/33", ""},
	{"1.2.3.4/", ""},
	{"::ffff:010.0.0.1", ""},
	{"2001:db8::1/064", ""},
	{"02001:db8::1", ""},
	{"fe80::1%eth0", ""},
	{"::ffff:1.2.3.4%eth0", ""},
}

// TestCanonicalAddressesPostgresEdges pins the Go side of postgresInetEdges.
func TestCanonicalAddressesPostgresEdges(t *testing.T) {
	for _, tc := range postgresInetEdges {
		want := []string{}
		if tc.want != "" {
			want = []string{tc.want}
		}
		require.Equal(t, want, CanonicalAddresses([]string{tc.in}), "%q", tc.in)
	}
}
