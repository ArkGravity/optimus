package datapolicy

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

func u64(v uint64) *uint64 { return &v }

// baseRead is a valid single-account resource_read input with conditions.
func baseRead() PolicyInput {
	return PolicyInput{
		Name: "dba", SubjectType: "group", SubjectID: 7, Kind: "resource_read",
		AccountMode: "one", CloudAccountID: u64(3),
		Families:    []string{"instance", "database"},
		Regions:     []string{"us-east-1"},
		NamePattern: "db_prod*",
		TagExact:    map[string]string{"team": "dba"},
		TagPresent:  []string{"owner"},
	}
}

func baseAction() PolicyInput {
	return PolicyInput{
		Name: "ops", SubjectType: "role", SubjectID: 2, Kind: "account_action",
		AccountMode: "all", Action: "manage", ConfirmAllAccounts: true,
	}
}

func manyStrings(n int, prefix string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i)
	}
	return out
}

func manyTags(n int) map[string]string {
	out := map[string]string{}
	for i := 0; i < n; i++ {
		out[fmt.Sprintf("k%d", i)] = "v"
	}
	return out
}

func TestValidate_Rejects(t *testing.T) {
	long := strings.Repeat("é", 129) // 129 characters, more bytes
	cases := []struct {
		name   string
		mutate func(*PolicyInput)
		base   func() PolicyInput
	}{
		{"empty name", func(p *PolicyInput) { p.Name = "  " }, baseRead},
		{"name too long", func(p *PolicyInput) { p.Name = long }, baseRead},
		{"description too long", func(p *PolicyInput) { p.Description = strings.Repeat("x", 513) }, baseRead},
		{"nul in name", func(p *PolicyInput) { p.Name = "a\x00b" }, baseRead},
		{"invalid utf8 in pattern", func(p *PolicyInput) { p.NamePattern = "\xff" }, baseRead},
		{"unknown subject type", func(p *PolicyInput) { p.SubjectType = "team" }, baseRead},
		{"zero subject", func(p *PolicyInput) { p.SubjectID = 0 }, baseRead},
		{"unknown kind", func(p *PolicyInput) { p.Kind = "write" }, baseRead},
		{"unknown account mode", func(p *PolicyInput) { p.AccountMode = "some" }, baseRead},
		{"one without account", func(p *PolicyInput) { p.CloudAccountID = nil }, baseRead},
		{"one with zero account", func(p *PolicyInput) { p.CloudAccountID = u64(0) }, baseRead},
		{"all without confirmation", func(p *PolicyInput) { p.ConfirmAllAccounts = false }, baseAction},
		{"all with account", func(p *PolicyInput) { p.CloudAccountID = u64(3) }, baseAction},
		{"all read without confirmation", func(p *PolicyInput) {
			*p = PolicyInput{Name: "r", SubjectType: "user", SubjectID: 1, Kind: "resource_read", AccountMode: "all", Families: []string{"network"}}
		}, baseRead},
		{"no families", func(p *PolicyInput) { p.Families = nil }, baseRead},
		{"unknown family", func(p *PolicyInput) { p.Families = []string{"instance", "bucket"} }, baseRead},
		{"public family name", func(p *PolicyInput) { p.Families = []string{"vpc"} }, baseRead},
		{"empty family", func(p *PolicyInput) { p.Families = []string{""} }, baseRead},
		{"read with action", func(p *PolicyInput) { p.Action = "manage" }, baseRead},
		{"regions with network", func(p *PolicyInput) {
			p.Families = []string{"instance", "network"}
			p.NamePattern, p.TagExact, p.TagPresent = "", nil, nil
		}, baseRead},
		{"pattern with firewall", func(p *PolicyInput) {
			p.Families = []string{"firewall"}
			p.Regions, p.TagExact, p.TagPresent = nil, nil, nil
		}, baseRead},
		{"tag exact with network", func(p *PolicyInput) {
			p.Families = []string{"network"}
			p.Regions, p.NamePattern, p.TagPresent = nil, "", nil
		}, baseRead},
		{"tag present with firewall", func(p *PolicyInput) {
			p.Families = []string{"firewall", "database"}
			p.Regions, p.NamePattern, p.TagExact = nil, "", nil
		}, baseRead},
		{"regions on all accounts", func(p *PolicyInput) {
			p.AccountMode, p.CloudAccountID, p.ConfirmAllAccounts = "all", nil, true
		}, baseRead},
		{"too many regions", func(p *PolicyInput) { p.Regions = manyStrings(51, "r-") }, baseRead},
		{"region too long", func(p *PolicyInput) { p.Regions = []string{long} }, baseRead},
		{"empty region", func(p *PolicyInput) { p.Regions = []string{""} }, baseRead},
		{"pattern too long", func(p *PolicyInput) { p.NamePattern = long }, baseRead},
		{"too many tag pairs", func(p *PolicyInput) { p.TagExact = manyTags(11) }, baseRead},
		{"empty tag key", func(p *PolicyInput) { p.TagExact = map[string]string{"": "v"} }, baseRead},
		{"tag key too long", func(p *PolicyInput) { p.TagExact = map[string]string{long: "v"} }, baseRead},
		{"tag value too long", func(p *PolicyInput) { p.TagExact = map[string]string{"k": long} }, baseRead},
		{"too many present keys", func(p *PolicyInput) { p.TagPresent = manyStrings(11, "k") }, baseRead},
		{"present key too long", func(p *PolicyInput) { p.TagPresent = []string{long} }, baseRead},
		{"empty present key", func(p *PolicyInput) { p.TagPresent = []string{""} }, baseRead},
		{"action missing", func(p *PolicyInput) { p.Action = "" }, baseAction},
		{"unknown action", func(p *PolicyInput) { p.Action = "delete" }, baseAction},
		{"action with families", func(p *PolicyInput) { p.Families = []string{"instance"} }, baseAction},
		{"action with regions", func(p *PolicyInput) {
			p.AccountMode, p.CloudAccountID, p.Regions = "one", u64(3), []string{"us-east-1"}
		}, baseAction},
		{"action with pattern", func(p *PolicyInput) { p.NamePattern = "x*" }, baseAction},
		{"action with tag exact", func(p *PolicyInput) { p.TagExact = map[string]string{"a": "b"} }, baseAction},
		{"action with tag present", func(p *PolicyInput) { p.TagPresent = []string{"a"} }, baseAction},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.base()
			tc.mutate(&in)
			_, err := validate(in, true)
			be, ok := apperr.AsBiz(err)
			require.True(t, ok, "want validation error, got %v", err)
			require.Equal(t, apperr.CodeValidation, be.Code)
		})
	}
}

