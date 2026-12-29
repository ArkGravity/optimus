//go:build dbtest

package aliyun

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/stretchr/testify/require"
)

// TestChangesSDKRecording drives every Aliyun unit through the production
// Provider (Plan and the SDK-backed Fetch over the HTTP transport seam), the
// real engine, fence, PublishSnapshot and an enabled change recorder. Rounds:
// empty baseline, populated (first_seen), changed (updated, missing_sweep and
// first_seen in one sweep), empty for every table (missing_sweep) and
// populated again (reappeared). Interval, gap, cascade and fault cases stay in the scripted
// matrix (TestChangesEngineAliyun).
func TestChangesSDKRecording(t *testing.T) {
	gdb, row := setupPersistence(t)
	row.EnabledRegions = models.StringArray{"cn-hangzhou"}
	require.NoError(t, gdb.Model(&row).Update("enabled_regions", row.EnabledRegions).Error)

	mode := "empty"
	provider := New(Options{Transport: allFamiliesFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		body, ok := sdkRecordingResponse(mode, r)
		if ok {
			_, _ = w.Write([]byte(body))
		}
		return ok
	})})
	registry, err := assetsync.NewRegistry(provider)
	require.NoError(t, err)
	engine := assetsync.NewProviderEngine(gdb, runs.NewRepo(gdb), registry, &engineConsumer{}, time.Second, time.Minute)
	engine.SetChangeRecorder(changes.NewRecorder(true))
	round := func(m string) map[string]models.AssetsSyncRun {
		t.Helper()
		mode = m
		require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
		out := assetstest.LatestRound(t, gdb, row.ID)
		require.Len(t, out, 4)
		return out
	}

	const (
		instances = "aliyun_instances"
		vpcs      = "aliyun_vpcs"
		vswitches = "aliyun_vswitches"
		databases = "aliyun_databases"
		groups    = "aliyun_security_groups"
	)
	baseAddrs := `"10.0.0.2","10.0.0.3","10.2.0.2","10.2.0.3","198.51.100.10","198.51.100.11","2001:db8::2","fd00::2"`
	changedAddrs := `"10.0.0.2","10.0.0.3","10.2.0.2","10.2.0.3","198.51.100.10","198.51.100.12","2001:db8::2","fd00::2"`
	proj := map[string]string{
		"i-a":          `{"status":"Stopped","addresses":[` + baseAddrs + `]}`,
		"i-a changed":  `{"status":"Running","addresses":[` + changedAddrs + `]}`,
		"i-b":          `{"status":"Suspended","addresses":[]}`,
		"i-c":          `{"status":"Running","addresses":[]}`,
		"i-d":          `{"status":"Running","addresses":[]}`,
		"rm-a":         `{"publicly_accessible":true,"engine_version":"8.0"}`,
		"rm-a changed": `{"publicly_accessible":false,"engine_version":"8.0.36"}`,
		"rm-b":         `{"publicly_accessible":true,"engine_version":"16"}`,
		"rm-c":         `{"publicly_accessible":true,"engine_version":"17"}`,
	}
	at := func(run models.AssetsSyncRun) *time.Time { s := run.StartedAt; return &s }
	firstSeen := func(table, id, after string) assetstest.WantChange {
		return assetstest.WantChange{Kind: changes.KindFirstSeen, Table: table, NativeID: id, After: after}
	}
	missing := func(table, id, before string, prev models.AssetsSyncRun) assetstest.WantChange {
		return assetstest.WantChange{Kind: changes.KindMissingSweep, Table: table, NativeID: id, Before: before, Previous: at(prev)}
	}
	reappeared := func(table, id, after string, exit models.AssetsSyncRun) assetstest.WantChange {
		return assetstest.WantChange{Kind: changes.KindReappeared, Table: table, NativeID: id, After: after, Previous: at(exit)}
	}
	updated := func(table, id, before, after string, fields []string, prev models.AssetsSyncRun) assetstest.WantChange {
		return assetstest.WantChange{Kind: changes.KindUpdated, Table: table, NativeID: id, Before: before, After: after, ChangedFields: fields, Previous: at(prev)}
	}
	check := func(r map[string]models.AssetsSyncRun, rt string, wants ...assetstest.WantChange) {
		t.Helper()
		assetstest.RequireRunChanges(t, gdb, r[rt], wants...)
	}

	// 1. Empty first success: the baseline of every unit, no rows.
	r1 := round("empty")
	for _, rt := range []string{"instance", "network", "database", "security_group"} {
		check(r1, rt)
	}

	// 2. Populated: every fetched resource is first_seen with its projection.
	r2 := round("base")
	check(r2, "instance", firstSeen(instances, "i-a", proj["i-a"]), firstSeen(instances, "i-b", proj["i-b"]), firstSeen(instances, "i-c", proj["i-c"]))
	check(r2, "network", firstSeen(vpcs, "vpc-a", ""), firstSeen(vpcs, "vpc-b", ""), firstSeen(vswitches, "vsw-a", ""))
	check(r2, "database", firstSeen(databases, "rm-a", proj["rm-a"]), firstSeen(databases, "rm-b", proj["rm-b"]))
	check(r2, "security_group", firstSeen(groups, "sg-a", ""))

	// 3. Changed: instance and database governed fields change; one
	// instance, one VPC and one database are replaced. VSwitches stay as
	// they are, and the renamed security group is a rename-only control: it
	// changes no projected field and records nothing.
	r3 := round("changed")
	check(r3, "instance",
		updated(instances, "i-a", proj["i-a"], proj["i-a changed"], []string{"addresses", "status"}, r2["instance"]),
		missing(instances, "i-c", proj["i-c"], r2["instance"]),
		firstSeen(instances, "i-d", proj["i-d"]))
	check(r3, "network", missing(vpcs, "vpc-b", "", r2["network"]), firstSeen(vpcs, "vpc-c", ""))
	check(r3, "database",
		updated(databases, "rm-a", proj["rm-a"], proj["rm-a changed"], []string{"engine_version", "publicly_accessible"}, r2["database"]),
		missing(databases, "rm-b", proj["rm-b"], r2["database"]),
		firstSeen(databases, "rm-c", proj["rm-c"]))
	check(r3, "security_group")

	// 4. Empty: every live resource disappears with its last projection.
	r4 := round("empty")
	check(r4, "instance", missing(instances, "i-a", proj["i-a changed"], r3["instance"]), missing(instances, "i-b", proj["i-b"], r3["instance"]), missing(instances, "i-d", proj["i-d"], r3["instance"]))
	check(r4, "network", missing(vpcs, "vpc-a", "", r3["network"]), missing(vpcs, "vpc-c", "", r3["network"]), missing(vswitches, "vsw-a", "", r3["network"]))
	check(r4, "database", missing(databases, "rm-a", proj["rm-a changed"], r3["database"]), missing(databases, "rm-c", proj["rm-c"], r3["database"]))
	check(r4, "security_group", missing(groups, "sg-a", "", r3["security_group"]))

	// 5. Populated again: tombstones reappear, bound to their own exits.
	r5 := round("base")
	check(r5, "instance", reappeared(instances, "i-a", proj["i-a"], r4["instance"]), reappeared(instances, "i-b", proj["i-b"], r4["instance"]), reappeared(instances, "i-c", proj["i-c"], r3["instance"]))
	check(r5, "network", reappeared(vpcs, "vpc-a", "", r4["network"]), reappeared(vpcs, "vpc-b", "", r3["network"]), reappeared(vswitches, "vsw-a", "", r4["network"]))
	check(r5, "database", reappeared(databases, "rm-a", proj["rm-a"], r4["database"]), reappeared(databases, "rm-b", proj["rm-b"], r3["database"]))
	check(r5, "security_group", reappeared(groups, "sg-a", "", r4["security_group"]))

	var total int64
	require.NoError(t, gdb.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", row.ID).Count(&total).Error)
	require.EqualValues(t, 9+8+9+9, total, "every change row belongs to one of the checked runs")
}

