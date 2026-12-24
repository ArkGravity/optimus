package errors_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

func TestAuthCodesAreStable(t *testing.T) {
	require.Equal(t, apperr.Code(40105), apperr.CodeAccountDisabled)
}

func TestP2_NewCodesAreDistinct(t *testing.T) {
	codes := map[apperr.Code]string{
		apperr.CodeClusterUnreachable:    "CodeClusterUnreachable",
		apperr.CodeAPIServerForbidden:    "CodeAPIServerForbidden",
		apperr.CodeAPIServerUnauthorized: "CodeAPIServerUnauthorized",
		apperr.CodeAPIServerOther:        "CodeAPIServerOther",
		apperr.CodeLogUnavailable:        "CodeLogUnavailable",
	}
	require.Equal(t, 5, len(codes), "duplicate numeric codes")
	for c, name := range codes {
		require.NotZero(t, int(c), "%s must be nonzero", name)
	}
	require.Equal(t, apperr.Code(41101), apperr.CodeClusterUnreachable)
	require.Equal(t, apperr.Code(41103), apperr.CodeAPIServerForbidden)
	require.Equal(t, apperr.Code(41104), apperr.CodeAPIServerUnauthorized)
	require.Equal(t, apperr.Code(41105), apperr.CodeAPIServerOther)
	require.Equal(t, apperr.Code(41202), apperr.CodeLogUnavailable)
}

func TestAppsCodes_DistinctAndNonZero(t *testing.T) {
	codes := []apperr.Code{
		apperr.CodeAppsApplicationInUse, apperr.CodeAppsChartRepoInUse,
		apperr.CodeAppsReleaseNameDuplicate, apperr.CodeAppsApplicationOnDeletedCluster,
		apperr.CodeAppsRepoUnreachable, apperr.CodeAppsRepoUnauthorized,
		apperr.CodeAppsRepoChartNotFound, apperr.CodeAppsRepoInvalidIndex,
		apperr.CodeAppsRepoOCIError, apperr.CodeAppsRepoOther,
		apperr.CodeAppsReleaseAlreadyExists, apperr.CodeAppsReleaseNotFound,
		apperr.CodeAppsReleaseHistoryTooShort, apperr.CodeAppsReleaseStillPresent,
		apperr.CodeAppsReleaseInvalidValues, apperr.CodeAppsReleaseOther,
	}
	seen := map[apperr.Code]bool{}
	for _, c := range codes {
		if c == 0 {
			t.Errorf("zero-valued code in apps block")
		}
		if seen[c] {
			t.Errorf("duplicate code %d in apps block", c)
		}
		seen[c] = true
	}
}

func TestAssets43xxxCodesDistinct(t *testing.T) {
	codes := []struct {
		name     string
		code     apperr.Code
		expected apperr.Code
	}{
		{"CodeAssetsCloudAccountInUse", apperr.CodeAssetsCloudAccountInUse, 43001},
		{"CodeAssetsCloudAccountNotFound", apperr.CodeAssetsCloudAccountNotFound, 43002},
		{"CodeAssetsCloudAccountNameConflict", apperr.CodeAssetsCloudAccountNameConflict, 43003},
		{"CodeAssetsRegionInvalid", apperr.CodeAssetsRegionInvalid, 43004},
		{"CodeAssetsProviderUnsupported", apperr.CodeAssetsProviderUnsupported, 43005},
		{"CodeAssetsCloudAccountDisabled", apperr.CodeAssetsCloudAccountDisabled, 43006},
		{"CodeAssetsCloudKeyNotFound", apperr.CodeAssetsCloudKeyNotFound, 43008},
		{"CodeAssetsVPCNotFound", apperr.CodeAssetsVPCNotFound, 43009},
		{"CodeAssetsSyncUnavailable", apperr.CodeAssetsSyncUnavailable, 43010},
		{"CodeAssetsSyncBusy", apperr.CodeAssetsSyncBusy, 43101},
		{"CodeAssetsAWSUnauthorized", apperr.CodeAssetsAWSUnauthorized, 43102},
		{"CodeAssetsAWSForbidden", apperr.CodeAssetsAWSForbidden, 43103},
		{"CodeAssetsAWSUnreachable", apperr.CodeAssetsAWSUnreachable, 43104},
		{"CodeAssetsAWSThrottled", apperr.CodeAssetsAWSThrottled, 43105},
		{"CodeAssetsAWSOther", apperr.CodeAssetsAWSOther, 43106},
		{"CodeAssetsAWSConfig", apperr.CodeAssetsAWSConfig, 43107},
	}
	seen := map[apperr.Code]bool{}
	for _, tc := range codes {
		if tc.code != tc.expected {
			t.Errorf("%s = %d, want %d", tc.name, tc.code, tc.expected)
		}
		if tc.code == 0 {
			t.Errorf("%s is zero", tc.name)
		}
		if tc.code < 43000 || tc.code > 43999 {
			t.Errorf("%s code %d outside 43xxx segment", tc.name, tc.code)
		}
		if seen[tc.code] {
			t.Errorf("%s code %d duplicated", tc.name, tc.code)
		}
		seen[tc.code] = true
	}
	if len(codes) != 16 {
		t.Errorf("expected 16 inventory codes, got %d", len(codes))
	}
}

