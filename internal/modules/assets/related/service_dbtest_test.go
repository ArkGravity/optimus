//go:build dbtest

package related_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/relworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/related"
)

func familyOf(t *testing.T, key string) string {
	t.Helper()
	parts := strings.Split(key, ":")
	require.Len(t, parts, 3, key)
	return parts[1]
}

// envelope renders err exactly as a handler would.
func envelope(t *testing.T, err error) []byte {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	response.Error(c, err)
	return rec.Body.Bytes()
}

func groupOf(t *testing.T, resp *related.Response, id string) related.Group {
	t.Helper()
	for _, g := range resp.Groups {
		if g.Group == id {
			return g
		}
	}
	t.Fatalf("group %s missing", id)
	return related.Group{}
}

// TestRelatedSerializedEquality: the whole marshalled response is
// byte-equal whether a target is hidden, soft-deleted or absent, and a
// missing and a hidden source give byte-equal 40401 envelopes.
func TestRelatedSerializedEquality(t *testing.T) {
	w := relworld.NewVariants(t)
	svc := related.NewService(related.Deps{DB: w.DB})
	asOf := time.Date(2026, 12, 31, 10, 0, 0, 123456000, time.UTC)
	ctx := context.Background()
	cases := []struct {
		name, grant, source, group string
		placeholder                string // "" means empty with total 0
	}{
		{"aws R1", "aws-hidden-fwd", "h-aw-i", "R1", "vpc-h"},
		{"aws R3", "aws-hidden-fwd", "h-aw-i", "R3", "sg-h"},
		{"aliyun R6", "aliyun-hidden-fwd", "h-al-d", "R6", "vsw-h"},
		{"gcp R5", "gcp-hidden-fwd", "h-gc-d", "R5", "global/networks/h-net"},
		{"a vpc R1.rev", "a-conditional-reverse", "h-aw-cv1", "R1.rev", ""},
		{"a sg R3.rev", "a-conditional-reverse", "h-aw-csg", "R3.rev", ""},
		{"a r2 vpc R1.rev", "a-conditional-reverse", "h-aw-cv2", "R1.rev", ""},
		{"gcp R3.declared", "gcp-hidden-inferred", "h-gc-i", "R3.declared", ""},
		{"gcp R3.service_accounts", "gcp-hidden-inferred", "h-gc-i", "R3.service_accounts", ""},
	}
	bodies := map[string]map[relworld.Variant][]byte{}
	for _, v := range relworld.Variants {
		w.SetVariant(t, v)
		for _, c := range cases {
			key := w.Key(t, c.source)
			resp, err := svc.RelatedAt(ctx, w.Grants(c.grant), familyOf(t, key), key, asOf)
			require.NoError(t, err, "%s %s: 200", c.name, v)
			require.Equal(t, key, resp.AssetKey, "%s %s: canonical key", c.name, v)
			grp := groupOf(t, resp, c.group)
			require.NotNil(t, grp.Total, "%s %s", c.name, v)
			if c.placeholder != "" {
				require.Equal(t, "ok", grp.Status, "%s %s", c.name, v)
				require.EqualValues(t, 1, *grp.Total)
				require.Equal(t, []related.Item{{Ref: c.placeholder}}, grp.Items, "%s %s", c.name, v)
			} else {
				require.Equal(t, "empty", grp.Status, "%s %s", c.name, v)
				require.Zero(t, *grp.Total)
				require.Empty(t, grp.Items)
			}
			raw, err := json.Marshal(resp)
			require.NoError(t, err)
			if bodies[c.name] == nil {
				bodies[c.name] = map[relworld.Variant][]byte{}
			}
			bodies[c.name][v] = raw
		}
		if v == relworld.VariantLive {
			// The live targets are real: the whole-account reader sees them.
			for _, c := range cases {
				key := w.Key(t, c.source)
				resp, err := svc.RelatedAt(ctx, w.Grants("all"), familyOf(t, key), key, asOf)
				require.NoError(t, err)
				grp := groupOf(t, resp, c.group)
				require.NotEmpty(t, grp.Items, c.name)
				require.True(t, grp.Items[0].Visible, "%s: live target readable under all", c.name)
			}
		}
	}
	for _, c := range cases {
		live := bodies[c.name][relworld.VariantLive]
		require.Equal(t, string(live), string(bodies[c.name][relworld.VariantDeleted]), "%s: hidden equals soft-deleted", c.name)
		require.Equal(t, string(live), string(bodies[c.name][relworld.VariantAbsent]), "%s: hidden equals absent", c.name)
	}

	// Sources: hidden (no grant on A's VPC), soft-deleted, absent and a
	// never-seeded ID give one envelope.
	w.SetVariant(t, relworld.VariantLive)
	vpcKey := w.Key(t, "h-aw-vpc")
	_, err := svc.RelatedAt(ctx, w.Grants("all"), "vpc", vpcKey, asOf)
	require.NoError(t, err, "the live source resolves for a whole reader")
	_, hidden := svc.RelatedAt(ctx, w.Grants("gcp-hidden-fwd"), "vpc", vpcKey, asOf)
	_, missing := svc.RelatedAt(ctx, w.Grants("all"), "vpc", "aws:vpc:987654321", asOf)
	w.SetVariant(t, relworld.VariantDeleted)
	_, deleted := svc.RelatedAt(ctx, w.Grants("all"), "vpc", vpcKey, asOf)
	w.SetVariant(t, relworld.VariantAbsent)
	_, absent := svc.RelatedAt(ctx, w.Grants("all"), "vpc", vpcKey, asOf)
	want := envelope(t, hidden)
	require.Contains(t, string(want), `"code":40401`)
	require.Contains(t, string(want), `"message_key":"common.not_found"`)
	for label, e := range map[string]error{"missing": missing, "deleted": deleted, "absent": absent} {
		require.Equal(t, string(want), string(envelope(t, e)), "%s source equals hidden", label)
	}
}

