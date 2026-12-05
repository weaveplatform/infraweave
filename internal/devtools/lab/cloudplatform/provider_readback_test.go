package cloudplatform_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

func TestUnitProviderReadbackChecksOwnerAndClusterIndependently(t *testing.T) {
	t.Parallel()
	const owner = "iw-lab-0123456789abcdef0123456789abcdef"
	const subscription = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const group = "/subscriptions/" + subscription + "/resourceGroups/lab_group"
	const searchAWS = "aws resourcegroupstaggingapi get-resources --region eu-north-1 --tag-filters Key=" + journal.OwnerLabel + ",Values=" + owner
	const searchAzure = "az resource list --subscription " + subscription + " --tag " + journal.OwnerLabel + "=" + owner
	const searchAzureGroup = "az group list --subscription " + subscription + " --tag " + journal.OwnerLabel + "=" + owner
	const searchGoogle = "gcloud asset search-all-resources --scope=projects/lab-project --query=labels." + journal.GoogleOwnerLabel + "=" + owner
	const awsLookup = "aws eks describe-cluster --region eu-north-1 --name lab-workers"
	const azureLookup = "az aks show --subscription " + subscription + " --resource-group lab_group --name lab-workers"
	const googleLookup = "gcloud container clusters describe lab-workers --location europe-west1 --project lab-project"
	const googleAsset = "//container.googleapis.com/" + googleCluster

	for _, tc := range []struct {
		name     string
		provider func(command.Runner) cloudplatform.ReadbackProvider
		ids      map[string]string
		owned    []string
		replies  []probeReply
	}{
		{
			name: "aws", provider: func(r command.Runner) cloudplatform.ReadbackProvider { return aws.Provider{Runner: r} },
			ids: map[string]string{"account_id": "123456789012", "region": "eu-north-1"}, owned: []string{awsCluster},
			replies: []probeReply{
				{searchAWS, `{"ResourceTagMappingList":[{"ResourceARN":"` + awsCluster + `"}]}`, ""},
				{awsLookup, `{"cluster":{"name":"lab-workers"}}`, ""},
				{awsLookup, "", "An error occurred (ResourceNotFoundException) when calling the DescribeCluster operation: missing"},
				{awsLookup, `{"cluster":{"name":"other"}}`, ""},
				{searchAWS, `{"ResourceTagMappingList":[],"PaginationToken":"more"}`, ""},
			},
		},
		{
			name: "azure", provider: func(r command.Runner) cloudplatform.ReadbackProvider { return azure.Provider{Runner: r} },
			ids: map[string]string{"subscription_id": subscription, "resource_group_name": "lab_group"}, owned: []string{azureCluster, group},
			replies: []probeReply{
				{searchAzure, `[{"id":"` + azureCluster + `"}]`, ""},
				{searchAzureGroup, `[{"id":"` + group + `"}]`, ""},
				{azureLookup, `{"id":"` + azureCluster + `"}`, ""},
				{azureLookup, "", "ERROR: (ResourceNotFound) The resource could not be found"},
				{azureLookup, `{"id":"` + group + `"}`, ""},
				{searchAzure, `[{"id":"/subscriptions/other/resourceGroups/lab_group"}]`, ""},
			},
		},
		{
			name: "google", provider: func(r command.Runner) cloudplatform.ReadbackProvider { return google.Provider{Runner: r} },
			ids: map[string]string{"project_id": "lab-project", "location": "europe-west1"}, owned: []string{googleAsset},
			replies: []probeReply{
				{searchGoogle, `[{"name":"` + googleAsset + `"}]`, ""},
				{googleLookup, `{"name":"lab-workers"}`, ""},
				{googleLookup, "", "ERROR: (gcloud.container.clusters.describe) NOT_FOUND: missing"},
				{googleLookup, "", "ERROR: (gcloud.container.clusters.describe) NOT_FOUND: missing or the caller lacks permission"},
				{searchGoogle, `[{"name":"unexpected"}]`, ""},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := &replyRunner{t: t, replies: tc.replies}
			provider := tc.provider(fixture)
			ctx := t.Context()
			if _, err := provider.FindOwned(ctx, tc.ids, "invalid,owner"); err == nil {
				t.Fatal("accepted an invalid owner filter")
			}
			owned, err := provider.FindOwned(ctx, tc.ids, owner)
			if err != nil || !slices.Equal(owned, tc.owned) {
				t.Fatalf("owner search = %v, %v, want %v", owned, err, tc.owned)
			}
			for _, want := range []struct{ present, failed bool }{{true, false}, {false, false}, {false, true}} {
				present, err := provider.ClusterPresent(ctx, tc.ids, "lab-workers")
				if present != want.present || (err != nil) != want.failed {
					t.Fatalf("cluster readback = %t, %v, want %+v", present, err, want)
				}
			}
			if _, err := provider.FindOwned(ctx, tc.ids, owner); err == nil {
				t.Fatal("accepted an incomplete or unexpected owner search")
			}
			if len(fixture.replies) != 0 {
				t.Fatal("some provider commands did not run")
			}
		})
	}
}

