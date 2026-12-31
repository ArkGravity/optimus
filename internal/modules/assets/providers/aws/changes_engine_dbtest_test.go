//go:build dbtest

package aws_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	stdsync "sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/changematrix"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// TestChangesEngineAWS runs the change-record gate matrix over every AWS
// unit. Fetch is real: the awstest fixture sits behind the real
// aws.Provider Fetch through its Fetcher seam (identity check, client
// factory, per-unit upsert and combined network counts), followed by the
// real engine, fence, PublishSnapshot and change observer.
//
// Instance and database items carry sentinel references that change every
// round, so the zero-diff and lifecycle gates prove references never cause a
// change row; refCheckingProvider asserts the stored columns equal them.
func TestChangesEngineAWS(t *testing.T) {
	const region = "us-east-1"
	unit := func(rt string) changematrix.Unit {
		return changematrix.Unit{Spec: unitspec.Unit{Provider: "aws", ResourceType: rt, LocationType: "region", Location: region, Region: region}, SiblingRegion: "us-west-2"}
	}
	changematrix.Run(t, changematrix.Provider{
		Name:     "aws",
		Regions:  []string{region},
		Units:    []changematrix.Unit{unit("instance"), unit("network"), unit("database"), unit("security_group")},
		Consumer: awstest.Consumer{},
		New: func(t *testing.T) (assetsync.Provider, func(changematrix.Unit, []changematrix.Item)) {
			f := awstest.NewFetcher()
			p := &refCheckingProvider{Provider: awstest.NewProvider(f), t: t}
			return p, func(u changematrix.Unit, items []changematrix.Item) {
				f.Round(u.Spec.ResourceType, u.Spec.Location, awsItems(u.Spec.ResourceType, items, p.nextRound(u.Spec.ResourceType, items)))
			}
		},
	}, []string{"instance", "network", "database", "security_group"})
}

// sentinelRefs are the references of one item in one queued round.
type sentinelRefs struct {
	network            string
	subnets, firewalls models.StringArray
}

// sentinels are canonical (sorted) because awstest bypasses the mappers.
func sentinels(round int, nativeID string) sentinelRefs {
	prefix := fmt.Sprintf("r%d-%s", round, nativeID)
	return sentinelRefs{
		network:   "vpc-" + prefix,
		subnets:   models.StringArray{"subnet-" + prefix + "-a", "subnet-" + prefix + "-b"},
		firewalls: models.StringArray{"sg-" + prefix + "-a", "sg-" + prefix + "-b"},
	}
}

// refCheckingProvider verifies, inside each successful instance or database
// publish, that the rows written by it store exactly the sentinel references
// of the latest queued round. Every matrix round queues and runs at once, so
// that round is the one published.
type refCheckingProvider struct {
	assetsync.Provider
	t *testing.T

	mu       stdsync.Mutex
	round    int
	expected map[string]map[string]sentinelRefs // resource type -> native ID
}

func (p *refCheckingProvider) nextRound(resourceType string, items []changematrix.Item) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.round++
	if p.expected == nil {
		p.expected = map[string]map[string]sentinelRefs{}
	}
	want := map[string]sentinelRefs{}
	for _, it := range items {
		want[it.NativeID] = sentinels(p.round, it.NativeID)
	}
	p.expected[resourceType] = want
	return p.round
}

func (p *refCheckingProvider) RequestTimeout() time.Duration {
	return p.Provider.(interface{ RequestTimeout() time.Duration }).RequestTimeout()
}

var errRefMismatch = errors.New("stored references differ from the sentinels")

type storedRefs struct {
	NativeID     string
	NetworkRef   *string
	SubnetRefs   models.StringArray `gorm:"type:text[]"`
	FirewallRefs models.StringArray `gorm:"type:text[]"`
}

