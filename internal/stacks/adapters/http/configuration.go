package stackshttp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// unbound is the configuration, run status, state, cloud integrations,
// schedules and module versions of a server whose configuration, runs,
// state, cloud, schedules and registry domains are not bound: no stack has
// a context, a config element, an output, an AWS integration attachment, a
// schedule or a module version, no run
// blocks one, no run exists, and no stack is rolled back.
type unbound struct{}

func (unbound) AttachedPolicies(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID][]stacksapi.AttachedPolicy, error) {
	return map[kernel.ULID][]stacksapi.AttachedPolicy{}, nil
}

func (unbound) PullRequests(context.Context, kernel.AccountID, []stacksapi.Settings) (map[kernel.ULID][]stacksapi.PullRequest, error) {
	return map[kernel.ULID][]stacksapi.PullRequest{}, nil
}

func (unbound) WebHosts(context.Context, kernel.AccountID, []stacksapi.Settings) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{}, nil
}

func (unbound) RepositoryTags(context.Context, kernel.AccountID, []stacksapi.Settings) (map[kernel.ULID][]string, error) {
	return map[kernel.ULID][]string{}, nil
}

func (unbound) RolledBack(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]bool, error) {
	return map[kernel.ULID]bool{}, nil
}

func (unbound) Blockers(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	return map[kernel.ULID]stacksapi.Blocker{}, nil
}

func (unbound) RunStack(context.Context, kernel.AccountID, kernel.ULID) (kernel.ULID, error) {
	return kernel.ULID{}, stacksapi.ErrNotFound
}

func (unbound) Outputs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Output, error) {
	return map[kernel.ULID][]stacksapi.Output{}, nil
}

func (unbound) Drifted(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	return map[kernel.ULID]kernel.ULID{}, nil
}

func (unbound) NeedApproval(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]bool, error) {
	return map[kernel.ULID]bool{}, nil
}

func (unbound) AttachedContexts(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.AttachedContext, error) {
	return map[kernel.ULID][]stacksapi.AttachedContext{}, nil
}

func (unbound) Config(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.ConfigElement, error) {
	return map[kernel.ULID][]stacksapi.ConfigElement{}, nil
}

func (unbound) RuntimeConfig(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.ConfigElementWithSource, error) {
	return map[kernel.ULID][]stacksapi.ConfigElementWithSource{}, nil
}

func (unbound) AwsAttachments(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID][]stacksapi.AwsAttachment, error) {
	return map[kernel.ULID][]stacksapi.AwsAttachment{}, nil
}

func (unbound) AzureAttachments(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID][]stacksapi.AzureAttachment, error) {
	return map[kernel.ULID][]stacksapi.AzureAttachment{}, nil
}

func (unbound) LegacyAws(context.Context, kernel.AccountID, []stacksapi.Stack) (map[kernel.ULID]stacksapi.LegacyAws, error) {
	return map[kernel.ULID]stacksapi.LegacyAws{}, nil
}

func (unbound) RunRecords(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error) {
	return map[kernel.ULID]stacksapi.RunRecord{}, nil
}

func (unbound) CredentialVariables(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]string, error) {
	return map[kernel.ULID][]string{}, nil
}

func (unbound) GCPIntegrations(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.GCPIntegration, error) {
	return map[kernel.ULID]stacksapi.GCPIntegration{}, nil
}

func (unbound) Schedules(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Schedule, error) {
	return map[kernel.ULID][]stacksapi.Schedule{}, nil
}

func (unbound) DriftDetections(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.DriftDetection, error) {
	return map[kernel.ULID]stacksapi.DriftDetection{}, nil
}

func (unbound) ModuleVersionsUsed(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID][]stacksapi.ModuleVersion, error) {
	return map[kernel.ULID][]stacksapi.ModuleVersion{}, nil
}

func (unbound) Webhooks(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	return map[kernel.ULID][]stacksapi.Webhook{}, nil
}

func (unbound) ChatChannels(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.ChatChannels, error) {
	return map[kernel.ULID]stacksapi.ChatChannels{}, nil
}