func TestUnitAWSOwnerReadbackRejectsAnUnavailableOrForeignInventory(t *testing.T) {
	t.Parallel()
	const owner = "iw-lab-0123456789abcdef0123456789abcdef"
	const call = "aws resourcegroupstaggingapi get-resources --region eu-north-1 --tag-filters Key=" + journal.OwnerLabel + ",Values=" + owner
	ids := map[string]string{"account_id": "123456789012", "region": "eu-north-1"}
	for _, body := range []string{`null`, `{"ResourceTagMappingList":[{"ResourceARN":"arn:aws:eks:eu-north-1:000000000000:cluster/other"}]}`} {
		runner := &replyRunner{t: t, replies: []probeReply{{call, body, ""}}}
		provider := aws.Provider{Runner: runner}
		if found, err := provider.FindOwned(t.Context(), ids, owner); err == nil || len(found) != 0 || len(runner.replies) != 0 {
			t.Fatalf("accepted an incomplete or foreign inventory: %v, %v", found, err)
		}
	}
}

func TestUnitAzureFixtureOwnerReadbackRequiresTheExactResourceGroup(t *testing.T) {
	t.Parallel()
	const owner = "iw-lab-0123456789abcdef0123456789abcdef"
	const subscription = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const group = "Lab_Group"
	const call = "az resource list --subscription " + subscription + " --tag " + journal.OwnerLabel + "=" + owner + " --resource-group " + group
	const resource = "/subscriptions/" + subscription + "/resourceGroups/lab_group/providers/Microsoft.Storage/storageAccounts/fixture"
	for _, tc := range []struct {
		name, group string
		want        []string
		replies     []probeReply
	}{
		{"matching group", group, []string{resource}, []probeReply{{call, `[{"id":"` + resource + `"}]`, ""}}},
		{"empty group", group, []string{}, []probeReply{{call, `[]`, ""}}},
		{"missing group", "", nil, nil},
		{"incomplete result", group, nil, []probeReply{{call, `null`, ""}}},
		{"unavailable result", group, nil, []probeReply{{call, `{}`, ""}}},
		{"sibling group", group, nil, []probeReply{{call, `[{"id":"` + strings.Replace(resource, "lab_group/", "lab_group_other/", 1) + `"}]`, ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &replyRunner{t: t, replies: tc.replies}
			provider := azure.Provider{Runner: runner, FixtureResourceGroup: true}
			ids := map[string]string{"subscription_id": subscription, "resource_group_name": tc.group}
			owned, err := provider.FindOwned(t.Context(), ids, owner)
			if !slices.Equal(owned, tc.want) || (err != nil) != (tc.want == nil) || len(runner.replies) != 0 {
				t.Fatalf("owner search = %v, %v, want %v after all provider calls", owned, err, tc.want)
			}
		})
	}
}

func TestUnitAWSReadbackSeparatesScheduledFromIndefiniteDeletion(t *testing.T) {
	t.Parallel()
	const key = "arn:aws:kms:eu-north-1:123456789012:key/example-key"
	for _, tc := range []struct {
		name, response, stderr string
		want                   cloudplatform.DeletionState
	}{
		{"scheduled", `{"KeyMetadata":{"Arn":"` + key + `","KeyState":"PendingDeletion","DeletionDate":"2026-12-15T12:00:00Z"}}`, "", cloudplatform.Scheduled},
		{"wire timestamp", `{"KeyMetadata":{"Arn":"` + key + `","KeyState":"PendingDeletion","DeletionDate":1797336000.125}}`, "", cloudplatform.Scheduled},
		{"pending without a date", `{"KeyMetadata":{"Arn":"` + key + `","KeyState":"PendingDeletion"}}`, "", cloudplatform.Present},
		{"invalid date", `{"KeyMetadata":{"Arn":"` + key + `","KeyState":"PendingDeletion","DeletionDate":"private-date"}}`, "", ""},
		{"replicas", `{"KeyMetadata":{"Arn":"` + key + `","KeyState":"PendingReplicaDeletion"}}`, "", cloudplatform.Present},
		{"absent", "", `An error occurred (NotFoundException) when calling the DescribeKey operation: unavailable`, cloudplatform.Absent},
		{"refused", "", `An error occurred (AccessDeniedException) when calling the DescribeKey operation: account-denied`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := replyRunner{t: t, replies: []probeReply{{"aws kms describe-key --region eu-north-1 --key-id " + key, tc.response, tc.stderr}}}
			p := aws.Provider{Runner: &fixture}
			state, err := p.ResourceState(t.Context(), map[string]string{"account_id": "123456789012", "region": "eu-north-1"}, "kms:key", key)
			if state != tc.want || (err != nil) != (tc.want == "") ||
				err != nil && (strings.Contains(err.Error(), "account-denied") || strings.Contains(err.Error(), "private-date")) {
				t.Fatalf("key readback = %q, %v", state, err)
			}
			if len(fixture.replies) != 0 {
				t.Fatal("describe-key did not run")
			}
		})
	}
}

