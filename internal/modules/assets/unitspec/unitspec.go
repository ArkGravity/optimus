// Package unitspec is the single source of truth for the provider unit
// matrix: allowed (provider, resource_type, location_type) triples, canonical
// unit identity and region/zone rules, and the per-unit asset table
// descriptors. It is a leaf package and imports only models and resource.
package unitspec

import (
	"errors"
	"slices"
	"strings"

	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
)

// Unit is the provider-independent shape of one sync unit.
type Unit struct{ Provider, ResourceType, LocationType, Location, Region, Zone string }

var ErrInvalid = errors.New("unit outside the provider unit matrix")

// matrix maps provider -> resource type -> required location type.
var matrix = map[string]map[string]string{
	"aws":    {"instance": "region", "network": "region", "database": "region", "security_group": "region"},
	"aliyun": {"instance": "region", "network": "region", "database": "region", "security_group": "region"},
	"gcp":    {"network": "global", "firewall": "global", "subnet": "region", "database": "region", "instance": "zone"},
}

// Validate accepts exactly the matrix with canonical location fields. A zone
// must be region + "-" + a non-empty suffix without '-', so its region is
// recoverable from the zone name.
func Validate(u Unit) error {
	if matrix[u.Provider][u.ResourceType] != u.LocationType || u.LocationType == "" {
		return ErrInvalid
	}
	return validateShape(u)
}

// validateShape checks everything except the provider matrix.
func validateShape(u Unit) error {
	for _, s := range []string{u.Provider, u.ResourceType, u.LocationType, u.Location, u.Region, u.Zone} {
		if strings.Contains(s, "/") {
			return ErrInvalid
		}
	}
	loc := resource.Location{Type: u.LocationType, Name: u.Location, Region: u.Region, Zone: u.Zone}
	if loc.Validate() != nil {
		return ErrInvalid
	}
	if u.LocationType == "zone" {
		suffix, ok := strings.CutPrefix(u.Zone, u.Region+"-")
		if !ok || suffix == "" || strings.Contains(suffix, "-") {
			return ErrInvalid
		}
	}
	return nil
}

// Identity is the canonical unit scope within one account: "rt/lt/location".
func Identity(u Unit) string {
	return u.ResourceType + "/" + u.LocationType + "/" + u.Location
}

// Element is the canonical set element: "rt/lt/location/region". Global
// units carry an empty region ("network/global/global/").
func Element(u Unit) string {
	return Identity(u) + "/" + u.Region
}

// ParseElement inverts Element. Provider is left empty: the resource and
// location types must form a pair of some provider's matrix, plus the
// provider-independent rules; Zone equals Location for zone units.
func ParseElement(s string) (Unit, error) {
	parts := strings.Split(s, "/")
	if len(parts) != 4 || !knownLocation(parts[0], parts[1]) {
		return Unit{}, ErrInvalid
	}
	u := Unit{ResourceType: parts[0], LocationType: parts[1], Location: parts[2], Region: parts[3]}
	if u.LocationType == "zone" {
		u.Zone = u.Location
	}
	if err := validateShape(u); err != nil {
		return Unit{}, err
	}
	return u, nil
}

// SortedElements returns the units' elements in ascending order.
func SortedElements(us []Unit) []string {
	out := make([]string, 0, len(us))
	for _, u := range us {
		out = append(out, Element(u))
	}
	slices.Sort(out)
	return out
}

// knownLocation reports whether some provider's matrix maps the resource
// type to the location type.
func knownLocation(rt, lt string) bool {
	for _, types := range matrix {
		if types[rt] == lt && lt != "" {
			return true
		}
	}
	return false
}
