package cloud

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	cloudhttp "github.com/weaveplatform/infraweave/internal/cloud/adapters/http"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/postgres"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Stream is the cloud domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the cloud columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// Keys are the key columns of the cloud rows another domain's columns
// hold, which the nightly orphan count pairs with them.
func Keys() []integrity.Key { return postgres.Keys() }

// The kinds of entity the access domain's middleware finds a space for,
// as the API's x-infraweave-subject names them: an AWS or an Azure
// integration, in its own space, and an attachment, in its stack's.
const (
	Entity                = "aws_integration"
	AttachmentEntity      = "aws_integration_attachment"
	AzureEntity           = "azure_integration"
	AzureAttachmentEntity = "azure_integration_attachment"
)

// Feature is the capability that gates AWS and Azure integrations.
const Feature = "cloud-integrations"

// Settings are the cloud domain's: cloud.aws, where the server reaches
// AWS STS, cloud.azure, the operator's Entra application that creates
// each Azure integration's application, and cloud.gcp, the installation's
// Google Cloud project that each stack's Google Cloud integration's
// service account is created in. Without cloud.azure the installation
// serves no Azure integration, and without cloud.gcp.project no
// Google Cloud integration.
type Settings struct {
	AWS   aws.Settings   `mapstructure:"aws"`
	Azure azure.Settings `mapstructure:"azure"`
	GCP   gcp.Settings   `mapstructure:"gcp"`
}

// ErrConfig reports a cloud setting the server could not start with.
var ErrConfig = errors.New("invalid cloud configuration")

// Validate refuses a cloud.aws the server's identity cannot reach STS
// with, such as an sts_endpoint that is not an absolute http or https
// URL or an identity it does not know, a cloud.azure the operator's
// application cannot be reached with, and a cloud.gcp the installation's
// Google Cloud identity cannot act with.
func (s Settings) Validate() error {
	if err := errors.Join(s.AWS.Validate(), s.Azure.Validate(os.Getenv), s.GCP.Validate()); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return nil
}

// Deps are what the cloud domain takes from the platform and the domains
// below it: the database, the keys Azure integrations' client secrets
// are sealed with, the spaces an integration lives in and holds, the
// accounts whose slugs external IDs start with, the stacks it attaches
// to and holds, the authorizer, the federation trusts federated
// credentials are written from, the platform assertions the server signs
// in to Entra ID with under cloud.azure.identity platform, the feature
// switches with the
// organization each account belongs to, its settings, the meter the
// maintenance's alarm is counted on, none when nil, and,
// for a test, the STS client's options, the Graph client's and the Google Cloud
// client's.
type Deps struct {
	DB           postgres.DB
	Keys         postgres.Sealer
	Trusts       accessapi.FederationTrusts
	Assertions   accessapi.PlatformAssertions
	Pools        workersapi.PoolIdentities
	Spaces       accessapi.Spaces
	Accounts     accessapi.Accounts
	Stacks       stacksapi.Stacks
	Authz        accessapi.Authorizer
	Features     featuresapi.Options
	Organization func(ctx context.Context, acct kernel.AccountID) (kernel.OrganizationID, error)
	Settings     Settings
	STS          []func(*sts.Options)
	Graph        azure.Options
	GCP          gcp.Options
	Meter        metric.Meter
	Now          func() time.Time
	Log          *slog.Logger
	// Events takes the reports of the clouds' refusals.
	Events internalerror.Outbox
	// Health answers whether each integration works.
	Health *health.Store
}

// Domain is the cloud domain, constructed once per process.
type Domain struct {
	svc     *integration.Service
	store   *postgres.Store
	api     cloudhttp.Server
	failing metric.Int64Counter
	// host is the Google Cloud client whose default identity Ready asks.
	host *gcp.Client
}