func TestValidate_NormalisesReadPolicy(t *testing.T) {
	in := baseRead()
	in.Name = "  dba  "
	in.Families = []string{"instance", "database", "instance"}
	in.Regions = []string{"us-west-2", "us-east-1", "us-west-2"}
	in.TagPresent = []string{"owner", "env", "owner"}
	n, err := validate(in, true)
	require.NoError(t, err)
	p := n.policy
	require.Equal(t, "dba", p.Name)
	require.Equal(t, []string{"database", "instance"}, []string(p.Families))
	require.Equal(t, []string{"us-east-1", "us-west-2"}, []string(p.Regions))
	require.Equal(t, []string{"env", "owner"}, []string(p.TagPresent))
	require.NotNil(t, p.NamePattern)
	require.Equal(t, "db_prod*", *p.NamePattern)
	require.JSONEq(t, `{"team":"dba"}`, string(p.TagExact))
	require.Nil(t, p.Action)
	require.Equal(t, uint64(3), *p.CloudAccountID)
	require.NotNil(t, p.GroupID)
	require.Equal(t, uint64(7), *p.GroupID)
	require.Nil(t, p.UserID)
	require.Nil(t, p.RoleID)
}

func TestValidate_AcceptsBoundaries(t *testing.T) {
	at := strings.Repeat("é", 128)
	in := baseRead()
	in.Name = at
	in.Description = strings.Repeat("x", 512)
	in.Regions = manyStrings(50, "r-")
	in.NamePattern = at
	in.TagExact = manyTags(10)
	in.TagExact["k0"] = at
	in.TagPresent = append(manyStrings(9, "p"), at)
	_, err := validate(in, true)
	require.NoError(t, err)

	// Empty tag values are allowed (cloud tags may have empty values).
	in = baseRead()
	in.TagExact = map[string]string{"k": ""}
	_, err = validate(in, true)
	require.NoError(t, err)
}

