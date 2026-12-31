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
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
	requireBaseSentinels := func() {
		t.Helper()
		require.Equal(t, aliyunRefRow{FirewallRefs: refText("{sg-sentinel-a,sg-sentinel-b}"), Live: true}, readAliyunRefs(t, gdb, instances, "instance_id", "i-a"))
		require.Equal(t, aliyunRefRow{FirewallRefs: refText("{}"), Live: true}, readAliyunRefs(t, gdb, instances, "instance_id", "i-b"))
		require.Equal(t, aliyunRefRow{NetworkRef: refText("vpc-sentinel-a"), SubnetRefs: refText("{vsw-sentinel-a,vsw-sentinel-b}"), Live: true}, readAliyunRefs(t, gdb, databases, "database_id", "rm-a"))
		require.Equal(t, aliyunRefRow{NetworkRef: refText(""), SubnetRefs: refText("{}"), Live: true}, readAliyunRefs(t, gdb, databases, "database_id", "rm-b"))
	}
	requireBaseSentinels()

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
	// The changed sentinels are stored, yet produce no changed field above.
	require.Equal(t, aliyunRefRow{FirewallRefs: refText("{sg-sentinel-c}"), Live: true}, readAliyunRefs(t, gdb, instances, "instance_id", "i-a"))
	require.Equal(t, aliyunRefRow{NetworkRef: refText("vpc-sentinel-c"), SubnetRefs: refText("{vsw-sentinel-c}"), Live: true}, readAliyunRefs(t, gdb, databases, "database_id", "rm-a"))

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
	requireBaseSentinels()

	// 6. Malformed sentinels fail the instance and database units with the
	// fixed 43210 text; nothing is published, so the stored refs survive.
	mode = "malformed"
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	r6 := latestRoundRuns(t, gdb, row.ID)
	require.Len(t, r6, 4)
	for rt, run := range r6 {
		if rt == "instance" || rt == "database" {
			require.Equal(t, "failed", run.Status, rt)
			require.EqualValues(t, errs.CodeAssetsUnexpectedResponse, run.ErrorCode, rt)
			require.Equal(t, "cloud API returned an unexpected response", run.Error, rt)
		} else {
			require.Equal(t, "success", run.Status, rt)
		}
		require.NotContains(t, run.Error, "sentinel")
	}
	requireBaseSentinels()
	for _, kind := range []string{"instance", "database"} {
		_, err := provider.Fetch(context.Background(), fixtureUnit(kind), fixtureKey())
		requireUnexpectedResponse(t, err, "sentinel")
	}

	var total int64
	require.NoError(t, gdb.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", row.ID).Count(&total).Error)
	require.EqualValues(t, 9+8+9+9, total, "every change row belongs to one of the checked runs")
}

// sdkRecordingResponse overrides the shared Aliyun SDK fixtures for one
// recording round. "base" keeps the fixtures, "empty" returns complete empty
// lists for every table and "changed" edits governed fields, replaces one
// instance, VPC and database, keeps the VSwitches and renames the security
// group only; it also changes the instance and database reference sentinels,
// which must be stored without producing a changed field. "malformed" breaks
// one sentinel per unit.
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
			return strings.NewReplacer(`"Status":"Stopped"`, `"Status":"Running"`, `["sg-sentinel-b","sg-sentinel-a"]`, `["sg-sentinel-c"]`).Replace(firstInstances), true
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
		case action == "DescribeDBInstances":
			return strings.NewReplacer(`"vpc-sentinel-a"`, `"vpc-sentinel-c"`, `"vsw-sentinel-b,vsw-sentinel-a"`, `"vsw-sentinel-c"`).Replace(dbList), true
		case action == "DescribeDBInstanceAttribute" && r.FormValue("DBInstanceId") == "rm-a":
			return strings.Replace(dbAttribute, `"EngineVersion":"8.0"`, `"EngineVersion":"8.0.36"`, 1), true
		case action == "DescribeDBInstanceAttribute" && r.FormValue("DBInstanceId") == "rm-c":
			return `{"Items":{"DBInstanceAttribute":[{"DBInstanceId":"rm-c","Engine":"PostgreSQL","EngineVersion":"17"}]}}`, true
		case action == "DescribeDBInstanceNetInfo" && r.FormValue("DBInstanceId") == "rm-a":
			return `{"DBInstanceNetInfos":{"DBInstanceNetInfo":[{"ConnectionString":"internal.example","Port":"3306","IPType":"Private"}]}}`, true
		}
	case "malformed":
		switch {
		case action == "DescribeInstances" && !page2:
			return strings.Replace(firstInstances, `["sg-sentinel-b","sg-sentinel-a"]`, `["sg-sentinel-bad",""]`, 1), true
		case action == "DescribeDBInstances" && !page2:
			return strings.Replace(dbList, `"vsw-sentinel-b,vsw-sentinel-a"`, `"vsw-sentinel-bad,"`, 1), true
		}
	}
	return "", false
}

