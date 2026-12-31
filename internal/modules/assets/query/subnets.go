package query

import (
	"context"
	"encoding/json"

	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type SubnetNativeDetails struct {
	AvailableIPCount      *int64 `json:"available_ip_count,omitempty"`
	Purpose               string `json:"purpose,omitempty"`
	PrivateIPGoogleAccess *bool  `json:"private_ip_google_access,omitempty"`
}
type Subnet struct {
	Base
	NetworkRef       string              `json:"network_ref"`
	CIDRBlocks       []string            `json:"cidr_blocks"`
	SubnetID         string              `json:"subnet_id"`
	VPCID            string              `json:"vpc_id"`
	CIDRBlock        string              `json:"cidr_block,omitempty"`
	AvailabilityZone string              `json:"availability_zone"`
	NativeDetails    SubnetNativeDetails `json:"native_details"`
}

var subnetSources = map[string]string{
	"aws":    projection("aws", "aws_subnets", "r.subnet_id", "r.name", "''", "r.availability_zone", "region", `jsonb_build_object('network_ref',r.vpc_id,'vpc_id',r.vpc_id,'cidr_blocks',CASE WHEN r.cidr_block IS NULL THEN '[]'::jsonb ELSE jsonb_build_array(r.cidr_block::text) END,'cidr_block',COALESCE(r.cidr_block::text,''),'availability_zone',r.availability_zone)`, `'{}'::jsonb`, tagsObserved),
	"aliyun": projection("aliyun", "aliyun_vswitches", "r.subnet_id", "r.name", "''", "r.zone", "region", `jsonb_build_object('network_ref',r.network_ref,'cidr_blocks',r.cidr_blocks)`, "r.native_details", tagsObserved),
	"gcp":    projection("gcp", "gcp_subnets", "r.subnet_id", "r.name", "''", "r.zone", "region", `jsonb_build_object('network_ref',r.network_ref,'cidr_blocks',r.cidr_blocks)`, "r.native_details", noTagsObserved),
}

func subnetFrom(row projectionRow) (Subnet, error) {
	item := Subnet{}
	if err := json.Unmarshal(row.Facts, &item); err != nil {
		return item, err
	}
	if err := json.Unmarshal(row.NativeDetails, &item.NativeDetails); err != nil {
		return item, err
	}
	item.Base = row.base("subnet")
	item.SubnetID = item.NativeID
	if item.CIDRBlocks == nil {
		item.CIDRBlocks = []string{}
	}
	return item, nil
}
func (r *Repo) ListSubnets(ctx context.Context, g scope.Grants, f Filter) ([]Subnet, int64, error) {
	extra := ""
	var args []any
	if f.NetworkRef != "" {
		extra = "facts->>'network_ref' = ?"
		args = []any{f.NetworkRef}
	}
	rows, total, err := r.page(ctx, g, scope.FamilyNetwork, "subnet", subnetSources, f, extra, args)
	if err != nil {
		return nil, 0, err
	}
	items := make([]Subnet, len(rows))
	for i, row := range rows {
		items[i], err = subnetFrom(row)
		if err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

// ListSubnetsByVPC scopes the child relation using the selected parent's full identity.
// Global GCP networks retain all regional children, including Shared VPC host references.
// The parent must pass the network scope (else not found); children use the same scope.
func (r *Repo) ListSubnetsByVPC(ctx context.Context, g scope.Grants, key string, f Filter) ([]Subnet, int64, error) {
	// The nested list is never a drill-down.
	f.Related = nil
	if err := f.Validate(); err != nil {
		return nil, 0, err
	}
	parent, err := r.FindVPC(ctx, g, key, f.IncludeDeleted)
	if err != nil {
		return nil, 0, err
	}
	if parent.NetworkRef == "" {
		return []Subnet{}, 0, nil
	}
	if (f.Provider != "" && f.Provider != parent.Provider) || (f.AccountID != 0 && f.AccountID != parent.CloudAccountID) || (f.ProjectID != "" && f.ProjectID != parent.ProjectID) || (parent.LocationType != "global" && f.Region != "" && f.Region != parent.Region) {
		return []Subnet{}, 0, nil
	}
	f.Provider = parent.Provider
	f.AccountID = parent.CloudAccountID
	f.ProjectID = parent.ProjectID
	f.NetworkRef = parent.NetworkRef
	if parent.LocationType != "global" {
		f.Region = parent.Region
	}
	return r.ListSubnets(ctx, g, f)
}
func (r *Repo) FindSubnet(ctx context.Context, g scope.Grants, key string, includeDeleted bool) (*Subnet, error) {
	row, err := r.find(ctx, g, scope.FamilyNetwork, subnetSources, key, "subnet", includeDeleted)
	if err != nil {
		return nil, err
	}
	item, err := subnetFrom(*row)
	return &item, err
}

// FindSubnetParent returns the key of the live, network-readable parent VPC
// of s, matched by its full identity: a non-empty reference, the same
// provider and live account, and AWS vpc_id + region, Aliyun native_ref +
// region or the GCP exact global native_ref. A deleted subnet is matched
// against live parents too. ok is false for every other case (hidden,
// absent, deleted, another region or account, a Shared VPC host network,
// a blank AWS or Aliyun region): callers render one unavailable state.
func (r *Repo) FindSubnetParent(ctx context.Context, g scope.Grants, s Subnet) (key string, ok bool, err error) {
	if s.NetworkRef == "" || s.CloudAccountID == 0 {
		return "", false, nil
	}
	if _, known := vpcSources[s.Provider]; !known {
		return "", false, nil
	}
	f := Filter{Provider: s.Provider, AccountID: s.CloudAccountID}
	if s.Provider != "gcp" {
		// GCP networks are global; AWS and Aliyun parents share the region.
		// A regionless regional snapshot is malformed: an empty region would
		// drop the region filter, so it never names a parent.
		if s.Region == "" {
			return "", false, nil
		}
		f.Region = s.Region
	}
	where, args, scoped := scopedWhere(g, scope.FamilyNetwork, f, "facts->>'network_ref' = ?", []any{s.NetworkRef})
	if !scoped {
		return "", false, nil
	}
	var ids []uint64
	err = r.db.WithContext(ctx).
		Raw("SELECT id FROM ("+union(vpcSources, s.Provider)+") assets WHERE "+where+" ORDER BY "+stableOrder+" LIMIT 1", args...).
		Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return "", false, err
	}
	return resource.AssetKey{Provider: s.Provider, Family: "vpc", ID: ids[0]}.String(), true, nil
}
