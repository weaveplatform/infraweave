package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// whose tags do not name its owner exactly, that is in another
	// subscription, whose ID does not have its kind's shape, or that sits
	// where the one-time roots keep what every run needs.
	ErrRefused = errors.New("the resource is refused")
)

// The kinds that are no ARM type. Every other kind is the resource's ARM
// type in lower case, as Owned and LabResources list it.
const (
	roleAssignmentKind = "microsoft.authorization/roleassignments"
	clusterKind        = "microsoft.containerservice/managedclusters"
	natGatewayKind     = "microsoft.network/natgateways"
	dnsRecordKind      = "network:dns-record"
)

// PollInterval is the wait between two readbacks of a deletion Azure
// completes asynchronously, when Provider.PollInterval names none.
const PollInterval = 15 * time.Second

// deletionOrder is the kinds Delete removes, in the order it removes them:
// a resource group takes everything inside it; then what a cluster or a
// grant hangs on; then the hosting root's types, compute before database
// before network before identity; then a run's credential on the
// launchers' identity, which nothing of the run hangs on; then the records
// in the hosting environment's DNS zone, which outlive the resources they
// point at.
var deletionOrder = []string{
	groupKind,
	clusterKind,
	roleAssignmentKind,
	"microsoft.app/containerapps",
	"microsoft.app/managedenvironments/managedcertificates",
	"microsoft.app/managedenvironments",
	"microsoft.operationalinsights/workspaces",
	"microsoft.dbforpostgresql/flexibleservers",
	"microsoft.keyvault/vaults",
	"microsoft.storage/storageaccounts",
	"microsoft.network/privatednszones/virtualnetworklinks",
	"microsoft.network/privatednszones",
	natGatewayKind,
	"microsoft.network/publicipaddresses",
	"microsoft.network/virtualnetworks",
	"microsoft.managedidentity/userassignedidentities",
	KindLauncherCredential,
	dnsRecordKind,
}

// labListActions are the ARM actions LabResources, the owner search and
// CustomRoles need.
var labListActions = []string{
	"Microsoft.Resources/subscriptions/resourceGroups/read",
	"Microsoft.Resources/subscriptions/resources/read",
	"Microsoft.Authorization/roleAssignments/read",
	"Microsoft.Authorization/roleDefinitions/read",
	"Microsoft.Storage/storageAccounts/blobServices/containers/read",
	"Microsoft.Network/dnszones/read",
	"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
}

// recordTypes are the record set types the reaper's role may delete, each
// the type segment of a record set's ARM ID.
var recordTypes = []string{"A", "CNAME", "TXT"}

// remover is how Delete removes one kind: the ARM actions its commands
// need, which the reaper's role must grant, and the commands.
type remover struct {
	actions []string
	remove  func(ctx context.Context, p *Provider, t target) error
}

// removers holds each kind's deletion. A kind is deletable exactly when it
// is in deletionOrder.
var removers = func() map[string]remover {
	m := map[string]remover{
		groupKind: {
			actions: []string{"Microsoft.Resources/subscriptions/resourceGroups/read", "Microsoft.Resources/subscriptions/resourceGroups/delete"},
			remove:  removeGroup,
		},
		clusterKind: {
			actions: []string{"Microsoft.ContainerService/managedClusters/read", "Microsoft.ContainerService/managedClusters/delete"},
			remove:  removeCluster,
		},
		roleAssignmentKind: {
			actions: []string{"Microsoft.Authorization/roleAssignments/read", "Microsoft.Authorization/roleAssignments/delete"},
			remove:  removeRoleAssignment,
		},
		natGatewayKind: {
			actions: []string{
				"Microsoft.Network/natGateways/read", "Microsoft.Network/virtualNetworks/subnets/write", "Microsoft.Network/natGateways/delete",
			},
			remove: removeNATGateway,
		},
		KindLauncherCredential: {
			actions: []string{
				"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
				"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete",
			},
			remove: removeLauncherCredential,
		},
		dnsRecordKind: {actions: nil, remove: removeRecordSet},
	}
	for _, t := range recordTypes {
		r := m[dnsRecordKind]
		r.actions = append(r.actions, "Microsoft.Network/dnszones/"+t+"/read", "Microsoft.Network/dnszones/"+t+"/delete")
		m[dnsRecordKind] = r
	}
	for _, kind := range deletionOrder {
		if _, ok := m[kind]; !ok {
			m[kind] = remover{actions: []string{kind + "/read", kind + "/delete"}, remove: removeResource}
		}
	}
	return m
}()

