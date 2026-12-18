package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

var (
	// ErrDeletionOrder is returned by Delete for a kind outside the deletion
	// order: it is reported as remaining and never guessed at.
	ErrDeletionOrder = errors.New("the kind is outside the deletion order")
	// ErrRefused is returned by Delete for a resource it will not delete: one
	// without a valid owner, of another account or region, or whose ID does
	// not have the shape its kind's commands need.
	ErrRefused = errors.New("the resource is refused")
	// ErrNotDeleted is returned by Delete when a command answered but left
	// what it was asked to delete.
	ErrNotDeleted = errors.New("the cloud left what was asked to be deleted")
)

// RolePathPrefix is the IAM path the worker stages' roles sit under, the
// default of workers-identity/aws's iam_path. IAM roles are global, so the
// tag search of a region never lists them; they are listed by this path.
const RolePathPrefix = "/infraweave-workers/"

// ServerRole is workers-identity/aws's server role, its name_prefix default
// and "server": the role every aws hosting deployment's server runs as. It
// outlives every run, so Delete never removes it, only a run's inline
// policy on it.
const ServerRole = "iw-workers-server"

// KindRolePolicy is a run's inline policy on ServerRole, by the ID
// <role>:<policy>. An inline policy takes no tags: its name is the run's
// owner, which LabResources reads as the resource's Owner.
const KindRolePolicy = "iam:role-policy"

// policyOwner is the prefix of a run's owner, and so of a policy name a
// run's grants on ServerRole carry.
const policyOwner = "iw-lab-"

// errGone is a command's answer that the resource it names does not exist.
var errGone = errors.New("the resource does not exist")

// goneMarkers are the standard error texts of a command that names a
// resource the cloud does not have. A deletion that finds none has nothing
// left to do; any other refusal leaves the resource remaining.
var goneMarkers = []string{
	"NotFound", "NoSuch", "does not exist", "it was not found",
	"ServiceNotActiveException", "Unable to describe task definition", "is pending deletion",
}

// pageObjects is how many object versions one delete-objects call removes,
// the most S3 accepts.
const pageObjects = "1000"

// pollInterval is the wait between two readbacks of a deletion that the
// cloud completes asynchronously.
const pollInterval = 15 * time.Second

// deletionOrder is the kinds Delete removes, in the order it removes them:
// what depends on another kind comes first, so each delete finds the
// resources it needs gone, and a role goes before the OIDC provider its
// trust names.
var deletionOrder = []string{
	"eks:cluster", "ecs:service", "ecs:cluster", "ecs:task-definition",
	"elasticloadbalancing:listener-rule", "elasticloadbalancing:listener",
	"elasticloadbalancing:loadbalancer", "elasticloadbalancing:targetgroup",
	"rds:db", "rds:subgrp", "rds:pg",
	"ec2:vpc-endpoint", "ec2:natgateway", "ec2:elastic-ip", "ec2:network-interface",
	"ec2:security-group", "ec2:subnet", "ec2:route-table", "ec2:internet-gateway", "ec2:vpc",
	"secretsmanager:secret", "logs:log-group", "acm:certificate", "kms:key", "s3:bucket",
	KindRolePolicy, "iam:role", "route53:record", "iam:oidc-provider", "ssm:parameter",
}

// labListActions are the IAM actions LabResources needs beyond the read
// actions each kind's readback uses.
var labListActions = []string{
	"tag:GetResources", "iam:ListRoles", "iam:ListRoleTags", "iam:ListRolePolicies",
	"iam:ListOpenIDConnectProviders", "iam:ListOpenIDConnectProviderTags",
}

// remover is how Delete removes one kind of resource: the commands, and
// the IAM actions they need, which the reaper's role must grant.
type remover struct {
	actions []string
	remove  func(ctx context.Context, p *Provider, t target) error
}

