package aliyun

import (
	"context"
	"strconv"
	"strings"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	rds "github.com/alibabacloud-go/rds-20140815/v17/client"
	"github.com/alibabacloud-go/tea/dara"
	"golang.org/x/sync/errgroup"
)

// The pinned RDS SDK has no WithContext API; bind each call through HttpClient.
func rdsRequest[T any](ctx context.Context, p *Provider, key *credentials.CloudKey, region string, call func(*rds.Client) (*T, error)) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, p.options.RequestTimeout)
	defer cancel()
	cfg, err := p.config(ctx, key, region)
	if err != nil {
		return nil, err
	}
	client, err := rds.NewClient(cfg)
	if err != nil {
		return nil, safeError(err)
	}
	result, err := call(client)
	if ctx.Err() != nil {
		return nil, safeError(ctx.Err())
	}
	if err != nil {
		return nil, safeError(err)
	}
	return result, nil
}

// Workers share the unit cancellation budget and finish before returning any error.
func collectDetails(ctx context.Context, count int, call func(context.Context, int) error) error {
	group, ctx := errgroup.WithContext(ctx)
	for worker := 0; worker < 4 && worker < count; worker++ {
		group.Go(func() error {
			for index := worker; index < count; index += 4 {
				if err := ctx.Err(); err != nil {
					return safeError(err)
				}
				if err := call(ctx, index); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return group.Wait()
}

func (p *Provider) databases(ctx context.Context, key *credentials.CloudKey, region string) ([]models.AliyunDatabase, *assetsync.SafeWarning, error) {
	ids := []string{}
	seen := map[string]bool{}
	// Reference columns come from the list item, carried by ID into the rows
	// built from the attribute call; they are never re-read from it.
	refs := map[string]databaseRefs{}
	var total int32
	for page := int32(1); ; page++ {
		response, err := rdsRequest(ctx, p, key, region, func(client *rds.Client) (*rds.DescribeDBInstancesResponse, error) {
			return client.DescribeDBInstancesWithOptions(&rds.DescribeDBInstancesRequest{RegionId: dara.String(region), PageNumber: dara.Int32(page), PageSize: dara.Int32(100)}, runtimeOptions())
		})
		if err != nil {
			return nil, nil, err
		}
		if response == nil || response.Body == nil || response.Body.Items == nil {
			return nil, nil, unexpectedResponse()
		}
		body := response.Body
		count := len(body.Items.DBInstance)
		if body.PageNumber == nil || *body.PageNumber != page || body.PageRecordCount == nil || int(*body.PageRecordCount) != count || count > 100 || body.TotalRecordCount == nil || *body.TotalRecordCount < 0 || dara.StringValue(body.NextToken) != "" || page > 10000 {
			return nil, nil, unexpectedResponse()
		}
		if page == 1 {
			total = *body.TotalRecordCount
		} else if total != *body.TotalRecordCount {
			return nil, nil, unexpectedResponse()
		}
		if len(ids)+count > int(total) || (count == 0 && len(ids) < int(total)) {
			return nil, nil, unexpectedResponse()
		}
		for _, item := range body.Items.DBInstance {
			if item == nil {
				return nil, nil, unexpectedResponse()
			}
			id := dara.StringValue(item.DBInstanceId)
			if id == "" || seen[id] || (item.RegionId != nil && *item.RegionId != region) {
				return nil, nil, unexpectedResponse()
			}
			subnets, err := splitVSwitches(dara.StringValue(item.VSwitchId))
			if err != nil {
				return nil, nil, err
			}
			seen[id] = true
			ids = append(ids, id)
			refs[id] = databaseRefs{network: dara.StringValue(item.VpcId), subnets: subnets}
		}
		if len(ids) == int(total) {
			break
		}
	}
	rows := make([]models.AliyunDatabase, len(ids))
	err := collectDetails(ctx, len(ids), func(ctx context.Context, index int) error {
		row, err := p.databaseDetail(ctx, key, region, ids[index])
		if err != nil {
			return err
		}
		ref := refs[ids[index]]
		network := ref.network
		row.NetworkRef, row.SubnetRefs = &network, ref.subnets
		rows[index] = row
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	tags, warning, err := p.databaseTags(ctx, key, region, ids)
	if err != nil {
		return nil, nil, err
	}
	// Tag evidence is unit-wide: a denied batch discards every batch's tags.
	for i := range rows {
		if warning != nil {
			rows[i].Tags, rows[i].TagsObserved = jsonValue(map[string]string{}), false
			continue
		}
		found := tags[rows[i].DatabaseID]
		if found == nil {
			found = map[string]string{}
		}
		rows[i].Tags, rows[i].TagsObserved = jsonValue(found), true
	}
	return rows, warning, nil
}

// databaseRefs holds one DescribeDBInstances list item's references.
type databaseRefs struct {
	network string
	subnets models.StringArray
}

// splitVSwitches splits a comma-separated VSwitchId, trimming each
// fragment; "" gives {}; any empty fragment is an unexpected response.
// The result is canonical (sorted, de-duplicated, every element at most
// resource.MaxRefLength characters) and never nil on success.
func splitVSwitches(raw string) ([]string, error) {
	if raw == "" {
		return []string{}, nil
	}
	fragments := strings.Split(raw, ",")
	for i, fragment := range fragments {
		fragments[i] = strings.TrimSpace(fragment)
	}
	refs, ok := resource.CanonicalRefs(fragments)
	if !ok {
		return nil, unexpectedResponse()
	}
	return refs, nil
}

// rdsTagBatch is the ListTagResources ResourceId limit per request.
const rdsTagBatch = 50

// rdsTagPages bounds NextToken pages per batch (50 instances × 20 tags fit in
// far fewer pages); exceeding it is an unexpected response.
const rdsTagPages = 100

// rdsTagSite labels the degraded tag read in payload-free warnings.
const rdsTagSite = "aliyun/rds.ListTagResources"

// rdsTagResourceType accepts an absent ResourceType, or the spellings that
// name an RDS instance ("INSTANCE" as requested, or "ALIYUN::RDS::INSTANCE"),
// case-insensitively; anything else contradicts the request.
func rdsTagResourceType(value *string) bool {
	if value == nil {
		return true
	}
	return strings.EqualFold(*value, "INSTANCE") || strings.EqualFold(*value, "ALIYUN::RDS::INSTANCE")
}

// databaseTags reads RDS instance tags in ResourceId batches. A denied batch
// (43202) degrades the unit: it returns a warning and no tags, discarding
// batches already read. Any other failure fails the unit.
func (p *Provider) databaseTags(ctx context.Context, key *credentials.CloudKey, region string, ids []string) (map[string]map[string]string, *assetsync.SafeWarning, error) {
	tags := map[string]map[string]string{}
	for start := 0; start < len(ids); start += rdsTagBatch {
		batch := ids[start:min(start+rdsTagBatch, len(ids))]
		members := make(map[string]bool, len(batch))
		resourceIDs := make([]*string, len(batch))
		for i, id := range batch {
			members[id] = true
			resourceIDs[i] = dara.String(id)
		}
		tokens := map[string]bool{}
		token := ""
		for page := 0; ; page++ {
			if page >= rdsTagPages {
				return nil, nil, unexpectedResponse()
			}
			request := &rds.ListTagResourcesRequest{RegionId: dara.String(region), ResourceType: dara.String("INSTANCE"), ResourceId: resourceIDs}
			if token != "" {
				request.NextToken = dara.String(token)
			}
			response, err := rdsRequest(ctx, p, key, region, func(client *rds.Client) (*rds.ListTagResourcesResponse, error) {
				return client.ListTagResourcesWithOptions(request, runtimeOptions())
			})
			if err != nil {
				if biz, ok := apperr.AsBiz(err); ok && biz.Code == errs.CodeAssetsForbidden && ctx.Err() == nil {
					diagnosis, _ := errs.DiagnosisOf(err)
					return nil, &assetsync.SafeWarning{Code: strconv.Itoa(int(errs.CodeAssetsForbidden)), NativeCode: diagnosis.NativeCode, Site: rdsTagSite}, nil
				}
				return nil, nil, err
			}
			if response == nil || response.Body == nil || response.Body.TagResources == nil {
				return nil, nil, unexpectedResponse()
			}
			for _, entry := range response.Body.TagResources.TagResource {
				// TagKey and TagValue are both required. The API documents no
				// omitted-value encoding (an empty value arrives as ""), so a
				// missing or null TagValue is malformed rather than evidence of
				// an empty value.
				if entry == nil || entry.TagKey == nil || *entry.TagKey == "" || entry.TagValue == nil ||
					!members[dara.StringValue(entry.ResourceId)] || !rdsTagResourceType(entry.ResourceType) {
					return nil, nil, unexpectedResponse()
				}
				id, name, value := *entry.ResourceId, *entry.TagKey, *entry.TagValue
				if tags[id] == nil {
					tags[id] = map[string]string{}
				}
				if old, ok := tags[id][name]; ok && old != value {
					return nil, nil, unexpectedResponse()
				}
				tags[id][name] = value
			}
			token = dara.StringValue(response.Body.NextToken)
			if token == "" {
				break
			}
			if tokens[token] {
				return nil, nil, unexpectedResponse()
			}
			tokens[token] = true
		}
	}
	return tags, nil, nil
}

func (p *Provider) databaseDetail(ctx context.Context, key *credentials.CloudKey, region, id string) (models.AliyunDatabase, error) {
	row := models.AliyunDatabase{}
	response, err := rdsRequest(ctx, p, key, region, func(client *rds.Client) (*rds.DescribeDBInstanceAttributeResponse, error) {
		return client.DescribeDBInstanceAttributeWithOptions(&rds.DescribeDBInstanceAttributeRequest{DBInstanceId: dara.String(id)}, runtimeOptions())
	})
	if err != nil {
		return row, err
	}
	if response == nil || response.Body == nil || response.Body.Items == nil || len(response.Body.Items.DBInstanceAttribute) != 1 {
		return row, unexpectedResponse()
	}
	item := response.Body.Items.DBInstanceAttribute[0]
	if item == nil || dara.StringValue(item.DBInstanceId) != id || (item.RegionId != nil && *item.RegionId != region) {
		return row, unexpectedResponse()
	}
	details := query.DatabaseNativeDetails{Category: dara.StringValue(item.Category), InstanceType: dara.StringValue(item.DBInstanceType), StorageType: dara.StringValue(item.DBInstanceStorageType), MemoryMB: item.DBInstanceMemory}
	if item.DBInstanceCPU != nil && *item.DBInstanceCPU != "" {
		n, err := strconv.ParseInt(*item.DBInstanceCPU, 10, 64)
		if err != nil || n < 0 {
			return row, unexpectedResponse()
		}
		details.CPUCount = &n
	}
	if details.MemoryMB != nil && *details.MemoryMB < 0 {
		return row, unexpectedResponse()
	}
	row = models.AliyunDatabase{DatabaseID: id, Name: dara.StringValue(item.DBInstanceDescription), Product: "rds", Engine: dara.StringValue(item.Engine), EngineVersion: dara.StringValue(item.EngineVersion), InstanceClass: dara.StringValue(item.DBInstanceClass), NativeStatus: dara.StringValue(item.DBInstanceStatus), Region: region, Zone: dara.StringValue(item.ZoneId), Tags: jsonValue(map[string]string{}), NativeDetails: jsonValue(details)}
	if item.DBInstanceStorage != nil {
		n := int64(*item.DBInstanceStorage)
		if n < 0 {
			return row, unexpectedResponse()
		}
		row.StorageGB = &n
	}
	if item.Category != nil && *item.Category != "" {
		category := *item.Category
		row.HAMode = &category
	}
	net, err := rdsRequest(ctx, p, key, region, func(client *rds.Client) (*rds.DescribeDBInstanceNetInfoResponse, error) {
		return client.DescribeDBInstanceNetInfoWithOptions(&rds.DescribeDBInstanceNetInfoRequest{DBInstanceId: dara.String(id)}, runtimeOptions())
	})
	if err != nil {
		return row, err
	}
	if net == nil || net.Body == nil || net.Body.DBInstanceNetInfos == nil {
		return row, unexpectedResponse()
	}
	endpoints := []resource.DatabaseEndpoint{}
	seen := map[string]bool{}
	knownPublic := true
	public := false
	for _, endpoint := range net.Body.DBInstanceNetInfos.DBInstanceNetInfo {
		if endpoint == nil {
			return row, unexpectedResponse()
		}
		address := dara.StringValue(endpoint.ConnectionString)
		if address == "" {
			address = dara.StringValue(endpoint.IPAddress)
		}
		if address == "" {
			return row, unexpectedResponse()
		}
		port, err := endpointPort(endpoint.Port)
		if err != nil {
			return row, err
		}
		nativeType := dara.StringValue(endpoint.IPType)
		identity := address + "/" + dara.StringValue(endpoint.Port) + "/" + nativeType
		if seen[identity] {
			return row, unexpectedResponse()
		}
		seen[identity] = true
		endpoints = append(endpoints, resource.DatabaseEndpoint{Address: address, Port: port, Type: nativeType})
		switch strings.ToLower(nativeType) {
		case "public":
			public = true
		case "private", "inner":
		default:
			knownPublic = false
		}
	}
	if public || knownPublic && len(endpoints) > 0 {
		row.PubliclyAccessible = &public
	}
	row.Endpoints = jsonValue(endpoints)
	return row, nil
}

func endpointPort(raw *string) (*int32, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(*raw, 10, 32)
	if err != nil || n < 1 || n > 65535 {
		return nil, unexpectedResponse()
	}
	v := int32(n)
	return &v, nil
}
