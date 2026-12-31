package aliyun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/stretchr/testify/require"
)

const dbList = `{"PageNumber":1,"PageRecordCount":1,"TotalRecordCount":2,"Items":{"DBInstance":[{"DBInstanceId":"rm-a","RegionId":"cn-hangzhou","VpcId":"vpc-sentinel-a","VSwitchId":"vsw-sentinel-b,vsw-sentinel-a"}]}}`
const dbList2 = `{"PageNumber":2,"PageRecordCount":1,"TotalRecordCount":2,"Items":{"DBInstance":[{"DBInstanceId":"rm-b"}]}}`
const dbAttribute = `{"Items":{"DBInstanceAttribute":[{"DBInstanceId":"rm-a","DBInstanceDescription":"db name","Engine":"MySQL","EngineVersion":"8.0","DBInstanceClass":"unknown.large","DBInstanceStatus":"Running","RegionId":"cn-hangzhou","ZoneId":"cn-hangzhou-b","DBInstanceCPU":"8","DBInstanceMemory":8589934592,"DBInstanceStorage":500,"Category":"HighAvailability","DBInstanceType":"Primary","DBInstanceStorageType":"cloud_essd","Password":"discard-me"}]}}`
const dbTags = `{"RequestId":"r","TagResources":{"TagResource":[{"ResourceId":"rm-a","ResourceType":"INSTANCE","TagKey":"env","TagValue":"prod"},{"ResourceId":"rm-a","ResourceType":"INSTANCE","TagKey":"empty","TagValue":""}]}}`
const dbNet = `{"DBInstanceNetInfos":{"DBInstanceNetInfo":[{"ConnectionString":"internal.example","Port":"3306","IPType":"Private"},{"ConnectionString":"public.example","Port":"3306","IPType":"Public"},{"IPAddress":"2001:db8::3","IPType":"Private"}]}}`

func databaseFixture(t *testing.T, override func(http.ResponseWriter, *http.Request) bool) http.RoundTripper {
	return fixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if override != nil && override(w, r) {
			return
		}
		switch r.Header.Get("x-acs-action") {
		case "GetCallerIdentity":
			_, _ = w.Write([]byte(`{"AccountId":"1234567890123456"}`))
		case "DescribeDBInstances":
			if r.FormValue("PageSize") != "100" {
				t.Errorf("RDS page bound %s", r.FormValue("PageSize"))
			}
			payload := dbList
			if r.FormValue("PageNumber") == "2" {
				payload = dbList2
			}
			_, _ = w.Write([]byte(payload))
		case "DescribeDBInstanceAttribute":
			payload := dbAttribute
			if r.FormValue("DBInstanceId") == "rm-b" {
				payload = `{"Items":{"DBInstanceAttribute":[{"DBInstanceId":"rm-b","Engine":"PostgreSQL","EngineVersion":"16"}]}}`
			}
			_, _ = w.Write([]byte(payload))
		case "DescribeDBInstanceNetInfo":
			_, _ = w.Write([]byte(dbNet))
		case "ListTagResources":
			_, _ = w.Write([]byte(dbTags))
		default:
			t.Errorf("unexpected SDK action %s", r.Header.Get("x-acs-action"))
			http.Error(w, "unexpected", 500)
		}
	})
}

