//go:build dbtest

package aliyun_test

import (
	"testing"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/changematrix"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aliyun/aliyuntest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// TestChangesEngineAliyun runs the scripted change-record gate matrix over
// every Aliyun unit. Fetch here is NOT the production SDK-backed Fetch: the
// aliyuntest fixture Provider replaces Plan and Fetch and publishes through
// the real aliyun.Publish* functions (including the combined network counts
// of PublishNetwork), followed by the real engine, fence, PublishSnapshot and
// change observer. The production Fetch over the HTTP transport seam is
// covered with recording on by TestChangesSDKRecording; the interval, gap,
// cascade and fault cases live only here.
func TestChangesEngineAliyun(t *testing.T) {
	const region = "cn-hangzhou"
	unit := func(rt string) changematrix.Unit {
		return changematrix.Unit{Spec: unitspec.Unit{Provider: "aliyun", ResourceType: rt, LocationType: "region", Location: region, Region: region}, SiblingRegion: "cn-shanghai"}
	}
	changematrix.Run(t, changematrix.Provider{
		Name:     "aliyun",
		Regions:  []string{region},
		Units:    []changematrix.Unit{unit("instance"), unit("network"), unit("database"), unit("security_group")},
		Consumer: aliyuntest.Consumer{},
		New: func(*testing.T) (assetsync.Provider, func(changematrix.Unit, []changematrix.Item)) {
			f := aliyuntest.NewFetcher()
			return f, func(u changematrix.Unit, items []changematrix.Item) {
				f.Round(u.Spec.ResourceType, u.Spec.Location, aliyunItems(u.Spec.ResourceType, items))
			}
		},
	}, []string{"instance", "network", "database", "security_group"})
}

func aliyunItems(resourceType string, items []changematrix.Item) any {
	switch resourceType {
	case "instance":
		out := []models.AliyunInstance{}
		for _, it := range items {
			out = append(out, models.AliyunInstance{InstanceID: it.NativeID, Name: changematrix.Name(it.Modified), NativeStatus: changematrix.Status(it.Modified), NetworkInterfaces: changematrix.NICs(it.Modified)})
		}
		return out
	case "network":
		out := aliyuntest.Network{VPCs: []models.AliyunVPC{}, VSwitches: []models.AliyunVSwitch{}}
		for _, it := range items {
			switch it.Table {
			case models.AliyunVPC{}.TableName():
				out.VPCs = append(out.VPCs, models.AliyunVPC{NetworkID: it.NativeID, Name: changematrix.Name(it.Modified)})
			case models.AliyunVSwitch{}.TableName():
				out.VSwitches = append(out.VSwitches, models.AliyunVSwitch{SubnetID: it.NativeID, Name: changematrix.Name(it.Modified)})
			default:
				panic("aliyun network table " + it.Table)
			}
		}
		return out
	case "database":
		out := []models.AliyunDatabase{}
		for _, it := range items {
			public := changematrix.PubliclyAccessible(it.Modified)
			out = append(out, models.AliyunDatabase{DatabaseID: it.NativeID, Name: changematrix.Name(it.Modified), EngineVersion: changematrix.EngineVersion(it.Modified), PubliclyAccessible: &public})
		}
		return out
	case "security_group":
		out := []models.AliyunSecurityGroup{}
		for _, it := range items {
			out = append(out, models.AliyunSecurityGroup{FirewallID: it.NativeID, Name: changematrix.Name(it.Modified)})
		}
		return out
	}
	panic("aliyun resource type " + resourceType)
}
