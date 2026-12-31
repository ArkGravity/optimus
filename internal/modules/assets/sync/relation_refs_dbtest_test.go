//go:build dbtest

package sync

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"
)

// refRow is one asset row's reference columns as stored text, so NULL, an
// empty string and an empty array stay distinct and comparisons are
// byte-exact.
type refRow struct {
	NetworkRef   *string
	SubnetRefs   *string
	FirewallRefs *string
	Live         bool
}

func readInstanceRefs(t *testing.T, gdb *gorm.DB, accountID uint64, id string) refRow {
	t.Helper()
	var row refRow
	require.NoError(t, gdb.Raw(`SELECT firewall_refs::text AS firewall_refs, deleted_at IS NULL AS live
FROM aws_instances WHERE cloud_account_id = ? AND instance_id = ?`, accountID, id).Scan(&row).Error)
	return row
}

func readDatabaseRefs(t *testing.T, gdb *gorm.DB, accountID uint64, id string) refRow {
	t.Helper()
	var row refRow
	require.NoError(t, gdb.Raw(`SELECT network_ref, subnet_refs::text AS subnet_refs, firewall_refs::text AS firewall_refs, deleted_at IS NULL AS live
FROM aws_databases WHERE cloud_account_id = ? AND db_instance_id = ?`, accountID, id).Scan(&row).Error)
	return row
}

func text(s string) *string { return &s }

func TestUpsertInstancesWritesRefs(t *testing.T) {
	gdb, account := setupSweepDB(t)
	ctx := context.Background()
	const region = "us-east-1"
	at := time.Now().UTC().Truncate(time.Microsecond)
	publish := func(refs models.StringArray, ids ...string) {
		t.Helper()
		at = at.Add(time.Second)
		items := make([]models.AWSInstance, len(ids))
		for i, id := range ids {
			items[i] = models.AWSInstance{InstanceID: id, FirewallRefs: refs}
		}
		_, err := UpsertInstances(ctx, gdb, account.ID, region, at, items)
		require.NoError(t, err)
	}

	publish(models.StringArray{"sg-a"}, "i-1")
	require.Equal(t, refRow{FirewallRefs: text("{sg-a}"), Live: true}, readInstanceRefs(t, gdb, account.ID, "i-1"), "insert")

	publish(models.StringArray{"sg-a", "sg-b"}, "i-1")
	require.Equal(t, refRow{FirewallRefs: text("{sg-a,sg-b}"), Live: true}, readInstanceRefs(t, gdb, account.ID, "i-1"), "conflict update")

	publish(models.StringArray{}, "i-other")
	require.Equal(t, refRow{FirewallRefs: text("{sg-a,sg-b}"), Live: false}, readInstanceRefs(t, gdb, account.ID, "i-1"), "soft-deleted by the sweep")

	publish(models.StringArray{}, "i-1")
	require.Equal(t, refRow{FirewallRefs: text("{}"), Live: true}, readInstanceRefs(t, gdb, account.ID, "i-1"), "reactivation")
}