// sdkEngine runs the production Provider over the shared SDK fixtures, with
// respond overriding individual responses, through the real engine.
func sdkEngine(t *testing.T, respond func(*http.Request) (string, bool)) (*gorm.DB, models.CloudAccount, *assetsync.Engine) {
	t.Helper()
	gdb, row := setupPersistence(t)
	row.EnabledRegions = models.StringArray{"cn-hangzhou"}
	require.NoError(t, gdb.Model(&row).Update("enabled_regions", row.EnabledRegions).Error)
	provider := New(Options{Transport: allFamiliesFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		body, ok := respond(r)
		if ok {
			_, _ = w.Write([]byte(body))
		}
		return ok
	})})
	registry, err := assetsync.NewRegistry(provider)
	require.NoError(t, err)
	return gdb, row, assetsync.NewProviderEngine(gdb, runs.NewRepo(gdb), registry, &engineConsumer{}, time.Second, time.Minute)
}

// latestRoundRuns maps the latest round's unit runs by resource type,
// whatever their status.
func latestRoundRuns(t *testing.T, gdb *gorm.DB, accountID uint64) map[string]models.AssetsSyncRun {
	t.Helper()
	var head models.AssetsSyncRun
	require.NoError(t, gdb.Where("cloud_account_id = ? AND parent_run_id IS NULL", accountID).Order("id DESC").First(&head).Error)
	var children []models.AssetsSyncRun
	require.NoError(t, gdb.Where("parent_run_id = ?", head.ID).Order("id").Find(&children).Error)
	out := map[string]models.AssetsSyncRun{}
	for _, run := range children {
		out[run.ResourceType] = run
	}
	require.Len(t, out, len(children), "one unit per resource type")
	return out
}

// tableText is every row of table as text, ordered by id.
func tableText(t *testing.T, gdb *gorm.DB, table string) []string {
	t.Helper()
	var out []string
	require.NoError(t, gdb.Raw(`SELECT t::text FROM `+table+` t ORDER BY id`).Scan(&out).Error)
	return out
}

// TestAliyunValidationLaterPage: a malformed reference on page 2 fails the
// whole unit, although page 1 changed refs and omitted a live row.
func TestAliyunValidationLaterPage(t *testing.T) {
	mode := "base"
	gdb, row, engine := sdkEngine(t, func(r *http.Request) (string, bool) {
		if mode != "invalid" {
			return "", false
		}
		page2 := r.FormValue("PageNumber") == "2"
		switch action := r.Header.Get("x-acs-action"); {
		case action == "DescribeInstances" && page2:
			return strings.Replace(secondInstances, `"Status":"Running"`, `"Status":"Running","InstanceNetworkType":"vpc","SecurityGroupIds":{"SecurityGroupId":["sg-c",""]}`, 1), true
		case action == "DescribeInstances":
			return strings.NewReplacer(`["sg-sentinel-b","sg-sentinel-a"]`, `["sg-new"]`, `"i-b"`, `"i-e"`).Replace(firstInstances), true
		case action == "DescribeDBInstances" && page2:
			return strings.Replace(dbList2, `"rm-b"`, `"rm-b","VpcId":"vpc-b","VSwitchId":"vsw-b,"`, 1), true
		case action == "DescribeDBInstances":
			return strings.Replace(dbList, `"vpc-sentinel-a"`, `"vpc-new"`, 1), true
		}
		return "", false
	})
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	instancesBefore, databasesBefore := tableText(t, gdb, "aliyun_instances"), tableText(t, gdb, "aliyun_databases")
	require.Len(t, instancesBefore, 3)
	require.Len(t, databasesBefore, 2)

	mode = "invalid"
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	round := latestRoundRuns(t, gdb, row.ID)
	for _, rt := range []string{"instance", "database"} {
		require.Equal(t, "failed", round[rt].Status, rt)
		require.EqualValues(t, errs.CodeAssetsUnexpectedResponse, round[rt].ErrorCode, rt)
		require.Equal(t, "cloud API returned an unexpected response", round[rt].Error, rt)
	}
	require.Equal(t, instancesBefore, tableText(t, gdb, "aliyun_instances"), "no partial publication and no deletion")
	require.Equal(t, databasesBefore, tableText(t, gdb, "aliyun_databases"), "no partial publication and no deletion")
	require.Equal(t, aliyunRefRow{FirewallRefs: refText("{sg-sentinel-a,sg-sentinel-b}"), Live: true}, readAliyunRefs(t, gdb, "aliyun_instances", "instance_id", "i-a"))
	require.True(t, readAliyunRefs(t, gdb, "aliyun_instances", "instance_id", "i-b").Live)
	require.Equal(t, aliyunRefRow{NetworkRef: refText("vpc-sentinel-a"), SubnetRefs: refText("{vsw-sentinel-a,vsw-sentinel-b}"), Live: true}, readAliyunRefs(t, gdb, "aliyun_databases", "database_id", "rm-a"))
}