// New constructs the domain on d. It fails when the meter refuses the
// maintenance's instrument, and when cloud.gcp's settings build no
// Google Cloud client.
func New(d Deps) (*Domain, error) {
	store := postgres.New(d.DB)
	var apps integration.Applications
	if d.Settings.Azure.Configured() {
		graph := d.Graph
		if graph.AWS == nil {
			graph.AWS = hostidentity.NewAWS(d.Settings.AWS.STSEndpoint, d.STS...)
		}
		if graph.Platform == nil && d.Assertions != nil {
			graph.Platform = platform{d.Assertions}
		}
		apps = azure.Applications{C: azure.New(d.Settings.Azure, graph)}
	}
	client, err := serviceAccounts(d)
	if err != nil {
		return nil, err
	}
	var sas integration.ServiceAccounts
	var host *gcp.Client
	if client != nil {
		sas = client
		if d.Settings.GCP.Identity == "" || d.Settings.GCP.Identity == gcp.IdentityDefault {
			host = client
		}
	}
	svc := integration.New(integration.Deps{
		Store: store, Azure: postgres.NewAzure(d.DB, d.Keys), GCP: store, ServiceAccounts: sas,
		Applications: apps, Trusts: d.Trusts, Pools: d.Pools, DB: d.DB,
		Spaces: d.Spaces, Accounts: d.Accounts, Stacks: d.Stacks, Authz: d.Authz,
		Roles:   roles{aws.New(d.Settings.AWS, d.STS...)},
		Enabled: enabled(d.Features, d.Organization), Now: d.Now, Log: d.Log, Events: d.Events,
	})
	meter := d.Meter
	if meter == nil {
		meter = noop.Meter{}
	}
	failing, err := meter.Int64Counter(FailingMetric,
		metric.WithDescription("Azure integrations whose client secret maintenance has failed for 48 hours or longer, counted at each pass."),
		metric.WithUnit("{integration}"))
	if err != nil {
		return nil, fmt.Errorf("cloud: %s: %w", FailingMetric, err)
	}
	return &Domain{svc: svc, store: store, api: cloudhttp.New(svc, d.Spaces, d.Stacks).WithHealth(d.Health), failing: failing, host: host}, nil
}

// serviceAccounts is the installation's Google Cloud identity in cloud.gcp's
// project, nil without one.
func serviceAccounts(d Deps) (*gcp.Client, error) {
	if !d.Settings.GCP.Configured() {
		return nil, nil //nolint:nilnil // no project has no service accounts
	}
	o := d.GCP
	if o.AWS == nil {
		o.AWS = hostidentity.NewAWS(d.Settings.AWS.STSEndpoint, d.STS...)
	}
	c, err := gcp.New(d.Settings.GCP, o)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return c, nil
}

// Ready asks the host for its Google Cloud token when cloud.gcp names a
// project with the default identity, so the server stops before it
// serves, naming the setting, on a host with no Google Cloud identity
// rather than failing each stack's runs later.
func (d *Domain) Ready(ctx context.Context) error {
	if d.host == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, gcp.DefaultTimeout)
	defer cancel()
	if err := d.host.Ready(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return nil
}

// SealedColumns are the cloud stream's sealed columns, which
// secrets.reseal walks after a data key rotation.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

// Rotate is the periodic task that rotates Azure integrations' client
// secrets and keeps federated ones' credentials in step with their
// attachments. It runs hourly, so a secret is replaced within the hour
// after it turns integration.RotateAfter old, on the maintenance queue with
// policy Ignore, so a slow pass never overlaps the next.
//
// ref: decision 0011 § "Scheduling and cron"
var Rotate = queue.Kind{Name: "cloud.azure.secrets.rotate", Queue: queue.Maintenance, Policy: queue.Ignore}

// RotateEvery is how often Rotate runs.
const RotateEvery = time.Hour

// FailingMetric counts, at each pass of Rotate, the Azure integrations
// whose maintenance has failed for integration.RotationAlarm or longer.
const FailingMetric = "infraweave.cloud.azure.rotation.failing"

// Cron is the domain's periodic task, Rotate. A pass's failures return
// its error, which the queue retries on its backoff; each integration
// failing for integration.RotationAlarm or longer is logged at error level and
// counted on FailingMetric, naming the integration and Graph's error,
// never a secret.
func (d *Domain) Cron(log *slog.Logger) []cron.Task {
	return []cron.Task{{
		Kind:  Rotate,
		Every: RotateEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			failing, err := d.svc.MaintainAzure(ctx)
			d.report(ctx, log, failing)
			return err //nolint:wrapcheck // the service names each integration
		},
	}}
}

