package sync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
)

const describeInstancesPage1 = `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  <nextToken>page-2</nextToken>
  <reservationSet>
    <item>
      <reservationId>r-001</reservationId>
      <instancesSet>
        <item>
          <instanceId>i-aaa</instanceId>
          <instanceType>t3.micro</instanceType>
          <instanceState><code>16</code><name>running</name></instanceState>
          <privateIpAddress>10.0.0.5</privateIpAddress>
          <ipAddress>54.10.20.30</ipAddress>
          <vpcId>vpc-1</vpcId>
          <subnetId>subnet-1</subnetId>
          <placement><availabilityZone>us-east-1a</availabilityZone></placement>
          <launchTime>2024-01-02T03:04:05Z</launchTime>
          <groupSet>
            <item><groupId>sg-sentinel-b</groupId><groupName>b</groupName></item>
            <item><groupId>sg-sentinel-a</groupId><groupName>a</groupName></item>
          </groupSet>
          <tagSet>
            <item><key>Name</key><value>web-1</value></item>
            <item><key>env</key><value>prod</value></item>
          </tagSet>
        </item>
        <item><instanceId>i-bbb</instanceId><instanceType>m7g.large</instanceType></item>
      </instancesSet>
    </item>
  </reservationSet>
</DescribeInstancesResponse>`

const describeInstancesPage2 = `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  <reservationSet>
    <item><instancesSet><item><instanceId>i-ccc</instanceId><instanceType>c7g.large</instanceType></item></instancesSet></item>
  </reservationSet>
</DescribeInstancesResponse>`

func TestEC2Fetcher_PaginatesFlattensAndMapsFields(t *testing.T) {
	var requests atomic.Int32
	client := newEC2Client(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := request.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		call := requests.Add(1)
		if got := request.Form.Get("Action"); got != "DescribeInstances" {
			t.Errorf("Action = %q", got)
		}
		writer.Header().Set("Content-Type", "text/xml")
		switch call {
		case 1:
			if token := request.Form.Get("NextToken"); token != "" {
				t.Errorf("first NextToken = %q", token)
			}
			_, _ = writer.Write([]byte(describeInstancesPage1))
		case 2:
			if token := request.Form.Get("NextToken"); token != "page-2" {
				t.Errorf("second NextToken = %q", token)
			}
			_, _ = writer.Write([]byte(describeInstancesPage2))
		default:
			t.Errorf("unexpected request %d", call)
			http.Error(writer, "unexpected request", http.StatusInternalServerError)
		}
	}))

	got, err := (EC2Fetcher{}).FetchInstances(context.Background(), &Clients{EC2: client})
	if err != nil {
		t.Fatalf("FetchInstances: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
	if len(got) != 3 {
		t.Fatalf("instances = %d, want 3: %#v", len(got), got)
	}
	instance := got[0]
	if instance.InstanceID != "i-aaa" || instance.InstanceType != "t3.micro" || instance.State != "running" || instance.Name != "web-1" {
		t.Errorf("identity fields = %#v", instance)
	}
	if instance.VPCID != "vpc-1" || instance.SubnetID != "subnet-1" || instance.AvailabilityZone != "us-east-1a" {
		t.Errorf("network fields = %#v", instance)
	}
	if instance.PrivateIP == nil || instance.PrivateIP.String() != "10.0.0.5" || instance.PublicIP == nil || instance.PublicIP.String() != "54.10.20.30" {
		t.Errorf("IP fields = private %v public %v", instance.PrivateIP, instance.PublicIP)
	}
	wantLaunch := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	if instance.LaunchTime == nil || !instance.LaunchTime.Equal(wantLaunch) {
		t.Errorf("LaunchTime = %v", instance.LaunchTime)
	}
	if got := string(instance.Tags); got != `{"Name":"web-1","env":"prod"}` {
		t.Errorf("Tags = %q", got)
	}
	if got[1].InstanceID != "i-bbb" || got[2].InstanceID != "i-ccc" {
		t.Errorf("flattened IDs = %q, %q, %q", got[0].InstanceID, got[1].InstanceID, got[2].InstanceID)
	}
	if !slices.Equal(instance.FirewallRefs, models.StringArray{"sg-sentinel-a", "sg-sentinel-b"}) {
		t.Errorf("FirewallRefs = %#v, want the sorted sentinels", instance.FirewallRefs)
	}
	for _, row := range got[1:] {
		if row.FirewallRefs == nil || len(row.FirewallRefs) != 0 {
			t.Errorf("FirewallRefs of %q = %#v, want observed empty", row.InstanceID, row.FirewallRefs)
		}
	}
	for _, row := range got {
		if !row.TagsObserved {
			t.Errorf("inline EC2 tags must be observed: %q", row.InstanceID)
		}
	}
}

func TestEC2InstanceToModel_NilAndInvalidFieldsAreSafe(t *testing.T) {
	row, err := ec2InstanceToModel(ec2types.Instance{
		InstanceId:       aws.String("i-safe"),
		PrivateIpAddress: aws.String("not-an-ip"),
		PublicIpAddress:  aws.String(""),
		Tags: []ec2types.Tag{
			{Key: nil, Value: aws.String("ignored")},
			{Key: aws.String("ignored"), Value: nil},
		},
	})
	if err != nil {
		t.Fatalf("ec2InstanceToModel: %v", err)
	}
	if row.InstanceID != "i-safe" {
		t.Fatalf("InstanceID = %q", row.InstanceID)
	}
	if row.AvailabilityZone != "" || row.State != "" || row.LaunchTime != nil {
		t.Fatalf("nil fields mapped incorrectly: %#v", row)
	}
	if row.PrivateIP != nil || row.PublicIP != nil {
		t.Fatalf("invalid IPs must remain nil: private=%v public=%v", row.PrivateIP, row.PublicIP)
	}
	if string(row.Tags) != `{}` {
		t.Fatalf("Tags = %q", row.Tags)
	}
	if !row.TagsObserved {
		t.Fatal("untagged EC2 instance must still be observed")
	}
}

func TestEC2Fetcher_SecondPageErrorDiscardsPartialItems(t *testing.T) {
	var requests atomic.Int32
	client := newEC2Client(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			writer.Header().Set("Content-Type", "text/xml")
			_, _ = writer.Write([]byte(describeInstancesPage1))
			return
		}
		http.Error(writer, "upstream failed", http.StatusInternalServerError)
	}))

	items, err := (EC2Fetcher{}).FetchInstances(context.Background(), &Clients{EC2: client})
	if err == nil {
		t.Fatal("expected second-page error")
	}
	if items != nil {
		t.Fatalf("partial items = %#v, want nil", items)
	}
}

