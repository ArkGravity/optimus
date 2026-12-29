//go:build dbtest

package gcp_test

import (
	"testing"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/changematrix"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp/gcptest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// TestChangesEngineGCP runs the change-record gate matrix over every GCP
// unit. The GCP provider has no injectable fetcher (it reaches the SDK
// through an HTTP transport), so "real Fetch" here is the gcptest fixture
// Provider standing in for Fetch and publishing through the REAL
// gcp.Publish* functions, followed by the real engine, fence,
// PublishSnapshot and change observer.
func TestChangesEngineGCP(t *testing.T) {
	const region, zone = "us-central1", "us-central1-a"
	global := func(rt string) changematrix.Unit {
		return changematrix.Unit{Spec: unitspec.Unit{Provider: "gcp", ResourceType: rt, LocationType: "global", Location: "global"}}
	}
	regional := func(rt string) changematrix.Unit {
		return changematrix.Unit{Spec: unitspec.Unit{Provider: "gcp", ResourceType: rt, LocationType: "region", Location: region, Region: region}, SiblingRegion: "europe-west1"}
	}
	changematrix.Run(t, changematrix.Provider{
		Name:    "gcp",
		Regions: []string{region},
		Units: []changematrix.Unit{
			global("network"), global("firewall"), regional("subnet"), regional("database"),
			{Spec: unitspec.Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: zone, Region: region, Zone: zone}, SiblingZone: "us-central1-b"},
		},
		Consumer: gcptest.Consumer{},
		New: func(*testing.T) (assetsync.Provider, func(changematrix.Unit, []changematrix.Item)) {
			f := gcptest.NewFetcher()
			return f, func(u changematrix.Unit, items []changematrix.Item) {
				f.Round(u.Spec.ResourceType, u.Spec.Location, gcpItems(u.Spec.ResourceType, items))
			}
		},
	}, []string{"network", "firewall", "subnet", "database", "instance"})
}

func gcpItems(resourceType string, items []changematrix.Item) any {
	switch resourceType {
	case "network":
		out := []models.GCPNetwork{}
		for _, it := range items {
			out = append(out, models.GCPNetwork{NetworkID: it.NativeID, Name: changematrix.Name(it.Modified)})
		}
		return out
	case "firewall":
		out := []models.GCPFirewall{}
		for _, it := range items {
			out = append(out, models.GCPFirewall{FirewallID: it.NativeID, Name: changematrix.Name(it.Modified)})
		}
		return out
	case "subnet":
		out := []models.GCPSubnet{}
		for _, it := range items {
			out = append(out, models.GCPSubnet{SubnetID: it.NativeID, Name: changematrix.Name(it.Modified)})
		}
		return out
	case "database":
		out := []models.GCPDatabase{}
		for _, it := range items {
			public := changematrix.PubliclyAccessible(it.Modified)
			out = append(out, models.GCPDatabase{DatabaseID: it.NativeID, Name: changematrix.Name(it.Modified), EngineVersion: changematrix.EngineVersion(it.Modified), PubliclyAccessible: &public})
		}
		return out
	case "instance":
		out := []models.GCPInstance{}
		for _, it := range items {
			out = append(out, models.GCPInstance{InstanceID: it.NativeID, Name: changematrix.Name(it.Modified), NativeStatus: changematrix.Status(it.Modified), NetworkInterfaces: changematrix.NICs(it.Modified)})
		}
		return out
	}
	panic("gcp resource type " + resourceType)
}