// removers holds each kind's deletion. A kind is deletable exactly when it
// is in deletionOrder.
var removers = map[string]remover{
	"eks:cluster": {
		actions: []string{"eks:DeleteCluster", "eks:DescribeCluster"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			if _, err := p.act(ctx, t.region, "eks", "delete-cluster", "--name", t.name()); err != nil {
				return err
			}
			return p.until(ctx, func() (bool, error) {
				var answer struct{ Cluster struct{ Status string } }
				found, err := p.read(ctx, &answer, t.region, []string{"ResourceNotFoundException"}, "eks", "describe-cluster", "--name", t.name())
				return !found, err
			})
		},
	},
	"ecs:service": {
		actions: []string{"ecs:UpdateService", "ecs:DeleteService"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			cluster, service, ok := strings.Cut(t.name(), "/")
			if !ok || cluster == "" || service == "" {
				return fmt.Errorf("%w: an ECS service ID names no cluster", ErrRefused)
			}
			if _, err := p.act(ctx, t.region, "ecs", "update-service", "--cluster", cluster, "--service", service, "--desired-count", "0"); err != nil {
				return err
			}
			_, err := p.act(ctx, t.region, "ecs", "delete-service", "--cluster", cluster, "--service", service, "--force")
			return err
		},
	},
	"ecs:cluster": {
		actions: []string{"ecs:DeleteCluster"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "ecs", "delete-cluster", "--cluster", t.id)
			return err
		},
	},
	"ecs:task-definition": {
		actions: []string{"ecs:DeregisterTaskDefinition"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "ecs", "deregister-task-definition", "--task-definition", t.id)
			return err
		},
	},
	"elasticloadbalancing:listener-rule": {
		actions: []string{"elasticloadbalancing:DeleteRule"},
		remove:  byARN("delete-rule", "--rule-arn"),
	},
	"elasticloadbalancing:listener": {
		actions: []string{"elasticloadbalancing:DeleteListener"},
		remove:  byARN("delete-listener", "--listener-arn"),
	},
	"elasticloadbalancing:loadbalancer": {
		actions: []string{"elasticloadbalancing:DeleteLoadBalancer"},
		remove:  byARN("delete-load-balancer", "--load-balancer-arn"),
	},
	"elasticloadbalancing:targetgroup": {
		actions: []string{"elasticloadbalancing:DeleteTargetGroup"},
		remove:  byARN("delete-target-group", "--target-group-arn"),
	},
	"rds:db": {
		actions: []string{"rds:ModifyDBInstance", "rds:DeleteDBInstance", "rds:DescribeDBInstances"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			id := t.name()
			if _, err := p.act(ctx, t.region, "rds", "modify-db-instance", "--db-instance-identifier", id, "--no-deletion-protection", "--apply-immediately"); err != nil {
				return err
			}
			if _, err := p.act(ctx, t.region, "rds", "delete-db-instance", "--db-instance-identifier", id, "--skip-final-snapshot", "--delete-automated-backups"); err != nil {
				return err
			}
			// A subnet group cannot go while its instance still deletes.
			return p.until(ctx, func() (bool, error) {
				var answer struct{ DBInstances []json.RawMessage }
				found, err := p.read(ctx, &answer, t.region, []string{"DBInstanceNotFound"}, "rds", "describe-db-instances", "--db-instance-identifier", id)
				return !found, err
			})
		},
	},
	"rds:subgrp": {
		actions: []string{"rds:DeleteDBSubnetGroup"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "rds", "delete-db-subnet-group", "--db-subnet-group-name", t.name())
			return err
		},
	},
	"rds:pg": {
		actions: []string{"rds:DeleteDBParameterGroup"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "rds", "delete-db-parameter-group", "--db-parameter-group-name", t.name())
			return err
		},
	},
	"ec2:vpc-endpoint": {
		actions: []string{"ec2:DeleteVpcEndpoints"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			out, err := p.act(ctx, t.region, "ec2", "delete-vpc-endpoints", "--vpc-endpoint-ids", t.name())
			if err != nil {
				return err
			}
			// The call answers 200 with the endpoints it could not delete.
			var answer struct {
				Unsuccessful []struct{ Error struct{ Code string } }
			}
			if err := decodeAnswer(out, &answer); err != nil {
				return fmt.Errorf("%w: aws ec2 answered malformed JSON", provider.ErrUnavailable)
			}
			for _, u := range answer.Unsuccessful {
				if !containsAny(u.Error.Code, goneMarkers) {
					return fmt.Errorf("%w: aws ec2 delete-vpc-endpoints: %s", ErrNotDeleted, u.Error.Code)
				}
			}
			return nil
		},
	},
	"ec2:natgateway": {
		actions: []string{"ec2:DeleteNatGateway", "ec2:DescribeNatGateways"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			if _, err := p.act(ctx, t.region, "ec2", "delete-nat-gateway", "--nat-gateway-id", t.name()); err != nil {
				return err
			}
			return p.until(ctx, func() (bool, error) {
				var answer struct{ NatGateways []struct{ State string } }
				found, err := p.read(ctx, &answer, t.region, []string{"NatGatewayNotFound"}, "ec2", "describe-nat-gateways", "--nat-gateway-ids", t.name())
				if err != nil || !found {
					return !found, err
				}
				return !slices.ContainsFunc(answer.NatGateways, func(n struct{ State string }) bool { return n.State != "deleted" }), nil
			})
		},
	},
	"ec2:elastic-ip": {
		actions: []string{"ec2:DescribeAddresses", "ec2:DisassociateAddress", "ec2:ReleaseAddress"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			var answer struct {
				Addresses []struct{ AssociationId string }
			}
			found, err := p.read(ctx, &answer, t.region, goneMarkers, "ec2", "describe-addresses", "--allocation-ids", t.name())
			if err != nil || !found {
				return goneOr(found, err)
			}
			for _, a := range answer.Addresses {
				if a.AssociationId == "" {
					continue
				}
				if _, err := p.act(ctx, t.region, "ec2", "disassociate-address", "--association-id", a.AssociationId); err != nil && !errors.Is(err, errGone) {
					return err
				}
			}
			_, err = p.act(ctx, t.region, "ec2", "release-address", "--allocation-id", t.name())
			return err
		},
	},
	"ec2:network-interface": {
		actions: []string{"ec2:DeleteNetworkInterface"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "ec2", "delete-network-interface", "--network-interface-id", t.name())
			return err
		},
	},
	"ec2:security-group": {
		actions: []string{"ec2:DescribeSecurityGroupRules", "ec2:RevokeSecurityGroupIngress", "ec2:RevokeSecurityGroupEgress", "ec2:DeleteSecurityGroup"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			var answer struct {
				SecurityGroupRules []struct {
					SecurityGroupRuleId string
					IsEgress            bool
				}
			}
			found, err := p.read(ctx, &answer, t.region, goneMarkers, "ec2", "describe-security-group-rules", "--filters", "Name=group-id,Values="+t.name())
			if err != nil || !found {
				return goneOr(found, err)
			}
			// A rule that names another group keeps that group from being
			// deleted, so every rule goes before the group does.
			for _, egress := range []bool{false, true} {
				var ruleIDs []string
				for _, r := range answer.SecurityGroupRules {
					if r.IsEgress == egress {
						ruleIDs = append(ruleIDs, r.SecurityGroupRuleId)
					}
				}
				if len(ruleIDs) == 0 {
					continue
				}
				verb := "revoke-security-group-ingress"
				if egress {
					verb = "revoke-security-group-egress"
				}
				args := append([]string{"ec2", verb, "--group-id", t.name(), "--security-group-rule-ids"}, ruleIDs...)
				if _, err := p.act(ctx, t.region, args...); err != nil && !errors.Is(err, errGone) {
					return err
				}
			}
			_, err = p.act(ctx, t.region, "ec2", "delete-security-group", "--group-id", t.name())
			return err
		},
	},
	"ec2:subnet": {
		actions: []string{"ec2:DeleteSubnet"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "ec2", "delete-subnet", "--subnet-id", t.name())
			return err
		},
	},
	"ec2:route-table": {
		actions: []string{"ec2:DescribeRouteTables", "ec2:DisassociateRouteTable", "ec2:DeleteRouteTable"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			var answer struct {
				RouteTables []struct {
					Associations []struct {
						RouteTableAssociationId string
						Main                    bool
					}
				}
			}
			found, err := p.read(ctx, &answer, t.region, goneMarkers, "ec2", "describe-route-tables", "--route-table-ids", t.name())
			if err != nil || !found {
				return goneOr(found, err)
			}
			for _, table := range answer.RouteTables {
				for _, a := range table.Associations {
					if a.Main {
						continue
					}
					if _, err := p.act(ctx, t.region, "ec2", "disassociate-route-table", "--association-id", a.RouteTableAssociationId); err != nil && !errors.Is(err, errGone) {
						return err
					}
				}
			}
			_, err = p.act(ctx, t.region, "ec2", "delete-route-table", "--route-table-id", t.name())
			return err
		},
	},
	"ec2:internet-gateway": {
		actions: []string{"ec2:DescribeInternetGateways", "ec2:DetachInternetGateway", "ec2:DeleteInternetGateway"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			var answer struct {
				InternetGateways []struct{ Attachments []struct{ VpcId string } }
			}
			found, err := p.read(ctx, &answer, t.region, goneMarkers, "ec2", "describe-internet-gateways", "--internet-gateway-ids", t.name())
			if err != nil || !found {
				return goneOr(found, err)
			}
			for _, gateway := range answer.InternetGateways {
				for _, a := range gateway.Attachments {
					if _, err := p.act(
						ctx,
						t.region,
						"ec2",
						"detach-internet-gateway",
						"--internet-gateway-id",
						t.name(),
						"--vpc-id",
						a.VpcId,
					); err != nil &&
						!errors.Is(err, errGone) {
						return err
					}
				}
			}
			_, err = p.act(ctx, t.region, "ec2", "delete-internet-gateway", "--internet-gateway-id", t.name())
			return err
		},
	},
	"ec2:vpc": {
		actions: []string{"ec2:DeleteVpc"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "ec2", "delete-vpc", "--vpc-id", t.name())
			return err
		},
	},
	"secretsmanager:secret": {
		actions: []string{"secretsmanager:DeleteSecret"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "secretsmanager", "delete-secret", "--secret-id", t.id, "--force-delete-without-recovery")
			return err
		},
	},
	"logs:log-group": {
		actions: []string{"logs:DeleteLogGroup"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "logs", "delete-log-group", "--log-group-name", strings.TrimSuffix(t.name(), ":*"))
			return err
		},
	},
	"acm:certificate": {
		actions: []string{"acm:DeleteCertificate"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "acm", "delete-certificate", "--certificate-arn", t.id)
			return err
		},
	},
	"kms:key": {
		actions: []string{"kms:ScheduleKeyDeletion"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "kms", "schedule-key-deletion", "--key-id", t.name(), "--pending-window-in-days", "7")
			return err
		},
	},
	"s3:bucket": {
		actions: []string{"s3:ListBucketVersions", "s3:DeleteObject", "s3:DeleteObjectVersion", "s3:DeleteBucket"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			if err := p.emptyBucket(ctx, t); err != nil {
				return err
			}
			_, err := p.act(ctx, t.region, "s3api", "delete-bucket", "--bucket", t.name())
			return err
		},
	},
	"iam:role": {
		actions: []string{"iam:ListAttachedRolePolicies", "iam:DetachRolePolicy", "iam:ListRolePolicies", "iam:DeleteRolePolicy", "iam:DeleteRole"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			name := t.name()
			if i := strings.LastIndex(name, "/"); i >= 0 {
				name = name[i+1:]
			}
			if name == ServerRole {
				return fmt.Errorf("%w: the server role outlives every run", ErrRefused)
			}
			var attached struct{ AttachedPolicies []struct{ PolicyArn string } }
			if err := p.query(ctx, &attached, t.region, "iam", "list-attached-role-policies", "--role-name", name); err != nil {
				return err
			}
			for _, a := range attached.AttachedPolicies {
				if _, err := p.act(ctx, t.region, "iam", "detach-role-policy", "--role-name", name, "--policy-arn", a.PolicyArn); err != nil && !errors.Is(err, errGone) {
					return err
				}
			}
			var inline struct{ PolicyNames []string }
			if err := p.query(ctx, &inline, t.region, "iam", "list-role-policies", "--role-name", name); err != nil {
				return err
			}
			for _, policy := range inline.PolicyNames {
				if _, err := p.act(ctx, t.region, "iam", "delete-role-policy", "--role-name", name, "--policy-name", policy); err != nil && !errors.Is(err, errGone) {
					return err
				}
			}
			_, err := p.act(ctx, t.region, "iam", "delete-role", "--role-name", name)
			return err
		},
	},
	KindRolePolicy: {
		actions: []string{"iam:DeleteRolePolicy"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			role, policy, ok := serverPolicy(t.id)
			if !ok || policy != t.owner {
				return fmt.Errorf("%w: the policy is not its owner's on the server role", ErrRefused)
			}
			_, err := p.act(ctx, t.region, "iam", "delete-role-policy", "--role-name", role, "--policy-name", policy)
			return err
		},
	},
	"route53:record": {
		actions: []string{"route53:ListResourceRecordSets", "route53:ChangeResourceRecordSets"},
		remove:  removeRecord,
	},
	"iam:oidc-provider": {
		actions: []string{"iam:DeleteOpenIDConnectProvider"},
		remove: func(ctx context.Context, p *Provider, t target) error {
			_, err := p.act(ctx, t.region, "iam", "delete-open-id-connect-provider", "--open-id-connect-provider-arn", t.id)
			return err
		},
	},
	"ssm:parameter": {
		actions: []string{"ssm:DeleteParameter"},
		remove:  removeParameter,
	},
}