// target is the resource Delete removes.
type target struct {
	provider.Resource
	ids provider.Identifiers
	// subscription is the identifiers' subscription, which every command
	// names.
	subscription string
	// poll is the wait between two readbacks of an asynchronous deletion.
	poll time.Duration
}

// DeletionOrder is the kinds Delete removes, in the order it removes them.
func (*Provider) DeletionOrder() []string { return slices.Clone(deletionOrder) }

// LabResources are the resource groups and resources of the subscription
// that carry the owner tag, whatever its value: a group is kind
// resources:group and a resource its lowercase ARM type. One carrying an
// empty owner tag names no owner and is left out. The runs' credentials
// on the launchers' identity follow, each the owner its name is.
func (p *Provider) LabResources(ctx context.Context, ids provider.Identifiers) ([]provider.Resource, error) {
	if err := p.check(ids); err != nil {
		return nil, err
	}
	query := fmt.Sprintf(`[?tags."%s"]`, journal.OwnerLabel)
	var groups, resources []entry
	if err := p.readJSON(ctx, &groups, "group", "list", "--subscription", ids[SubscriptionKey], "--query", query, "--output", "json"); err != nil {
		return nil, err
	}
	if err := p.readJSON(ctx, &resources, "resource", "list", "--subscription", ids[SubscriptionKey], "--query", query, "--output", "json"); err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, e := range groups {
		out = appendLab(out, e, groupKind)
	}
	for _, e := range resources {
		out = appendLab(out, e, kindOfType(e.Type))
	}
	credentials, err := p.launcherCredentials(ctx, ids[SubscriptionKey])
	if err != nil {
		return nil, err
	}
	return append(out, credentials...), nil
}

func appendLab(out []provider.Resource, e entry, kind string) []provider.Resource {
	owner := e.Tags[journal.OwnerLabel]
	if owner == "" {
		return out
	}
	return append(out, provider.Resource{
		Kind: kind, ID: e.ID, Scope: e.Location, Owner: owner,
		ExpiresAt: e.Tags[expiresAtTag], WorkflowRun: e.Tags[workflowRunTag],
	})
}

// kindOfType is the kind of a resource of the ARM type armType.
func kindOfType(armType string) string { return strings.ToLower(armType) }

// Delete removes r. It refuses, before any command that deletes, a kind
// outside the deletion order, a resource without a valid owner, an ID that
// is not in the identifiers' subscription or not its kind's, and every
// resource whose tags, read first, do not name r.Owner exactly: Azure
// cannot restrict a role by tag, so that read is the only check, and every
// delete goes through it. A resource Azure reports as not existing is
// deleted.
func (p *Provider) Delete(ctx context.Context, ids provider.Identifiers, r provider.Resource) error {
	rm, ok := removers[r.Kind]
	if !ok {
		return fmt.Errorf("%w: %s", ErrDeletionOrder, r.Kind)
	}
	if err := p.check(ids); err != nil {
		return err
	}
	if err := journal.CheckOwner(r.Owner); err != nil {
		return fmt.Errorf("%w: it names no valid owner", ErrRefused)
	}
	poll := p.PollInterval
	if poll <= 0 {
		poll = PollInterval
	}
	t := target{Resource: r, ids: ids, subscription: ids[SubscriptionKey], poll: poll}
	if err := rm.remove(ctx, p, t); err != nil && !errors.Is(err, errGone) {
		return err
	}
	return nil
}

// errGone is a command's answer that the resource does not exist.
var errGone = errors.New("the resource does not exist")

