// Package subnet serves the standalone subnet list and detail (policy family
// network). The list includes orphaned subnets; the detail names the parent
// VPC only when it is live, readable and matched by full identity.
package subnet

import "github.com/ArkGravity/optimus/internal/modules/assets/vpc"

// ParentUnavailable is the one state of every parent that is not shown:
// hidden, absent, not collected, deleted, in another region or account, or a
// GCP Shared VPC host network.
const ParentUnavailable = "unavailable"

// Parent is the subnet's parent VPC: either its asset key or the
// unavailable status, never both.
type Parent struct {
	AssetKey string `json:"asset_key,omitempty"`
	Status   string `json:"status,omitempty" enums:"unavailable"`
}

var unavailable = Parent{Status: ParentUnavailable}

// Detail is the subnet projection plus its parent.
type Detail struct {
	vpc.SubnetSummary
	Parent Parent `json:"parent"`
}

// RelationQuery is the drill-down pair of the standalone subnet list (both
// or neither). It stays out of vpc.ListQuery, which the VPC list and the
// nested VPC subnet list share and which never drill down.
type RelationQuery struct {
	RelatedTo *string `form:"related_to"`
	Relation  *string `form:"relation"`
}

// ListResponse is one page of the standalone subnet list.
type ListResponse struct {
	Items []vpc.SubnetSummary `json:"items"`
	Total int64               `json:"total"`
}