func TestDatabaseSnapshotRequiresEveryDetailAndPreservesNativeFacts(t *testing.T) {
	p := New(Options{Transport: databaseFixture(t, nil)})
	snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
	require.NoError(t, err)
	require.True(t, snapshot.Complete)
	require.NotNil(t, snapshot.Publish)
	require.Empty(t, snapshot.Warnings)
	rows, warning, err := p.databases(context.Background(), fixtureKey(), "cn-hangzhou")
	require.NoError(t, err)
	require.Nil(t, warning)
	require.Len(t, rows, 2)
	require.Equal(t, "MySQL", rows[0].Engine)
	require.Equal(t, "rds", rows[0].Product)
	require.Equal(t, "db name", rows[0].Name)
	require.EqualValues(t, 500, *rows[0].StorageGB)
	require.Equal(t, "HighAvailability", *rows[0].HAMode)
	require.True(t, *rows[0].PubliclyAccessible)
	require.Nil(t, rows[1].StorageGB)
	require.Nil(t, rows[1].HAMode)
	require.Contains(t, string(rows[0].NativeDetails), `"memory_mb":8589934592`)
	require.NotContains(t, string(rows[0].NativeDetails), "discard-me")
	var endpoints []resource.DatabaseEndpoint
	require.NoError(t, json.Unmarshal(rows[0].Endpoints, &endpoints))
	require.Len(t, endpoints, 3)
	require.Equal(t, "Private", endpoints[0].Type)
	require.EqualValues(t, 3306, *endpoints[0].Port)
	require.Nil(t, endpoints[2].Port)
	require.Equal(t, "2001:db8::3", endpoints[2].Address)
	// Every row of a fully read unit carries tag evidence, untagged ones too.
	require.JSONEq(t, `{"env":"prod","empty":""}`, string(rows[0].Tags))
	require.JSONEq(t, `{}`, string(rows[1].Tags))
	require.True(t, rows[0].TagsObserved)
	require.True(t, rows[1].TagsObserved)
}

func TestDatabasesRejectIncompleteListOrRequiredDetails(t *testing.T) {
	for _, mode := range []string{"attribute-failed", "net-failed", "attribute-missing-id", "attribute-wrong-id", "duplicate-id", "repeated-page", "changed-total", "truncated", "unexpected-token", "malformed", "invalid-port"} {
		t.Run(mode, func(t *testing.T) {
			p := New(Options{Transport: databaseFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
				action := r.Header.Get("x-acs-action")
				payload := ""
				if (mode == "attribute-failed" && action == "DescribeDBInstanceAttribute") || (mode == "net-failed" && action == "DescribeDBInstanceNetInfo") {
					w.WriteHeader(403)
					_, _ = w.Write([]byte(`{"Code":"Forbidden.RAM","Message":"synthetic-secret"}`))
					return true
				}
				if action == "DescribeDBInstanceAttribute" {
					switch mode {
					case "attribute-missing-id":
						payload = strings.Replace(dbAttribute, `"DBInstanceId":"rm-a",`, "", 1)
					case "attribute-wrong-id":
						payload = strings.Replace(dbAttribute, "rm-a", "other", 1)
					}
				}
				if action == "DescribeDBInstanceNetInfo" && mode == "invalid-port" {
					payload = strings.Replace(dbNet, `"3306"`, `"invalid"`, 1)
				}
				if action == "DescribeDBInstances" && r.FormValue("PageNumber") == "2" {
					switch mode {
					case "duplicate-id":
						payload = strings.Replace(dbList2, "rm-b", "rm-a", 1)
					case "repeated-page":
						payload = dbList
					case "changed-total":
						payload = strings.Replace(dbList2, `"TotalRecordCount":2`, `"TotalRecordCount":3`, 1)
					case "truncated":
						payload = `{"PageNumber":2,"PageRecordCount":1,"TotalRecordCount":2,"Items":{"DBInstance":[]}}`
					case "unexpected-token":
						payload = strings.Replace(dbList2, `"PageNumber":2`, `"PageNumber":2,"NextToken":"unexpected"`, 1)
					case "malformed":
						payload = `{`
					}
				}
				if payload == "" {
					return false
				}
				_, _ = w.Write([]byte(payload))
				return true
			})})
			snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
			require.Error(t, err)
			require.False(t, snapshot.Complete)
			require.Nil(t, snapshot.Publish)
			require.NotContains(t, err.Error(), "synthetic-secret")
		})
	}
}

func TestDatabaseClassicInternalEndpointAndUnknownTypesStayNative(t *testing.T) {
	for _, tc := range []struct {
		native string
		known  bool
		public bool
	}{{"Inner", true, false}, {"Private", true, false}, {"Public", true, true}, {"future-type", false, false}} {
		t.Run(tc.native, func(t *testing.T) {
			p := New(Options{Transport: databaseFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("x-acs-action") != "DescribeDBInstanceNetInfo" {
					return false
				}
				_, _ = w.Write([]byte(`{"DBInstanceNetInfos":{"DBInstanceNetInfo":[{"ConnectionString":"native.example","IPType":"` + tc.native + `"}]}}`))
				return true
			})})
			rows, _, err := p.databases(context.Background(), fixtureKey(), "cn-hangzhou")
			require.NoError(t, err)
			var endpoints []resource.DatabaseEndpoint
			require.NoError(t, json.Unmarshal(rows[0].Endpoints, &endpoints))
			require.Equal(t, tc.native, endpoints[0].Type)
			require.Nil(t, endpoints[0].Port)
			if tc.known {
				require.NotNil(t, rows[0].PubliclyAccessible)
				require.Equal(t, tc.public, *rows[0].PubliclyAccessible)
			} else {
				require.Nil(t, rows[0].PubliclyAccessible)
			}
		})
	}
}

