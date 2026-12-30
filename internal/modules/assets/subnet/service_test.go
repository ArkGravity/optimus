package subnet

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
)

// noDB is a service whose repository has no database: any statement panics,
// so a passing call proves that no SQL ran.
func noDB() *Service { return NewService(NewRepo(nil)) }

func requireCode(t *testing.T, err error, code apperr.Code, key, label string) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "%s: %v", label, err)
	require.Equal(t, code, be.Code, label)
	require.Equal(t, key, be.MessageKey, label)
}

func TestServiceListValidatesBeforeRepo(t *testing.T) {
	ctx := scope.WithGrants(context.Background(), scope.System())
	for name, q := range map[string]vpc.ListQuery{
		"provider":           {Provider: "azure"},
		"tag_op without key": {TagOp: "exists"},
		"value without key":  {TagValue: "prod"},
		"equals no value":    {TagKey: "env", TagOp: "equals"},
		"exists with value":  {TagKey: "env", TagOp: "exists", TagValue: "x"},
		"unknown tag_op":     {TagKey: "env", TagOp: "like"},
		"size":               {Size: 201},
		"negative page":      {Page: -1},
	} {
		_, err := noDB().List(ctx, q)
		requireCode(t, err, apperr.CodeValidation, "common.validation", name)
	}
}

func TestServiceListZeroGrantsRunsNoSQL(t *testing.T) {
	for name, g := range map[string]scope.Grants{
		"zero":     {},
		"instance": {Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}}},
	} {
		res, err := noDB().List(scope.WithGrants(context.Background(), g), vpc.ListQuery{})
		require.NoError(t, err, name)
		require.NotNil(t, res.Items, name)
		require.Empty(t, res.Items, name)
		require.Zero(t, res.Total, name)
	}
}

func TestServiceFindByKeyValidation(t *testing.T) {
	ctx := scope.WithGrants(context.Background(), scope.System())
	for _, key := range []string{"aws:vpc:1", "aws:subnet:0", "0", "-1", "abc", "aws:subnet:x", "azure:subnet:1", ""} {
		_, err := noDB().FindByKey(ctx, key, false)
		requireCode(t, err, apperr.CodeValidation, "common.validation", key)
	}
}

func TestServiceFindByKeyZeroGrantsNotFound(t *testing.T) {
	for _, key := range []string{"aws:subnet:1", "1", "gcp:subnet:7"} {
		_, err := noDB().FindByKey(scope.WithGrants(context.Background(), scope.Grants{}), key, true)
		requireCode(t, err, apperr.CodeNotFound, "common.not_found", key)
		be, _ := apperr.AsBiz(err)
		require.Equal(t, "asset not found", be.Message)
	}
}

func TestDetailJSONShape(t *testing.T) {
	summary := vpc.SubnetSummary{AssetKey: "aws:subnet:4", Provider: "aws", CIDRBlocks: []string{}, Tags: map[string]string{}, TagStatus: "unknown"}
	for want, parent := range map[string]Parent{
		`{"asset_key":"aws:vpc:3"}`: {AssetKey: "aws:vpc:3"},
		`{"status":"unavailable"}`:  unavailable,
	} {
		raw, err := json.Marshal(Detail{SubnetSummary: summary, Parent: parent})
		require.NoError(t, err)
		var body map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &body))
		require.JSONEq(t, want, string(body["parent"]))
		require.Equal(t, want, string(body["parent"]), "byte-equal parent")
		// The subnet projection is flattened next to parent.
		require.Equal(t, `"aws:subnet:4"`, string(body["asset_key"]))
		require.Contains(t, body, "tags_observed_at")
		require.Equal(t, `"unknown"`, string(body["tag_status"]))
	}
}