// armID is a resource ID taken apart.
type armID struct {
	// base is "/subscriptions/<id>/resourceGroups/<group>", group the group's
	// name, and segments what follows it: "providers", a namespace, then type
	// and name pairs.
	base, group string
	segments    []string
}

// parseID splits id, which must be in the subscription, into its group and
// the segments after it.
func parseID(subscription, id string) (armID, error) {
	parts := resourceID.FindStringSubmatch(id)
	if parts == nil || !strings.EqualFold(parts[1], subscription) {
		return armID{}, fmt.Errorf("%w: the ID is not in the run's subscription", ErrRefused)
	}
	rest := id[len(parts[0]):]
	var segments []string
	if rest != "" {
		segments = strings.Split(rest, "/")
	}
	if slices.Contains(segments, "") || strings.HasSuffix(id, "/") {
		return armID{}, fmt.Errorf("%w: the ID has an empty segment", ErrRefused)
	}
	return armID{base: "/subscriptions/" + parts[1] + "/resourceGroups/" + parts[2], group: parts[2], segments: segments}, nil
}

// armType is the lowercase type of the resource an ID names, which is the
// namespace and each type segment of its last "providers" section.
func (a armID) armType() (string, bool) {
	start := -1
	for i, s := range a.segments {
		if strings.EqualFold(s, "providers") {
			start = i
		}
	}
	if start < 0 || len(a.segments) < start+4 {
		return "", false
	}
	section := a.segments[start+1:]
	if len(section)%2 != 1 {
		return "", false
	}
	types := []string{section[0]}
	for i := 1; i < len(section); i += 2 {
		types = append(types, section[i])
	}
	return strings.ToLower(strings.Join(types, "/")), true
}

// guard returns the ID's parts after the checks every ARM resource's
// delete shares: the ID is in the subscription and is of the kind.
func (t target) guard(wantKind string) (armID, error) {
	a, err := parseID(t.subscription, t.ID)
	if err != nil {
		return armID{}, err
	}
	if wantKind != groupKind {
		got, ok := a.armType()
		if !ok || got != wantKind {
			return armID{}, fmt.Errorf("%w: the ID is not a %s", ErrRefused, wantKind)
		}
	} else if len(a.segments) != 0 {
		return armID{}, fmt.Errorf("%w: the ID is not a resource group's", ErrRefused)
	}
	return a, nil
}

// absent reports whether az's standard error says the resource, or its
// group, does not exist.
func absent(err error, stderr string) bool {
	return errors.Is(err, command.ErrExit) && containsAny(stderr, absentMarkers)
}

// verifyTags reads the tags of the group or resource id names, with
// command, and returns errGone when it does not exist and ErrRefused
// unless the owner tag equals owner. This is the one place that attributes
// a resource to its owner before a delete.
func (p *Provider) verifyTags(ctx context.Context, owner string, args ...string) error {
	out, stderr, err := p.run(ctx, args...)
	if err != nil {
		if absent(err, stderr) {
			return errGone
		}
		return unavailable(err)
	}
	var tags map[string]string
	if err := json.Unmarshal(out, &tags); err != nil {
		return fmt.Errorf("%w: az %s answered malformed tags", provider.ErrUnavailable, args[0])
	}
	if tags[journal.OwnerLabel] != owner {
		return fmt.Errorf("%w: its owner tag is not the owner's", ErrRefused)
	}
	return nil
}

// verifyResource is verifyTags of the resource with id.
func (p *Provider) verifyResource(ctx context.Context, t target, id string) error {
	return p.verifyTags(ctx, t.Owner, "resource", "show", "--ids", id, "--subscription", t.subscription, "--query", "tags", "--output", "json")
}

// act runs a command that changes the cloud; a refusal that says the
// resource does not exist is errGone.
func (p *Provider) act(ctx context.Context, args ...string) ([]byte, error) {
	out, stderr, err := p.run(ctx, args...)
	if err != nil {
		if absent(err, stderr) {
			return nil, errGone
		}
		return nil, unavailable(err)
	}
	return out, nil
}

