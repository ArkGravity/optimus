//go:build dbtest

// Package gcptest provides a scripted fixture fetcher for GCP. The GCP
// provider has no injectable fetcher (it talks to the SDK through an HTTP
// transport), so the fixture is an assetsync.Provider that plans the real
// unit matrix and publishes through the real gcp.Publish* functions.
package gcptest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// Fetcher is a scripted per-round fixture provider. Round items are
// []models.GCPNetwork ("network"), []models.GCPFirewall ("firewall"),
// []models.GCPSubnet ("subnet"), []models.GCPDatabase ("database") and
// []models.GCPInstance ("instance"). Rounds are keyed by the unit location:
// "global" for network and firewall, the region for subnet and database and
// the zone for instance.
type Fetcher struct {
	script assetstest.Script
	mu     sync.Mutex
	zones  map[string][]string
}

var _ assetsync.Provider = (*Fetcher)(nil)

func NewFetcher() *Fetcher { return &Fetcher{zones: map[string][]string{}} }

// Zones sets the zones planned for region; by default each enabled region
// has the single zone region + "-a".
func (f *Fetcher) Zones(region string, zones ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zones[region] = slices.Clone(zones)
}

// Round queues items for the next Fetch of resourceType at location.
func (f *Fetcher) Round(resourceType, region string, items any) {
	switch resourceType {
	case "network":
		mustBe[[]models.GCPNetwork](resourceType, items)
	case "firewall":
		mustBe[[]models.GCPFirewall](resourceType, items)
	case "subnet":
		mustBe[[]models.GCPSubnet](resourceType, items)
	case "database":
		mustBe[[]models.GCPDatabase](resourceType, items)
	case "instance":
		mustBe[[]models.GCPInstance](resourceType, items)
	default:
		panic(fmt.Sprintf("gcptest: unknown resource type %q", resourceType))
	}
	f.script.Round(resourceType, region, items)
}

// Fail queues a failing Fetch of resourceType at location.
func (f *Fetcher) Fail(resourceType, region string, err error) {
	f.script.Fail(resourceType, region, err)
}

// Barrier blocks the next Fetch of resourceType after it has read its items:
// reached closes once the publish is in its fetch-to-lock window; release
// lets it continue.
func (f *Fetcher) Barrier(resourceType string) (reached <-chan struct{}, release func()) {
	return f.script.Barrier(resourceType)
}

func (*Fetcher) Name() string { return "gcp" }

// Plan returns the real GCP unit order: global network and firewall, then
// subnet and database per sorted region, then instance per sorted zone.
func (f *Fetcher) Plan(_ context.Context, row models.CloudAccount, _ *credentials.CloudKey) (assetsync.Plan, error) {
	plan := assetsync.Plan{}
	for _, kind := range []string{"network", "firewall"} {
		plan.Units = append(plan.Units, assetsync.Unit{Key: kind + "/global", ResourceType: kind, LocationType: "global", Location: "global", Budget: assetsync.DefaultAccountTimeout})
	}
	regions := slices.Sorted(slices.Values(row.EnabledRegions))
	for _, region := range regions {
		for _, kind := range []string{"subnet", "database"} {
			plan.Units = append(plan.Units, assetsync.Unit{Key: kind + "/" + region, ResourceType: kind, LocationType: "region", Location: region, Region: region, Budget: assetsync.DefaultAccountTimeout})
		}
	}
	type zone struct{ name, region string }
	var zones []zone
	f.mu.Lock()
	for _, region := range regions {
		names, ok := f.zones[region]
		if !ok {
			names = []string{region + "-a"}
		}
		for _, name := range names {
			zones = append(zones, zone{name, region})
		}
	}
	f.mu.Unlock()
	slices.SortFunc(zones, func(a, b zone) int { return strings.Compare(a.name, b.name) })
	for _, z := range zones {
		plan.Units = append(plan.Units, assetsync.Unit{Key: "instance/" + z.name, ResourceType: "instance", LocationType: "zone", Location: z.name, Region: z.region, Zone: z.name, Budget: assetsync.DefaultAccountTimeout})
	}
	return plan, nil
}

// Fetch returns the next scripted round as a snapshot published by the real
// GCP publishers at the admitted sweep time.
func (f *Fetcher) Fetch(ctx context.Context, unit assetsync.Unit, _ *credentials.CloudKey) (assetsync.Snapshot, error) {
	v, err := f.script.Next(ctx, unit.ResourceType, unit.Location)
	if err != nil {
		return assetsync.Snapshot{}, err
	}
	loc := resource.Location{Type: unit.LocationType, Name: unit.Location, Region: unit.Region, Zone: unit.Zone}
	started, scope := unit.SweepAt, unit.Scope
	var publish func(context.Context, *gorm.DB) (int64, int64, error)
	switch unit.ResourceType {
	case "network":
		items := as[[]models.GCPNetwork](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return gcp.PublishNetworks(ctx, tx, scope, loc, started, items)
		}
	case "firewall":
		items := as[[]models.GCPFirewall](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return gcp.PublishFirewalls(ctx, tx, scope, loc, started, items)
		}
	case "subnet":
		items := as[[]models.GCPSubnet](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return gcp.PublishSubnets(ctx, tx, scope, loc, started, items)
		}
	case "database":
		items := as[[]models.GCPDatabase](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return gcp.PublishDatabases(ctx, tx, scope, loc, started, items)
		}
	case "instance":
		items := as[[]models.GCPInstance](v)
		publish = func(ctx context.Context, tx *gorm.DB) (int64, int64, error) {
			return gcp.PublishInstances(ctx, tx, scope, loc, started, items)
		}
	default:
		return assetsync.Snapshot{}, fmt.Errorf("gcptest: unknown resource type %q", unit.ResourceType)
	}
	return assetsync.Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
		seen, deleted, err := publish(ctx, tx)
		return assetsync.Stats{Seen: seen, SoftDeleted: deleted}, err
	}}, nil
}

// Consumer hands out a fresh fixture service-account key per call.
type Consumer struct{}

func (Consumer) GetCloudKey(context.Context, uint64, string) (*credentials.CloudKey, error) {
	return &credentials.CloudKey{Provider: "gcp", AuthType: "service_account_json", ServiceAccountJSON: []byte(`{"type":"service_account"}`)}, nil
}

// NewEngine builds a provider engine on env with f as the GCP provider.
func NewEngine(t *testing.T, env *assetstest.Env, f *Fetcher) *assetsync.Engine {
	t.Helper()
	registry, err := assetsync.NewRegistry(f)
	if err != nil {
		t.Fatalf("gcptest: registry: %v", err)
	}
	return assetsync.NewProviderEngine(env.DB, env.Runs, registry, Consumer{}, 30*time.Second, assetsync.DefaultAccountTimeout)
}

func mustBe[T any](resourceType string, items any) {
	if items == nil {
		return
	}
	if _, ok := items.(T); !ok {
		var want T
		panic(fmt.Sprintf("gcptest: %s round needs %T, got %T", resourceType, want, items))
	}
}

func as[T any](v any) T {
	out, _ := v.(T)
	return out
}