// edges holds the server's back edges. Every copy of a Server shares
// one, so a binding made after the server was handed out reaches it.
type edges struct {
	attachments stacksapi.StackCloudAttachments
	credentials stacksapi.StackCredentials
	policies    stacksapi.StackPolicies
	requests    stacksapi.PullRequestReader
	tags        stacksapi.RepositoryTagReader
	config      stacksapi.StackConfiguration
	status      stacksapi.StackStatus
	rollbacks   stacksapi.StateRollbacks
	schedules   stacksapi.StackSchedules
	versions    stacksapi.ModuleVersionsUsed
	counts      kernel.NotificationCounts
	events      stacksapi.EventIntegrations
}

// BindPolicies binds the policy projections without a stacks-to-policies import.
func (s Server) BindPolicies(p stacksapi.StackPolicies) { s.edges.policies = p }

func policyView(p stacksapi.AttachedPolicy) api.StackPolicyAttachment {
	records := make([]api.PolicyEvaluationRecord, 0, len(p.EvaluationRecords))
	for _, record := range p.EvaluationRecords {
		records = append(records, api.PolicyEvaluationRecord{Key: record.ID.String(), Outcome: record.Outcome, Timestamp: unix(record.CreatedAt.Unix())})
	}
	return api.StackPolicyAttachment{
		Id:                 p.ID.String(),
		PolicyId:           p.Policy.String(),
		PolicyName:         p.Name,
		PolicyBody:         p.Body,
		PolicyLabels:       orEmpty(p.Labels),
		PolicyType:         api.PolicyType(p.Type),
		PolicyTemplateSlug: p.TemplateSlug,
		IsAutoattached:     p.Autoattached,
		EvaluationRecords:  records,
	}
}

// BindRepositoryTags binds the read of the tags of stacks' repositories
// after VCS construction.
func (s Server) BindRepositoryTags(r stacksapi.RepositoryTagReader) { s.edges.tags = r }

// BindPullRequests binds the request history read after VCS construction.
func (s Server) BindPullRequests(r stacksapi.PullRequestReader) { s.edges.requests = r }

// BindConfiguration makes c the configuration every copy of s reads. It
// runs during construction, before the server serves a request.
func (s Server) BindConfiguration(c stacksapi.StackConfiguration) { s.edges.config = c }

// BindCloudAttachments makes a what every copy of s reads a stack's AWS
// and Azure integration attachments through. It runs during construction, before
// the server serves a request.
func (s Server) BindCloudAttachments(a stacksapi.StackCloudAttachments) { s.edges.attachments = a }

// awsAttachmentViews are a stack's AWS integration attachments as the API
// answers them.
func awsAttachmentViews(as []stacksapi.AwsAttachment) []api.StackAwsIntegrationAttachment {
	out := make([]api.StackAwsIntegrationAttachment, 0, len(as))
	for _, a := range as {
		out = append(out, api.StackAwsIntegrationAttachment{
			Id: a.ID, IntegrationId: a.Integration.String(), Name: a.Name, RoleArn: a.RoleARN,
			ExternalId: a.ExternalID, DurationSeconds: a.Duration, Labels: orEmpty(a.Labels),
			GenerateCredentialsInWorker: a.Worker, Legacy: a.Legacy, Read: a.Read, Write: a.Write,
			IsAutoattached: a.Autoattached,
		})
	}
	return out
}

// azureAttachmentViews are a stack's Azure integration attachments as the
// API answers them.
func azureAttachmentViews(as []stacksapi.AzureAttachment) []api.StackAzureIntegrationAttachment {
	out := make([]api.StackAzureIntegrationAttachment, 0, len(as))
	for _, a := range as {
		out = append(out, api.StackAzureIntegrationAttachment{
			Id: a.ID, IntegrationId: a.Integration.String(), IntegrationName: a.Name,
			IntegrationDisplayName: a.DisplayName, Labels: orEmpty(a.Labels),
			DefaultSubscriptionId: a.DefaultSubscriptionID, SubscriptionId: a.SubscriptionID,
			Read: a.Read, Write: a.Write, IsAutoattached: a.Autoattached,
		})
	}
	return out
}

// legacyAwsView is a stack's legacy AWS role as the API answers it,
// inactive with the policy a role would need when the stack has none.
func legacyAwsView(l stacksapi.LegacyAws) api.StackIntegrationAws {
	v := api.StackIntegrationAws{AssumeRoleLink: l.Link, AssumeRolePolicyStatement: l.Statement}
	if l.RoleARN == "" {
		return v
	}
	v.Activated, v.AssumedRoleArn, v.DurationSeconds = true, &l.RoleARN, &l.Duration
	v.GenerateCredentialsInWorker, v.Region = l.Worker, l.Region
	if l.ExternalID != "" {
		v.ExternalID = &l.ExternalID
	}
	return v
}