// until runs check every poll until it reports done or fails, or ctx ends.
func until(ctx context.Context, poll time.Duration, check func() (bool, error)) error {
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("the deletion did not finish: %w", context.Cause(ctx))
		case <-timer.C:
		}
	}
}

// removeGroup deletes the group whole, once its tags name the owner, and
// waits until it no longer exists. Everything inside goes with it.
func removeGroup(ctx context.Context, p *Provider, t target) error {
	a, err := t.guard(groupKind)
	if err != nil {
		return err
	}
	for _, key := range []string{ResourceGroupKey, DNSZoneResourceGroup} {
		if kept := t.ids[key]; kept != "" && strings.EqualFold(a.group, kept) {
			return fmt.Errorf("%w: the group is one the runs share", ErrRefused)
		}
	}
	if err := p.verifyTags(ctx, t.Owner, "group", "show", "--name", a.group, "--subscription", t.subscription, "--query", "tags", "--output", "json"); err != nil {
		return err
	}
	if _, err := p.act(ctx, "group", "delete", "--subscription", t.subscription, "--name", a.group, "--yes", "--no-wait", "--output", "json"); err != nil {
		return err
	}
	return until(ctx, t.poll, func() (bool, error) {
		var exists bool
		if err := p.readJSON(ctx, &exists, "group", "exists", "--name", a.group, "--subscription", t.subscription, "--output", "json"); err != nil {
			return false, err
		}
		return !exists, nil
	})
}

// removeCluster deletes the AKS cluster and waits until it is absent. AKS
// removes its node resource group with it.
func removeCluster(ctx context.Context, p *Provider, t target) error {
	a, err := t.guard(clusterKind)
	if err != nil {
		return err
	}
	name := a.segments[len(a.segments)-1]
	if err := p.verifyResource(ctx, t, t.ID); err != nil {
		return err
	}
	if _, err := p.act(ctx, "aks", "delete", "--subscription", t.subscription, "--resource-group", a.group, "--name", name, "--yes", "--no-wait", "--output", "json"); err != nil {
		return err
	}
	return until(ctx, t.poll, func() (bool, error) {
		_, stderr, err := p.run(ctx, "aks", "show", "--subscription", t.subscription, "--resource-group", a.group, "--name", name, "--output", "json")
		if err != nil {
			if absent(err, stderr) {
				return true, nil
			}
			return false, unavailable(err)
		}
		return false, nil
	})
}

// removeResource deletes a resource of the kind's type.
func removeResource(ctx context.Context, p *Provider, t target) error {
	if _, err := t.guard(t.Kind); err != nil {
		return err
	}
	if err := p.verifyResource(ctx, t, t.ID); err != nil {
		return err
	}
	_, err := p.act(ctx, "resource", "delete", "--ids", t.ID, "--subscription", t.subscription, "--output", "json")
	return err
}

// removeNATGateway detaches the gateway from each subnet that uses it, as
// Azure refuses to delete an attached gateway, then deletes it.
func removeNATGateway(ctx context.Context, p *Provider, t target) error {
	if _, err := t.guard(natGatewayKind); err != nil {
		return err
	}
	if err := p.verifyResource(ctx, t, t.ID); err != nil {
		return err
	}
	var subnets []string
	if err := p.readJSON(
		ctx,
		&subnets,
		"network",
		"nat",
		"gateway",
		"show",
		"--ids",
		t.ID,
		"--subscription",
		t.subscription,
		"--query",
		"subnets[].id",
		"--output",
		"json",
	); err != nil {
		return err
	}
	for _, subnet := range subnets {
		a, err := parseID(t.subscription, subnet)
		if err != nil {
			return err
		}
		if kind, ok := a.armType(); !ok || kind != "microsoft.network/virtualnetworks/subnets" {
			return fmt.Errorf("%w: the gateway names a subnet by an ID that is not one", ErrRefused)
		}
		if _, err := p.act(
			ctx,
			"network",
			"vnet",
			"subnet",
			"update",
			"--ids",
			subnet,
			"--subscription",
			t.subscription,
			"--remove",
			"natGateway",
			"--output",
			"json",
		); err != nil &&
			!errors.Is(err, errGone) {
			return err
		}
	}
	_, err := p.act(ctx, "resource", "delete", "--ids", t.ID, "--subscription", t.subscription, "--output", "json")
	return err
}

