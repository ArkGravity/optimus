//go:build dbtest

package aws_test

import (
	"net"
	"testing"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/changematrix"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// TestChangesEngineAWS runs the change-record gate matrix over every AWS
// unit. Fetch is real: the awstest fixture sits behind the real
// aws.Provider Fetch through its Fetcher seam (identity check, client
// factory, per-unit upsert and combined network counts), followed by the
// real engine, fence, PublishSnapshot and change observer.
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
		New: func(*testing.T) (assetsync.Provider, func(changematrix.Unit, []changematrix.Item)) {
			f := awstest.NewFetcher()
			return awstest.NewProvider(f), func(u changematrix.Unit, items []changematrix.Item) {
				f.Round(u.Spec.ResourceType, u.Spec.Location, awsItems(u.Spec.ResourceType, items))
			}
		},
	}, []string{"instance", "network", "database", "security_group"})
}

func awsItems(resourceType string, items []changematrix.Item) any {
	switch resourceType {
	case "instance":
		out := []models.AWSInstance{}
		for _, it := range items {
			row := models.AWSInstance{InstanceID: it.NativeID, Name: changematrix.Name(it.Modified), State: changematrix.Status(it.Modified), PrivateIP: ip(changematrix.PrivateIP)}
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
			out = append(out, models.AWSDatabase{DBInstanceID: it.NativeID, Endpoint: changematrix.Name(it.Modified), EngineVersion: changematrix.EngineVersion(it.Modified), PubliclyAccessible: changematrix.PubliclyAccessible(it.Modified)})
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
