package unitspec

import (
	"maps"
	"slices"

	"github.com/ArkGravity/optimus/internal/models"
)

// Descriptor names one asset table a unit publishes into. Family is the
// public asset-key family; NativeIDColumn is the provider-native identifier.
type Descriptor struct {
	Table, Family, NativeIDColumn string
	Global                        bool
}

var descriptors = map[string]map[string][]Descriptor{
	"aws": {
		"instance":       {{models.AWSInstance{}.TableName(), "instance", "instance_id", false}},
		"network":        {{models.AWSVPC{}.TableName(), "vpc", "vpc_id", false}, {models.AWSSubnet{}.TableName(), "subnet", "subnet_id", false}},
		"database":       {{models.AWSDatabase{}.TableName(), "database", "db_instance_id", false}},
		"security_group": {{models.AWSSecurityGroup{}.TableName(), "firewall", "group_id", false}},
	},
	"aliyun": {
		"instance":       {{models.AliyunInstance{}.TableName(), "instance", "instance_id", false}},
		"network":        {{models.AliyunVPC{}.TableName(), "vpc", "network_id", false}, {models.AliyunVSwitch{}.TableName(), "subnet", "subnet_id", false}},
		"database":       {{models.AliyunDatabase{}.TableName(), "database", "database_id", false}},
		"security_group": {{models.AliyunSecurityGroup{}.TableName(), "firewall", "firewall_id", false}},
	},
	"gcp": {
		"network":  {{models.GCPNetwork{}.TableName(), "vpc", "network_id", true}},
		"firewall": {{models.GCPFirewall{}.TableName(), "firewall", "firewall_id", true}},
		"subnet":   {{models.GCPSubnet{}.TableName(), "subnet", "subnet_id", false}},
		"database": {{models.GCPDatabase{}.TableName(), "database", "database_id", false}},
		"instance": {{models.GCPInstance{}.TableName(), "instance", "instance_id", false}},
	},
}

// Descriptors returns a copy of the tables a matrix unit publishes into, or
// nil outside the matrix.
func Descriptors(provider, resourceType string) []Descriptor {
	ds := descriptors[provider][resourceType]
	if ds == nil {
		return nil
	}
	return append([]Descriptor(nil), ds...)
}

// DescriptorByTable finds the provider and descriptor of one asset table.
func DescriptorByTable(table string) (provider string, d Descriptor, ok bool) {
	for _, p := range slices.Sorted(maps.Keys(descriptors)) {
		for _, rt := range slices.Sorted(maps.Keys(descriptors[p])) {
			for _, d := range descriptors[p][rt] {
				if d.Table == table {
					return p, d, true
				}
			}
		}
	}
	return "", Descriptor{}, false
}

// LocationPredicate is the publisher's prune scope for a unit: regional units
// filter by region, zone units by zone and global units by account only. A
// descriptor and unit that disagree (a global table for a located unit, or a
// located table for a global unit or one without its region or zone) return
// ErrInvalid instead of a predicate on an empty value.
func LocationPredicate(d Descriptor, accountID uint64, u Unit) (string, []any, error) {
	switch {
	case d.Global != (u.LocationType == "global"):
		return "", nil, ErrInvalid
	case d.Global:
		return "cloud_account_id = ?", []any{accountID}, nil
	case u.LocationType == "zone" && u.Zone != "":
		return "cloud_account_id = ? AND zone = ?", []any{accountID, u.Zone}, nil
	case u.LocationType == "region" && u.Region != "":
		return "cloud_account_id = ? AND region = ?", []any{accountID, u.Region}, nil
	default:
		return "", nil, ErrInvalid
	}
}

// Tables lists the 15 asset tables, derived from the descriptor map (sorted
// by provider, then resource type), so a new descriptor is never omitted.
func Tables() []string {
	var out []string
	for _, provider := range slices.Sorted(maps.Keys(descriptors)) {
		for _, rt := range slices.Sorted(maps.Keys(descriptors[provider])) {
			for _, d := range descriptors[provider][rt] {
				out = append(out, d.Table)
			}
		}
	}
	return out
}