// removeRoleAssignment deletes a role assignment. An assignment carries no
// tags, so it is attributed through its scope: the resource it is assigned
// on, the first resource of the scope's ID, must carry the owner's tag.
func removeRoleAssignment(ctx context.Context, p *Provider, t target) error {
	scope, err := assignmentScope(t.subscription, t.ID)
	if err != nil {
		return err
	}
	if err := p.verifyResource(ctx, t, scope); err != nil {
		if errors.Is(err, errGone) {
			return fmt.Errorf("%w: the assignment's scope no longer names the owner", ErrRefused)
		}
		return err
	}
	_, err = p.act(ctx, "role", "assignment", "delete", "--ids", t.ID, "--subscription", t.subscription, "--output", "json")
	return err
}

// assignmentScope is the ID of the resource a role assignment is assigned on:
// the first resource of the assignment's scope, "providers/<namespace>/<type>/
// <name>" in its group. An assignment at the subscription or a group, or an
// ID that is no assignment's, is refused.
func assignmentScope(subscription, id string) (string, error) {
	const marker = "/providers/microsoft.authorization/roleassignments/"
	i := strings.Index(strings.ToLower(id), marker)
	if i < 0 || id[i+len(marker):] == "" || strings.Contains(id[i+len(marker):], "/") {
		return "", fmt.Errorf("%w: the ID is not a role assignment's", ErrRefused)
	}
	a, err := parseID(subscription, id[:i])
	if err != nil {
		return "", err
	}
	if len(a.segments) < 4 || !strings.EqualFold(a.segments[0], "providers") {
		return "", fmt.Errorf("%w: the assignment is not on a resource", ErrRefused)
	}
	return a.base + "/" + strings.Join(a.segments[:4], "/"), nil
}

// removeRecordSet deletes a record set of the hosting environment's DNS zone: A, CNAME or TXT,
// named by the owner's short ID or below it. A record set carries no tags,
// so the name, the zone and its group, all from the identifiers, are the
// attribution.
func removeRecordSet(ctx context.Context, p *Provider, t target) error {
	zone, zoneGroup := t.ids[DNSZoneNameKey], t.ids[DNSZoneResourceGroup]
	if zone == "" || zoneGroup == "" {
		return fmt.Errorf("%w: the identifiers name no DNS zone", ErrRefused)
	}
	a, err := parseID(t.subscription, t.ID)
	if err != nil {
		return err
	}
	// <group>/providers/Microsoft.Network/dnszones/<zone>/<type>/<name>
	if len(a.segments) != 6 || !strings.EqualFold(a.segments[0], "providers") || !strings.EqualFold(a.segments[1], "Microsoft.Network") ||
		!strings.EqualFold(a.segments[2], "dnszones") {
		return fmt.Errorf("%w: the ID is not a DNS record set's", ErrRefused)
	}
	kind, name := a.segments[4], a.segments[5]
	if !strings.EqualFold(a.group, zoneGroup) || !strings.EqualFold(a.segments[3], zone) {
		return fmt.Errorf("%w: the record set is outside the DNS zone", ErrRefused)
	}
	if !slices.ContainsFunc(recordTypes, func(t string) bool { return strings.EqualFold(t, kind) }) {
		return fmt.Errorf("%w: the record type is not one the reaper deletes", ErrRefused)
	}
	if !ownsRecord(t.Owner, name) {
		return fmt.Errorf("%w: the record set's name is not the owner's", ErrRefused)
	}
	_, err = p.act(ctx, "network", "dns", "record-set", strings.ToLower(kind), "delete", "--resource-group", zoneGroup,
		"--zone-name", zone, "--name", name, "--subscription", t.subscription, "--yes", "--output", "json")
	return err
}

