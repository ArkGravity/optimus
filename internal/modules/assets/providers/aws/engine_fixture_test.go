//go:build dbtest

package aws_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

const fixtureRegion = "us-east-1"

type countingConsumer struct {
	mu       stdsync.Mutex
	purposes []string
	keys     []*credentials.CloudKey
}

func (c *countingConsumer) GetCloudKey(_ context.Context, _ uint64, purpose string) (*credentials.CloudKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := &credentials.CloudKey{Provider: "aws", AuthType: "access_key", AccessKeyID: "access", SecretAccessKey: "secret"}
	c.purposes = append(c.purposes, purpose)
	c.keys = append(c.keys, key)
	return key, nil
}

type countingFactory struct {
	calls int
	err   error
}

func (f *countingFactory) For(context.Context, *credentials.CloudKey, string, time.Duration) (*assetsync.Clients, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return &assetsync.Clients{}, nil
}

type fixedIdentity struct{}

func (fixedIdentity) AccountID(context.Context, *credentials.CloudKey, string) (string, error) {
	return "111111111111", nil
}

func newFixtureEngine(gdb *gorm.DB, factory assetsync.ClientFactory, fetcher *awstest.Fetcher, consumer assetsync.CloudKeyConsumer) *assetsync.Engine {
	registry, err := assetsync.NewRegistry(aws.New(aws.Options{ClientFactory: fetcher.WrapFactory(factory), Fetcher: fetcher, RequestTimeout: time.Second, Identity: fixedIdentity{}}))
	if err != nil {
		panic(err)
	}
	return assetsync.NewProviderEngine(gdb, runs.NewRepo(gdb), registry, consumer, time.Second, assetsync.DefaultAccountTimeout)
}

func setupEngine(t *testing.T, fetcher *awstest.Fetcher) (*gorm.DB, *models.CloudAccount, *assetsync.Engine, *countingConsumer, *countingFactory) {
	t.Helper()
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "engine-key-"+t.Name())
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "engine-account-"+t.Name(), fixtureRegion)
	consumer := &countingConsumer{}
	factory := &countingFactory{}
	return gdb, account, newFixtureEngine(gdb, factory, fetcher, consumer), consumer, factory
}

// runAtBarrier starts RunAccount, calls during once the instance fetch has
// read its items, then releases it and returns RunAccount's result.
func runAtBarrier(ctx context.Context, t *testing.T, engine *assetsync.Engine, fetcher *awstest.Fetcher, accountID uint64, during func()) error {
	t.Helper()
	reached, release := fetcher.Barrier("instance")
	defer release()
	done := make(chan error, 1)
	go func() { done <- engine.RunAccount(ctx, accountID, "cron", nil) }()
	select {
	case <-reached:
	case err := <-done:
		t.Fatalf("run finished before the instance fetch: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("instance fetch barrier not reached")
	}
	during()
	release()
	// The join deadline is a plain timer, independent of ctx, which a
	// caller may cancel in during.
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("run did not finish after the barrier was released")
		return nil
	}
}

func TestEngineRunAccountUsesFreshCredentialsAndClientsPerSweep(t *testing.T) {
	fetcher := awstest.NewFetcher()
	fetcher.Round("instance", fixtureRegion, []models.AWSInstance{{InstanceID: "i-a"}})
	gdb, account, engine, consumer, factory := setupEngine(t, fetcher)

	require.NoError(t, engine.RunAccount(context.Background(), account.ID, "cron", nil))
	require.Equal(t, 4, factory.calls)
	require.Len(t, consumer.purposes, 5)
	for _, purpose := range consumer.purposes {
		require.True(t, strings.HasPrefix(purpose, "system:assets.sync.cron.account-"), purpose)
	}
	for _, key := range consumer.keys {
		require.Empty(t, key.AccessKeyID)
		require.Empty(t, key.SecretAccessKey)
	}
	var runsFound []models.AssetsSyncRun
	require.NoError(t, gdb.Order("id").Find(&runsFound).Error)
	require.Len(t, runsFound, 5)
	for _, run := range runsFound {
		require.Equal(t, "success", run.Status)
	}
}

