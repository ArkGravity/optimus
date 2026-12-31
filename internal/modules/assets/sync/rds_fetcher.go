package sync

import (
	"context"
	"errors"
	"strings"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"gorm.io/datatypes"
)

// ErrRDSClientRequired is returned when a database sweep has no RDS client.
var ErrRDSClientRequired = errors.New("assets sync: RDS client is required")

// ErrRDSPaginationMarkerRepeated indicates a non-authoritative response cycle.
// The caller must discard all databases fetched before this error.
var ErrRDSPaginationMarkerRepeated = errors.New("assets sync: RDS pagination marker repeated")

type RDSFetcher struct{}

// FetchDatabases returns an authoritative region snapshot only after every
// DescribeDBInstances page has been fetched and validated successfully. Any
// failure, including a reference that fails validation (43210), discards
// every page fetched so far.
func (RDSFetcher) FetchDatabases(ctx context.Context, clients *Clients) ([]models.AWSDatabase, error) {
	if clients == nil || clients.RDS == nil {
		return nil, ErrRDSClientRequired
	}

	var out []models.AWSDatabase
	seenMarkers := make(map[string]struct{})
	paginator := rds.NewDescribeDBInstancesPaginator(clients.RDS, &rds.DescribeDBInstancesInput{
		MaxRecords: aws.Int32(100),
	}, func(options *rds.DescribeDBInstancesPaginatorOptions) {
		// Repeated markers are errors below, never an authoritative early stop.
		options.StopOnDuplicateToken = false
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, database := range page.DBInstances {
			row, err := rdsDatabaseToModel(database)
			if err != nil {
				return nil, err
			}
			out = append(out, row)
		}

		nextMarker := aws.ToString(page.Marker)
		if nextMarker != "" {
			if _, seen := seenMarkers[nextMarker]; seen {
				return nil, ErrRDSPaginationMarkerRepeated
			}
			seenMarkers[nextMarker] = struct{}{}
		}
	}
	return out, nil
}

// rdsDatabaseToModel maps one database. It fails with 43210 when a present
// subnet group has no VPC, or a subnet or security group reference is empty
// or too long; the error carries the validating site only, never the
// response value.
func rdsDatabaseToModel(database rdstypes.DBInstance) (models.AWSDatabase, error) {
	networkRef, subnetRefs, err := rdsSubnetGroupRefs(database.DBSubnetGroup)
	if err != nil {
		return models.AWSDatabase{}, err
	}
	securityGroups := make([]string, 0, len(database.VpcSecurityGroups))
	for _, membership := range database.VpcSecurityGroups {
		securityGroups = append(securityGroups, aws.ToString(membership.VpcSecurityGroupId))
	}
	firewallRefs, ok := resource.CanonicalRefs(securityGroups)
	if !ok {
		return models.AWSDatabase{}, errs.UnexpectedResponse()
	}
	row := models.AWSDatabase{
		DBInstanceID:       aws.ToString(database.DBInstanceIdentifier),
		Engine:             aws.ToString(database.Engine),
		EngineVersion:      aws.ToString(database.EngineVersion),
		InstanceClass:      aws.ToString(database.DBInstanceClass),
		Status:             aws.ToString(database.DBInstanceStatus),
		MultiAZ:            aws.ToBool(database.MultiAZ),
		PubliclyAccessible: aws.ToBool(database.PubliclyAccessible),
		Tags:               datatypes.JSON(RDSTagJSON(database.TagList)),
		TagsObserved:       true,
		NetworkRef:         &networkRef,
		SubnetRefs:         subnetRefs,
		FirewallRefs:       firewallRefs,
	}
	if database.Endpoint != nil {
		row.Endpoint = aws.ToString(database.Endpoint.Address)
		if database.Endpoint.Port != nil {
			port := *database.Endpoint.Port
			row.Port = &port
		}
	}
	if database.AllocatedStorage != nil {
		storage := *database.AllocatedStorage
		row.StorageGB = &storage
	}
	return row, nil
}

// rdsSubnetGroupRefs returns the VPC and canonical subnet set of a subnet
// group. An absent group is observed: none (an empty VPC and an empty set);
// a present group without a VPC is invalid. Duplicate subnets are de-duplicated.
func rdsSubnetGroupRefs(group *rdstypes.DBSubnetGroup) (string, models.StringArray, error) {
	if group == nil {
		return "", models.StringArray{}, nil
	}
	networkRef := aws.ToString(group.VpcId)
	if strings.TrimSpace(networkRef) == "" {
		return "", nil, errs.UnexpectedResponse()
	}
	subnets := make([]string, 0, len(group.Subnets))
	for _, subnet := range group.Subnets {
		subnets = append(subnets, aws.ToString(subnet.SubnetIdentifier))
	}
	subnetRefs, ok := resource.CanonicalRefs(subnets)
	if !ok {
		return "", nil, errs.UnexpectedResponse()
	}
	return networkRef, subnetRefs, nil
}
