package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// runnerImage is the image a module that parses its versions on a
// worker names.
const runnerImage = "registry.example/runner:1"

// parsedHarness is a test run harness whose module names a runner image,
// with config its configuration file.
func parsedHarness(t *testing.T, config string) testRunHarness {
	t.Helper()
	h := newTestRunHarness(t, config)
	if _, err := h.db.Exec(t.Context(), `UPDATE modules SET runner_image = $1 WHERE account_id = $2 AND id = $3`,
		runnerImage, h.acct, h.module); err != nil {
		t.Fatal(err)
	}
	return h
}

// parseRun is the PARSE run the harness's creator was asked for, and its
// request; it fails the test when there is none or more than one.
func (h testRunHarness) parseRun(t *testing.T) (kernel.ULID, runsapi.CreateRequest) {
	t.Helper()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	var (
		id  kernel.ULID
		req runsapi.CreateRequest
		n   int
	)
	for i, r := range h.runs.got {
		if r.Type == kernel.RunTypeParse {
			id, req, n = h.runs.ids[i], r, n+1
		}
	}
	if n != 1 {
		t.Fatalf("%d PARSE runs were created, want 1", n)
	}
	return id, req
}

// parsed tells the domain's parse hook, in a transaction as the runs
// domain does, that run ended in state with metadata.
func (h testRunHarness) parsed(t *testing.T, run kernel.ULID, state kernel.RunState, metadata json.RawMessage) {
	t.Helper()
	if err := tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
		return h.d.ParseHook().Ended(ctx, runsapi.ParseEnded{
			Account: h.acct, Module: h.module, Run: run, State: state, Metadata: metadata,
		})
	}); err != nil {
		t.Fatalf("Ended(%s, %s) = %v", run, state, err)
	}
}

// runMetadata is a PARSE run's metadata document.
const runMetadata = `{"root": {"path": "", "name": "vpc", "readme": "", "changelog": "", "empty": false, ` +
	`"inputs": [{"name": "cidr", "type": "", "description": "", "default": "", "required": true}], ` +
	`"outputs": [{"name": "id", "description": ""}], "dependencies": [], "providerDependencies": [], ` +
	`"resources": []}, "submodules": [], "examples": []}`

// TestAccAVersionOfAModuleWithARunnerImageIsParsedByARun releases a
// version of a module that names a runner image: it creates a PARSE run
// of the module at the version's commit, names it and stays PENDING with
// no metadata until the run has finished and the archive is built,
// whichever ends second; a module that names no runner image is parsed
// on the server alone.
//
// ref: capture C360
// ref: decision 0014 § "Module versions"
func TestAccAVersionOfAModuleWithARunnerImageIsParsedByARun(t *testing.T) {
	t.Run("the run finishes after the archive", func(t *testing.T) {
		h := parsedHarness(t, "")
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		run, req := h.parseRun(t)
		if req.Module == nil || req.Module.ID != h.module || req.Module.RunnerImage != runnerImage ||
			req.Commit.Hash != v.Commit.Hash || req.Mode != runsapi.None {
			t.Errorf("the PARSE request is %+v, want the module with its runner image at the version's commit", req)
		}
		got := h.state(t, v.ID)
		if got.State != version.StatePending || got.Metadata != nil || got.ParseRun == nil || *got.ParseRun != run {
			t.Errorf("the released version is %s with metadata %v, parsed by %v; want PENDING with none, parsed by %s",
				got.State, got.Metadata, got.ParseRun, run)
		}
		h.archive(t)
		if got := h.state(t, v.ID); got.State != version.StatePending || got.Metadata != nil || got.ArchiveKey == "" {
			t.Errorf("after the archive the version is %s with metadata %v, archive %q; want PENDING with none, archived",
				got.State, got.Metadata, got.ArchiveKey)
		}
		h.parsed(t, run, kernel.RunStateFinished, json.RawMessage(runMetadata))
		got = h.state(t, v.ID)
		if got.State != version.StateActive || got.Metadata == nil || len(got.Metadata.Root.Inputs) != 1 ||
			got.Metadata.Root.Inputs[0].Name != "cidr" {
			t.Errorf("after the run the version is %s with metadata %+v; want ACTIVE with the run's", got.State, got.Metadata)
		}
		h.parsed(t, run, kernel.RunStateFinished, json.RawMessage(`{"root": {}}`))
		if again := h.state(t, v.ID); again.State != version.StateActive || len(again.Metadata.Root.Inputs) != 1 {
			t.Errorf("a second ending changed the version to %s with %+v", again.State, again.Metadata)
		}
	})

	t.Run("the run finishes before the archive", func(t *testing.T) {
		h := parsedHarness(t, "")
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		run, _ := h.parseRun(t)
		h.parsed(t, run, kernel.RunStateFinished, json.RawMessage(runMetadata))
		if got := h.state(t, v.ID); got.State != version.StatePending || got.Metadata == nil {
			t.Errorf("before the archive the version is %s with metadata %v; want PENDING with the run's", got.State, got.Metadata)
		}
		h.archive(t)
		if got := h.state(t, v.ID); got.State != version.StateActive || got.Metadata == nil ||
			len(got.Metadata.Root.Inputs) != 1 {
			t.Errorf("after the archive the version is %s with metadata %+v; want ACTIVE with the run's", got.State, got.Metadata)
		}
	})

	t.Run("a module with no runner image", func(t *testing.T) {
		h := newTestRunHarness(t, "")
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(h.runs.titles()); n != 0 {
			t.Errorf("%d runs were created, want none", n)
		}
		h.archive(t)
		if got := h.state(t, v.ID); got.State != version.StateActive || got.Metadata == nil || got.ParseRun != nil {
			t.Errorf("the version is %s with metadata %v, parsed by %v; want ACTIVE with the server's, by no run",
				got.State, got.Metadata, got.ParseRun)
		}
	})
}