// serverPolicy splits id, a KindRolePolicy ID, into ServerRole and the
// policy's name; ok is false for another role or a name no run's owner
// takes.
func serverPolicy(id string) (role, policy string, ok bool) {
	role, policy, found := strings.Cut(id, ":")
	if !found || role != ServerRole || !strings.HasPrefix(policy, policyOwner) || journal.CheckOwner(policy) != nil {
		return "", "", false
	}
	return role, policy, true
}

// removeParameter deletes the parameter t names. An ARN names a
// hierarchical parameter without its leading slash, and a run's parameters
// are all below /<owner>/, so one outside its owner's hierarchy is refused.
func removeParameter(ctx context.Context, p *Provider, t target) error {
	name := "/" + t.name()
	if !strings.HasPrefix(name, "/"+t.owner+"/") {
		return fmt.Errorf("%w: the parameter is outside its owner's hierarchy", ErrRefused)
	}
	_, err := p.act(ctx, t.region, "ssm", "delete-parameter", "--name", name)
	return err
}

// byARN is a deletion of one command that names the resource by its ARN.
func byARN(verb, flag string) func(context.Context, *Provider, target) error {
	return func(ctx context.Context, p *Provider, t target) error {
		_, err := p.act(ctx, t.region, "elbv2", verb, flag, t.id)
		return err
	}
}

