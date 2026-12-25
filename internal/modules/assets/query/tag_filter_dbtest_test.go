//go:build dbtest

package query

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func vpcNames(t *testing.T, repo *Repo, f Filter) []string {
	t.Helper()
	f.Page, f.Size = 1, 200
	rows, total, err := repo.ListVPCs(context.Background(), scope.System(), f)
	require.NoError(t, err)
	require.EqualValues(t, len(rows), total)
	names := []string{}
	for _, r := range rows {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names
}

// TestTagOperatorTruthTable: exists/equals match any row that carries the
// key (observed, unknown or a stored not-applicable pair); empty/missing
// match only observed rows. Unknown and not-applicable rows never match
// empty or missing.
func TestTagOperatorTruthTable(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "tagop-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "tagop-a", "us-east-1").ID
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	empty, list := datatypes.JSON(`{}`), datatypes.JSON(`[]`)
	for _, row := range []any{
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "obs-v", Name: "obs-v", Tags: datatypes.JSON(`{"k":"v"}`), LastSeenAt: now, TagsObservedAt: &now},
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "obs-empty", Name: "obs-empty", Tags: datatypes.JSON(`{"k":""}`), LastSeenAt: now, TagsObservedAt: &now},
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "obs-none", Name: "obs-none", Tags: datatypes.JSON(`{"other":"x"}`), LastSeenAt: now, TagsObservedAt: &now},
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "unk-v", Name: "unk-v", Tags: datatypes.JSON(`{"k":"v"}`), LastSeenAt: now},
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "unk-empty", Name: "unk-empty", Tags: datatypes.JSON(`{"k":""}`), LastSeenAt: now},
		&models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: "unk-none", Name: "unk-none", Tags: empty, LastSeenAt: now},
		&models.GCPNetwork{CloudAccountID: acct, NetworkID: "gcp-net", Name: "gcp-net", CIDRBlocks: list, Tags: empty, NativeDetails: empty, LastSeenAt: now},
		// A not-applicable row that holds the key with an empty value: exists
		// and equals see the stored pair, empty and missing never match.
		&models.GCPNetwork{CloudAccountID: acct, NetworkID: "gcp-key", Name: "gcp-key", CIDRBlocks: list, Tags: datatypes.JSON(`{"k":""}`), NativeDetails: empty, LastSeenAt: now},
	} {
		require.NoError(t, gdb.Create(row).Error)
	}
	repo := NewRepo(gdb)

	for _, test := range []struct {
		op, value string
		want      []string
	}{
		{"exists", "", []string{"gcp-key", "obs-empty", "obs-v", "unk-empty", "unk-v"}},
		{"equals", "v", []string{"obs-v", "unk-v"}},
		{"empty", "", []string{"obs-empty"}},
		{"missing", "", []string{"obs-none"}}, // gcp-net and gcp-key never match
		// The absent operator keeps the legacy matching.
		{"", "", []string{"gcp-key", "obs-empty", "obs-v", "unk-empty", "unk-v"}},
		{"", "v", []string{"obs-v", "unk-v"}},
	} {
		require.Equal(t, test.want, vpcNames(t, repo, Filter{TagKey: "k", TagOp: test.op, TagValue: test.value}), "op %q", test.op)
	}
	// The status a caller sees explains why rows are excluded.
	rows, _, err := repo.ListVPCs(context.Background(), scope.System(), Filter{Page: 1, Size: 50})
	require.NoError(t, err)
	status := map[string]string{}
	for _, r := range rows {
		status[r.Name] = r.TagStatus
	}
	require.Equal(t, "not_applicable", status["gcp-net"])
	require.Equal(t, "not_applicable", status["gcp-key"])
	require.Equal(t, "unknown", status["unk-none"])
	require.Equal(t, "observed", status["obs-none"])
}

// TestLegacyTagFilterUnchanged: without tag_op the repository returns the
// same rows as the pre-change SQL for empty, whitespace, multibyte and long
// values, with no new length limit.
func TestLegacyTagFilterUnchanged(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "legacy-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "legacy-a", "us-east-1").ID
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	long := strings.Repeat("长", 512)
	tagsOf := func(m map[string]string) datatypes.JSON { raw, _ := json.Marshal(m); return raw }
	for name, tags := range map[string]map[string]string{
		"blank":     {"env": "  "},
		"empty":     {"env": ""},
		"prod":      {"env": "prod"},
		"multibyte": {"环境": "生产"},
		"long":      {"env": long},
		"none":      {},
	} {
		require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: name, Name: name, Tags: tagsOf(tags), LastSeenAt: now}).Error)
	}
	repo := NewRepo(gdb)
	ctx := context.Background()
	// legacyRows applies the pre-change clause straight to the table.
	legacyRows := func(k, v string) []string {
		clause, arg := "jsonb_exists(tags, ?)", any(k)
		if v != "" {
			raw, _ := json.Marshal(map[string]string{k: v})
			clause, arg = "tags @> ?::jsonb", string(raw)
		}
		var names []string
		require.NoError(t, gdb.Raw("SELECT name FROM aws_instances WHERE deleted_at IS NULL AND "+clause, arg).Scan(&names).Error)
		if names == nil {
			names = []string{}
		}
		sort.Strings(names)
		return names
	}
	for _, test := range []struct{ k, v string }{
		{"env", ""}, {"env", "  "}, {"环境", ""}, {"环境", "生产"}, {"env", long}, {"env", "prod"},
	} {
		rows, total, err := repo.ListInstances(ctx, scope.System(), Filter{TagKey: test.k, TagValue: test.v, Page: 1, Size: 200})
		require.NoError(t, err)
		require.EqualValues(t, len(rows), total)
		names := []string{}
		for _, r := range rows {
			names = append(names, r.Name)
		}
		sort.Strings(names)
		require.Equal(t, legacyRows(test.k, test.v), names, "key %q value %q", test.k, test.v)
	}
}