func TestUnitAWSSecretReadbackRequiresAValidDeletionTimestamp(t *testing.T) {
	t.Parallel()
	const secret = "arn:aws:secretsmanager:eu-north-1:123456789012:secret:fixture-abc123"
	const describe = "aws secretsmanager describe-secret --region eu-north-1 --secret-id " + secret
	ids := map[string]string{"account_id": "123456789012", "region": "eu-north-1"}
	for _, tc := range []struct {
		name, timestamp string
		want            cloudplatform.DeletionState
	}{
		{"no timestamp", "", cloudplatform.Present},
		{"null timestamp", `,"DeletedDate":null`, cloudplatform.Present},
		{"ISO timestamp", `,"DeletedDate":"2026-12-15T12:00:00+00:00"`, cloudplatform.Scheduled},
		{"wire timestamp", `,"DeletedDate":1797336000.125`, cloudplatform.Scheduled},
		{"unexpected response", `,"DeletedDate":{"value":"private-date"}`, ""},
		{"zero timestamp", `,"DeletedDate":0`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &replyRunner{t: t, replies: []probeReply{{describe, `{"ARN":"` + secret + `"` + tc.timestamp + `}`, ""}}}
			provider := aws.Provider{Runner: runner}
			state, err := provider.ResourceState(t.Context(), ids, "secretsmanager:secret", secret)
			if state != tc.want || (err != nil) != (tc.want == "") || len(runner.replies) != 0 ||
				err != nil && strings.Contains(err.Error(), "private-date") {
				t.Fatalf("secret readback = %q, %v, want %q", state, err, tc.want)
			}
		})
	}
}