// object is one object version or delete marker of a bucket.
type object struct{ Key, VersionId string }

// target is the resource Delete removes, as its commands name it.
type target struct {
	// id is the resource's ID as it was given, an ARN or a service's own ID.
	id string
	// arn is id's fields when it is an ARN.
	arn   arnParts
	isARN bool
	// region is the identifiers' region, which every command runs in.
	region string
	// owner is the owner the resource carries; zone the hosting environment's zone ID.
	owner, zone string
}

// name is what follows the resource type of an ARN, or an ID that is no
// ARN as it is.
func (t target) name() string {
	if t.isARN {
		return t.arn.name
	}
	return t.id
}

// DeletionOrder is the kinds Delete removes, in the order it removes them.
func (*Provider) DeletionOrder() []string { return slices.Clone(deletionOrder) }

// LabResources are the resources of every run owner: each resource the
// region's tag search lists that carries the owner tag, whatever its
// value, that its service still reports, each IAM role under
// RolePathPrefix and each IAM OIDC provider of the account that carries
// it, and each run's inline policy on ServerRole. A resource whose owner
// tag is empty names no owner and is left out.
func (p *Provider) LabResources(ctx context.Context, ids provider.Identifiers) ([]provider.Resource, error) {
	region := ids[RegionKey]
	// A key without values matches every owner.
	hits, err := p.search(ctx, region, "Key="+journal.OwnerLabel)
	if err != nil {
		return nil, err
	}
	var found []provider.Resource
	seen := map[string]bool{}
	for _, h := range hits {
		owner := h.tags[journal.OwnerLabel]
		if owner == "" || seen[h.arn] {
			continue
		}
		seen[h.arn] = true
		r := resource(region, owner, h.tags, h.arn)
		here, err := p.Present(ctx, ids, r)
		if err != nil {
			return nil, err
		}
		if here {
			found = append(found, r)
		}
	}
	roles, err := p.labRoles(ctx, region)
	if err != nil {
		return nil, err
	}
	providers, err := p.labProviders(ctx, region)
	if err != nil {
		return nil, err
	}
	policies, err := p.serverPolicies(ctx, region)
	if err != nil {
		return nil, err
	}
	for _, r := range slices.Concat(roles, providers, policies) {
		if !seen[r.ID] {
			found = append(found, r)
		}
	}
	return found, nil
}

