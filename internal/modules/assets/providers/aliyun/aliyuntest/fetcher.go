//go:build dbtest

// Package aliyuntest provides a scripted fixture fetcher for Aliyun. The
// Aliyun provider has no injectable fetcher (it talks to the SDK through an
// HTTP transport), so the fixture is an assetsync.Provider that plans the
// real unit matrix and publishes through the real aliyun.Publish* functions.
package aliyuntest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aliyun"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// Network is the items type of a "network" round.
type Network struct {
	VPCs      []models.AliyunVPC
	VSwitches []models.AliyunVSwitch
}

// Fetcher is a scripted per-round fixture provider. Round items are
// []models.AliyunInstance ("instance"), Network ("network"),
// []models.AliyunDatabase ("database") and []models.AliyunSecurityGroup
// ("security_group"); rounds are keyed by region.
type Fetcher struct{ script assetstest.Script }

var _ assetsync.Provider = (*Fetcher)(nil)

func NewFetcher() *Fetcher { return &Fetcher{} }

// Round queues items for the next Fetch of resourceType in region.
func (f *Fetcher) Round(resourceType, region string, items any) {
	switch resourceType {
	case "instance":
		mustBe[[]models.AliyunInstance](resourceType, items)
	case "network":
		mustBe[Network](resourceType, items)
	case "database":
		mustBe[[]models.AliyunDatabase](resourceType, items)
	case "security_group":
		mustBe[[]models.AliyunSecurityGroup](resourceType, items)
	default:
		panic(fmt.Sprintf("aliyuntest: unknown resource type %q", resourceType))
	}
	f.script.Round(resourceType, region, items)
}

// Fail queues a failing Fetch of resourceType in region.
func (f *Fetcher) Fail(resourceType, region string, err error) {
	f.script.Fail(resourceType, region, err)
}

// Barrier blocks the next Fetch of resourceType after it has read its items:
// reached closes once the publish is in its fetch-to-lock window; release
// lets it continue.
func (f *Fetcher) Barrier(resourceType string) (reached <-chan struct{}, release func()) {
	return f.script.Barrier(resourceType)
}

func (*Fetcher) Name() string { return "aliyun" }

// Plan returns the real Aliyun unit order: four regional units per region.
func (*Fetcher) Plan(_ context.Context, row models.CloudAccount, _ *credentials.CloudKey) (assetsync.Plan, error) {
	plan := assetsync.Plan{ExternalAccountID: assetstest.AliyunAccountID}
	for _, region := range row.EnabledRegions {
		for _, kind := range []string{"instance", "network", "database", "security_group"} {
			plan.Units = append(plan.Units, assetsync.Unit{Key: kind + "/" + region, ResourceType: kind, LocationType: "region", Location: region, Region: region, Budget: assetsync.DefaultAccountTimeout})
		}
	}
	return plan, nil
}

// Fetch returns the next scripted round as a snapshot published by the real
// Aliyun publishers at the admitted sweep time.
func (f *Fetcher) Fetch(ctx context.Context, unit assetsync.Unit, _ *credentials.CloudKey) (assetsync.Snapshot, error) {
	v, err := f.script.Next(ctx, unit.ResourceType, unit.Location)
	if err != nil {
		return assetsync.Snapshot{}, err
	}
	loc := resource.Location{Type: unit.LocationType, Name: unit.Location, Region: unit.Region, Zone: unit.Zone}
	started, scope := unit.SweepAt, unit.Scope
	var publish func(context.Context, *gorm.DB) (int64, int64, error)
	switch unit.ResourceType {
	case "instance":
		items := as[[]models.AliyunInstance](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return aliyun.PublishInstances(ctx, tx, scope, loc, started, items)
		}
	case "network":
		n := as[Network](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return aliyun.PublishNetwork(ctx, tx, scope, loc, started, n.VPCs, n.VSwitches)
		}
	case "database":
		items := as[[]models.AliyunDatabase](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return aliyun.PublishDatabases(ctx, tx, scope, loc, started, items)
		}
	case "security_group":
		items := as[[]models.AliyunSecurityGroup](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return aliyun.PublishSecurityGroups(ctx, tx, scope, loc, started, items)
		}
	default:
		return assetsync.Snapshot{}, fmt.Errorf("aliyuntest: unknown resource type %q", unit.ResourceType)
	}
	return assetsync.Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
		seen, deleted, err := publish(ctx, tx)
		return assetsync.Stats{Seen: seen, SoftDeleted: deleted}, err
	}}, nil
}

// Consumer hands out a fresh fixture access key per call.
type Consumer struct{}

func (Consumer) GetCloudKey(context.Context, uint64, string) (*credentials.CloudKey, error) {
	return &credentials.CloudKey{Provider: "aliyun", AuthType: "access_key", AccessKeyID: "fixture-access", SecretAccessKey: "fixture-secret"}, nil
}

// NewEngine builds a provider engine on env with f as the Aliyun provider.
func NewEngine(t *testing.T, env *assetstest.Env, f *Fetcher) *assetsync.Engine {
	t.Helper()
	registry, err := assetsync.NewRegistry(f)
	if err != nil {
		t.Fatalf("aliyuntest: registry: %v", err)
	}
	return assetsync.NewProviderEngine(env.DB, env.Runs, registry, Consumer{}, 30*time.Second, assetsync.DefaultAccountTimeout)
}

func mustBe[T any](resourceType string, items any) {
	if items == nil {
		return
	}
	if _, ok := items.(T); !ok {
		var want T
		panic(fmt.Sprintf("aliyuntest: %s round needs %T, got %T", resourceType, want, items))
	}
}

func as[T any](v any) T {
	out, _ := v.(T)
	return out
}