// report logs and counts each integration in failing.
func (d *Domain) report(ctx context.Context, log *slog.Logger, failing []integration.Failing) {
	for _, f := range failing {
		d.failing.Add(ctx, 1)
		log.ErrorContext(ctx, "Azure integration's client secret maintenance keeps failing",
			"account", f.Integration.Account.String(), "integration", f.Integration.ID.String(),
			"name", f.Integration.Name, "since", f.Since, "error", f.Err.Error())
	}
}

// enabled reports whether an account may use AWS integrations: whether
// its organization's entitlement, the installation's switches and the
// account's preview opt-in admit Feature.
func enabled(features featuresapi.Options, org func(context.Context, kernel.AccountID) (kernel.OrganizationID, error)) func(context.Context, kernel.AccountID) (bool, error) {
	return func(ctx context.Context, acct kernel.AccountID) (bool, error) {
		o, err := org(ctx, acct)
		if err != nil {
			return false, fmt.Errorf("cloud: the organization of account %s: %w", acct, err)
		}
		err = features.AllowAccount(ctx, o, acct, Feature)
		if _, refused := errors.AsType[*featuresapi.Refusal](err); refused {
			return false, nil
		}
		return err == nil, err //nolint:wrapcheck // the features domain names the read
	}
}

// platform is the access domain's platform assertion as a
// hostidentity.Source.
type platform struct{ a accessapi.PlatformAssertions }

// Token is the server's own assertion for audience.
func (p platform) Token(ctx context.Context, audience string) (string, error) {
	tok, err := p.a.PlatformAssertion(ctx, audience)
	if err != nil {
		return "", fmt.Errorf("the platform assertion: %w", err)
	}
	return tok.Raw, nil
}

// roles is the STS client as the service's integration.Roles.
type roles struct{ c *aws.Client }

// CallerAccount answers integration.ErrUnsupported without AWS credentials and a
// *integration.Upstream for any other STS failure.
func (r roles) CallerAccount(ctx context.Context) (string, error) {
	account, err := r.c.CallerAccount(ctx)
	return account, mapped(err)
}

// Assume assumes a's role and answers the session's credentials.
func (r roles) Assume(ctx context.Context, a integration.Assumption) (integration.Session, error) {
	c, err := r.c.AssumeRole(ctx, aws.AssumeInput{
		RoleARN: a.RoleARN, ExternalID: a.ExternalID, SessionName: a.SessionName,
		Duration: a.Duration, Region: a.Region, Tags: a.Tags,
	})
	if err != nil {
		return integration.Session{}, mapped(err)
	}
	return integration.Session{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken}, nil
}

// mapped is the client's err as the service's refusals.
func mapped(err error) error {
	var refused *aws.Refused
	var identity *aws.IdentityRefused
	switch {
	case err == nil:
		return nil
	case errors.Is(err, aws.ErrNoCredentials):
		return fmt.Errorf("%w: %w", integration.ErrUnsupported, err)
	case errors.As(err, &identity):
		return &integration.Upstream{Code: identity.Code, Message: aws.Message(identity.Err), Identity: true, Err: err}
	case errors.As(err, &refused):
		return &integration.Refused{Message: refused.Message}
	}
	return &integration.Upstream{Code: aws.Code(err), Message: aws.Message(err), Err: err}
}

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every integration at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's integrations and attachments,
// PurgeBatch rows at a time, the Azure ones with their Entra
// applications and the Google Cloud ones with their service accounts.
// internal/app runs it for each accessapi.Deleted; a purge stopped part
// way keeps what it deleted, and running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for _, purge := range []func(context.Context, kernel.AccountID, int) (bool, error){d.svc.PurgeAzure, d.svc.PurgeGCP} {
		for {
			done, err := purge(ctx, acct, PurgeBatch)
			if err != nil {
				return err //nolint:wrapcheck // the service names the purge
			}
			if done {
				break
			}
		}
	}
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.svc.SpaceGuard() }