// labRoles are the roles under RolePathPrefix whose tags carry the owner
// tag. A role deleted between the listing and its tag read is not one.
func (p *Provider) labRoles(ctx context.Context, region string) ([]provider.Resource, error) {
	var listed struct {
		Roles []struct{ RoleName, Arn string }
	}
	if err := p.aws(ctx, &listed, region, "iam", "list-roles", "--path-prefix", RolePathPrefix); err != nil {
		return nil, err
	}
	var found []provider.Resource
	for _, role := range listed.Roles {
		r, ok, err := p.ownedIAM(ctx, region, role.Arn, "list-role-tags", "--role-name", role.RoleName)
		if err != nil {
			return nil, err
		}
		if ok {
			found = append(found, r)
		}
	}
	return found, nil
}

// serverPolicies are the runs' inline policies on ServerRole: each whose
// name is a run's owner, which is the resource's Owner. The role's own
// policies, such as infraweave-integrations, name no owner and are left out,
// and a role not yet made holds none.
func (p *Provider) serverPolicies(ctx context.Context, region string) ([]provider.Resource, error) {
	var listed struct{ PolicyNames []string }
	found, err := p.read(ctx, &listed, region, []string{"NoSuchEntity"}, "iam", "list-role-policies", "--role-name", ServerRole)
	if err != nil {
		return nil, fmt.Errorf("%w: aws iam list-role-policies was refused or answered malformed JSON", provider.ErrUnavailable)
	}
	if !found {
		return nil, nil
	}
	var out []provider.Resource
	for _, name := range listed.PolicyNames {
		id := ServerRole + ":" + name
		if _, _, ok := serverPolicy(id); ok {
			out = append(out, provider.Resource{Kind: KindRolePolicy, ID: id, Scope: "global", Owner: name})
		}
	}
	return out, nil
}

