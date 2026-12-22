package aws

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// errIncomplete is a readback answer that lacks the field its verdict
// reads.
var errIncomplete = errors.New("the answer lacks a field")

// readback is how one kind of resource is read back from its own service
// after the tag search lists it.
type readback struct {
	// command is the service's arguments, after the service name, that
	// describe the resource with the given ARN and the ARN's text after
	// its type.
	command func(arn, name string) []string
	// missing are the standard error markers of a describe that found no
	// such resource.
	missing []string
	// gone reads the describe answer: whether the resource no longer
	// exists, though the service still describes it.
	gone func(answer []byte) (bool, error)
}

// readbacks are the kinds whose tag search lags a delete, by ARN service
// and resource type. Each stays listed after the resource is deleted:
// ECS keeps clusters, services and task definitions INACTIVE and describes
// a task STOPPED, KMS keeps a
// key pending its deletion, and a NAT gateway, VPC endpoint or security
// group rule is listed for a while after it is gone.
var readbacks = map[[2]string]readback{
	{"ecs", "cluster"}: {
		command: func(arn, _ string) []string { return []string{"describe-clusters", "--clusters", arn} },
		gone: decode(func(a struct{ Clusters []struct{ Status string } }) (bool, error) {
			for _, c := range a.Clusters {
				if c.Status != "INACTIVE" {
					return false, nil
				}
			}
			return true, nil
		}),
	},
	{"ecs", "service"}: {
		command: func(arn, name string) []string {
			cluster, _, _ := strings.Cut(name, "/")
			return []string{"describe-services", "--cluster", cluster, "--services", arn}
		},
		missing: []string{"ClusterNotFoundException"},
		gone: decode(func(a struct {
			Services []struct{ Status string }
			Failures []struct{ Reason string }
		},
		) (bool, error) {
			for _, s := range a.Services {
				if s.Status != "INACTIVE" {
					return false, nil
				}
			}
			for _, f := range a.Failures {
				if f.Reason != "MISSING" {
					return false, nil
				}
			}
			return true, nil
		}),
	},
	// A task carries its service's tags, and ECS describes a stopped task
	// for at least an hour, even after its cluster is deleted, so the tag
	// search lists it past the teardown. Its lastStatus tells a stopped
	// task, STOPPED or the DELETED that follows a stop, from a running or
	// stopping one; a task's ARN names its cluster before its ID.
	// ref: https://docs.aws.amazon.com/AmazonECS/latest/APIReference/API_DescribeTasks.html
	// ref: https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-lifecycle-explanation.html
	{"ecs", "task"}: {
		command: func(arn, name string) []string {
			cluster, _, _ := strings.Cut(name, "/")
			return []string{"describe-tasks", "--cluster", cluster, "--tasks", arn}
		},
		missing: []string{"ClusterNotFoundException"},
		gone: decode(func(a struct {
			Tasks    []struct{ LastStatus string }
			Failures []struct{ Reason string }
		},
		) (bool, error) {
			for _, t := range a.Tasks {
				if t.LastStatus != "STOPPED" && t.LastStatus != "DELETED" {
					return false, nil
				}
			}
			for _, f := range a.Failures {
				if f.Reason != "MISSING" {
					return false, nil
				}
			}
			return true, nil
		}),
	},
	{"ecs", "task-definition"}: {
		command: func(arn, _ string) []string { return []string{"describe-task-definition", "--task-definition", arn} },
		missing: []string{"Unable to describe task definition"},
		gone: decode(func(a struct{ TaskDefinition *struct{ Status string } }) (bool, error) {
			if a.TaskDefinition == nil {
				return false, errIncomplete
			}
			return a.TaskDefinition.Status == "INACTIVE" || a.TaskDefinition.Status == "DELETE_IN_PROGRESS", nil
		}),
	},
	{"kms", "key"}: {
		command: func(arn, _ string) []string { return []string{"describe-key", "--key-id", arn} },
		missing: []string{"NotFoundException"},
		gone: decode(func(a struct{ KeyMetadata *struct{ KeyState string } }) (bool, error) {
			if a.KeyMetadata == nil {
				return false, errIncomplete
			}
			return a.KeyMetadata.KeyState == "PendingDeletion" || a.KeyMetadata.KeyState == "PendingReplicaDeletion", nil
		}),
	},
	{"ec2", "natgateway"}: {
		command: func(_, name string) []string { return []string{"describe-nat-gateways", "--nat-gateway-ids", name} },
		missing: []string{"NatGatewayNotFound"},
		gone: decode(func(a struct{ NatGateways []struct{ State string } }) (bool, error) {
			for _, n := range a.NatGateways {
				if n.State != "deleted" {
					return false, nil
				}
			}
			return true, nil
		}),
	},
	{"ec2", "vpc-endpoint"}: {
		command: func(_, name string) []string { return []string{"describe-vpc-endpoints", "--vpc-endpoint-ids", name} },
		missing: []string{"InvalidVpcEndpointId.NotFound"},
		gone: decode(func(a struct{ VpcEndpoints []struct{ State string } }) (bool, error) {
			for _, e := range a.VpcEndpoints {
				if !strings.EqualFold(e.State, "deleted") {
					return false, nil
				}
			}
			return true, nil
		}),
	},
	{"ec2", "security-group-rule"}: {
		command: func(_, name string) []string {
			return []string{"describe-security-group-rules", "--security-group-rule-ids", name}
		},
		missing: []string{"InvalidSecurityGroupRuleId.NotFound"},
		gone: decode(func(a struct{ SecurityGroupRules []json.RawMessage }) (bool, error) {
			return len(a.SecurityGroupRules) == 0, nil
		}),
	},
}

// decode is a verdict on the document type T as a verdict on the answer's
// bytes.
func decode[T any](verdict func(T) (bool, error)) func([]byte) (bool, error) {
	return func(answer []byte) (bool, error) {
		var v T
		if err := json.Unmarshal(answer, &v); err != nil {
			return false, fmt.Errorf("%w: %w", errIncomplete, err)
		}
		return verdict(v)
	}
}
