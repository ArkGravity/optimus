package changes

import (
	"encoding/json"
	"slices"
)

// ProjectionVersion is stored with every change row.
const ProjectionVersion int16 = 1

// Projection holds v1 fields by name; a nil value is JSON null (unknown).
type Projection map[string]any

// Raw is what a projector reads per row; only the family's fields are used.
type Raw struct {
	Status             string
	NICs               []byte   // Aliyun/GCP network_interfaces JSON
	HostAddrs          []string // AWS host(private_ip), host(public_ip); "" skipped
	PubliclyAccessible *bool
	EngineVersion      string
}

// Project builds the v1 projection of one row. Instances carry the raw
// native status and the canonical address set; databases carry
// publicly_accessible (nil when unknown) and engine_version; database status
// is excluded. vpc, subnet and firewall have no fields and return nil.
func Project(family string, raw Raw) Projection {
	switch family {
	case "instance":
		return Projection{
			"status":    raw.Status,
			"addresses": InstanceAddresses(raw.NICs, raw.HostAddrs...),
		}
	case "database":
		var public any
		if raw.PubliclyAccessible != nil {
			public = *raw.PubliclyAccessible
		}
		return Projection{
			"publicly_accessible": public,
			"engine_version":      raw.EngineVersion,
		}
	}
	return nil
}

// Diff returns the sorted names of fields whose JSON values differ between
// before and after. A field present on one side only counts as changed.
func Diff(before, after Projection) []string {
	changed := []string{}
	seen := map[string]bool{}
	for _, side := range []Projection{before, after} {
		for name := range side {
			if seen[name] {
				continue
			}
			seen[name] = true
			b, inBefore := before[name]
			a, inAfter := after[name]
			if inBefore != inAfter || !sameJSON(b, a) {
				changed = append(changed, name)
			}
		}
	}
	slices.Sort(changed)
	return changed
}

// sameJSON compares two field values by their JSON encoding, so a value
// decoded from storage equals the projected value it came from.
func sameJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// Fields returns the sorted Projection v1 field names of a family, or nil
// for lifecycle-only families. It is derived from Project so the two never
// disagree.
func Fields(family string) []string {
	p := Project(family, Raw{})
	if p == nil {
		return nil
	}
	names := make([]string, 0, len(p))
	for name := range p {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