func (p *refCheckingProvider) Fetch(ctx context.Context, unit assetsync.Unit, key *credentials.CloudKey) (assetsync.Snapshot, error) {
	s, err := p.Provider.Fetch(ctx, unit, key)
	if err != nil || (unit.ResourceType != "instance" && unit.ResourceType != "database") {
		return s, err
	}
	p.mu.Lock()
	want := maps.Clone(p.expected[unit.ResourceType])
	p.mu.Unlock()
	publish := s.Publish
	s.Publish = func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
		stats, err := publish(ctx, tx)
		if err != nil {
			return stats, err
		}
		query := `SELECT instance_id AS native_id, NULL AS network_ref, NULL AS subnet_refs, firewall_refs FROM aws_instances`
		if unit.ResourceType == "database" {
			query = `SELECT db_instance_id AS native_id, network_ref, subnet_refs, firewall_refs FROM aws_databases`
		}
		var rows []storedRefs
		if err := tx.Raw(query+` WHERE cloud_account_id = ? AND region = ? AND last_seen_at = ? AND deleted_at IS NULL`, unit.Scope.AccountID, unit.Region, unit.SweepAt).Scan(&rows).Error; err != nil {
			return stats, err
		}
		got := map[string]sentinelRefs{}
		for _, r := range rows {
			if unit.ResourceType == "instance" && (r.NetworkRef != nil || r.SubnetRefs != nil) {
				p.t.Errorf("instance %s read database refs", r.NativeID)
			}
			network := ""
			if r.NetworkRef != nil {
				network = *r.NetworkRef
			} else if unit.ResourceType == "database" {
				network = "<NULL>"
			}
			got[r.NativeID] = sentinelRefs{network: network, subnets: r.SubnetRefs, firewalls: r.FirewallRefs}
		}
		if unit.ResourceType == "instance" {
			for id, w := range want {
				want[id] = sentinelRefs{firewalls: w.firewalls}
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			p.t.Errorf("%s refs: got %v, want %v", unit.ResourceType, got, want)
			return stats, errRefMismatch
		}
		return stats, nil
	}
	return s, nil
}

func awsItems(resourceType string, items []changematrix.Item, round int) any {
	switch resourceType {
	case "instance":
		out := []models.AWSInstance{}
		for _, it := range items {
			row := models.AWSInstance{InstanceID: it.NativeID, Name: changematrix.Name(it.Modified), State: changematrix.Status(it.Modified), PrivateIP: ip(changematrix.PrivateIP), FirewallRefs: sentinels(round, it.NativeID).firewalls}
			if public := changematrix.PublicIP(it.Modified); public != "" {
				row.PublicIP = ip(public)
			}
			out = append(out, row)
		}
		return out
	case "network":
		out := awstest.Network{VPCs: []models.AWSVPC{}, Subnets: []models.AWSSubnet{}}
		for _, it := range items {
			switch it.Table {
			case models.AWSVPC{}.TableName():
				out.VPCs = append(out.VPCs, models.AWSVPC{VPCID: it.NativeID, Name: changematrix.Name(it.Modified)})
			case models.AWSSubnet{}.TableName():
				out.Subnets = append(out.Subnets, models.AWSSubnet{SubnetID: it.NativeID, Name: changematrix.Name(it.Modified)})
			default:
				panic("aws network table " + it.Table)
			}
		}
		return out
	case "database":
		out := []models.AWSDatabase{}
		for _, it := range items {
			refs := sentinels(round, it.NativeID)
			out = append(out, models.AWSDatabase{DBInstanceID: it.NativeID, Endpoint: changematrix.Name(it.Modified), EngineVersion: changematrix.EngineVersion(it.Modified), PubliclyAccessible: changematrix.PubliclyAccessible(it.Modified),
				NetworkRef: &refs.network, SubnetRefs: refs.subnets, FirewallRefs: refs.firewalls})
		}
		return out
	case "security_group":
		out := []models.AWSSecurityGroup{}
		for _, it := range items {
			out = append(out, models.AWSSecurityGroup{GroupID: it.NativeID, Name: changematrix.Name(it.Modified)})
		}
		return out
	}
	panic("aws resource type " + resourceType)
}

func ip(s string) *net.IP {
	v := net.ParseIP(s)
	return &v
}
