package handover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// moduleHandover builds the specification of r, a module's run, from the
// module as r's creation carried it, since the runs domain cannot read
// the registry: its stack slot names the module, its environment is the
// configuration elements the creation gave it, with no repository file
// read and no template rendered, and the runtime configuration the
// creation gave it names a test case's project root, relative to the
// module's tree, which is all its source archive holds, the tool its run
// mounts and the hooks it runs. A module holds no state, so its run has
// no state backend, and the in-run and federation tokens name the
// module. A test run, the only run of a module that uses cloud
// credentials, receives those of the module's integrations as a stack's
// run receives its stack's.
//
// ref: decision 0006 § "In-run API token"
// ref: decision 0006 § "OIDC federation token"
// ref: report 15 § 2.2
func (s *Service) moduleHandover(ctx context.Context, r lifecycle.Run) (workersapi.Handover, error) {
	if s.modules == nil {
		return workersapi.Handover{}, fmt.Errorf("%w: no module run sources are bound", kernel.ErrUnavailable)
	}
	m := r.Module
	slugs, err := s.spaces.Slugs(ctx, r.Account)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the access domain names the read
	}
	in, err := runtimeconfig.Read(r.RuntimeConfig)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the record names the stored configuration
	}
	image := in.RunnerImage
	if image == nil && m.RunnerImage != "" {
		image = &m.RunnerImage
	}
	st := moduleSettings(m)
	if err := in.ApplySettings(&st); err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the configuration names the refused setting
	}
	tool, tg, err := s.runtimeTools(ctx, st, in)
	if err != nil {
		return workersapi.Handover{}, err
	}
	if r.Type == kernel.RunTypeParse {
		// A PARSE run reads the module's source and runs no tool, so the
		// launcher mounts no release for it.
		if tool != nil {
			tool.Download = false
		}
		if tg != nil {
			tg.Download = false
		}
	}
	spec := workersapi.Spec{
		Run: workersapi.SpecRun{
			Account: r.Account, ID: r.ID, Type: r.Type, State: r.State, StateVersion: r.Version,
			TriggeredBy: r.TriggeredBy, Priority: r.Priority, CreatedAt: r.CreatedAt,
		},
		Stack: workersapi.SpecStack{
			ID: m.ID, Slug: m.Slug, Name: m.Name, Space: slugs[m.Space], Labels: nonNil(m.Labels),
			Repository: m.Repository, Branch: m.Branch, ProjectRoot: in.ProjectRoot,
			Vendor: st.Vendor, VendorConfig: st.VendorConfig,
		},
		Commit: workersapi.SpecCommit{
			Branch: r.Commit.Branch, Hash: r.Commit.Hash, Tag: r.Commit.Tag, URL: r.Commit.URL,
			Message: r.Commit.Message, AuthorName: r.Commit.AuthorName,
			AuthorLogin: r.Commit.AuthorLogin, Timestamp: r.Commit.Timestamp,
		},
		RunnerImage:      image,
		Source:           workersapi.SpecSource{SparsePaths: slices.Clone(m.SparsePaths)},
		PlanSanitization: workersapi.SanitizationDefault,
		Task:             r.Task,
		Tool:             tool,
		Terragrunt:       tg,
		Hooks:            in.Hooks,
	}
	if len(r.RuntimeConfig) > 0 {
		// A configuration that Read decoded always encodes.
		spec.RuntimeConfig, _ = json.Marshal(in.Public())
	}
	spec.TraceParent, spec.TraceState = trace(r)
	sec := secrets{Environment: map[string]string{}, Files: map[string][]byte{}}
	elements, err := s.store.ConfigElements(ctx, r)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the store names the read
	}
	moduleEnvironment(elements, &spec, &sec)
	if r.Type == kernel.RunTypeTesting {
		if err := s.cloud(ctx, r, false, &spec, &sec); err != nil {
			return workersapi.Handover{}, err
		}
	}
	if err := s.moduleSource(ctx, r, &spec); err != nil {
		return workersapi.Handover{}, err
	}
	tok, err := s.tokens.InRunToken(ctx, accessapi.InRunRequest{Account: r.Account, Run: r.ID, Slug: m.Slug})
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the access domain names the mint
	}
	if err := s.moduleFederation(ctx, r, &sec); err != nil {
		return workersapi.Handover{}, err
	}
	key, err := s.store.ArtifactKey(ctx, r)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the store names the key
	}
	sec.APIToken, sec.APITokenExpiresAt = tok.Raw, tok.Expires.Unix()
	sec.ArtifactKey = key.Reveal()
	// A document of strings, byte slices, an integer and a struct of
	// strings always encodes.
	doc, _ := json.Marshal(sec) //nolint:gosec // the secrets, held only sealed to the pool
	return workersapi.Handover{
		Account: r.Account, Pool: *r.ExecutionPool(), Public: r.WorkerPool == nil, Spec: spec,
		Secrets: crypt.NewValue(doc),
	}, nil
}