func TestEngineFetcherFailureIsSanitizedAndDoesNotSoftDelete(t *testing.T) {
	secretError := errors.New("upstream failed with secret-access-material")
	fetcher := awstest.NewFetcher()
	fetcher.Fail("instance", fixtureRegion, secretError)
	gdb, account, engine, _, _ := setupEngine(t, fetcher)
	dbtest.SeedAWSInstance(t, gdb, account.ID, fixtureRegion, "i-old")

	require.Error(t, engine.RunAccount(context.Background(), account.ID, "cron", nil))
	var run models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = ?", "instance").First(&run).Error)
	require.Equal(t, "failed", run.Status)
	require.NotContains(t, run.Error, "secret-access-material")
	var alive int64
	require.NoError(t, gdb.Model(&models.AWSInstance{}).Where("instance_id = ?", "i-old").Count(&alive).Error)
	require.EqualValues(t, 1, alive)
}

func TestEngineRejectsPublicationWhenPersistenceGateClosesAfterFetch(t *testing.T) {
	fetcher := awstest.NewFetcher()
	fetcher.Round("instance", fixtureRegion, []models.AWSInstance{{InstanceID: "i-new"}})
	gdb, account, engine, _, _ := setupEngine(t, fetcher)

	err := runAtBarrier(context.Background(), t, engine, fetcher, account.ID, func() {
		require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("id = ?", account.ID).Update("enabled", false).Error)
	})
	require.Error(t, err)
	var run models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = ?", "instance").First(&run).Error)
	require.Equal(t, "failed", run.Status)
	var count int64
	require.NoError(t, gdb.Unscoped().Model(&models.AWSInstance{}).Where("instance_id = ?", "i-new").Count(&count).Error)
	require.Zero(t, count)
}

func TestEngineLockedRunWritesOneSkippedRowWithoutCredentialAudit(t *testing.T) {
	gdb, account, engine, consumer, _ := setupEngine(t, awstest.NewFetcher())
	require.True(t, engine.TryLock(account.ID))
	defer engine.Unlock(account.ID)

	require.NoError(t, engine.RunAccount(context.Background(), account.ID, "cron", nil))
	var rows []models.AssetsSyncRun
	require.NoError(t, gdb.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "skipped", rows[0].Status)
	require.Empty(t, consumer.purposes)
}

func TestEngineCancellationFinalizesRunningRunAsFailed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetcher := awstest.NewFetcher()
	fetcher.Fail("instance", fixtureRegion, context.Canceled)
	gdb, account, engine, _, _ := setupEngine(t, fetcher)

	err := runAtBarrier(ctx, t, engine, fetcher, account.ID, cancel)
	require.ErrorIs(t, err, context.Canceled)

	var run models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = ?", "instance").First(&run).Error)
	require.Equal(t, "failed", run.Status)
	require.NotNil(t, run.FinishedAt)
	var running int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("status = ?", "running").Count(&running).Error)
	require.Zero(t, running)
}

func TestEngineFactoryConfigErrorKeepsSafe43107Code(t *testing.T) {
	gdb, account, engine, _, factory := setupEngine(t, awstest.NewFetcher())
	factory.err = apperr.Wrap(errors.New("secret-config-cause"), errs.CodeAssetsAWSConfig, errs.KeyAWSConfig, "failed to load AWS SDK configuration")

	require.Error(t, engine.RunAccount(context.Background(), account.ID, "cron", nil))
	var found []models.AssetsSyncRun
	require.NoError(t, gdb.Order("id").Find(&found).Error)
	require.Len(t, found, 5)
	require.Equal(t, "success", found[0].Status)
	for _, run := range found[1:] {
		require.Equal(t, "failed", run.Status)
		require.EqualValues(t, errs.CodeAssetsAWSConfig, run.ErrorCode)
		require.NotContains(t, run.Error, "secret-config-cause")
	}
}

func TestEngineRunAllContinuesAfterAccountErrorAndReturnsAggregate(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "run-all-key-"+t.Name())
	broken := dbtest.SeedCloudAccount(t, gdb, key.ID, "run-all-broken-"+t.Name(), strings.Repeat("r", 33))
	healthy := dbtest.SeedCloudAccount(t, gdb, key.ID, "run-all-healthy-"+t.Name(), fixtureRegion)
	engine := newFixtureEngine(gdb, &countingFactory{}, awstest.NewFetcher(), &countingConsumer{})

	err := engine.RunAll(context.Background(), "cron")
	require.Error(t, err)
	var healthyRuns int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("cloud_account_id = ? AND status = ?", healthy.ID, "success").Count(&healthyRuns).Error)
	require.EqualValues(t, 5, healthyRuns)
	var brokenRuns int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("cloud_account_id = ?", broken.ID).Count(&brokenRuns).Error)
	require.EqualValues(t, 1, brokenRuns)
}
