//go:build dbtest

package gcp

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

// TestChangesSDKRecording drives every GCP unit through the production
// Provider (Plan and the SDK-backed Fetch over the HTTP transport seam), the
// real engine, fence, PublishSnapshot and an enabled change recorder. Rounds:
// empty baseline, populated (first_seen), changed (updated, missing_sweep and
// first_seen in one sweep), empty for every table (missing_sweep) and
// populated again (reappeared). Interval, gap, cascade and fault cases stay in the scripted
// matrix (TestChangesEngineGCP).
func TestChangesSDKRecording(t *testing.T) {
	gdb, row := setupPersistence(t)
	row.EnabledRegions = models.StringArray{"us-central1"}
	require.NoError(t, gdb.Model(&row).Update("enabled_regions", row.EnabledRegions).Error)
	key, private := fixtureKey(t)

	mode := "empty"
	transport, _ := fixtureTransport(t, private, func(r *http.Request) (int, string) {
		body, ok := gcpRecordingResponse(mode, r.URL.Path)
		if !ok {
			t.Errorf("unexpected API %s", r.URL.Path)
			return 500, `{}`
		}
		return 200, body
	})
	registry, err := assetsync.NewRegistry(New(Options{Transport: transport}))
	require.NoError(t, err)
	engine := assetsync.NewProviderEngine(gdb, runs.NewRepo(gdb), registry, &engineConsumer{raw: key.ServiceAccountJSON}, time.Second, time.Minute)
	engine.SetChangeRecorder(changes.NewRecorder(true))
	round := func(m string) map[string]models.AssetsSyncRun {
		t.Helper()
		mode = m
		require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
		out := assetstest.LatestRound(t, gdb, row.ID)
		require.Len(t, out, 5)
		return out
	}

	const (
		networks  = "gcp_networks"
		firewalls = "gcp_firewalls"
		subnets   = "gcp_subnets"
		databases = "gcp_databases"
		instances = "gcp_instances"
	)
	proj := map[string]string{
		"201":                `{"status":"RUNNING","addresses":["10.0.0.2","203.0.113.5"]}`,
		"201 changed":        `{"status":"TERMINATED","addresses":["10.0.0.2"]}`,
		"202":                `{"status":"TERMINATED","addresses":[]}`,
		"203":                `{"status":"RUNNING","addresses":["10.0.0.9"]}`,
		"central-db":         `{"publicly_accessible":true,"engine_version":"POSTGRES_16"}`,
		"central-db changed": `{"publicly_accessible":null,"engine_version":"POSTGRES_17"}`,
		"plain-db":           `{"publicly_accessible":null,"engine_version":"MYSQL_8_0"}`,
		"new-db":             `{"publicly_accessible":null,"engine_version":"MYSQL_8_4"}`,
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
	for _, rt := range []string{"network", "firewall", "subnet", "database", "instance"} {
		check(r1, rt)
	}

	// 2. Populated: every in-scope resource is first_seen with its
	// projection; the europe-west1 database is outside the enabled region.
	r2 := round("base")
	check(r2, "network", firstSeen(networks, "1", ""), firstSeen(networks, "2", ""))
	check(r2, "firewall", firstSeen(firewalls, "999", ""))
	check(r2, "subnet", firstSeen(subnets, "101", ""))
	check(r2, "database", firstSeen(databases, "central-db", proj["central-db"]), firstSeen(databases, "plain-db", proj["plain-db"]))
	check(r2, "instance", firstSeen(instances, "201", proj["201"]), firstSeen(instances, "202", proj["202"]))

	// 3. Changed: instance and database governed fields change; one network,
	// subnet, database and instance are replaced. The renamed firewall is a
	// rename-only control: it changes no projected field and records
	// nothing.
	r3 := round("changed")
	check(r3, "network", missing(networks, "2", "", r2["network"]), firstSeen(networks, "3", ""))
	check(r3, "firewall")
	check(r3, "subnet", missing(subnets, "101", "", r2["subnet"]), firstSeen(subnets, "102", ""))
	check(r3, "database",
		updated(databases, "central-db", proj["central-db"], proj["central-db changed"], []string{"engine_version", "publicly_accessible"}, r2["database"]),
		missing(databases, "plain-db", proj["plain-db"], r2["database"]),
		firstSeen(databases, "new-db", proj["new-db"]))
	check(r3, "instance",
		updated(instances, "201", proj["201"], proj["201 changed"], []string{"addresses", "status"}, r2["instance"]),
		missing(instances, "202", proj["202"], r2["instance"]),
		firstSeen(instances, "203", proj["203"]))

	// 4. Empty: every live resource disappears with its last projection.
	r4 := round("empty")
	check(r4, "network", missing(networks, "1", "", r3["network"]), missing(networks, "3", "", r3["network"]))
	check(r4, "firewall", missing(firewalls, "999", "", r3["firewall"]))
	check(r4, "subnet", missing(subnets, "102", "", r3["subnet"]))
	check(r4, "database", missing(databases, "central-db", proj["central-db changed"], r3["database"]), missing(databases, "new-db", proj["new-db"], r3["database"]))
	check(r4, "instance", missing(instances, "201", proj["201 changed"], r3["instance"]), missing(instances, "203", proj["203"], r3["instance"]))

	// 5. Populated again: tombstones reappear, bound to their own exits.
	r5 := round("base")
	check(r5, "network", reappeared(networks, "1", "", r4["network"]), reappeared(networks, "2", "", r3["network"]))
	check(r5, "firewall", reappeared(firewalls, "999", "", r4["firewall"]))
	check(r5, "subnet", reappeared(subnets, "101", "", r3["subnet"]))
	check(r5, "database", reappeared(databases, "central-db", proj["central-db"], r4["database"]), reappeared(databases, "plain-db", proj["plain-db"], r3["database"]))
	check(r5, "instance", reappeared(instances, "201", proj["201"], r4["instance"]), reappeared(instances, "202", proj["202"], r3["instance"]))

	var total int64
	require.NoError(t, gdb.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", row.ID).Count(&total).Error)
	require.EqualValues(t, 8+10+8+8, total, "every change row belongs to one of the checked runs")
}

// gcpRecordingResponse is the Compute and Cloud SQL fixture body of one
// recording round. "base" is a populated project, "empty" complete empty
// lists for every table and "changed" edits governed fields, replaces one
// network, subnet, database and instance and renames the firewall only. The zone catalog is the same in every round.
func gcpRecordingResponse(mode, path string) (string, bool) {
	if strings.HasSuffix(path, "/zones") {
		return `{"items":[{"name":"us-central1-a","region":"regions/us-central1"}]}`, true
	}
	var family string
	switch {
	case strings.HasSuffix(path, "/global/networks"):
		family = "networks"
	case strings.HasSuffix(path, "/global/firewalls"):
		family = "firewalls"
	case strings.HasSuffix(path, "/regions/us-central1/subnetworks"):
		family = "subnets"
	case strings.HasSuffix(path, "/zones/us-central1-a/instances"):
		family = "instances"
	case strings.HasPrefix(path, "/v1/projects/target-project/instances"):
		family = "databases"
	default:
		return "", false
	}
	if mode == "empty" {
		return `{}`, true
	}
	changed := mode == "changed"
	switch family {
	case "networks":
		if changed {
			return `{"items":[{"id":"1","name":"main"},{"id":"3","name":"third"}]}`, true
		}
		return `{"items":[{"id":"1","name":"main"},{"id":"2","name":"other"}]}`, true
	case "firewalls":
		name := "allow-web"
		if changed {
			name = "allow-web-renamed"
		}
		return `{"items":[{"id":"999","name":"` + name + `","network":"global/networks/main","priority":0,"allowed":[{"IPProtocol":"tcp","ports":["80","443"]}]}]}`, true
	case "subnets":
		id := "101"
		if changed {
			id = "102"
		}
		return `{"items":[{"id":"` + id + `","name":"subnet","region":"regions/us-central1","network":"global/networks/main","ipCidrRange":"10.0.0.0/24"}]}`, true
	case "instances":
		if changed {
			return `{"items":[` +
				`{"id":"201","name":"vm","zone":"zones/us-central1-a","status":"TERMINATED","networkInterfaces":[{"network":"global/networks/main","networkIP":"10.0.0.2"}]},` +
				`{"id":"203","name":"vm3","zone":"zones/us-central1-a","status":"RUNNING","networkInterfaces":[{"network":"global/networks/main","networkIP":"10.0.0.9"}]}]}`, true
		}
		return `{"items":[` +
			`{"id":"201","name":"vm","zone":"zones/us-central1-a","status":"RUNNING","networkInterfaces":[{"network":"global/networks/main","networkIP":"10.0.0.2","accessConfigs":[{"natIP":"203.0.113.5"}]}]},` +
			`{"id":"202","name":"vm2","zone":"zones/us-central1-a","status":"TERMINATED"}]}`, true
	default:
		east := `{"name":"east-db","project":"target-project","region":"europe-west1","databaseVersion":"MYSQL_8_0"}`
		if changed {
			return `{"items":[` +
				`{"name":"central-db","project":"target-project","region":"us-central1","databaseVersion":"POSTGRES_17","ipAddresses":[{"type":"PRIVATE","ipAddress":"10.0.0.3"}]},` +
				`{"name":"new-db","project":"target-project","region":"us-central1","databaseVersion":"MYSQL_8_4","ipAddresses":[{"type":"PRIVATE","ipAddress":"10.0.0.5"}]},` + east + `]}`, true
		}
		return `{"items":[` +
			`{"name":"central-db","project":"target-project","region":"us-central1","databaseVersion":"POSTGRES_16","ipAddresses":[{"type":"PRIMARY","ipAddress":"203.0.113.7"},{"type":"PRIVATE","ipAddress":"10.0.0.3"}]},` +
			`{"name":"plain-db","project":"target-project","region":"us-central1","databaseVersion":"MYSQL_8_0","ipAddresses":[{"type":"PRIVATE","ipAddress":"10.0.0.4"}]},` + east + `]}`, true
	}
}