// BindCredentials makes c what every copy of s reads the computed cloud
// credential variables of a stack's runtimeConfig through. It runs during
// construction, before the server serves a request.
func (s Server) BindCredentials(c stacksapi.StackCredentials) { s.edges.credentials = c }

// SetStackStatus makes st the run status every copy of s reads. It runs
// during construction, before the server serves a request.
func (s Server) SetStackStatus(st stacksapi.StackStatus) { s.edges.status = st }

// BindStateRollbacks makes r what every copy of s reads isStateRollback
// through. It runs during construction, before the server serves a
// request.
func (s Server) BindStateRollbacks(r stacksapi.StateRollbacks) { s.edges.rollbacks = r }

// BindSchedules makes sc what every copy of s reads a stack's scheduled
// runs, tasks and deletes through. It runs during construction, before
// the server serves a request.
func (s Server) BindSchedules(sc stacksapi.StackSchedules) { s.edges.schedules = sc }

// BindModuleVersions makes m what every copy of s reads the module
// versions a stack uses through. It runs during construction, before the
// server serves a request.
func (s Server) BindModuleVersions(m stacksapi.ModuleVersionsUsed) { s.edges.versions = m }

// BindNotificationCounts makes n what every copy of s counts a stack's open
// notifications through. It runs during construction, before the server
// serves a request.
func (s Server) BindNotificationCounts(n kernel.NotificationCounts) { s.edges.counts = n }

// BindEventIntegrations makes w what every copy of s reads a stack's webhooks
// and chat channels through. It runs during construction, before the server serves a request.
func (s Server) BindEventIntegrations(w stacksapi.EventIntegrations) { s.edges.events = w }

// moduleVersions reads the module versions each of p's account's stacks
// ids uses as the API answers them, an entry for every stack; one that does
// not decode is a fault of the server's.
func (s Server) moduleVersions(ctx context.Context, p kernel.Principal, ids []kernel.ULID) (map[kernel.ULID][]api.Version, error) {
	used, err := s.edges.versions.ModuleVersionsUsed(ctx, p, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry domain names the read
	}
	out := make(map[kernel.ULID][]api.Version, len(ids))
	for _, id := range ids {
		views := make([]api.Version, len(used[id]))
		for i, v := range used[id] {
			if err := json.Unmarshal(v.View, &views[i]); err != nil {
				return nil, fmt.Errorf("stacks: decode a module version stack %s uses: %w", id, err)
			}
		}
		out[id] = views
	}
	return out, nil
}

// scheduleViews fills v's scheduledRuns, scheduledTasks and
// scheduledDeletes with ss, in the stack slug. A run's runtimeConfig is
// the API's RuntimeConfig as JSON, which the schedules domain writes, so
// one that does not decode is a fault of the server's.
func scheduleViews(v *api.Stack, slug string, ss []stacksapi.Schedule) error {
	for _, sc := range ss {
		var cron *[]string
		if sc.Cron != nil {
			cron = new(slices.Clone(sc.Cron))
		}
		var at *float32
		if sc.Timestamp != nil {
			at = new(float32(sc.Timestamp.Unix()))
		}
		var next *int32
		if sc.NextFire != nil {
			next = new(unix(sc.NextFire.Unix()))
		}
		switch sc.Kind {
		case stacksapi.ScheduleRun:
			r := api.ScheduledRun{
				Id: sc.ID.String(), Name: sc.Name, CronSchedule: cron, Timezone: sc.Timezone,
				TimestampSchedule: at, NextSchedule: next,
			}
			if sc.RuntimeConfig != nil {
				r.CustomRuntimeConfig = &api.RuntimeConfig{}
				if err := json.Unmarshal(sc.RuntimeConfig, r.CustomRuntimeConfig); err != nil {
					return fmt.Errorf("stacks: runtime configuration of schedule %s: %w", sc.ID, err)
				}
			}
			v.ScheduledRuns = append(v.ScheduledRuns, r)
		case stacksapi.ScheduleTask:
			v.ScheduledTasks = append(v.ScheduledTasks, api.ScheduledTask{
				Id: sc.ID.String(), Stack: slug, Command: sc.Command, CronSchedule: cron,
				Timezone: sc.Timezone, TimestampSchedule: at, NextSchedule: next,
			})
		case stacksapi.ScheduleDelete:
			v.ScheduledDeletes = append(v.ScheduledDeletes, api.ScheduledDelete{
				Id: sc.ID.String(), Stack: slug, ShouldDeleteResources: sc.DeleteResources,
				TimestampSchedule: at, NextSchedule: next,
			})
		}
	}
	return nil
}