// tagCall records the payload-free parameters of one ListTagResources request.
type tagCall struct {
	Region, ResourceType, Token string
	IDs                         []string
}

func parseTagCall(r *http.Request) tagCall {
	call := tagCall{Region: r.FormValue("RegionId"), ResourceType: r.FormValue("ResourceType"), Token: r.FormValue("NextToken")}
	for i := 1; ; i++ {
		id := r.FormValue(fmt.Sprintf("ResourceId.%d", i))
		if id == "" {
			break
		}
		call.IDs = append(call.IDs, id)
	}
	return call
}

func writeTagPage(w http.ResponseWriter, token string, entries ...map[string]any) {
	body := map[string]any{"RequestId": "r", "TagResources": map[string]any{"TagResource": entries}}
	if token != "" {
		body["NextToken"] = token
	}
	_ = json.NewEncoder(w).Encode(body)
}

func tagEntry(id, key, value string) map[string]any {
	return map[string]any{"ResourceId": id, "ResourceType": "INSTANCE", "TagKey": key, "TagValue": value}
}

// manyDatabasesFixture lists n RDS instances (rm-0 … rm-n-1) with minimal
// details and delegates ListTagResources to tags, recording every tag call.
func manyDatabasesFixture(t *testing.T, n int, tags func(int, tagCall, http.ResponseWriter)) (http.RoundTripper, *[]tagCall) {
	var mu sync.Mutex
	calls := []tagCall{}
	return fixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("x-acs-action") {
		case "GetCallerIdentity":
			_, _ = w.Write([]byte(`{"AccountId":"1234567890123456"}`))
		case "DescribeDBInstances":
			items := []map[string]string{}
			for i := 0; i < n; i++ {
				items = append(items, map[string]string{"DBInstanceId": fmt.Sprintf("rm-%d", i)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"PageNumber": 1, "PageRecordCount": n, "TotalRecordCount": n, "Items": map[string]any{"DBInstance": items}})
		case "DescribeDBInstanceAttribute":
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": map[string]any{"DBInstanceAttribute": []any{map[string]any{"DBInstanceId": r.FormValue("DBInstanceId"), "Engine": "MySQL"}}}})
		case "DescribeDBInstanceNetInfo":
			_, _ = w.Write([]byte(dbNet))
		case "ListTagResources":
			call := parseTagCall(r)
			mu.Lock()
			calls = append(calls, call)
			index := len(calls)
			mu.Unlock()
			tags(index, call, w)
		default:
			t.Errorf("unexpected SDK action %s", r.Header.Get("x-acs-action"))
			http.Error(w, "unexpected", 500)
		}
	}), &calls
}

func idRange(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("rm-%d", i)
	}
	return ids
}

func TestDatabaseTagsBatchesOf50(t *testing.T) {
	transport, calls := manyDatabasesFixture(t, 0, func(_ int, call tagCall, w http.ResponseWriter) {
		entries := []map[string]any{}
		for _, id := range call.IDs {
			entries = append(entries, tagEntry(id, "owner", id))
		}
		writeTagPage(w, "", entries...)
	})
	p := New(Options{Transport: transport})
	tags, warning, err := p.databaseTags(context.Background(), fixtureKey(), "cn-hangzhou", idRange(120))
	require.NoError(t, err)
	require.Nil(t, warning)
	require.Len(t, *calls, 3)
	for i, size := range []int{50, 50, 20} {
		call := (*calls)[i]
		require.Len(t, call.IDs, size)
		require.Equal(t, "INSTANCE", call.ResourceType)
		require.Equal(t, "cn-hangzhou", call.Region)
		require.Empty(t, call.Token)
	}
	require.Equal(t, "rm-50", (*calls)[1].IDs[0])
	require.Len(t, tags, 120)
	require.Equal(t, map[string]string{"owner": "rm-119"}, tags["rm-119"])
}