func TestEC2Fetcher_RepeatedPaginationTokenDiscardsPartialItems(t *testing.T) {
	responses := []string{
		describeInstancesPage("token-a", "i-first"),
		describeInstancesPage("token-b", "i-second"),
		describeInstancesPage("token-a", "i-third"),
	}
	var requests atomic.Int32
	client := newEC2Client(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		call := int(requests.Add(1))
		if call > len(responses) {
			t.Errorf("request %d proves the repeated token loop was not stopped", call)
			http.Error(writer, "unexpected request", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/xml")
		_, _ = writer.Write([]byte(responses[call-1]))
	}))

	items, err := (EC2Fetcher{}).FetchInstances(context.Background(), &Clients{EC2: client})
	if items != nil || !errors.Is(err, ErrEC2PaginationTokenRepeated) {
		t.Fatalf("items=%#v err=%v", items, err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3", got)
	}
}

func describeInstancesPage(nextToken, instanceID string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  <nextToken>` + nextToken + `</nextToken>
  <reservationSet><item><instancesSet><item><instanceId>` + instanceID + `</instanceId></item></instancesSet></item></reservationSet>
</DescribeInstancesResponse>`
}

func TestEC2Fetcher_ContextCancellationDiscardsItems(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	client := newEC2Client(t, http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	// Registered after the server cleanup so LIFO cleanup releases the handler
	// before httptest waits for active connections to close.
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var itemsNil bool
	var fetchErr error
	go func() {
		items, err := (EC2Fetcher{}).FetchInstances(ctx, &Clients{EC2: client})
		itemsNil = items == nil
		fetchErr = err
		close(done)
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("FetchInstances did not honor cancellation")
	}
	if !itemsNil || fetchErr == nil || !errors.Is(fetchErr, context.Canceled) {
		t.Fatalf("itemsNil=%v err=%v", itemsNil, fetchErr)
	}
}

func TestEC2Fetcher_NilClientsReturnSafeError(t *testing.T) {
	for name, clients := range map[string]*Clients{"clients": nil, "ec2": {}} {
		t.Run(name, func(t *testing.T) {
			items, err := (EC2Fetcher{}).FetchInstances(context.Background(), clients)
			if items != nil || err == nil {
				t.Fatalf("items=%#v err=%v", items, err)
			}
			if !strings.Contains(err.Error(), "EC2 client") {
				t.Fatalf("unsafe or unclear error: %q", err)
			}
		})
	}
}

func groupIDs(ids ...string) []ec2types.GroupIdentifier {
	out := make([]ec2types.GroupIdentifier, len(ids))
	for i, id := range ids {
		out[i] = ec2types.GroupIdentifier{GroupId: aws.String(id), GroupName: aws.String("name-" + id)}
	}
	return out
}

func requireUnexpectedResponse(t *testing.T, err error) {
	t.Helper()
	biz, ok := apperr.AsBiz(err)
	if !ok || biz.Code != errs.CodeAssetsUnexpectedResponse {
		t.Fatalf("err = %v, want code %d", err, errs.CodeAssetsUnexpectedResponse)
	}
}

func TestEC2InstanceFirewallRefs(t *testing.T) {
	row, err := ec2InstanceToModel(ec2types.Instance{InstanceId: aws.String("i-1"), SecurityGroups: groupIDs("sg-b", "sg-a")})
	if err != nil {
		t.Fatalf("ec2InstanceToModel: %v", err)
	}
	if !slices.Equal(row.FirewallRefs, models.StringArray{"sg-a", "sg-b"}) {
		t.Fatalf("FirewallRefs = %#v", row.FirewallRefs)
	}

	none, err := ec2InstanceToModel(ec2types.Instance{InstanceId: aws.String("i-2")})
	if err != nil {
		t.Fatalf("ec2InstanceToModel: %v", err)
	}
	if none.FirewallRefs == nil || len(none.FirewallRefs) != 0 {
		t.Fatalf("FirewallRefs = %#v, want non-nil empty", none.FirewallRefs)
	}

	for name, groups := range map[string][]ec2types.GroupIdentifier{
		"empty GroupId":     groupIDs("sg-a", ""),
		"nil GroupId":       {{GroupName: aws.String("no-id")}},
		"blank GroupId":     groupIDs(" "),
		"duplicate GroupId": groupIDs("sg-a", "sg-b", "sg-a"),
		"too long GroupId":  groupIDs(strings.Repeat("g", 129)),
	} {
		t.Run(name, func(t *testing.T) {
			row, err := ec2InstanceToModel(ec2types.Instance{InstanceId: aws.String("i-bad"), SecurityGroups: groups})
			requireUnexpectedResponse(t, err)
			if row.InstanceID != "" || row.FirewallRefs != nil {
				t.Fatalf("a failed mapping returned a row: %#v", row)
			}
		})
	}
}

func describeInstancesGroupsPage(nextToken, instanceID string, groupIDs ...string) string {
	groups := ""
	for _, id := range groupIDs {
		groups += `<item><groupId>` + id + `</groupId><groupName>n</groupName></item>`
	}
	token := ""
	if nextToken != "" {
		token = `<nextToken>` + nextToken + `</nextToken>`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  ` + token + `
  <reservationSet><item><instancesSet><item><instanceId>` + instanceID + `</instanceId><groupSet>` + groups + `</groupSet></item></instancesSet></item></reservationSet>
</DescribeInstancesResponse>`
}

func servePages(t *testing.T, requests *atomic.Int32, pages ...string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		call := int(requests.Add(1))
		if call > len(pages) {
			t.Errorf("unexpected request %d", call)
			http.Error(writer, "unexpected request", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/xml")
		_, _ = writer.Write([]byte(pages[call-1]))
	}
}

func TestFetchInstancesValidationDiscardsPages(t *testing.T) {
	var requests atomic.Int32
	client := newEC2Client(t, servePages(t, &requests,
		describeInstancesGroupsPage("page-2", "i-valid", "sg-a"),
		describeInstancesGroupsPage("", "i-invalid", ""),
	))
	items, err := (EC2Fetcher{}).FetchInstances(context.Background(), &Clients{EC2: client})
	requireUnexpectedResponse(t, err)
	if items != nil {
		t.Fatalf("items = %#v, want nil", items)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
}

// The diagnosis of a malformed reference names the validating site only:
// neither the error text nor the diagnosis carries the response value.
func TestFetchInstancesMalformedRefDiagnosisIsPayloadFree(t *testing.T) {
	const sentinel = "sg-SENTINEL-PAYLOAD"
	for name, groups := range map[string][]string{
		"too long":  {sentinel + strings.Repeat("x", 129)},
		"duplicate": {sentinel, sentinel},
	} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			client := newEC2Client(t, servePages(t, &requests, describeInstancesGroupsPage("", "i-bad", groups...)))
			items, err := (EC2Fetcher{}).FetchInstances(context.Background(), &Clients{EC2: client})
			requireUnexpectedResponse(t, err)
			if items != nil {
				t.Fatalf("items = %#v", items)
			}
			requirePayloadFreeDiagnosis(t, err, "sync/ec2_fetcher.go:", sentinel)
		})
	}
}

func requirePayloadFreeDiagnosis(t *testing.T, err error, sitePrefix, sentinel string) {
	t.Helper()
	diagnosis, ok := errs.DiagnosisOf(err)
	if !ok {
		t.Fatalf("no diagnosis on %v", err)
	}
	if !strings.HasPrefix(diagnosis.Site, sitePrefix) || diagnosis.NativeCode != "" || diagnosis.Status != 0 {
		t.Fatalf("diagnosis = %#v, want only a %s site", diagnosis, sitePrefix)
	}
	if err.Error() != "cloud API returned an unexpected response" {
		t.Fatalf("error text = %q, want the fixed text", err.Error())
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(fmt.Sprintf("%#v", diagnosis), sentinel) {
		t.Fatalf("the sentinel leaked: %q / %#v", err.Error(), diagnosis)
	}
}
