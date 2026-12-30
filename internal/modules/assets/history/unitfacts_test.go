package history

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestUnitFactsReadable(t *testing.T) {
	all := []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: 7, Families: all}}}
	// Two grants that only together cover the account are not one whole
	// read.
	split := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 2, AccountID: 7, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		{PolicyID: 3, AccountID: 7, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyDatabase}},
	}}
	regional := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 4, AccountID: 7, Families: all, Regions: []string{"eu-west-1"}}}}
	manage := scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 5, AccountID: 7, Action: scope.ActionManage}}}
	both := CallerCodes{SyncRead: true, ResourceRead: true}
	for _, c := range []struct {
		name    string
		g       scope.Grants
		codes   CallerCodes
		account uint64
		family  string
		want    bool
	}{
		{"whole account, both codes", whole, both, 7, "instance", true},
		{"every public family", whole, both, 7, "subnet", true},
		{"system", scope.System(), both, 9, "database", true},
		{"no sync read", whole, CallerCodes{ResourceRead: true}, 7, "instance", false},
		{"no resource read", whole, CallerCodes{SyncRead: true}, 7, "instance", false},
		{"other account", whole, both, 8, "instance", false},
		{"split grants", split, both, 7, "instance", false},
		{"regional grant", regional, both, 7, "instance", false},
		{"action only", manage, both, 7, "instance", false},
		{"zero grants", scope.Grants{}, both, 7, "instance", false},
		{"unknown family", whole, both, 7, "eip", false},
	} {
		require.Equal(t, c.want, unitFactsReadable(c.g, c.codes, c.account, c.family), c.name)
	}
}

func TestCoverageUnitMappingErrorIsTyped(t *testing.T) {
	// A GCP instance row without a zone has no unit: the mapping fails before
	// any statement, with a typed error that carries no raw text.
	for _, a := range []timelineAsset{
		{family: "instance", Base: query.Base{Provider: "gcp", AssetKey: "gcp:instance:9", Region: "europe-west1"}},
		{family: "nat_gateway", Base: query.Base{Provider: "aws", AssetKey: "aws:nat_gateway:9", Region: "eu-west-1"}},
	} {
		_, err := coverageTx(context.Background(), nil, a)
		be, ok := apperr.AsBiz(err)
		require.True(t, ok, "%v", err)
		require.Equal(t, apperr.CodeInternal, be.Code)
		require.Equal(t, "common.internal_error", be.MessageKey)
		require.NotContains(t, be.Message, a.AssetKey)
		require.Error(t, be.Cause, "the cause is kept for logs")
	}
}