func TestDatabaseTagsFollowsNextToken(t *testing.T) {
	transport, calls := manyDatabasesFixture(t, 0, func(_ int, call tagCall, w http.ResponseWriter) {
		switch call.Token {
		case "":
			writeTagPage(w, "page-2", tagEntry("rm-0", "env", "prod"))
		case "page-2":
			writeTagPage(w, "", tagEntry("rm-1", "env", "dev"), tagEntry("rm-0", "team", "db"))
		default:
			t.Errorf("unexpected token")
		}
	})
	p := New(Options{Transport: transport})
	tags, warning, err := p.databaseTags(context.Background(), fixtureKey(), "cn-hangzhou", idRange(2))
	require.NoError(t, err)
	require.Nil(t, warning)
	require.Len(t, *calls, 2)
	require.Equal(t, "page-2", (*calls)[1].Token)
	require.Equal(t, []string{"rm-0", "rm-1"}, (*calls)[1].IDs)
	require.Equal(t, map[string]map[string]string{"rm-0": {"env": "prod", "team": "db"}, "rm-1": {"env": "dev"}}, tags)
}

func TestDatabaseTagsEmptyIDsNoCall(t *testing.T) {
	transport, calls := manyDatabasesFixture(t, 0, func(int, tagCall, http.ResponseWriter) {
		t.Error("empty ID list must not call ListTagResources")
	})
	p := New(Options{Transport: transport})
	tags, warning, err := p.databaseTags(context.Background(), fixtureKey(), "cn-hangzhou", nil)
	require.NoError(t, err)
	require.Nil(t, warning)
	require.Empty(t, tags)
	snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
	require.NoError(t, err)
	require.True(t, snapshot.Complete)
	require.Empty(t, snapshot.Warnings)
	require.Empty(t, *calls)
}

