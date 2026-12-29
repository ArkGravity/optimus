//go:build dbtest

// Package awstest provides a scripted fixture fetcher for the AWS provider's
// assetsync.Fetcher seam and an engine wired to it.
package awstest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// Network is the items type of a "network" round.
type Network struct {
	VPCs    []models.AWSVPC
	Subnets []models.AWSSubnet
}

// Fetcher is a scripted per-round fixture fetcher. Round items are
// []models.AWSInstance ("instance"), Network ("network"),
// []models.AWSDatabase ("database") and []models.AWSSecurityGroup
// ("security_group"). The region of a Fetch is the one its clients were
// built for through WrapFactory (or NewEngine).
type Fetcher struct {
	script  assetstest.Script
	mu      sync.Mutex
	regions map[*assetsync.Clients]string
}

var _ assetsync.Fetcher = (*Fetcher)(nil)

func NewFetcher() *Fetcher { return &Fetcher{regions: map[*assetsync.Clients]string{}} }

// Round queues items for the next Fetch of resourceType in region.
func (f *Fetcher) Round(resourceType, region string, items any) {
	switch resourceType {
	case "instance":
		mustBe[[]models.AWSInstance](resourceType, items)
	case "network":
		mustBe[Network](resourceType, items)
	case "database":
		mustBe[[]models.AWSDatabase](resourceType, items)
	case "security_group":
		mustBe[[]models.AWSSecurityGroup](resourceType, items)
	default:
		panic(fmt.Sprintf("awstest: unknown resource type %q", resourceType))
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

// WrapFactory records the region of every client set inner builds, so a
// Fetch can find its region's rounds. A nil inner returns empty clients.
func (f *Fetcher) WrapFactory(inner assetsync.ClientFactory) assetsync.ClientFactory {
	return assetsync.ClientFactoryFunc(func(ctx context.Context, key *credentials.CloudKey, region string, timeout time.Duration) (*assetsync.Clients, error) {
		clients := &assetsync.Clients{}
		if inner != nil {
			var err error
			if clients, err = inner.For(ctx, key, region, timeout); err != nil || clients == nil {
				return clients, err
			}
		}
		f.mu.Lock()
		f.regions[clients] = region
		f.mu.Unlock()
		return clients, nil
	})
}

// errUnknownClients fails a Fetch whose clients were not built through
// WrapFactory, instead of silently serving an empty sweep for region "".
var errUnknownClients = errors.New("awstest: fetch with clients not built by WrapFactory")

func (f *Fetcher) next(ctx context.Context, resourceType string, clients *assetsync.Clients) (any, error) {
	f.mu.Lock()
	region, ok := f.regions[clients]
	f.mu.Unlock()
	if !ok {
		return nil, errUnknownClients
	}
	return f.script.Next(ctx, resourceType, region)
}

func (f *Fetcher) FetchInstances(ctx context.Context, clients *assetsync.Clients) ([]models.AWSInstance, error) {
	v, err := f.next(ctx, "instance", clients)
	return as[[]models.AWSInstance](v), err
}

func (f *Fetcher) FetchVPCsAndSubnets(ctx context.Context, clients *assetsync.Clients) ([]models.AWSVPC, []models.AWSSubnet, error) {
	v, err := f.next(ctx, "network", clients)
	n := as[Network](v)
	return n.VPCs, n.Subnets, err
}

func (f *Fetcher) FetchDatabases(ctx context.Context, clients *assetsync.Clients) ([]models.AWSDatabase, error) {
	v, err := f.next(ctx, "database", clients)
	return as[[]models.AWSDatabase](v), err
}

func (f *Fetcher) FetchSecurityGroups(ctx context.Context, clients *assetsync.Clients) ([]models.AWSSecurityGroup, error) {
	v, err := f.next(ctx, "security_group", clients)
	return as[[]models.AWSSecurityGroup](v), err
}

// Consumer hands out a fresh fixture access key per call.
type Consumer struct{}

func (Consumer) GetCloudKey(context.Context, uint64, string) (*credentials.CloudKey, error) {
	return &credentials.CloudKey{Provider: "aws", AuthType: "access_key", AccessKeyID: "fixture-access", SecretAccessKey: "fixture-secret"}, nil
}

type identity struct{}

func (identity) AccountID(context.Context, *credentials.CloudKey, string) (string, error) {
	return assetstest.AWSAccountID, nil
}

// NewProvider builds the real AWS provider over f (identity
// assetstest.AWSAccountID, empty clients built through WrapFactory).
func NewProvider(f *Fetcher) *aws.Provider {
	return aws.New(aws.Options{ClientFactory: f.WrapFactory(nil), Fetcher: f, Identity: identity{}, RequestTimeout: 30 * time.Second})
}

// NewEngine builds NewProvider(f) and a provider engine on env.
func NewEngine(t *testing.T, env *assetstest.Env, f *Fetcher) *assetsync.Engine {
	t.Helper()
	registry, err := assetsync.NewRegistry(NewProvider(f))
	if err != nil {
		t.Fatalf("awstest: registry: %v", err)
	}
	return assetsync.NewProviderEngine(env.DB, env.Runs, registry, Consumer{}, 30*time.Second, assetsync.DefaultAccountTimeout)
}

func mustBe[T any](resourceType string, items any) {
	if items == nil {
		return
	}
	if _, ok := items.(T); !ok {
		var want T
		panic(fmt.Sprintf("awstest: %s round needs %T, got %T", resourceType, want, items))
	}
}

func as[T any](v any) T {
	out, _ := v.(T)
	return out
}