// TestAccAVersionWhosePARSERunFailedIsFailed checks that a version whose
// PARSE run failed or was canceled is FAILED with no metadata and keeps
// its number from a new release of it, while triggering the version again
// releases the number as a new PENDING version parsed by a new run.
//
// ref: capture C361
func TestAccAVersionWhosePARSERunFailedIsFailed(t *testing.T) {
	for _, state := range []kernel.RunState{kernel.RunStateFailed, kernel.RunStateCanceled} {
		t.Run(string(state), func(t *testing.T) {
			h := parsedHarness(t, "")
			v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.1.0"})
			if err != nil {
				t.Fatal(err)
			}
			run, _ := h.parseRun(t)
			h.archive(t)
			h.parsed(t, run, state, nil)
			if got := h.state(t, v.ID); got.State != version.StateFailed || got.Metadata != nil {
				t.Fatalf("the version is %s with metadata %v; want FAILED with none", got.State, got.Metadata)
			}
			_, err = h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.1.0"})
			var refused *kernel.Invalid
			if !errors.As(err, &refused) || !strings.Contains(refused.Detail, `version "0.1.0" already exists`) {
				t.Errorf("a new release of the number = %v, want it refused as already existing", err)
			}
			again, err := h.d.Modules().TriggerVersion(t.Context(), by(h.acct, ""), h.module, v.ID)
			if err != nil {
				t.Fatalf("TriggerVersion = %v", err)
			}
			if again.ID == v.ID || again.Number != "0.1.0" || again.State != string(version.StatePending) {
				t.Errorf("the triggered version is %+v, want a new PENDING 0.1.0", again)
			}
			if got := h.state(t, again.ID); got.ParseRun == nil || *got.ParseRun == run {
				t.Errorf("the triggered version is parsed by %v, want a new run", got.ParseRun)
			}
		})
	}
}

// TestAccAParsedVersionsTestRunsDoNotWaitForItsPARSERun checks that the
// test runs of a version parsed by a PARSE run start once its archive is
// built, whether or not the run has finished, and that the version is
// ACTIVE once both its test cases passed and its PARSE run finished, in
// either order.
//
// ref: capture C362
func TestAccAParsedVersionsTestRunsDoNotWaitForItsPARSERun(t *testing.T) {
	t.Run("the tests pass first", func(t *testing.T) {
		h := parsedHarness(t, twoCases)
		v := h.released(t)
		run, _ := h.parseRun(t)
		plain, broken := h.runs.byTitle(t, "plain"), h.runs.byTitle(t, "broken")
		h.end(t, plain, kernel.RunStateFinished, "", true)
		h.end(t, broken, kernel.RunStateFailed, kernel.RunStatePlanning, true)
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("with its cases passed and its PARSE run going the version is %s, want PENDING", got)
		}
		h.parsed(t, run, kernel.RunStateFinished, json.RawMessage(runMetadata))
		if got := h.state(t, v.ID).State; got != version.StateActive {
			t.Errorf("after its PARSE run the version is %s, want ACTIVE", got)
		}
	})

	t.Run("the PARSE run finishes first", func(t *testing.T) {
		h := parsedHarness(t, twoCases)
		v := h.released(t)
		run, _ := h.parseRun(t)
		h.parsed(t, run, kernel.RunStateFinished, json.RawMessage(runMetadata))
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("with its cases going the version is %s, want PENDING", got)
		}
		h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFinished, "", true)
		h.end(t, h.runs.byTitle(t, "broken"), kernel.RunStateFailed, kernel.RunStatePlanning, true)
		if got := h.state(t, v.ID).State; got != version.StateActive {
			t.Errorf("after its cases the version is %s, want ACTIVE", got)
		}
	})
}