// eventIntegrations reads the webhooks and subscribed chat channels of ids.
func (s Server) eventIntegrations(
	ctx context.Context,
	account kernel.AccountID,
	ids []kernel.ULID,
) (map[kernel.ULID][]stacksapi.Webhook, map[kernel.ULID]stacksapi.ChatChannels, error) {
	hooks, err := s.edges.events.Webhooks(ctx, account, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("read webhooks: %w", err)
	}
	channels, err := s.edges.events.ChatChannels(ctx, account, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("read chat subscriptions: %w", err)
	}
	return hooks, channels, nil
}

// integrationsView is a stack's integrations as the API answers them:
// awsV2 and azure its attachments aws and azure, aws its legacy AWS role,
// gcp its Google Cloud integration, inactive when nil, its drift
// detection d, its webhooks hooks and its subscribed chat channels.
func integrationsView(aws []api.StackAwsIntegrationAttachment, azure []api.StackAzureIntegrationAttachment, legacy stacksapi.LegacyAws,
	d *stacksapi.DriftDetection, gcp *stacksapi.GCPIntegration, hooks []stacksapi.Webhook, channels stacksapi.ChatChannels,
) *api.StackIntegrations {
	v := &api.StackIntegrations{
		AwsV2: aws, Azure: azure, Aws: legacyAwsView(legacy),
		Gcp:      api.StackIntegrationGcp{TokenScopes: []string{}},
		Slack:    api.StackIntegrationSlack{Activated: len(channels.Slack) > 0, ChannelNames: append([]string{}, channels.Slack...)},
		Teams:    api.StackIntegrationTeams{Activated: len(channels.Teams) > 0, ChannelNames: append([]string{}, channels.Teams...)},
		Webhooks: make([]api.WebhooksIntegration, 0, len(hooks)),
	}
	for _, w := range hooks {
		v.Webhooks = append(v.Webhooks, api.WebhooksIntegration{Id: w.ID.String(), Endpoint: w.Endpoint, Enabled: w.Enabled, RetryOnFailure: w.Retry})
	}
	if gcp != nil {
		v.Gcp = api.StackIntegrationGcp{
			Activated: true, ServiceAccountEmail: new(gcp.ServiceAccountEmail), TokenScopes: slices.Clone(gcp.TokenScopes),
			GenerateCredentialsInWorker: gcp.Worker,
		}
		if gcp.Worker {
			v.Gcp.WorkloadIdentityProvider = new(gcp.WorkloadIdentityProvider)
		}
	}
	if d != nil {
		var next *int32
		if d.NextFire != nil {
			next = new(unix(d.NextFire.Unix()))
		}
		v.DriftDetection = &api.DriftDetectionIntegration{
			Schedule: slices.Clone(d.Cron), Timezone: d.Timezone, Reconcile: d.Reconcile,
			IgnoreState: d.IgnoreState, NextSchedule: next,
		}
	}
	return v
}

// contextView is a context attachment as the API answers it.
func contextView(c stacksapi.AttachedContext) api.StackContextAttachment {
	return api.StackContextAttachment{
		Id:                 c.ID.String(),
		ContextId:          c.Context,
		ContextName:        c.Name,
		ContextDescription: c.Description,
		ContextLabels:      orEmpty(c.Labels),
		ContextHooks:       hooksOf(c.Hooks),
		Config:             elementViews(c.Config),
		Priority:           c.Priority,
		IsAutoattached:     c.Autoattached,
	}
}