// labProviders are the account's IAM OIDC providers whose tags carry the
// owner tag: the relying-party roots' providers of a deployment's issuer.
// IAM is global, and the tag search lists them in us-east-1 alone. A
// provider deleted between the listing and its tag read is skipped.
func (p *Provider) labProviders(ctx context.Context, region string) ([]provider.Resource, error) {
	var listed struct {
		OpenIDConnectProviderList []struct{ Arn string }
	}
	if err := p.aws(ctx, &listed, region, "iam", "list-open-id-connect-providers"); err != nil {
		return nil, err
	}
	var found []provider.Resource
	for _, op := range listed.OpenIDConnectProviderList {
		r, ok, err := p.ownedIAM(ctx, region, op.Arn, "list-open-id-connect-provider-tags", "--open-id-connect-provider-arn", op.Arn)
		if err != nil {
			return nil, err
		}
		if ok {
			found = append(found, r)
		}
	}
	return found, nil
}

// ownedIAM reads the tags of the IAM resource arn with the iam command
// args and returns it when they carry the owner tag. ok is false for a
// resource without it or one IAM no longer has.
func (p *Provider) ownedIAM(ctx context.Context, region, arn string, args ...string) (provider.Resource, bool, error) {
	var answer struct{ Tags []struct{ Key, Value string } }
	found, err := p.read(ctx, &answer, region, []string{"NoSuchEntity"}, append([]string{"iam"}, args...)...)
	if err != nil {
		return provider.Resource{}, false, fmt.Errorf("%w: aws iam %s was refused or answered malformed JSON", provider.ErrUnavailable, args[0])
	}
	tags := make(map[string]string, len(answer.Tags))
	for _, t := range answer.Tags {
		tags[t.Key] = t.Value
	}
	if !found || tags[journal.OwnerLabel] == "" {
		return provider.Resource{}, false, nil
	}
	return resource("global", tags[journal.OwnerLabel], tags, arn), true, nil
}

// Delete removes r with its kind's commands. A resource its cloud reports
// as not existing is deleted. It refuses, before any command, a kind
// outside the deletion order, a resource without a valid owner, an ARN of
// another account or region, and a record outside the hosting environment's zone or whose
// name is not the owner's.
func (p *Provider) Delete(ctx context.Context, ids provider.Identifiers, r provider.Resource) error {
	rm, ok := removers[r.Kind]
	if !ok {
		return fmt.Errorf("%w: %s", ErrDeletionOrder, r.Kind)
	}
	if err := journal.CheckOwner(r.Owner); err != nil {
		return fmt.Errorf("%w: it names no valid owner", ErrRefused)
	}
	t, err := p.target(ids, r)
	if err != nil {
		return err
	}
	if err := rm.remove(ctx, p, t); err != nil && !errors.Is(err, errGone) {
		return err
	}
	return nil
}

// target checks that r is in the identifiers' account and region and
// returns it as its commands name it.
func (p *Provider) target(ids provider.Identifiers, r provider.Resource) (target, error) {
	t := target{id: r.ID, region: ids[RegionKey], owner: r.Owner, zone: ids[ZoneKey]}
	if t.id == "" || strings.ContainsAny(t.id, " \t\r\n") {
		return target{}, fmt.Errorf("%w: its ID is empty or holds whitespace", ErrRefused)
	}
	if r.Scope != t.region && r.Scope != "global" {
		return target{}, fmt.Errorf("%w: it is outside the identifiers' region", ErrRefused)
	}
	if strings.HasPrefix(t.id, "arn:") {
		a, ok := parseARN(t.id)
		if !ok || a.service+":"+a.kind != r.Kind {
			return target{}, fmt.Errorf("%w: its ARN is not a %s", ErrRefused, r.Kind)
		}
		if a.region != "" && a.region != t.region || a.account != "" && a.account != ids[AccountKey] {
			return target{}, fmt.Errorf("%w: its ARN names another account or region", ErrRefused)
		}
		t.arn, t.isARN = a, true
		if a.name == "" {
			return target{}, fmt.Errorf("%w: its ARN names no resource", ErrRefused)
		}
	}
	return t, nil
}