// ownsRecord reports whether name is the owner's short ID or a name below
// it, which is what the hosting deployment's domain and its verification
// record are.
func ownsRecord(owner, name string) bool {
	short := journal.ShortID(owner)
	name = strings.ToLower(name)
	return name == short || strings.HasSuffix(name, "."+short)
}

// ownedUntagged are the kinds Azure cannot tag, which a tag search never
// lists: the owner's role assignments, on the resources that carry its tag
// and on the containers of its storage accounts, its credential on the
// launchers' identity, named for it, and the record sets of the test zone
// named by its short ID or below it. Each is attributed exactly as Delete
// attributes it, so what Owned lists, Delete accepts.
func (p *Provider) ownedUntagged(ctx context.Context, ids provider.Identifiers, owner string, resources []entry) ([]provider.Resource, error) {
	subscription := ids[SubscriptionKey]
	var out []provider.Resource
	for _, e := range resources {
		if e.Tags[journal.OwnerLabel] != owner {
			continue
		}
		found, err := p.assignments(ctx, subscription, owner, e)
		// The search still lists a resource for a while after its delete.
		if err != nil && !errors.Is(err, errGone) {
			return nil, err
		}
		out = append(out, found...)
	}
	credentials, err := p.launcherCredentials(ctx, subscription)
	if err != nil {
		return nil, err
	}
	for _, c := range credentials {
		if c.Owner == owner {
			out = append(out, c)
		}
	}
	zone, group := ids[DNSZoneNameKey], ids[DNSZoneResourceGroup]
	if zone == "" || group == "" {
		return out, nil
	}
	var sets []entry
	if err := p.readJSON(ctx, &sets, "network", "dns", "record-set", "list", "--resource-group", group,
		"--zone-name", zone, "--subscription", subscription, "--output", "json"); err != nil {
		return nil, err
	}
	for _, s := range sets {
		kind := s.Type[strings.LastIndex(s.Type, "/")+1:]
		name := s.ID[strings.LastIndex(s.ID, "/")+1:]
		if slices.ContainsFunc(recordTypes, func(t string) bool { return strings.EqualFold(t, kind) }) && ownsRecord(owner, name) {
			out = append(out, provider.Resource{Kind: dnsRecordKind, ID: s.ID, Scope: "global", Owner: owner})
		}
	}
	return out, nil
}

// assignments are the role assignments on e, a resource of owner's.
func (p *Provider) assignments(ctx context.Context, subscription, owner string, e entry) ([]provider.Resource, error) {
	scopes, err := p.assignmentScopes(ctx, subscription, e)
	if err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, at := range scopes {
		var listed []entry
		if err := p.readJSON(ctx, &listed, "role", "assignment", "list", "--scope", at,
			"--subscription", subscription, "--output", "json"); err != nil {
			return nil, err
		}
		for _, a := range listed {
			scope, err := assignmentScope(subscription, a.ID)
			if err != nil || !strings.EqualFold(scope, e.ID) {
				continue
			}
			out = append(out, provider.Resource{Kind: roleAssignmentKind, ID: a.ID, Scope: e.Location, Owner: owner})
		}
	}
	return out, nil
}

// assignmentScopes are the scopes an assignment attributed to e may sit
// at: e itself and, for a storage account, each of its containers. az role
// assignment list --scope lists the assignments at that scope and never
// those below it, and the management plane lists a container where the
// reader holds no blob data role.
func (p *Provider) assignmentScopes(ctx context.Context, subscription string, e entry) ([]string, error) {
	scopes := []string{e.ID}
	if !strings.EqualFold(e.Type, "Microsoft.Storage/storageAccounts") {
		return scopes, nil
	}
	var containers []entry
	if err := p.readJSON(ctx, &containers, "storage", "container-rm", "list", "--storage-account", e.ID,
		"--subscription", subscription, "--output", "json"); err != nil {
		return nil, err
	}
	for _, c := range containers {
		scopes = append(scopes, c.ID)
	}
	return scopes, nil
}