func TestDatabaseTagsMalformed(t *testing.T) {
	for name, page := range map[string]func(tagCall, http.ResponseWriter){
		"missing-structure": func(_ tagCall, w http.ResponseWriter) { _, _ = w.Write([]byte(`{"RequestId":"r"}`)) },
		"foreign-id":        func(_ tagCall, w http.ResponseWriter) { writeTagPage(w, "", tagEntry("rm-other", "env", "prod")) },
		"repeated-token": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "same-token", tagEntry("rm-0", "env", "prod"))
		},
		"nil-entry": func(_ tagCall, w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"TagResources":{"TagResource":[null]}}`))
		},
		"missing-key": func(_ tagCall, w http.ResponseWriter) { writeTagPage(w, "", tagEntry("rm-0", "", "prod")) },
		"missing-id": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"TagKey": "env", "TagValue": "prod"})
		},
		"conflict-pair": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", tagEntry("rm-0", "env", "a"), tagEntry("rm-0", "env", "b"))
		},
		"omitted-key": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "INSTANCE", "TagValue": "prod"})
		},
		"null-key": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "INSTANCE", "TagKey": nil, "TagValue": "prod"})
		},
		"omitted-value": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "INSTANCE", "TagKey": "env"})
		},
		"null-value": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "INSTANCE", "TagKey": "env", "TagValue": nil})
		},
		"foreign-resource-type": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "ALIYUN::ECS::INSTANCE", "TagKey": "env", "TagValue": "prod"})
		},
		"empty-resource-type": func(_ tagCall, w http.ResponseWriter) {
			writeTagPage(w, "", map[string]any{"ResourceId": "rm-0", "ResourceType": "", "TagKey": "env", "TagValue": "prod"})
		},
		"page-limit": func(call tagCall, w http.ResponseWriter) {
			// A fresh token on every page never ends; the page bound must stop it.
			n := 0
			if call.Token != "" {
				_, _ = fmt.Sscanf(call.Token, "t-%d", &n)
			}
			writeTagPage(w, fmt.Sprintf("t-%d", n+1), tagEntry("rm-0", "env", "prod"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			transport, _ := manyDatabasesFixture(t, 2, func(_ int, call tagCall, w http.ResponseWriter) { page(call, w) })
			p := New(Options{Transport: transport})
			tags, warning, err := p.databaseTags(context.Background(), fixtureKey(), "cn-hangzhou", idRange(2))
			require.Nil(t, tags)
			require.Nil(t, warning)
			biz, ok := apperr.AsBiz(err)
			require.True(t, ok)
			require.Equal(t, errs.CodeAssetsUnexpectedResponse, biz.Code)
			diagnosis, ok := errs.DiagnosisOf(err)
			require.True(t, ok)
			require.Regexp(t, `^aliyun/databases\.go:\d+$`, diagnosis.Site)
			snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
			require.Error(t, err)
			require.False(t, snapshot.Complete)
			require.Nil(t, snapshot.Publish)
		})
	}
}

// TestDatabaseTagsAcceptsResourceTypeSpellings pins the accepted ResourceType
// encodings: absent, the request's "INSTANCE" and the ROS-style
// "ALIYUN::RDS::INSTANCE", case-insensitively.
func TestDatabaseTagsAcceptsResourceTypeSpellings(t *testing.T) {
	transport, _ := manyDatabasesFixture(t, 0, func(_ int, _ tagCall, w http.ResponseWriter) {
		writeTagPage(w, "",
			map[string]any{"ResourceId": "rm-0", "TagKey": "absent", "TagValue": "a"},
			map[string]any{"ResourceId": "rm-0", "ResourceType": "INSTANCE", "TagKey": "upper", "TagValue": "b"},
			map[string]any{"ResourceId": "rm-0", "ResourceType": "instance", "TagKey": "lower", "TagValue": "c"},
			map[string]any{"ResourceId": "rm-1", "ResourceType": "ALIYUN::RDS::INSTANCE", "TagKey": "ros", "TagValue": ""},
			map[string]any{"ResourceId": "rm-1", "ResourceType": "aliyun::rds::instance", "TagKey": "ros-lower", "TagValue": "d"},
		)
	})
	p := New(Options{Transport: transport})
	tags, warning, err := p.databaseTags(context.Background(), fixtureKey(), "cn-hangzhou", idRange(2))
	require.NoError(t, err)
	require.Nil(t, warning)
	require.Equal(t, map[string]map[string]string{
		"rm-0": {"absent": "a", "upper": "b", "lower": "c"},
		"rm-1": {"ros": "", "ros-lower": "d"},
	}, tags)
}

func TestDatabaseTagsDeniedDegradesUnit(t *testing.T) {
	transport, calls := manyDatabasesFixture(t, 60, func(index int, call tagCall, w http.ResponseWriter) {
		// Every second call is the second batch of one sweep.
		if index%2 == 0 {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"Code":"Forbidden.RAM","Message":"synthetic-secret tag-body"}`))
			return
		}
		writeTagPage(w, "", tagEntry(call.IDs[0], "leak", "first-batch"))
	})
	p := New(Options{Transport: transport})
	rows, warning, err := p.databases(context.Background(), fixtureKey(), "cn-hangzhou")
	require.NoError(t, err)
	require.Equal(t, &assetsync.SafeWarning{Code: "43202", NativeCode: "Forbidden.RAM", Site: rdsTagSite}, warning)
	require.Len(t, *calls, 2)
	require.Len(t, rows, 60)
	for _, row := range rows {
		require.JSONEq(t, `{}`, string(row.Tags))
		require.False(t, row.TagsObserved)
	}
	snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
	require.NoError(t, err)
	require.True(t, snapshot.Complete)
	require.NotNil(t, snapshot.Publish)
	require.Equal(t, []assetsync.SafeWarning{{Code: "43202", NativeCode: "Forbidden.RAM", Site: rdsTagSite}}, snapshot.Warnings)
}

