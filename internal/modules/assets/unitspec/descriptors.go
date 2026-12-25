package unitspec

import "github.com/ArkGravity/optimus/internal/models"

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

// LocationPredicate is the publisher's prune scope for a unit: regional units
// filter by region, zone units by zone and global units by account only.
func LocationPredicate(d Descriptor, accountID uint64, u Unit) (string, []any) {
	switch {
	case d.Global:
		return "cloud_account_id = ?", []any{accountID}
	case u.LocationType == "zone":
		return "cloud_account_id = ? AND zone = ?", []any{accountID, u.Zone}
	default:
		return "cloud_account_id = ? AND region = ?", []any{accountID, u.Region}
	}
}

// Tables lists the 15 asset tables, in descriptor order.
func Tables() []string {
	var out []string
	for _, provider := range []string{"aws", "aliyun", "gcp"} {
		for _, rt := range []string{"instance", "network", "subnet", "database", "security_group", "firewall"} {
			for _, d := range descriptors[provider][rt] {
				out = append(out, d.Table)
			}
		}
	}
	return out
}