func TestUpsertDatabasesWritesRefs(t *testing.T) {
	gdb, account := setupSweepDB(t)
	ctx := context.Background()
	const region = "us-east-1"
	at := time.Now().UTC().Truncate(time.Microsecond)
	publish := func(network string, subnets, firewalls models.StringArray, ids ...string) {
		t.Helper()
		at = at.Add(time.Second)
		items := make([]models.AWSDatabase, len(ids))
		for i, id := range ids {
			items[i] = models.AWSDatabase{DBInstanceID: id, NetworkRef: text(network), SubnetRefs: subnets, FirewallRefs: firewalls}
		}
		_, err := UpsertDatabases(ctx, gdb, account.ID, region, at, items)
		require.NoError(t, err)
	}

	publish("vpc-1", models.StringArray{"subnet-a"}, models.StringArray{"sg-a"}, "db-1")
	require.Equal(t, refRow{NetworkRef: text("vpc-1"), SubnetRefs: text("{subnet-a}"), FirewallRefs: text("{sg-a}"), Live: true}, readDatabaseRefs(t, gdb, account.ID, "db-1"), "insert")

	publish("vpc-2", models.StringArray{"subnet-a", "subnet-b"}, models.StringArray{"sg-a", "sg-b"}, "db-1")
	require.Equal(t, refRow{NetworkRef: text("vpc-2"), SubnetRefs: text("{subnet-a,subnet-b}"), FirewallRefs: text("{sg-a,sg-b}"), Live: true}, readDatabaseRefs(t, gdb, account.ID, "db-1"), "conflict update")

	publish("", models.StringArray{}, models.StringArray{}, "db-other")
	require.Equal(t, refRow{NetworkRef: text("vpc-2"), SubnetRefs: text("{subnet-a,subnet-b}"), FirewallRefs: text("{sg-a,sg-b}"), Live: false}, readDatabaseRefs(t, gdb, account.ID, "db-1"), "soft-deleted by the sweep")

	publish("", models.StringArray{}, models.StringArray{}, "db-1")
	require.Equal(t, refRow{NetworkRef: text(""), SubnetRefs: text("{}"), FirewallRefs: text("{}"), Live: true}, readDatabaseRefs(t, gdb, account.ID, "db-1"), "reactivation")
}

// refsEnv drives the real engine over one AWS instance unit and one AWS
// database unit. Each Fetch runs the real EC2/RDS fetchers against scripted
// HTTP pages, and each Publish runs the real AWS publishers.
type refsEnv struct {
	t         *testing.T
	gdb       *gorm.DB
	row       *models.CloudAccount
	engine    *Engine
	mu        stdsync.Mutex
	ec2Pages  []string
	rdsPages  []string
	publishes atomic.Int32
}

// pageHandler serves pages[0] for a request without a pagination token and
// pages[n] for the token "page-n".
func pageHandler(t *testing.T, mu *stdsync.Mutex, pages *[]string, tokenField string) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if err := request.ParseForm(); err != nil {
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		index := 0
		if token := request.Form.Get(tokenField); token != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(token, "page-"))
			if err != nil {
				t.Errorf("unexpected %s %q", tokenField, token)
				http.Error(writer, "bad token", http.StatusBadRequest)
				return
			}
			index = n
		}
		mu.Lock()
		current := *pages
		mu.Unlock()
		if index >= len(current) {
			t.Errorf("page %d of %d requested", index, len(current))
			http.Error(writer, "no page", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/xml")
		_, _ = writer.Write([]byte(current[index]))
	}
}

func newRefsEnv(t *testing.T) *refsEnv {
	t.Helper()
	env := &refsEnv{t: t}
	ec2Client := newEC2Client(t, pageHandler(t, &env.mu, &env.ec2Pages, "NextToken"))
	rdsServer := httptestNewServer(t, pageHandler(t, &env.mu, &env.rdsPages, "Marker"))
	rdsClient := rds.NewFromConfig(awsTestConfig(), func(options *rds.Options) {
		options.BaseEndpoint = aws.String(rdsServer.URL)
	})
	instanceUnit, databaseUnit := regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1")
	instanceUnit.Budget, databaseUnit.Budget = 30*time.Second, 30*time.Second
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{instanceUnit, databaseUnit}), fetch: func(ctx context.Context, unit Unit, _ *credentials.CloudKey) (Snapshot, error) {
		clients := &Clients{EC2: ec2Client, RDS: rdsClient}
		accountID, region, sweepAt := unit.Scope.AccountID, unit.Region, unit.SweepAt
		switch unit.ResourceType {
		case "instance":
			items, err := (EC2Fetcher{}).FetchInstances(ctx, clients)
			if err != nil {
				return Snapshot{}, err
			}
			return Snapshot{Complete: true, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
				env.publishes.Add(1)
				deleted, err := UpsertInstancesTx(ctx, tx, accountID, region, sweepAt, items)
				return Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
			}}, nil
		case "database":
			items, err := (RDSFetcher{}).FetchDatabases(ctx, clients)
			if err != nil {
				return Snapshot{}, err
			}
			return Snapshot{Complete: true, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
				env.publishes.Add(1)
				deleted, err := UpsertDatabasesTx(ctx, tx, accountID, region, sweepAt, items)
				return Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
			}}, nil
		}
		t.Errorf("unexpected unit %q", unit.ResourceType)
		return Snapshot{}, errs.UnexpectedResponse()
	}}
	env.gdb, env.row, env.engine, _ = setupScopedEngine(t, p)
	return env
}