func TestDocker44xxxCodes(t *testing.T) {
	require.Equal(t, apperr.Code(44001), apperr.CodeDockerHostInUse)
	require.Equal(t, apperr.Code(44101), apperr.CodeDockerHostUnreachable)
	require.Equal(t, apperr.Code(44102), apperr.CodeDockerHostAuthFailed)
	require.Equal(t, apperr.Code(44103), apperr.CodeDockerEngineError)
	require.Equal(t, apperr.Code(44104), apperr.CodeDockerHostConfigInvalid)
	require.Equal(t, apperr.Code(44105), apperr.CodeDockerResourceConflict)
	require.Equal(t, 409, apperr.HTTPStatus(apperr.CodeDockerHostInUse))
	require.Equal(t, 409, apperr.HTTPStatus(apperr.CodeDockerResourceConflict))
	require.Equal(t, 422, apperr.HTTPStatus(apperr.CodeDockerHostConfigInvalid))
	require.Equal(t, 500, apperr.HTTPStatus(apperr.CodeDockerHostUnreachable))
}

func TestDockerComposeCodes(t *testing.T) {
	cases := []struct {
		code   apperr.Code
		value  int
		status int
	}{
		{apperr.CodeDockerComposeInUse, 44002, 409},
		{apperr.CodeDockerComposeProjectExists, 44003, 409},
		{apperr.CodeDockerDeploymentBusy, 44004, 409},
		{apperr.CodeDockerHostKeyMismatch, 44106, 409},
		{apperr.CodeDockerComposeInvalid, 44204, 422},
		{apperr.CodeDockerComposeUnavailable, 44205, 422},
		{apperr.CodeDockerCommandFailed, 44206, 500},
	}
	for _, tc := range cases {
		require.Equal(t, apperr.Code(tc.value), tc.code)
		require.Equal(t, tc.status, apperr.HTTPStatus(tc.code), "code %d", tc.value)
	}
}

func TestGitRepo45xxxCodes(t *testing.T) {
	cases := []struct {
		code   apperr.Code
		value  int
		status int
	}{
		{apperr.CodeGitRepoInUse, 45001, 409},
		{apperr.CodeGitRepoSSHKeyInUse, 45002, 409},
		{apperr.CodeGitUnreachable, 45201, 500},
		{apperr.CodeGitAuthFailed, 45202, 500},
		{apperr.CodeGitRefNotFound, 45203, 404},
	}
	for _, tc := range cases {
		require.Equal(t, apperr.Code(tc.value), tc.code)
		require.GreaterOrEqual(t, int(tc.code), 45000)
		require.Less(t, int(tc.code), 46000)
		require.Equal(t, tc.status, apperr.HTTPStatus(tc.code), "code %d", tc.value)
	}
}

func TestUserGroup46xxxCodes(t *testing.T) {
	require.Equal(t, apperr.Code(46001), apperr.CodeUserGroupAlreadyExists)
	require.Equal(t, 409, apperr.HTTPStatus(apperr.CodeUserGroupAlreadyExists))
}

func TestDataPolicy461xxCodes(t *testing.T) {
	require.Equal(t, apperr.Code(46101), apperr.CodeDataPolicyTargetInvalid)
	require.Equal(t, apperr.Code(46102), apperr.CodeDataPolicySubjectInvalid)
	require.Equal(t, 422, apperr.HTTPStatus(apperr.CodeDataPolicyTargetInvalid))
	require.Equal(t, 422, apperr.HTTPStatus(apperr.CodeDataPolicySubjectInvalid))
	require.Equal(t, apperr.Code(46103), apperr.CodeDataPolicyVersionConflict)
	require.Equal(t, 409, apperr.HTTPStatus(apperr.CodeDataPolicyVersionConflict))
}