// moduleSettings are the vendor settings m's runs take before their
// runtime configuration applies: a module is of the Terraform vendor, and
// its workflow tool picks Terraform or OpenTofu as a Terraform stack's
// vendorConfig.workflowTool does.
func moduleSettings(m *runsapi.Module) stacksapi.Settings {
	st := stacksapi.Settings{Vendor: string(vendorsapi.Terraform)}
	if m.WorkflowTool != "" {
		// A document of one string always encodes.
		st.VendorConfig, _ = json.Marshal(map[string]string{"workflowTool": m.WorkflowTool})
	}
	return st
}

// moduleEnvironment puts elements in spec and sec as they are: a mounted
// file stays a mounted file and a write-only element stays write-only,
// its value in sec alone.
func moduleEnvironment(elements []runsapi.ConfigElement, spec *workersapi.Spec, sec *secrets) {
	for _, e := range elements {
		if e.FileMount {
			f := workersapi.File{Path: e.Name, Mode: e.FileMode, Checksum: e.Checksum, WriteOnly: e.WriteOnly}
			if e.WriteOnly {
				sec.Files[e.Name] = e.Value
			} else {
				f.Content = e.Value
			}
			spec.Files = append(spec.Files, f)
			continue
		}
		if e.WriteOnly {
			sec.Environment[e.Name] = string(e.Value)
			spec.Environment = append(spec.Environment, workersapi.Variable{Name: e.Name, WriteOnly: true})
			continue
		}
		v := string(e.Value)
		spec.Environment = append(spec.Environment, workersapi.Variable{Name: e.Name, Value: &v})
	}
	slices.SortFunc(spec.Environment, func(a, b workersapi.Variable) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(spec.Files, func(a, b workersapi.File) int { return strings.Compare(a.Path, b.Path) })
}

// moduleFederation puts in sec the OIDC federation token of r, a module's
// run, minted for the module when r's account has
// featuresapi.OIDCFederation; a run of an account without it receives
// none and goes on, as does a PARSE run, which runs no command and for
// which the access domain mints none. A module's run carries no extra
// audience.
//
// ref: decision 0006 § "OIDC federation token"
func (s *Service) moduleFederation(ctx context.Context, r lifecycle.Run, sec *secrets) error {
	if r.Type == kernel.RunTypeParse {
		return nil
	}
	err := s.federated(ctx, r)
	if _, refused := errors.AsType[*featuresapi.Refusal](err); refused {
		return nil
	}
	if err != nil {
		return err
	}
	tok, err := s.tokens.FederationToken(ctx, moduleFederationRequest(r))
	if err != nil {
		return err //nolint:wrapcheck // the access domain names the mint
	}
	sec.OIDCToken, sec.OIDCTokenExpiresAt = tok.Raw, tok.Expires.Unix()
	return nil
}

// moduleFederationRequest is the federation token request of r, a
// module's run, in its current state.
func moduleFederationRequest(r lifecycle.Run) accessapi.FederationRequest {
	return accessapi.FederationRequest{
		Account: r.Account, Run: r.ID, RunType: r.Type,
		CallerType: accessapi.FederationModule, Caller: r.Module.Slug, Space: r.Module.Space,
		Phase: r.State, Labels: slices.Clone(r.Module.Labels),
	}
}

// moduleSource names module run r's source in spec: a local preview's
// uploaded archive, as a stack's preview names it, with
// TF_VAR_infraweave_local_preview true, or the archive of the module's
// commit the vcs domain builds.
//
// ref: report 15 § 5.2
func (s *Service) moduleSource(ctx context.Context, r lifecycle.Run, spec *workersapi.Spec) error {
	if r.LocalPreview() {
		if err := s.source(ctx, r, spec); err != nil {
			return err
		}
		on := strconv.FormatBool(true)
		spec.Environment = append(spec.Environment, workersapi.Variable{Name: "TF_VAR_infraweave_local_preview", Value: &on})
		slices.SortFunc(spec.Environment, func(a, b workersapi.Variable) int { return strings.Compare(a.Name, b.Name) })
		return nil
	}
	src, err := s.modules.Source(ctx, r.Account, r.Module.ID, r.ID, s.sourceRequest(r, spec))
	if err != nil {
		return sourceError(err)
	}
	return s.signSource(ctx, src, spec)
}