// StackGuard is the domain's say in the stacks domain's stack deletes and
// moves, which internal/app registers there.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.svc.StackGuard() }

// ModuleGuard is the domain's say in the registry's module moves, which
// internal/app hands the registry.
func (d *Domain) ModuleGuard() cloudapi.ModuleGuard { return d.svc.ModuleGuard() }

// StackAttachments answers each stack's AWS and Azure integration
// attachments that its reader may see, a back edge internal/app binds into
// the stacks domain, whose view lists them in a stack's
// attachedAwsIntegrations and attachedAzureIntegrations.
func (d *Domain) StackAttachments() stacksapi.StackCloudAttachments { return d.svc }

// BindModules binds the registry's side of a module's AWS and Azure
// attachments, which internal/app constructs after this domain.
func (d *Domain) BindModules(m cloudapi.ModuleAttachments) { d.svc.BindModules(m) }

// BindNotificationCounts binds the events domain's count of each AWS
// integration's open notifications, a back edge internal/app binds after it
// constructs that domain; until then an integration answers none.
func (d *Domain) BindNotificationCounts(n kernel.NotificationCounts) { d.api.BindNotificationCounts(n) }

// ModuleIntegrations reads the integrations that serve a module, stored
// and computed from its labels, which the registry's module view lists.
func (d *Domain) ModuleIntegrations() cloudapi.ModuleIntegrations { return d.svc.ModuleIntegrations() }

// Credentials answers each run's phase its cloud credentials, a back edge
// internal/app binds into the runs domain, whose handovers read it.
func (d *Domain) Credentials() cloudapi.Credentials { return d.svc }

// StackCredentials names the computed variables each stack's runs receive
// their cloud credentials in, a back edge internal/app binds into the
// stacks domain, whose view lists them in a stack's runtimeConfig.
func (d *Domain) StackCredentials() stacksapi.StackCredentials { return d.svc }

// SpaceOf finds an integration's space by its ID, which internal/app
// registers with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// AttachmentSpaceOf finds the space of an attachment's stack by the
// attachment's ID, which internal/app registers for AttachmentEntity.
func (d *Domain) AttachmentSpaceOf() accessapi.SpaceOf { return d.svc.AttachmentSpaceOf }

// AzureSpaceOf finds an Azure integration's space by its ID, which
// internal/app registers for AzureEntity.
func (d *Domain) AzureSpaceOf() accessapi.SpaceOf { return d.svc.AzureSpaceOf }

// AzureAttachmentSpaceOf finds the space of an Azure attachment's stack by
// the attachment's ID, which internal/app registers for
// AzureAttachmentEntity.
func (d *Domain) AzureAttachmentSpaceOf() accessapi.SpaceOf { return d.svc.AzureAttachmentSpaceOf }

// Count sets the counts of acct's AWS and Azure integrations on into,
// legacy AWS integrations left out, for the account's integrationsCount.
func (d *Domain) Count(ctx context.Context, acct kernel.AccountID, into *api.IntegrationsCount) error {
	aws, err := d.store.Count(ctx, acct)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	azure, err := d.svc.AzureCount(ctx, acct)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	into.Aws, into.Azure = count(aws), count(azure)
	return nil
}

// count is n as the API's int32 counts carry it, clamped.
func count(n int) int32 { return int32(min(n, math.MaxInt32)) } //nolint:gosec // clamped

// CloudAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type CloudAPI = cloudhttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() CloudAPI {
	if d == nil {
		return CloudAPI{}
	}
	return d.api
}

// CloudOperatorAPI is the domain's partial of the operator API's strict
// server, which internal/app embeds under this alias.
type CloudOperatorAPI = cloudhttp.OperatorServer

// OperatorAPI is the domain's partial of the operator API's strict
// server, naming organizations' accounts through accounts and deleting
// stacks through deletes; a nil domain's is the zero partial, for tests
// that construct none.
func (d *Domain) OperatorAPI(accounts accessapi.OrganizationAccounts, deletes stacksapi.StackDeletes) CloudOperatorAPI {
	if d == nil {
		return CloudOperatorAPI{}
	}
	return cloudhttp.NewOperatorServer(d.svc, accounts, deletes)
}