// act runs a command that changes the cloud in region as JSON and returns
// its standard output. A refusal that says the resource does not exist is
// errGone, and any other failure is the error as the command line tools
// report it.
func (p *Provider) act(ctx context.Context, region string, args ...string) ([]byte, error) {
	args = append(args, "--region", region, "--output", "json")
	out, stderr, err := p.cli.Run(ctx, "aws", args...)
	if err != nil {
		if errors.Is(err, command.ErrExit) && containsAny(stderr, goneMarkers) {
			return nil, errGone
		}
		return nil, fmt.Errorf("the aws command: %w", err)
	}
	return out, nil
}

// query runs a read command and decodes its answer into v. A refusal is
// ErrUnavailable, except that a resource that does not exist is errGone.
func (p *Provider) query(ctx context.Context, v any, region string, args ...string) error {
	found, err := p.read(ctx, v, region, goneMarkers, args...)
	if err != nil {
		return err
	}
	if !found {
		return errGone
	}
	return nil
}

// goneOr is errGone for a read that found nothing and err otherwise.
func goneOr(found bool, err error) error {
	if err != nil {
		return err
	}
	if !found {
		return errGone
	}
	return nil
}

// until runs check every pollInterval until it reports done or fails, or
// ctx ends.
func (p *Provider) until(ctx context.Context, check func() (bool, error)) error {
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		timer := time.NewTimer(p.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("the wait did not finish: %w", context.Cause(ctx))
		case <-timer.C:
		}
	}
}

// emptyBucket deletes every object version and delete marker of the bucket
// t names, a page at a time, until a listing is empty. The page goes to
// the command in a private file, never in its arguments: object keys are
// not infraweave-lab's to print.
func (p *Provider) emptyBucket(ctx context.Context, t target) error {
	for {
		var listed struct{ Versions, DeleteMarkers []object }
		found, err := p.read(ctx, &listed, t.region, goneMarkers, "s3api", "list-object-versions", "--bucket", t.name(), "--max-items", pageObjects)
		if err != nil {
			return err
		}
		if !found {
			return errGone
		}
		batch := slices.Concat(listed.Versions, listed.DeleteMarkers)
		if len(batch) == 0 {
			return nil
		}
		if err := p.deleteObjects(ctx, t, batch); err != nil {
			return err
		}
	}
}

// deleteObjects deletes the objects through a file only the caller reads.
func (p *Provider) deleteObjects(ctx context.Context, t target, objects []object) error {
	document, err := json.Marshal(map[string]any{"Objects": objects, "Quiet": true})
	if err != nil {
		return fmt.Errorf("encode the objects to delete: %w", err)
	}
	f, err := os.CreateTemp(p.credentials, "delete-objects-*.json")
	if err != nil {
		return fmt.Errorf("stage the objects to delete: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, writeErr := f.Write(document)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return fmt.Errorf("stage the objects to delete: %w", err)
	}
	out, err := p.act(ctx, t.region, "s3api", "delete-objects", "--bucket", t.name(), "--delete", "file://"+filepath.ToSlash(f.Name()))
	if err != nil {
		return err
	}
	var answer struct{ Errors []struct{ Code string } }
	if err := decodeAnswer(out, &answer); err != nil {
		return fmt.Errorf("%w: aws s3api answered malformed JSON", provider.ErrUnavailable)
	}
	if len(answer.Errors) > 0 {
		return fmt.Errorf("%w: aws s3api delete-objects left %d objects: %s", ErrNotDeleted, len(answer.Errors), answer.Errors[0].Code)
	}
	return nil
}

// decodeAnswer reads a command's answer into v, an empty one as an empty document.
func decodeAnswer(out []byte, v any) error {
	if err := json.Unmarshal(emptyAsObject(out), v); err != nil {
		return fmt.Errorf("%w: the answer is malformed JSON", provider.ErrUnavailable)
	}
	return nil
}

// emptyAsObject reads the empty answer a command prints for nothing as an
// empty document.
func emptyAsObject(out []byte) []byte {
	if trimmed := bytes.TrimSpace(out); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		return out
	}
	return []byte("{}")
}

