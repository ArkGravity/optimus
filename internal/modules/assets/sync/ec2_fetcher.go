package sync

import (
	"context"
	"errors"
	"net"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"gorm.io/datatypes"
)

var errEC2ClientRequired = errors.New("assets sync: EC2 client is required")

// ErrEC2PaginationTokenRepeated indicates a non-authoritative response cycle.
// The caller must discard all items fetched before this error.
var ErrEC2PaginationTokenRepeated = errors.New("assets sync: EC2 pagination token repeated")

type EC2Fetcher struct{}

// FetchInstances returns an authoritative region snapshot only after every
// DescribeInstances page has been fetched and validated successfully. Any
// failure, including a reference that fails validation (43210), discards
// every page fetched so far.
func (EC2Fetcher) FetchInstances(ctx context.Context, clients *Clients) ([]models.AWSInstance, error) {
	if clients == nil || clients.EC2 == nil {
		return nil, errEC2ClientRequired
	}

	var out []models.AWSInstance
	seenTokens := make(map[string]struct{})
	paginator := ec2.NewDescribeInstancesPaginator(clients.EC2, &ec2.DescribeInstancesInput{
		MaxResults: aws.Int32(100),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if _, seen := seenTokens[token]; seen {
				return nil, ErrEC2PaginationTokenRepeated
			}
			seenTokens[token] = struct{}{}
		}
		for _, reservation := range page.Reservations {
			for _, instance := range reservation.Instances {
				row, err := ec2InstanceToModel(instance)
				if err != nil {
					return nil, err
				}
				out = append(out, row)
			}
		}
	}
	return out, nil
}

// ec2InstanceToModel maps one instance. It fails with 43210 when a security
// group reference is empty, duplicated or too long; the error carries the
// validating site only, never the response value.
func ec2InstanceToModel(instance ec2types.Instance) (models.AWSInstance, error) {
	firewallRefs, err := ec2FirewallRefs(instance.SecurityGroups)
	if err != nil {
		return models.AWSInstance{}, err
	}
	row := models.AWSInstance{
		InstanceID:   aws.ToString(instance.InstanceId),
		InstanceType: string(instance.InstanceType),
		Name:         EC2TagName(instance.Tags),
		VPCID:        aws.ToString(instance.VpcId),
		SubnetID:     aws.ToString(instance.SubnetId),
		Tags:         datatypes.JSON(EC2TagJSON(instance.Tags)),
		TagsObserved: true,
		FirewallRefs: firewallRefs,
	}
	if instance.State != nil {
		row.State = string(instance.State.Name)
	}
	if instance.Placement != nil {
		row.AvailabilityZone = aws.ToString(instance.Placement.AvailabilityZone)
	}
	if privateIP := parseIP(instance.PrivateIpAddress); privateIP != nil {
		row.PrivateIP = privateIP
	}
	if publicIP := parseIP(instance.PublicIpAddress); publicIP != nil {
		row.PublicIP = publicIP
	}
	if instance.LaunchTime != nil {
		launchTime := *instance.LaunchTime
		row.LaunchTime = &launchTime
	}
	return row, nil
}

// ec2FirewallRefs returns the canonical security group set; no groups is the
// observed empty set. A duplicate GroupId is invalid for EC2 (unlike the
// other collectors, which de-duplicate), so it is checked before
// canonicalization removes it.
func ec2FirewallRefs(groups []ec2types.GroupIdentifier) (models.StringArray, error) {
	ids := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		id := aws.ToString(group.GroupId)
		if _, duplicate := seen[id]; duplicate {
			return nil, errs.UnexpectedResponse()
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	refs, ok := resource.CanonicalRefs(ids)
	if !ok {
		return nil, errs.UnexpectedResponse()
	}
	return refs, nil
}

func parseIP(value *string) *net.IP {
	if value == nil {
		return nil
	}
	parsed := net.ParseIP(*value)
	if parsed == nil {
		return nil
	}
	return &parsed
}
