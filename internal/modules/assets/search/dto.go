// Package search serves the cross-family asset search: one public family per
// request, always within the caller's data scope.
package search

import "github.com/ArkGravity/optimus/internal/modules/assets/query"

// SearchQuery is the request. Form tags are the query parameter names. The
// stutter is intentional: the name is part of the phase contract and reads
// unambiguously in Swagger definitions.
//
//nolint:revive // intentional stutter, see above
type SearchQuery struct {
	Family    string `form:"family"`
	Q         string `form:"q"`
	QMode     string `form:"q_mode"`
	IP        string `form:"ip"`
	CIDR      string `form:"cidr"`
	TagKey    string `form:"tag_key"`
	TagOp     string `form:"tag_op"`
	TagValue  string `form:"tag_value"`
	Provider  string `form:"provider"`
	AccountID uint64 `form:"account_id"`
	ProjectID string `form:"project_id"`
	Region    string `form:"region"`
	Page      int    `form:"page"`
	Size      int    `form:"size"`
}

// SearchResponse echoes the resolved match; it is never a request input.
//
//nolint:revive // intentional stutter, see SearchQuery
type SearchResponse struct {
	Items []query.SearchRow `json:"items"`
	Total int64             `json:"total"`
	Match query.SearchMatch `json:"match" enums:"text,ip,cidr,asset_key,tag_pair,filters"`
}