func TestDatabaseTagsThrottleFailsUnit(t *testing.T) {
	transport, _ := manyDatabasesFixture(t, 60, func(index int, call tagCall, w http.ResponseWriter) {
		if index%2 == 0 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"Code":"Throttling.User","Message":"synthetic-secret"}`))
			return
		}
		writeTagPage(w, "", tagEntry(call.IDs[0], "env", "prod"))
	})
	p := New(Options{Transport: transport})
	snapshot, err := p.Fetch(context.Background(), fixtureUnit("database"), fixtureKey())
	biz, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, errs.CodeAssetsThrottled, biz.Code)
	require.NotContains(t, err.Error(), "synthetic")
	require.False(t, snapshot.Complete)
	require.Nil(t, snapshot.Publish)
	require.Empty(t, snapshot.Warnings)
}

func TestAliyunDatabaseSubnetRefsSplit(t *testing.T) {
	long := strings.Repeat("v", resource.MaxRefLength+1)
	for raw, want := range map[string][]string{
		"":               {},
		"vsw-a":          {"vsw-a"},
		" vsw-b , vsw-a": {"vsw-a", "vsw-b"},
		"vsw-a,vsw-a":    {"vsw-a"},
		"vsw-a,":         nil,
		",vsw-a":         nil,
		"vsw-a,,vsw-b":   nil,
		" , ":            nil,
		" ":              nil,
		"vsw-a," + long:  nil,
	} {
		got, err := splitVSwitches(raw)
		if want == nil {
			requireUnexpectedResponse(t, err, "vsw-")
			require.Nil(t, got, "raw %q", raw)
			continue
		}
		require.NoError(t, err, "raw %q", raw)
		require.NotNil(t, got, "raw %q", raw)
		require.Equal(t, want, got, "raw %q", raw)
	}
}

func TestAliyunDatabaseSubnetRefs(t *testing.T) {
	cases := []struct {
		name, fields, attribute string
		network                 string
		subnets                 models.StringArray
	}{
		{"trimmed multi-zone", `,"VpcId":"vpc-a","VSwitchId":" vsw-b , vsw-a"`, "", "vpc-a", models.StringArray{"vsw-a", "vsw-b"}},
		{"trailing comma", `,"VpcId":"vpc-a","VSwitchId":"vsw-a,"`, "", "", nil},
		{"empty vswitch", `,"VpcId":"vpc-a","VSwitchId":""`, "", "vpc-a", models.StringArray{}},
		{"empty vpc", `,"VpcId":"","VSwitchId":""`, "", "", models.StringArray{}},
		{"absent fields", ``, "", "", models.StringArray{}},
		{"attribute values ignored", `,"VpcId":"vpc-list","VSwitchId":"vsw-list"`, `"VpcId":"vpc-attr","VSwitchId":"vsw-attr",`, "vpc-list", models.StringArray{"vsw-list"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list := `{"PageNumber":1,"PageRecordCount":1,"TotalRecordCount":1,"Items":{"DBInstance":[{"DBInstanceId":"rm-a","RegionId":"cn-hangzhou"` + tc.fields + `}]}}`
			p := New(Options{Transport: databaseFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.Header.Get("x-acs-action") {
				case "DescribeDBInstances":
					_, _ = w.Write([]byte(list))
					return true
				case "DescribeDBInstanceAttribute":
					if tc.attribute != "" {
						_, _ = w.Write([]byte(strings.Replace(dbAttribute, `"DBInstanceId":"rm-a",`, `"DBInstanceId":"rm-a",`+tc.attribute, 1)))
						return true
					}
				}
				return false
			})})
			rows, _, err := p.databases(context.Background(), fixtureKey(), "cn-hangzhou")
			if tc.subnets == nil {
				requireUnexpectedResponse(t, err, "vsw-a")
				require.Empty(t, rows)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.NotNil(t, rows[0].NetworkRef)
			require.Equal(t, tc.network, *rows[0].NetworkRef)
			require.NotNil(t, rows[0].SubnetRefs)
			require.Equal(t, tc.subnets, rows[0].SubnetRefs)
		})
	}
}

func TestAliyunDatabaseFixtureSubnetRefs(t *testing.T) {
	rows, _, err := New(Options{Transport: databaseFixture(t, nil)}).databases(context.Background(), fixtureKey(), "cn-hangzhou")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "vpc-sentinel-a", *rows[0].NetworkRef)
	require.Equal(t, models.StringArray{"vsw-sentinel-a", "vsw-sentinel-b"}, rows[0].SubnetRefs)
	require.Equal(t, "", *rows[1].NetworkRef)
	require.Equal(t, models.StringArray{}, rows[1].SubnetRefs)
}
