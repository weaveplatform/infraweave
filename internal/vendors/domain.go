package vendors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	vendorshttp "github.com/weaveplatform/infraweave/internal/vendors/adapters/http"
	"github.com/weaveplatform/infraweave/internal/vendors/adapters/index"
	"github.com/weaveplatform/infraweave/internal/vendors/adapters/postgres"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	"github.com/weaveplatform/infraweave/internal/vendors/core/catalogue"
	"github.com/weaveplatform/infraweave/internal/vendors/core/surface"
)

// Stream is the vendors domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// Settings are the vendors settings: the release index each vendor's
// versions are read from, the vendors' public ones by default, so an
// installation without the internet can serve a mirror of its own.
// Terragrunt's is a repository's releases in the layout of GitHub's REST
// API.
type Settings struct {
	TerraformIndex  string `mapstructure:"terraform_index"`
	OpenTofuIndex   string `mapstructure:"opentofu_index"`
	TerragruntIndex string `mapstructure:"terragrunt_index"`
}

// DefaultSettings read the vendors' public indexes.
func DefaultSettings() Settings {
	return Settings{
		TerraformIndex:  index.DefaultTerraformURL,
		OpenTofuIndex:   index.DefaultOpenTofuURL,
		TerragruntIndex: index.DefaultTerragruntURL,
	}
}

// ErrConfig reports a vendors setting the server could not start with.
var ErrConfig = errors.New("invalid vendors configuration")

// Validate rejects an index that is not an http or https URL, so a typo
// fails at startup rather than as a refresh that logs every hour.
func (s Settings) Validate() error {
	var errs []error
	for key, raw := range map[string]string{
		"vendors.terraform_index":  s.TerraformIndex,
		"vendors.opentofu_index":   s.OpenTofuIndex,
		"vendors.terragrunt_index": s.TerragruntIndex,
	} {
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Host == "" {
			errs = append(
				errs,
				fmt.Errorf("%w: %s %q is not an http or https URL", ErrConfig, key, raw),
			)
		}
	}
	return errors.Join(errs...)
}

// Deps are what the vendors domain takes from the platform: the database
// and its settings.
type Deps struct {
	DB       tx.Querier
	Settings Settings
}

// Domain is the vendors domain, the tool version catalogue, constructed
// once per process after access and ahead of stacks.
type Domain struct {
	catalog *catalogue.Service
	api     vendorshttp.Server
}

// indexTimeout bounds one request to an index, so a stalled vendor ends
// the refresh's read of it well inside the job's lease.
const indexTimeout = time.Minute

// New constructs the domain on d.
func New(d Deps) *Domain {
	web := outbound.Client(outbound.New(outbound.VendorIndex, nil))
	web.Timeout = indexTimeout
	svc := catalogue.New(postgres.New(d.DB), map[vendorsapi.Vendor]catalogue.Reader{
		vendorsapi.Terraform:  index.HashiCorp{URL: d.Settings.TerraformIndex, Client: web},
		vendorsapi.OpenTofu:   index.OpenTofu{URL: d.Settings.OpenTofuIndex, Client: web},
		vendorsapi.Terragrunt: index.GitHub{URL: d.Settings.TerragruntIndex, Client: web},
	})
	return &Domain{catalog: svc, api: vendorshttp.New(svc)}
}

// Refresh is the periodic task that reads the vendors' release indexes
// into the catalogue. It runs on the maintenance queue with policy
// Ignore, so a slow index never overlaps the next run. Its attempts last
// longer than RefreshEvery, so an index that a new installation cannot read
// yet is tried until it answers, and does not become a dead job meanwhile.
//
// ref: decision 0011
var Refresh = queue.Kind{Name: "vendors.refresh", Queue: queue.Maintenance, Policy: queue.Ignore, MaxAttempts: 20}

// RefreshEvery is how often the catalogue is refreshed: the vendors
// publish a few releases a month, so an hour shows a release the day it
// ships while reading HashiCorp's paged index two dozen times an hour, and
// GitHub's ten, at most across every replica.
const RefreshEvery = time.Hour

// Cron is the domain's periodic tasks: Refresh every RefreshEvery,
// logging to log an index it cannot read.
func (d *Domain) Cron(log *slog.Logger) []cron.Task {
	return []cron.Task{{
		Kind:  Refresh,
		Every: RefreshEvery,
		Handler: func(ctx context.Context, j queue.Job) error {
			return d.catalog.Refresh(ctx, log, j.Attempt > 1) //nolint:wrapcheck // the store names the write
		},
	}}
}

// Surfaces are the domain's expression surfaces: the workflow command
// templates', whose contexts are the vendors.
//
// ref: decision 0024 "Who declares a surface"
func (d *Domain) Surfaces() []expr.Surface { return []expr.Surface{surface.Workflow()} }

// Catalog is what other domains call of this one.
func (d *Domain) Catalog() vendorsapi.Catalog { return d.catalog }

// VendorsAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type VendorsAPI = vendorshttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() VendorsAPI {
	if d == nil {
		return VendorsAPI{}
	}
	return d.api
}