// TestAliyunRefsNotProjected: a republish that changes only reference
// columns stores them and records no change rows; a control round that
// changes projected fields on the same harness is recorded.
func TestAliyunRefsNotProjected(t *testing.T) {
	mode := "base"
	gdb, row, engine := sdkEngine(t, func(r *http.Request) (string, bool) {
		if mode == "base" {
			return "", false
		}
		page2 := r.FormValue("PageNumber") == "2"
		switch action := r.Header.Get("x-acs-action"); {
		case action == "DescribeInstances" && !page2:
			refs := strings.Replace(firstInstances, `["sg-sentinel-b","sg-sentinel-a"]`, `["sg-other"]`, 1)
			if mode == "control" {
				refs = strings.Replace(refs, `"Status":"Stopped"`, `"Status":"Running"`, 1)
			}
			return refs, true
		case action == "DescribeDBInstances" && page2:
			return strings.Replace(dbList2, `"rm-b"`, `"rm-b","VpcId":"vpc-b","VSwitchId":"vsw-b"`, 1), true
		case action == "DescribeDBInstances":
			return strings.NewReplacer(`"vpc-sentinel-a"`, `"vpc-other"`, `"vsw-sentinel-b,vsw-sentinel-a"`, `"vsw-other"`).Replace(dbList), true
		case action == "DescribeDBInstanceAttribute" && mode == "control" && r.FormValue("DBInstanceId") == "rm-a":
			return strings.Replace(dbAttribute, `"EngineVersion":"8.0"`, `"EngineVersion":"8.0.36"`, 1), true
		}
		return "", false
	})
	engine.SetChangeRecorder(changes.NewRecorder(true))
	count := func() int64 {
		t.Helper()
		var n int64
		require.NoError(t, gdb.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", row.ID).Count(&n).Error)
		return n
	}
	run := func(m string) {
		t.Helper()
		mode = m
		require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	}

	// The first success is the baseline and records nothing.
	run("base")
	baseline := count()

	run("refs")
	require.Equal(t, aliyunRefRow{FirewallRefs: refText("{sg-other}"), Live: true}, readAliyunRefs(t, gdb, "aliyun_instances", "instance_id", "i-a"))
	require.Equal(t, aliyunRefRow{NetworkRef: refText("vpc-other"), SubnetRefs: refText("{vsw-other}"), Live: true}, readAliyunRefs(t, gdb, "aliyun_databases", "database_id", "rm-a"))
	require.Equal(t, aliyunRefRow{NetworkRef: refText("vpc-b"), SubnetRefs: refText("{vsw-b}"), Live: true}, readAliyunRefs(t, gdb, "aliyun_databases", "database_id", "rm-b"))
	require.Equal(t, baseline, count(), "reference columns produce no change rows")

	run("control")
	require.Equal(t, baseline+2, count(), "recording is on: one instance and one database update")
}