// TestRelatedClockAndSnapshot drives Related through a decorated Snapshot:
// as_of is the transaction clock, every group statement runs on that
// transaction, a commit after the first group statement is invisible to
// later groups, and the transaction is read-only REPEATABLE READ with jit
// off.
func TestRelatedClockAndSnapshot(t *testing.T) {
	w := relworld.New(t)
	ctx := context.Background()
	var (
		txPool                  gorm.ConnPool
		clock                   time.Time
		jit, isolation, readOnl string
		jitOffArg               bool
	)
	snap := func(ctx context.Context, gdb *gorm.DB, jitOff bool, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error) {
		jitOffArg = jitOff
		return db.SnapshotTx(ctx, gdb, jitOff, func(tx *gorm.DB, asOf time.Time) error {
			txPool, clock = tx.Statement.ConnPool, asOf
			require.NoError(t, tx.Raw("SHOW jit").Scan(&jit).Error)
			require.NoError(t, tx.Raw("SHOW transaction_isolation").Scan(&isolation).Error)
			require.NoError(t, tx.Raw("SHOW transaction_read_only").Scan(&readOnl).Error)
			return fn(tx, asOf)
		})
	}
	svc := related.NewService(related.Deps{DB: w.DB, Snapshot: snap})

	type stmt struct {
		group string
		pool  gorm.ConnPool
	}
	var seen []stmt
	armed, fired := true, false
	net := relworld.NetRef("aws", "aw-v21")
	require.NoError(t, w.DB.Callback().Row().After("gorm:row").Register("related:snapshot", func(tx *gorm.DB) {
		if !armed {
			return
		}
		sql := strings.TrimSpace(tx.Statement.SQL.String())
		rest, ok := strings.CutPrefix(sql, "/* related:")
		if !ok {
			return
		}
		seen = append(seen, stmt{strings.Fields(rest)[0], tx.Statement.ConnPool})
		if fired {
			return
		}
		fired = true
		// Commit on another connection after the first group statement.
		armed = false
		w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aaa-late-1", Net: net, Refs: []string{}})
		armed = true
	}))
	t.Cleanup(func() { _ = w.DB.Callback().Row().Remove("related:snapshot") })

	key := w.Key(t, "aw-v21")
	resp, err := svc.Related(ctx, w.Grants("all"), "vpc", key)
	armed = false
	require.NoError(t, err)
	require.True(t, fired)
	require.True(t, jitOffArg, "Related asks for jit off")
	require.Equal(t, "off", jit)
	require.Equal(t, "repeatable read", isolation)
	require.Equal(t, "on", readOnl)
	require.Equal(t, clock.UTC().Format("2006-01-02T15:04:05.000000Z"), time.Time(resp.AsOf).UTC().Format("2006-01-02T15:04:05.000000Z"))
	require.True(t, time.Time(resp.AsOf).Equal(clock), "as_of is the transaction clock")
	require.NotNil(t, txPool)

	ids := make([]string, len(seen))
	for i, s := range seen {
		ids[i] = s.group
		require.True(t, s.pool == txPool, "%s runs on the snapshot transaction", s.group)
	}
	require.Equal(t, []string{"R9.rev", "R1.rev", "R5.rev", "R8.rev"}, ids)
	inflight := groupOf(t, resp, "R1.rev")
	require.EqualValues(t, 21, *inflight.Total, "the late commit is invisible to later groups")
	for _, it := range inflight.Items {
		require.NotEqual(t, "aaa-late-1", it.Name)
	}

	fresh, err := svc.Related(ctx, w.Grants("all"), "vpc", key)
	require.NoError(t, err)
	grp := groupOf(t, fresh, "R1.rev")
	require.EqualValues(t, 22, *grp.Total, "a fresh read sees the commit")
	require.Equal(t, "aaa-late-1", grp.Items[0].Name)
	require.True(t, time.Time(fresh.AsOf).After(time.Time(resp.AsOf)))
}