// removeRecord deletes the one record set the ID names, which is
// "<zone ID>/<name>/<type>". Records carry no tags, so ownership is the
// name: the owner's short ID is a label of it, as the hosting deployment's
// domain and its validation records are. The zone must be the hosting environment's.
func removeRecord(ctx context.Context, p *Provider, t target) error {
	parts := strings.Split(t.id, "/")
	if len(parts) != 3 || slices.Contains(parts, "") {
		return fmt.Errorf("%w: a record ID is <zone ID>/<name>/<type>", ErrRefused)
	}
	zone, name, kind := parts[0], parts[1], parts[2]
	if t.zone == "" || zone != t.zone {
		return fmt.Errorf("%w: the record is outside the hosting environment's zone", ErrRefused)
	}
	if !ownsRecord(t.owner, name) {
		return fmt.Errorf("%w: the record's name is not the owner's", ErrRefused)
	}
	var listed struct{ ResourceRecordSets []json.RawMessage }
	if err := p.query(ctx, &listed, t.region, "route53", "list-resource-record-sets", "--hosted-zone-id", zone); err != nil {
		return err
	}
	for _, raw := range listed.ResourceRecordSets {
		var set struct{ Name, Type string }
		if err := decodeAnswer(raw, &set); err != nil {
			return fmt.Errorf("%w: aws route53 answered a malformed record set", provider.ErrUnavailable)
		}
		if recordName(set.Name) != recordName(name) || set.Type != kind {
			continue
		}
		// The request goes as one JSON document: the one DELETE change carries
		// the set exactly as the zone lists it.
		change, err := json.Marshal(map[string]any{
			"HostedZoneId": zone,
			"ChangeBatch":  map[string]any{"Changes": []any{map[string]any{"Action": "DELETE", "ResourceRecordSet": raw}}},
		})
		if err != nil {
			return fmt.Errorf("encode the record deletion: %w", err)
		}
		_, err = p.act(ctx, t.region, "route53", "change-resource-record-sets", "--cli-input-json", string(change))
		return err
	}
	return nil
}

// recordName is a record name as Route 53 compares it: lower case, without
// the root dot.
func recordName(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

// ownsRecord reports whether name is <short ID>.<zone> or a subdomain of
// it, the short ID being the owner's.
func ownsRecord(owner, name string) bool {
	labels := strings.Split(recordName(name), ".")
	// The short ID needs a zone after it.
	return slices.Contains(labels[:len(labels)-1], journal.ShortID(owner))
}

// recordTypes are the record types the platform apply creates: the
// deployment's alias and its certificate's validation records.
var recordTypes = []string{"A", "AAAA", "CNAME", "TXT"}

// ownedRecords are the records of the test zone whose names the owner's
// run derives: <short ID>.<zone name> and the names below it, which is how
// the hosting deployment's domain and its validation records are named.
// Records carry no tags, so the name is the only attribution; a record
// that does not end in exactly that suffix is never the owner's.
func (p *Provider) ownedRecords(ctx context.Context, ids provider.Identifiers, owner string) ([]provider.Resource, error) {
	zone := ids[ZoneKey]
	if zone == "" {
		return nil, nil
	}
	var zoneAnswer struct{ HostedZone struct{ Name string } }
	if err := p.query(ctx, &zoneAnswer, ids[RegionKey], "route53", "get-hosted-zone", "--id", zone); err != nil {
		return nil, err
	}
	zoneName := recordName(zoneAnswer.HostedZone.Name)
	if zoneName == "" {
		return nil, fmt.Errorf("%w: aws route53 answered a zone without a name", provider.ErrUnavailable)
	}
	var listed struct{ ResourceRecordSets []json.RawMessage }
	if err := p.query(ctx, &listed, ids[RegionKey], "route53", "list-resource-record-sets", "--hosted-zone-id", zone); err != nil {
		return nil, err
	}
	domain := journal.ShortID(owner) + "." + zoneName
	var out []provider.Resource
	for _, raw := range listed.ResourceRecordSets {
		var set struct{ Name, Type string }
		if err := decodeAnswer(raw, &set); err != nil {
			return nil, fmt.Errorf("%w: aws route53 answered a malformed record set", provider.ErrUnavailable)
		}
		name := recordName(set.Name)
		if !slices.Contains(recordTypes, set.Type) || name != domain && !strings.HasSuffix(name, "."+domain) {
			continue
		}
		out = append(out, provider.Resource{Kind: "route53:record", ID: zone + "/" + name + "/" + set.Type, Scope: "global", Owner: owner})
	}
	return out, nil
}