func (env *refsEnv) script(ec2Pages, rdsPages []string) {
	env.mu.Lock()
	defer env.mu.Unlock()
	env.ec2Pages, env.rdsPages = ec2Pages, rdsPages
}

func (env *refsEnv) run() error {
	return env.engine.RunAccount(context.Background(), env.row.ID, "cron", nil)
}

// rowsText is every row of table as text, ordered by id.
func rowsText(t *testing.T, gdb *gorm.DB, table string) []string {
	t.Helper()
	var out []string
	require.NoError(t, gdb.Raw(`SELECT t::text FROM `+table+` t ORDER BY id`).Scan(&out).Error)
	return out
}

func ec2RefsPage(index, last int, id string, groupIDs ...string) string {
	next := ""
	if index < last {
		next = "page-" + strconv.Itoa(index+1)
	}
	return describeInstancesGroupsPage(next, id, groupIDs...)
}

type rdsRefsItem struct {
	id, engineVersion, vpc string
	subnets, groups        []string
}

func rdsRefsPage(index, last int, item rdsRefsItem) string {
	next := ""
	if index < last {
		next = "page-" + strconv.Itoa(index+1)
	}
	body := `<DBInstanceIdentifier>` + item.id + `</DBInstanceIdentifier><EngineVersion>` + item.engineVersion + `</EngineVersion>`
	if item.vpc != "" {
		body += `<DBSubnetGroup><DBSubnetGroupName>g</DBSubnetGroupName><VpcId>` + item.vpc + `</VpcId><Subnets>`
		for _, s := range item.subnets {
			body += `<Subnet><SubnetIdentifier>` + s + `</SubnetIdentifier></Subnet>`
		}
		body += `</Subnets></DBSubnetGroup>`
	}
	body += `<VpcSecurityGroups>`
	for _, g := range item.groups {
		body += `<VpcSecurityGroupMembership><VpcSecurityGroupId>` + g + `</VpcSecurityGroupId></VpcSecurityGroupMembership>`
	}
	return describeDBInstancesPage(next, body+`</VpcSecurityGroups>`)
}

