package assembly

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// TestAccModuleRunSource checks a module run's source: the URL its worker
// fetches the commit from, the module's project root as the checkout's
// root, and a token minted for the run, kept under the module and no
// stack until the run's release revokes it; raw Git with no credential;
// a module whose integration was deleted refused; a token row naming
// both a stack and a module, or neither, refused; and an account's purge
// removing a module's run tokens.
//
// ref: decision 0012 § "Source access for runs"
func TestAccModuleRunSource(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	h := newGitLabHost(t)
	w.cas = append(w.cas, h.srv.CA)
	commit := h.repo.Commit("main", "first", map[string]string{"modules/net/main.tf": "# net\n"})
	gitlab, raw, detached := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	w.modules = moduleBook{sources: map[kernel.ULID]registryapi.ModuleSource{
		gitlab: {
			Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
			Branch: "main", ProjectRoot: "modules/net", Space: w.acct.ULID,
		},
		raw: {
			Provider: integration.Git, Repository: "infra", Branch: "main",
			URL: "https://git.example/infra.git", Space: w.acct.ULID,
		},
		detached: {
			Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
			Branch: "main", Space: w.acct.ULID, Detached: true,
		},
	}}
	w.defaultIntegration(h)
	w.start("")
	sources := w.domain.ModuleRunSources()

	run := kernel.NewULID()
	got, err := sources.Source(ctx, w.acct, gitlab, run, commit)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != h.srv.URL+"/acme/terraform-aws-vpc.git" || got.Root != "modules/net" ||
		got.Credential == nil || !got.Credential.Narrowed || got.Credential.Username != "oauth2" {
		t.Errorf("the GitLab module's run source = %+v", got)
	}
	minted := h.fake.Minted()
	if len(minted) != 1 || minted[0].Name != "infraweave-run-"+run.String() || minted[0].Revoked {
		t.Errorf("GitLab minted %+v, want the run's token", minted)
	}
	var noStack, byModule bool
	if err := w.db.QueryRow(ctx, `SELECT stack_id IS NULL, module_id = $2 FROM vcs_run_tokens
		WHERE run_id = $1`, run, gitlab).Scan(&noStack, &byModule); err != nil || !noStack || !byModule {
		t.Errorf("the kept token names no stack %v and the module %v, %v", noStack, byModule, err)
	}
	w.release(run)
	if n := w.revoke(); n != 1 {
		t.Errorf("%d revoke jobs, want 1", n)
	}
	if m := h.fake.Minted(); !m[0].Revoked {
		t.Errorf("the module run's token is not revoked: %+v", m)
	}

	if got, err := sources.Source(ctx, w.acct, raw, kernel.NewULID(), commit); err != nil ||
		got.URL != "https://git.example/infra.git" || got.Credential != nil || got.Root != "" {
		t.Errorf("the raw Git module's run source = %+v, %v", got, err)
	}
	if _, err := sources.Source(ctx, w.acct, detached, kernel.NewULID(), commit); err == nil {
		t.Error("a detached module's run source succeeded")
	} else if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("a detached module's run source = %v, want a *kernel.Invalid", err)
	}

	for name, owners := range map[string][2]any{
		"both": {kernel.NewULID(), kernel.NewULID()}, "neither": {nil, nil},
	} {
		_, err := w.db.Exec(ctx, `INSERT INTO vcs_run_tokens (account_id, run_id, token_id,
			stack_id, module_id, integration_id, provider, namespace, repository, expires_at)
			VALUES ($1, $2, 't', $3, $4, $2, 'GITLAB', 'acme', 'infra', now())`,
			w.acct, kernel.NewULID(), owners[0], owners[1])
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "23514" {
			t.Errorf("a run token naming %s a stack and a module = %v, want a check violation", name, err)
		}
	}

	if _, err := sources.Source(ctx, w.acct, gitlab, kernel.NewULID(), commit); err != nil {
		t.Fatal(err)
	}
	if err := w.domain.Purge(ctx, w.acct); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := w.db.QueryRow(ctx, `SELECT count(*) FROM vcs_run_tokens WHERE account_id = $1`,
		w.acct).Scan(&left); err != nil || left != 0 {
		t.Errorf("the purge left %d run tokens, %v", left, err)
	}
}