func TestValidate_FamiliesWithoutConditions(t *testing.T) {
	in := PolicyInput{
		Name: "net", SubjectType: "user", SubjectID: 1, Kind: "resource_read",
		AccountMode: "all", ConfirmAllAccounts: true,
		Families: []string{"network", "instance", "firewall", "database"},
	}
	n, err := validate(in, true)
	require.NoError(t, err)
	require.Equal(t, []string{"database", "firewall", "instance", "network"}, []string(n.policy.Families))
	require.Nil(t, n.policy.CloudAccountID)
	require.Nil(t, n.policy.NamePattern)
	require.Equal(t, []string{}, []string(n.policy.Regions))
	require.Equal(t, []string{}, []string(n.policy.TagPresent))
	require.JSONEq(t, `{}`, string(n.policy.TagExact))
	require.Equal(t, uint64(1), *n.policy.UserID)
}

func TestValidate_AccountAction(t *testing.T) {
	n, err := validate(baseAction(), true)
	require.NoError(t, err)
	require.Equal(t, "manage", *n.policy.Action)
	require.Equal(t, []string{}, []string(n.policy.Families))
	require.Equal(t, uint64(2), *n.policy.RoleID)

	in := baseAction()
	in.AccountMode, in.CloudAccountID, in.ConfirmAllAccounts, in.Action = "one", u64(4), false, "operate"
	n, err = validate(in, true)
	require.NoError(t, err)
	require.Equal(t, uint64(4), *n.policy.CloudAccountID)
}

// Preview evaluates a draft: the subject and the all-accounts confirmation
// are not required yet, everything else is.
func TestValidate_PreviewSkipsSubjectAndConfirmation(t *testing.T) {
	in := PolicyInput{Kind: "resource_read", AccountMode: "all", Families: []string{"instance"}}
	_, err := validate(in, false)
	require.NoError(t, err)
	in.Families = nil
	_, err = validate(in, false)
	require.Error(t, err)
}

func TestCheckRegions(t *testing.T) {
	require.NoError(t, checkRegions([]string{"a", "b"}, []string{"b", "a", "c"}))
	require.NoError(t, checkRegions(nil, nil))
	err := checkRegions([]string{"a", "z"}, []string{"a"})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeValidation, be.Code)
}

func TestValidate_RejectsIDsBeyondBigint(t *testing.T) {
	huge := uint64(math.MaxInt64) + 1
	in := baseRead()
	in.SubjectID = huge
	_, err := validate(in, true)
	requireValidation(t, err)
	in = baseRead()
	in.CloudAccountID = &huge
	_, err = validate(in, true)
	requireValidation(t, err)
	in = baseRead()
	in.SubjectID = math.MaxInt64
	in.CloudAccountID = u64(math.MaxInt64)
	_, err = validate(in, true)
	require.NoError(t, err)
}

func requireValidation(t *testing.T, err error) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "want validation error, got %v", err)
	require.Equal(t, apperr.CodeValidation, be.Code)
}

func TestDecodeInput(t *testing.T) {
	bad := map[string]string{
		"unknown field (typo)":   `{"kind":"resource_read","region":["us-east-1"]}`,
		"null tag value":         `{"tag_exact":{"env":null}}`,
		"number tag value":       `{"tag_exact":{"env":1}}`,
		"object tag value":       `{"tag_exact":{"env":{}}}`,
		"tag_exact not object":   `{"tag_exact":["a"]}`,
		"trailing data":          `{"kind":"resource_read"} {}`,
		"not an object":          `[]`,
		"empty body":             ``,
		"string subject id":      `{"subject_id":"1"}`,
		"negative account id":    `{"cloud_account_id":-1}`,
		"id beyond uint64":       `{"subject_id":18446744073709551616}`,
		"nested unknown in root": `{"name":"x","Name2":"y"}`,
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := decodeInput(strings.NewReader(body))
			requireValidation(t, err)
		})
	}

	in, err := decodeInput(strings.NewReader(`{"name":"p","subject_type":"user","subject_id":1,
		"kind":"resource_read","account_mode":"one","cloud_account_id":2,"families":["instance"],
		"regions":["r"],"name_pattern":"x*","tag_exact":{"env":"","team":"dba"},"tag_present":["o"],
		"confirm_all_accounts":false}`))
	require.NoError(t, err)
	require.Equal(t, map[string]string{"env": "", "team": "dba"}, in.TagExact)
	require.Equal(t, uint64(2), *in.CloudAccountID)
	require.Equal(t, []string{"r"}, in.Regions)

	in, err = decodeInput(strings.NewReader(`{"tag_exact":null}`))
	require.NoError(t, err)
	require.Nil(t, in.TagExact)
}
