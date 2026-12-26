package changes

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
)

// nicAddressKeys are the address fields of one stored network interface.
var nicAddressKeys = []string{"private_ipv4", "private_ipv6", "public_ipv4", "public_ipv6"}

// mappedPrefix is ::ffff:0:0/96, the IPv4-mapped IPv6 block.
var mappedPrefix = netip.MustParsePrefix("::ffff:0:0/96")

// canonical renders one inet text as its host address, mirroring the search
// SQL (query/search.go canonicalHost) over PostgreSQL inet: valid inet only,
// mask dropped, zones rejected, and IPv4-mapped IPv6 unmapped when the inet
// lies inside ::ffff:0:0/96.
func canonical(v string) (string, bool) {
	v = trimIPv4Zeros(v)
	var addr netip.Addr
	if a, err := netip.ParseAddr(v); err == nil {
		// PostgreSQL inet rejects every zone; check before Unmap, which
		// drops the zone of an IPv4-mapped address.
		if a.Zone() != "" {
			return "", false
		}
		addr = a.Unmap()
	} else {
		prefix, err := netip.ParsePrefix(v)
		if err != nil {
			return "", false
		}
		addr = prefix.Addr()
		// PostgreSQL's <<= compares the inet's network: a mapped address
		// with a mask shorter than /96 is not contained and stays IPv6.
		if prefix.Bits() >= mappedPrefix.Bits() || !addr.Is4In6() {
			addr = addr.Unmap()
		}
	}
	return render(addr), true
}

// trimIPv4Zeros drops leading zeros from the octets and mask of a pure IPv4
// text ("010.0.0.1/024" -> "10.0.0.1/24"), which PostgreSQL inet accepts as
// decimal and net/netip rejects. Other text is returned unchanged. This only
// rewrites the text: the result must still pass net/netip parsing in
// canonical, so it never makes an invalid address valid on its own.
func trimIPv4Zeros(v string) string {
	if strings.Contains(v, ":") || !strings.Contains(v, ".") {
		return v
	}
	host, bits, masked := strings.Cut(v, "/")
	octets := strings.Split(host, ".")
	for i, o := range octets {
		octets[i] = trimZeros(o)
	}
	out := strings.Join(octets, ".")
	if masked {
		out += "/" + trimZeros(bits)
	}
	return out
}

// trimZeros keeps at least one digit of a decimal field.
func trimZeros(s string) string {
	t := strings.TrimLeft(s, "0")
	if t == "" && s != "" {
		return "0"
	}
	return t
}

// render prints addr like PostgreSQL host(): an IPv4-compatible IPv6
// address (first 96 bits zero, seventh group non-zero) keeps the dotted
// "::a.b.c.d" form; everything else matches net/netip.
func render(addr netip.Addr) string {
	if addr.Is6() && !addr.Is4In6() {
		b := addr.As16()
		if [12]byte(b[:12]) == [12]byte{} && (b[12] != 0 || b[13] != 0) {
			return "::" + netip.AddrFrom4([4]byte(b[12:])).String()
		}
	}
	return addr.String()
}

// CanonicalAddresses returns the sorted, de-duplicated canonical host
// addresses of values. Invalid values (hostnames, empty, zoned) are skipped.
func CanonicalAddresses(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if c, ok := canonical(v); ok {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// jsonArray decodes raw as a JSON array, or nil when it is anything else.
func jsonArray(raw []byte) []json.RawMessage {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	return items
}

// jsonString decodes raw as a JSON string.
func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// InstanceAddresses returns the canonical address set of an instance: every
// address field of every stored network interface plus hostAddrs (AWS host
// columns). Each NIC, field and element is decoded independently, so a
// malformed one is skipped alone and never drops its valid siblings, like
// the search SQL (query/search.go instanceAddresses).
func InstanceAddresses(nics []byte, hostAddrs ...string) []string {
	values := slices.Clone(hostAddrs)
	for _, rawNIC := range jsonArray(nics) {
		var nic map[string]json.RawMessage
		if json.Unmarshal(rawNIC, &nic) != nil {
			continue
		}
		for _, key := range nicAddressKeys {
			for _, el := range jsonArray(nic[key]) {
				if s, ok := jsonString(el); ok {
					values = append(values, s)
				}
			}
		}
	}
	return CanonicalAddresses(values)
}

// DatabaseAddresses returns the canonical address set of a database: the
// address of every endpoint object plus endpoint (the AWS endpoint column).
// Hostname endpoints are skipped. It mirrors the search SQL
// (query/search.go databaseAddresses) and is not part of Projection v1.
func DatabaseAddresses(endpoints []byte, endpoint string) []string {
	values := []string{endpoint}
	for _, rawEP := range jsonArray(endpoints) {
		var ep map[string]json.RawMessage
		if json.Unmarshal(rawEP, &ep) != nil {
			continue
		}
		if s, ok := jsonString(ep["address"]); ok {
			values = append(values, s)
		}
	}
	return CanonicalAddresses(values)
}