func TestRefsUnchangedOnFailedUnit(t *testing.T) {
	env := newRefsEnv(t)
	env.script(
		[]string{ec2RefsPage(0, 1, "i-keep", "sg-b", "sg-a"), ec2RefsPage(1, 1, "i-gone", "sg-c")},
		[]string{
			rdsRefsPage(0, 1, rdsRefsItem{id: "db-keep", engineVersion: "8.0.35", vpc: "vpc-1", subnets: []string{"subnet-a"}, groups: []string{"sg-1"}}),
			rdsRefsPage(1, 1, rdsRefsItem{id: "db-gone", engineVersion: "8.0.35"}),
		},
	)
	require.NoError(t, env.run())
	require.Equal(t, refRow{FirewallRefs: text("{sg-a,sg-b}"), Live: true}, readInstanceRefs(t, env.gdb, env.row.ID, "i-keep"))
	require.Equal(t, refRow{NetworkRef: text("vpc-1"), SubnetRefs: text("{subnet-a}"), FirewallRefs: text("{sg-1}"), Live: true}, readDatabaseRefs(t, env.gdb, env.row.ID, "db-keep"))
	require.Equal(t, refRow{NetworkRef: text(""), SubnetRefs: text("{}"), FirewallRefs: text("{}"), Live: true}, readDatabaseRefs(t, env.gdb, env.row.ID, "db-gone"))
	instancesBefore, databasesBefore := rowsText(t, env.gdb, "aws_instances"), rowsText(t, env.gdb, "aws_databases")
	env.publishes.Store(0)

	// Page 1 changes refs and omits the *-gone rows; the later page is
	// invalid, so the whole unit fails before publishing.
	env.script(
		[]string{ec2RefsPage(0, 2, "i-keep", "sg-z"), ec2RefsPage(1, 2, "i-new", "sg-n"), ec2RefsPage(2, 2, "i-bad", "")},
		[]string{
			rdsRefsPage(0, 2, rdsRefsItem{id: "db-keep", engineVersion: "8.0.35", vpc: "vpc-9", subnets: []string{"subnet-z"}, groups: []string{"sg-9"}}),
			rdsRefsPage(1, 2, rdsRefsItem{id: "db-new", engineVersion: "8.0.35"}),
			rdsRefsPage(2, 2, rdsRefsItem{id: "db-bad", engineVersion: "8.0.35", groups: []string{""}}),
		},
	)
	require.Error(t, env.run())
	for _, resourceType := range []string{"instance", "database"} {
		run := unitRun(t, env.gdb, resourceType)
		requireStored(t, run, errs.CodeAssetsUnexpectedResponse, "cloud API returned an unexpected response")
	}
	require.Zero(t, env.publishes.Load(), "nothing published")
	require.Equal(t, instancesBefore, rowsText(t, env.gdb, "aws_instances"), "instance rows and refs byte-identical, nothing soft-deleted")
	require.Equal(t, databasesBefore, rowsText(t, env.gdb, "aws_databases"), "database rows and refs byte-identical, nothing soft-deleted")
	require.True(t, readInstanceRefs(t, env.gdb, env.row.ID, "i-gone").Live)
	require.True(t, readDatabaseRefs(t, env.gdb, env.row.ID, "db-gone").Live)
}

func TestRefsNotProjected(t *testing.T) {
	env := newRefsEnv(t)
	env.engine.SetChangeRecorder(changes.NewRecorder(true))
	countChanges := func() int64 {
		t.Helper()
		var n int64
		require.NoError(t, env.gdb.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", env.row.ID).Count(&n).Error)
		return n
	}
	round := func(groups []string, vpc string, subnets, dbGroups []string, engineVersion string) {
		t.Helper()
		env.script(
			[]string{ec2RefsPage(0, 0, "i-1", groups...)},
			[]string{rdsRefsPage(0, 0, rdsRefsItem{id: "db-1", engineVersion: engineVersion, vpc: vpc, subnets: subnets, groups: dbGroups})},
		)
		require.NoError(t, env.run())
	}

	round([]string{"sg-a"}, "vpc-1", []string{"subnet-a"}, []string{"sg-1"}, "8.0.35")
	baseline := countChanges()

	// Only the references differ: the republish records nothing.
	round([]string{"sg-a", "sg-b"}, "vpc-2", []string{"subnet-b"}, []string{"sg-2"}, "8.0.35")
	require.Equal(t, refRow{FirewallRefs: text("{sg-a,sg-b}"), Live: true}, readInstanceRefs(t, env.gdb, env.row.ID, "i-1"), "the republish wrote the new refs")
	require.Equal(t, refRow{NetworkRef: text("vpc-2"), SubnetRefs: text("{subnet-b}"), FirewallRefs: text("{sg-2}"), Live: true}, readDatabaseRefs(t, env.gdb, env.row.ID, "db-1"))
	require.Equal(t, baseline, countChanges(), "reference columns produce no change rows")

	// Control: a projected field change on the same harness is recorded.
	round([]string{"sg-a", "sg-b"}, "vpc-2", []string{"subnet-b"}, []string{"sg-2"}, "8.0.36")
	require.Equal(t, baseline+1, countChanges(), "recording is on")
}