// outputViews are a stack's outputs as the API answers them, with no
// value for a sensitive output, and each value the JSON of the tool's
// output, as a string.
func outputViews(outs []stacksapi.Output) []api.StackOutput {
	out := make([]api.StackOutput, 0, len(outs))
	for _, o := range outs {
		v := api.StackOutput{Id: o.Name, Sensitive: o.Sensitive}
		if o.Description != "" {
			v.Description = new(o.Description)
		}
		if !o.Sensitive && o.Value != nil {
			v.Value = new(string(o.Value))
		}
		out = append(out, v)
	}
	return out
}

// elementViews are config elements as the API answers them.
func elementViews(es []stacksapi.ConfigElement) []api.ConfigElement {
	out := make([]api.ConfigElement, 0, len(es))
	for _, e := range es {
		out = append(out, elementView(e))
	}
	return out
}

func elementView(e stacksapi.ConfigElement) api.ConfigElement {
	v := api.ConfigElement{
		Id: e.ID, Type: api.ENVIRONMENTVARIABLE, Checksum: e.Checksum,
		Description: e.Description, FileMode: e.FileMode, WriteOnly: e.WriteOnly,
	}
	if e.FileMount {
		v.Type = api.FILEMOUNT
	}
	if !e.WriteOnly {
		v.Value = e.Value
	}
	if !e.CreatedAt.IsZero() {
		v.CreatedAt = new(unix(e.CreatedAt.Unix()))
	}
	return v
}

// withComputed is es with a computed write-only element for each of names
// that no element of es names, by ID: a stored variable of the same name
// replaces a computed one in the run's environment.
func withComputed(es []stacksapi.ConfigElementWithSource, names []string) []stacksapi.ConfigElementWithSource {
	out := slices.Clone(es)
	for _, name := range names {
		if !slices.ContainsFunc(es, func(e stacksapi.ConfigElementWithSource) bool { return e.ID == name }) {
			out = append(out, stacksapi.ConfigElementWithSource{
				ConfigElement: stacksapi.ConfigElement{ID: name, WriteOnly: true}, Runtime: true,
			})
		}
	}
	if len(out) > len(es) {
		slices.SortStableFunc(out, func(a, b stacksapi.ConfigElementWithSource) int { return strings.Compare(a.ID, b.ID) })
	}
	return out
}

// withReferences is es with a computed element for each input that a
// reference of deps, the stack's dependencies, maps and no element of es
// names, its source the dependency: the upstream's output reaches the run
// under that name, an environment variable whatever the reference's type,
// and its value is known only in the run. A stored or computed element of
// the same name replaces a reference in the run's environment, so it
// replaces it here too.
//
// ref: report 18 § "4.1 Model"
// ref: report 18 § "4.5 Output references"
func withReferences(es []api.ConfigElementWithSource, deps []api.StackDependency) []api.ConfigElementWithSource {
	named := make(map[string]bool, len(es))
	for _, e := range es {
		named[e.Element.Id] = true
	}
	out := es
	for _, d := range deps {
		for _, r := range d.References {
			if named[r.InputName] {
				continue
			}
			named[r.InputName] = true
			out = append(out, api.ConfigElementWithSource{
				Element:         api.ConfigElement{Id: r.InputName, Type: api.ENVIRONMENTVARIABLE, Runtime: true},
				StackDependency: new(d),
			})
		}
	}
	if len(out) > len(es) {
		slices.SortStableFunc(out, func(a, b api.ConfigElementWithSource) int {
			return strings.Compare(a.Element.Id, b.Element.Id)
		})
	}
	return out
}

func runtimeViews(es []stacksapi.ConfigElementWithSource) []api.ConfigElementWithSource {
	out := make([]api.ConfigElementWithSource, 0, len(es))
	for _, e := range es {
		v := api.ConfigElementWithSource{Element: elementView(e.ConfigElement)}
		if e.Runtime {
			v.Element = api.ConfigElement{
				Id: e.ID, Type: api.ENVIRONMENTVARIABLE, Runtime: true,
				WriteOnly: e.WriteOnly, Category: new(api.INFRAWEAVEENVIRONMENT),
			}
		} else if e.Context != nil {
			v.Context = new(contextView(*e.Context))
		}
		out = append(out, v)
	}
	return out
}

// optional is &v when ok, nil otherwise.
func optional[T any](v T, ok bool) *T {
	if !ok {
		return nil
	}
	return &v
}