// sdkRecordingResponse overrides the shared Aliyun SDK fixtures for one
// recording round. "base" keeps the fixtures, "empty" returns complete empty
// lists for every table and "changed" edits governed fields, replaces one
// instance, VPC and database, keeps the VSwitches and renames the security
// group only.
func sdkRecordingResponse(mode string, r *http.Request) (string, bool) {
	action := r.Header.Get("x-acs-action")
	page2 := r.FormValue("PageNumber") == "2"
	switch mode {
	case "empty":
		switch action {
		case "DescribeInstances":
			return `{"PageNumber":1,"PageSize":2,"TotalCount":0,"Instances":{"Instance":[]}}`, true
		case "DescribeVpcs":
			return `{"PageNumber":1,"PageSize":50,"TotalCount":0,"Vpcs":{"Vpc":[]}}`, true
		case "DescribeVSwitches":
			return `{"PageNumber":1,"PageSize":50,"TotalCount":0,"VSwitches":{"VSwitch":[]}}`, true
		case "DescribeDBInstances":
			return `{"PageNumber":1,"PageRecordCount":0,"TotalRecordCount":0,"Items":{"DBInstance":[]}}`, true
		case "DescribeSecurityGroups":
			return `{"PageNumber":1,"PageSize":100,"TotalCount":0,"SecurityGroups":{"SecurityGroup":[]}}`, true
		}
	case "changed":
		switch {
		case action == "DescribeInstances" && page2:
			return strings.Replace(secondInstances, `"i-c"`, `"i-d"`, 1), true
		case action == "DescribeInstances":
			return strings.Replace(firstInstances, `"Status":"Stopped"`, `"Status":"Running"`, 1), true
		case action == "DescribeNetworkInterfaces" && r.FormValue("InstanceId") == "i-a":
			return strings.Replace(firstNICs, "198.51.100.11", "198.51.100.12", 1), true
		case action == "DescribeVpcs" && page2:
			return strings.Replace(secondVPCs, `"vpc-b"`, `"vpc-c"`, 1), true
		case action == "DescribeVpcs":
			return strings.Replace(firstVPCs, `"network-a"`, `"network-renamed"`, 1), true
		case action == "DescribeSecurityGroups":
			return strings.Replace(sgList, `"synthetic group"`, `"renamed group"`, 1), true
		case action == "DescribeDBInstances" && page2:
			return strings.Replace(dbList2, `"rm-b"`, `"rm-c"`, 1), true
		case action == "DescribeDBInstanceAttribute" && r.FormValue("DBInstanceId") == "rm-a":
			return strings.Replace(dbAttribute, `"EngineVersion":"8.0"`, `"EngineVersion":"8.0.36"`, 1), true
		case action == "DescribeDBInstanceAttribute" && r.FormValue("DBInstanceId") == "rm-c":
			return `{"Items":{"DBInstanceAttribute":[{"DBInstanceId":"rm-c","Engine":"PostgreSQL","EngineVersion":"17"}]}}`, true
		case action == "DescribeDBInstanceNetInfo" && r.FormValue("DBInstanceId") == "rm-a":
			return `{"DBInstanceNetInfos":{"DBInstanceNetInfo":[{"ConnectionString":"internal.example","Port":"3306","IPType":"Private"}]}}`, true
		}
	}
	return "", false
}