func TestUnitAzureReadbackVerifiesAnAutomaticVaultPurge(t *testing.T) {
	t.Parallel()
	const sub = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const vault = "/subscriptions/" + sub + "/resourceGroups/lab_group/providers/Microsoft.KeyVault/vaults/lab-vault"
	const show = "az resource show --subscription " + sub + " --ids " + vault
	const list = "az keyvault list-deleted --subscription " + sub + " --resource-type vault"
	for _, tc := range []struct {
		name, active, deleted string
		want                  cloudplatform.DeletionState
	}{
		{"active vault", `{"id":"` + vault + `"}`, "", cloudplatform.Present},
		{"scheduled vault", "", `[{"properties":{"vaultId":"` + vault + `","scheduledPurgeDate":"2026-12-15T12:00:00Z"}}]`, cloudplatform.Scheduled},
		{"purged vault", "", `[]`, cloudplatform.Absent},
		{"deleted listing unavailable", "", `null`, ""},
		{"deleted vault without a purge date", "", `[{"properties":{"vaultId":"` + vault + `"}}]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			replies := []probeReply{{show, tc.active, ""}}
			if tc.deleted != "" {
				replies = []probeReply{{show, "", "ERROR: (ResourceNotFound) The resource could not be found"}, {list, tc.deleted, ""}}
			}
			runner := replyRunner{t: t, replies: replies}
			p := azure.Provider{Runner: &runner}
			state, err := p.ResourceState(t.Context(), map[string]string{"subscription_id": sub}, "Microsoft.KeyVault/vaults", vault)
			if state != tc.want || (err != nil) != (tc.want == "") || len(runner.replies) != 0 {
				t.Fatalf("vault readback = %q, %v, want %q", state, err, tc.want)
			}
		})
	}
}

func TestUnitGoogleReadbackChecksUnlabelledResourcesAndKeyVersions(t *testing.T) {
	t.Parallel()
	const kms = "projects/lab-project/locations/global/keyRings/lab/cryptoKeys/key"
	const network = "projects/lab-project/global/networks/lab-net"
	runner := replyRunner{t: t, replies: []probeReply{
		{"gcloud compute networks describe lab-net --project lab-project", "", "ERROR: (gcloud.compute.networks.describe) NOT_FOUND: network"},
		{"gcloud compute networks describe lab-net --project lab-project", "", "ERROR: (gcloud.compute.networks.describe) NOT_FOUND: network or the caller lacks permission"},
		{
			"gcloud kms keys versions list --location global --keyring lab --key key --project lab-project",
			`[{"name":"` + kms + `/cryptoKeyVersions/1","state":"DESTROY_SCHEDULED","destroyTime":"2026-12-06T12:00:00Z"}]`, "",
		},
		{
			"gcloud kms keys versions list --location global --keyring lab --key key --project lab-project",
			`[{"name":"` + kms + `/cryptoKeyVersions/2","state":"DISABLED"}]`, "",
		},
	}}
	p := google.Provider{Runner: &runner}
	ids := map[string]string{"project_id": "lab-project"}
	for _, tc := range []struct {
		kind, id string
		want     cloudplatform.DeletionState
	}{
		{"network", network, cloudplatform.Absent},
		{"network", network, ""},
		{"kms-crypto-key", kms, cloudplatform.Scheduled},
		{"kms-crypto-key", kms, cloudplatform.Present},
		{"network", "projects/other/global/networks/lab-net", ""},
	} {
		state, err := p.ResourceState(t.Context(), ids, tc.kind, tc.id)
		if state != tc.want || (err != nil) != (tc.want == "") || err != nil && strings.Contains(err.Error(), "lacks permission") {
			t.Fatalf("%s readback = %q, %v, want %q", tc.kind, state, err, tc.want)
		}
	}
	if len(runner.replies) != 0 {
		t.Fatal("did not read each Google resource")
	}
}

func TestUnitAzureReadbackChecksTheContainerAppsResourceGroup(t *testing.T) {
	t.Parallel()
	const subscription = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const group = "/subscriptions/" + subscription + "/resourceGroups/managed-apps"
	const show = "az group show --subscription " + subscription + " --name managed-apps"
	for _, tc := range []struct {
		name, id string
		want     cloudplatform.DeletionState
		replies  []probeReply
	}{
		{"matching managed group", group, cloudplatform.Present, []probeReply{{show, `{"id":"` + group + `"}`, ""}}},
		{"group removed", group, cloudplatform.Absent, []probeReply{{show, "", "ERROR: (ResourceGroupNotFound) The group was not found"}}},
		{"group from another subscription", "/subscriptions/other/resourceGroups/managed-apps", "", nil},
		{"ambiguous group lookup", group, "", []probeReply{{show, "", "ERROR: (AuthorizationFailed) The caller cannot read the group"}}},
		{"response identifies another group", group, "", []probeReply{{show, `{"id":"` + group + `-replacement"}`, ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &replyRunner{t: t, replies: tc.replies}
			provider := azure.Provider{Runner: runner}
			state, err := provider.ResourceState(t.Context(), map[string]string{"subscription_id": subscription}, "Microsoft.Resources/resourceGroups", tc.id)
			if state != tc.want || (err != nil) != (tc.want == "") || len(runner.replies) != 0 {
				t.Fatalf("readback = %q, %v, want %q after all provider calls", state, err, tc.want)
			}
		})
	}
}

func TestUnitGoogleReadbackScopesRegionalResourcesAndServicePeering(t *testing.T) {
	t.Parallel()
	const project = "projects/lab-project/"
	const network = project + "global/networks/lab-net"
	const peer = "servicenetworking.googleapis.com"
	networkFound := probeReply{"gcloud compute networks describe lab-net --project lab-project", `{"name":"lab-net"}`, ""}
	const listPeers = "gcloud services vpc-peerings list --network lab-net --service " + peer + " --project lab-project"
	for _, tc := range []struct {
		name, kind, id string
		want           cloudplatform.DeletionState
		replies        []probeReply
	}{
		{
			name: "regional subnetwork exists", kind: "compute:subnetwork", id: project + "regions/europe-west1/subnetworks/lab-subnet",
			want: cloudplatform.Present, replies: []probeReply{
				{"gcloud compute subnets describe lab-subnet --region europe-west1 --project lab-project", `{"name":"lab-subnet"}`, ""},
			},
		},
		{
			name: "regional router removed", kind: "compute:router", id: project + "regions/europe-west1/routers/lab-router",
			want: cloudplatform.Absent, replies: []probeReply{
				{"gcloud compute routers describe lab-router --region europe-west1 --project lab-project", "", "ERROR: (gcloud.compute.routers.describe) NOT_FOUND: router"},
			},
		},
		{name: "router in another project", kind: "compute:router", id: "projects/other/regions/europe-west1/routers/lab-router"},
		{
			name: "node pool missing", kind: "container:node-pool", id: project + "locations/europe-west1/clusters/lab/nodePools/main",
			want: cloudplatform.Absent, replies: []probeReply{
				{
					"gcloud container node-pools describe main --location europe-west1 --cluster lab --project lab-project", "",
					"ERROR: (gcloud.container.node-pools.describe) NOT_FOUND: node pool",
				},
			},
		},
		{name: "node pool without a cluster", kind: "container:node-pool", id: project + "locations/europe-west1/clusters//nodePools/main"},
		{
			name: "peering still present", kind: "service-networking-connection", id: "/" + network + ":" + peer,
			want: cloudplatform.Present, replies: []probeReply{networkFound, {listPeers, `[{"peering":"servicenetworking-googleapis-com"}]`, ""}},
		},
		{
			name: "peering removed", kind: "service-networking-connection", id: network + ":" + peer,
			want: cloudplatform.Absent, replies: []probeReply{networkFound, {listPeers, `[]`, ""}},
		},
		{
			name: "peering search incomplete", kind: "service-networking-connection", id: network + ":" + peer,
			replies: []probeReply{networkFound, {listPeers, `null`, ""}},
		},
		{
			name: "network already removed", kind: "service-networking-connection", id: network + ":" + peer,
			want: cloudplatform.Absent, replies: []probeReply{
				{networkFound.command, "", "ERROR: (gcloud.compute.networks.describe) NOT_FOUND: network"},
			},
		},
		{name: "invalid peering service", kind: "service-networking-connection", id: network + ":other.googleapis.com"},
		{name: "peering in another project", kind: "service-networking-connection", id: "projects/other/global/networks/lab-net:" + peer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &replyRunner{t: t, replies: tc.replies}
			provider := google.Provider{Runner: runner}
			state, err := provider.ResourceState(t.Context(), map[string]string{"project_id": "lab-project"}, tc.kind, tc.id)
			if state != tc.want || (err != nil) != (tc.want == "") || len(runner.replies) != 0 {
				t.Fatalf("readback = %q, %v, want %q after all provider calls", state, err, tc.want)
			}
		})
	}
}

func TestUnitObjectStoreReadbackRequiresExactProviderResponses(t *testing.T) {
	t.Parallel()
	const bucket = "iw-obj-0123456789abcdef0123456789abcdef"
	const subscription = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const accountID = "/subscriptions/" + subscription + "/resourceGroups/lab_group/providers/Microsoft.Storage/storageAccounts/iwobj0123456789abcdef01"
	runner := &replyRunner{t: t, replies: []probeReply{
		{
			"aws s3api get-bucket-tagging --region eu-north-1 --bucket " + bucket + " --expected-bucket-owner 123456789012",
			"",
			"An error occurred (NoSuchBucket) when calling the GetBucketTagging operation: missing",
		},
		{
			"aws s3api get-bucket-tagging --region eu-north-1 --bucket " + bucket + " --expected-bucket-owner 123456789012",
			"",
			"An error occurred (AccessDenied) when calling the GetBucketTagging operation: refused",
		},
		{"az resource show --subscription " + subscription + " --ids " + accountID, `{"id":"` + accountID + `"}`, ""},
		{"az resource show --subscription " + subscription + " --ids " + accountID, "", "ERROR: (ResourceNotFound) The resource could not be found"},
		{"gcloud storage buckets describe gs://" + bucket + " --raw --project lab-project", "", "ERROR: (gcloud.storage.buckets.describe) gs://" + bucket + " not found: 404."},
		{"gcloud storage buckets describe gs://" + bucket + " --raw --project lab-project", `{"name":"` + bucket + `","projectNumber":"42"}`, ""},
		{"gcloud storage buckets describe gs://" + bucket + " --raw --project lab-project", `{"name":"` + bucket + `","projectNumber":"41"}`, ""},
	}}
	s3 := aws.Provider{Runner: runner}
	blob := azure.Provider{Runner: runner}
	gcs := google.Provider{Runner: runner}
	awsIDs := map[string]string{"account_id": "123456789012", "region": "eu-north-1"}
	azureIDs := map[string]string{"subscription_id": subscription, "resource_group_name": "lab_group"}
	googleIDs := map[string]string{"project_id": "lab-project", "project_number": "42"}
	for _, tc := range []struct {
		provider cloudplatform.ReadbackProvider
		ids      map[string]string
		kind, id string
		want     cloudplatform.DeletionState
	}{
		{s3, awsIDs, "s3:bucket", "arn:aws:s3:::" + bucket, cloudplatform.Absent},
		{s3, awsIDs, "s3:bucket", "arn:aws:s3:::" + bucket, ""},
		{blob, azureIDs, "Microsoft.Storage/storageAccounts", accountID, cloudplatform.Present},
		{blob, azureIDs, "Microsoft.Storage/storageAccounts", accountID, cloudplatform.Absent},
		{gcs, googleIDs, "storage:bucket", "projects/_/buckets/" + bucket, cloudplatform.Absent},
		{gcs, googleIDs, "storage:bucket", "projects/_/buckets/" + bucket, cloudplatform.Present},
		{gcs, googleIDs, "storage:bucket", "projects/_/buckets/" + bucket, ""},
	} {
		state, err := tc.provider.ResourceState(t.Context(), tc.ids, tc.kind, tc.id)
		if state != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s readback = %q, %v, want %q", tc.kind, state, err, tc.want)
		}
	}
	if len(runner.replies) != 0 {
		t.Fatal("did not read each bucket and account")
	}
}

func TestUnitAWSGatewayReadbackChecksTheExactRunResources(t *testing.T) {
	t.Parallel()
	const region = "eu-north-1"
	const api = "arn:aws:apigateway:" + region + "::/apis/a123"
	const link = "arn:aws:apigateway:" + region + "::/vpclinks/b123"
	runner := &replyRunner{t: t, replies: []probeReply{
		{"aws apigatewayv2 get-api --region " + region + " --api-id a123", `{"ApiId":"a123"}`, ""},
		{"aws apigatewayv2 get-vpc-link --region " + region + " --vpc-link-id b123", "", "An error occurred (NotFoundException) when calling the GetVpcLink operation: missing"},
		{"aws apigatewayv2 get-api --region " + region + " --api-id a123", `{"ApiId":"other"}`, ""},
	}}
	p := aws.Provider{Runner: runner}
	ids := map[string]string{"region": region}
	for _, tc := range []struct {
		kind, id string
		want     cloudplatform.DeletionState
	}{
		{"apigateway:api", api, cloudplatform.Present},
		{"apigateway:vpc-link", link, cloudplatform.Absent},
		{"apigateway:api", api, ""},
		{"apigateway:api", link, ""},
		{"apigateway:api", "arn:aws:apigateway:eu-west-2::/apis/a123", ""},
	} {
		got, err := p.ResourceState(t.Context(), ids, tc.kind, tc.id)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("%s readback for %s = %q, %v, want %q", tc.kind, tc.id, got, err, tc.want)
		}
	}
	if len(runner.replies) != 0 {
		t.Fatal("readback omitted an API Gateway resource")
	}
}

func TestUnitWorkerReadbackRecognizesTheDeployedStorageAccounts(t *testing.T) {
	t.Parallel()
	const awsID = "arn:aws:s3:::iwlab-1234567890-123456789012-eu-north-1"
	const sub = "97507e1c-12ad-4826-bc44-6d043bd32889"
	const azureID = "/subscriptions/" + sub + "/resourceGroups/lab_group/providers/Microsoft.Storage/storageAccounts/iwp1234567890abcdef"
	const googleID = "projects/_/buckets/lab-project-iw-01234567"
	runner := &replyRunner{t: t, replies: []probeReply{
		{"aws s3api get-bucket-tagging --region eu-north-1 --bucket iwlab-1234567890-123456789012-eu-north-1 --expected-bucket-owner 123456789012", `{"TagSet":[]}`, ""},
		{"az resource show --subscription " + sub + " --ids " + azureID, `{"id":"` + azureID + `"}`, ""},
		{"gcloud storage buckets describe gs://lab-project-iw-01234567 --raw --project lab-project", `{"name":"lab-project-iw-01234567","projectNumber":"111222333444"}`, ""},
	}}
	for _, tc := range []struct {
		provider cloudplatform.ReadbackProvider
		ids      map[string]string
		kind, id string
	}{
		{aws.Provider{Runner: runner}, map[string]string{"region": "eu-north-1", "account_id": "123456789012"}, "s3:bucket", awsID},
		{azure.Provider{Runner: runner}, map[string]string{"subscription_id": sub}, "Microsoft.Storage/storageAccounts", azureID},
		{google.Provider{Runner: runner}, map[string]string{"project_id": "lab-project", "project_number": "111222333444"}, "storage:bucket", googleID},
	} {
		state, err := tc.provider.ResourceState(t.Context(), tc.ids, tc.kind, tc.id)
		if err != nil || state != cloudplatform.Present {
			t.Fatalf("%s readback = %q, %v", tc.kind, state, err)
		}
	}
	if _, err := (google.Provider{Runner: runner}).ResourceState(t.Context(), map[string]string{"project_id": "other-project"}, "storage:bucket", googleID); err == nil {
		t.Fatal("accepted a host bucket outside the recorded project")
	}
	if len(runner.replies) != 0 {
		t.Fatal("readback omitted a deployed object store")
	}
}

func TestUnitReadbackPreservesCancellationAndRejectsMalformedProviderOutput(t *testing.T) {
	t.Parallel()
	const bucket = "iw-obj-0123456789abcdef0123456789abcdef"
	const privateOutput = "private-provider-output"
	ids := map[string]string{"account_id": "123456789012", "region": "eu-north-1"}
	runner := &replyRunner{t: t, replies: []probeReply{{
		command: "aws s3api get-bucket-tagging --region eu-north-1 --bucket " + bucket + " --expected-bucket-owner 123456789012",
		body:    privateOutput,
	}}}
	provider := aws.Provider{Runner: runner}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state, err := provider.ResourceState(ctx, ids, "s3:bucket", "arn:aws:s3:::"+bucket)
	if state != "" || !errors.Is(err, context.Canceled) || len(runner.replies) != 1 {
		t.Fatalf("cancelled readback started a command or recorded a deletion state: %q, %v", state, err)
	}
	state, err = provider.ResourceState(t.Context(), ids, "s3:bucket", "arn:aws:s3:::"+bucket)
	if state != "" || err == nil || !strings.Contains(err.Error(), "malformed JSON") ||
		strings.Contains(err.Error(), privateOutput) || strings.Contains(err.Error(), bucket) || len(runner.replies) != 0 {
		t.Fatalf("malformed readback recorded a state or exposed private data: %q, %v", state, err)
	}
}

type probeReply struct{ command, body, stderr string }

type replyRunner struct {
	t       *testing.T
	replies []probeReply
}

func (r *replyRunner) Start(spec command.Spec) (command.Process, error) {
	r.t.Helper()
	args := append([]string{spec.Path}, spec.Args...)
	if len(r.replies) == 0 {
		r.t.Fatalf("unexpected command: %v", args)
		return nil, errors.New("unexpected command")
	}
	reply := r.replies[0]
	r.replies = r.replies[1:]
	want := strings.Fields(reply.command)
	if len(args) < len(want) || !slices.Equal(args[:len(want)], want) || spec.Bound != time.Minute {
		r.t.Fatalf("unexpected or unbounded CLI command %v, want %v", args, want)
	}
	var processErr error
	if reply.stderr != "" {
		if spec.Stderr == nil {
			r.t.Fatal("missing resource probe has no stderr capture")
		}
		if _, err := io.WriteString(spec.Stderr, reply.stderr); err != nil {
			return nil, err
		}
		processErr = &command.ExitError{Code: 1}
	} else if _, err := io.WriteString(spec.Stdout, reply.body); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	close(done)
	return probeProcess{done: done, err: processErr}, nil
}

type probeProcess struct {
	done chan struct{}
	err  error
}

func (p probeProcess) Done() <-chan struct{}                      { return p.done }
func (p probeProcess) Wait() error                                { return p.err }
func (probeProcess) Terminate(time.Duration, time.Duration) error { return nil }
