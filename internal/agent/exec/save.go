package exec

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workspace"
	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/iac/sanitize"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/seal"
)

// Uploads declares, puts and records a run's artifacts; *client.Client is
// one.
type Uploads interface {
	UploadURLs(ctx context.Context, token, run string, in wire.UploadURLsRequest) ([]wire.SignedUpload, error)
	PutFile(ctx context.Context, u wire.SignedUpload, path string) error
	Artifacts(ctx context.Context, token, run string, in wire.ArtifactsRequest) error
}

// The names planning's and applying's results are saved under, which the
// server reads the plan's JSON, its changes, its custom policy inputs and
// the stack's outputs by.
//
// ref: decision 0008 § "Logs and artifacts"
const (
	PlanArtifact    = "plan.json"
	ChangesArtifact = "changes.json"
	OutputsArtifact = "outputs.json"
	// CustomInputsArtifact holds planning's custom plan policy inputs by key.
	CustomInputsArtifact = "custom-inputs.json"
	// ModuleMetadataArtifact is the document a PARSE run records of its
	// module's source.
	ModuleMetadataArtifact = "module-metadata.json"
	WorkspaceName          = "workspace"
)

// errUpload marks uploads the worker API answered other than as declared.
var errUpload = errors.New("the worker API answered other uploads than declared")

// upload is one sealed file to declare, put and record.
type upload struct {
	kind wire.UploadKind
	name string
	path string
	size int64
	sum  string
}

// save keeps planning's results at version before its succeeded report:
// the plan's JSON, its changes and any custom plan policy inputs, sealed with the run's artifact key so
// the server opens them, and, for a tracked run whose plan changes
// something, which may wait for the plan's confirmation and apply in
// another container, the workspace sealed to the pool's key, which the
// server cannot open. A Terragrunt run saves its units plan and workspace,
// without a changes document. It answers the note of what
// failed, empty when nothing did.
//
// ref: decision 0008 § "Logs and artifacts"
// ref: decision 0008 § "The run specification and its secrets"
func (r *run) save(ctx context.Context, version int64, p plan.Plan, custom map[string]json.RawMessage) string {
	key, note := r.objectKeys(kernel.RunStatePlanning, version)
	if note != "" {
		return note
	}
	type artifact struct {
		name  string
		write func(io.Writer) error
	}
	artifacts := []artifact{
		{PlanArtifact, r.writePlan},
		{ChangesArtifact, func(w io.Writer) error { return plan.Write(w, p.Changes) }},
	}
	if r.terragrunt() {
		artifacts = artifacts[:1]
	}
	if len(custom) > 0 {
		artifacts = append(artifacts, artifact{CustomInputsArtifact, func(w io.Writer) error { return json.NewEncoder(w).Encode(custom) }})
	}
	ups := make([]upload, 0, 4)
	for _, a := range artifacts {
		u, err := r.sealArtifact(key(a.name), a.name, a.write)
		if err != nil {
			return fmt.Sprintf("The plan's %s could not be sealed: %v.", a.name, err)
		}
		ups = append(ups, u)
	}
	// A destroy run may wait for confirmation whatever its plan changes,
	// when a plan policy warns, and destroys from this workspace once
	// confirmed.
	if r.h.Spec.Run.Type == wire.TRACKED && changes(p.Delta) || r.h.Spec.Run.Type == wire.DESTROY {
		u, err := r.sealWorkspace(version)
		if err != nil {
			return fmt.Sprintf("The workspace could not be saved for the plan's confirmation: %v.",
				err)
		}
		ups = append(ups, u)
	}
	if len(ups) == 0 {
		return ""
	}
	if err := r.send(ctx, version, ups); err != nil {
		return fmt.Sprintf("The plan's results could not be uploaded: %v.", err)
	}
	return ""
}

// saveOutputs keeps applying's outputs at version before its succeeded
// report: the outputs' JSON, sealed with the run's artifact key, which the
// server opens and keeps as the stack's outputs. A sensitive output keeps
// its value only when both the launcher and the run's stack allow it, and
// otherwise has none, so no object holds it. It answers the note of what
// failed, empty when nothing did.
//
// ref: decision 0008 § "Logs and artifacts"
func (r *run) saveOutputs(ctx context.Context, version int64) string {
	key, note := r.objectKeys(kernel.RunStateApplying, version)
	if note != "" {
		return note
	}
	keep := r.h.SensitiveOutputUpload && r.h.Spec.Stack.EnableSensitiveOutputUpload
	u, err := r.sealArtifact(key(OutputsArtifact), OutputsArtifact, func(w io.Writer) error {
		if keep {
			return copyFile(w, r.options.OutputsJSON)
		}
		f, err := os.Open(r.options.OutputsJSON)
		if err != nil {
			return err //nolint:wrapcheck // names the path
		}
		defer f.Close()
		return plan.WithoutSensitiveValues(w, f) //nolint:wrapcheck // plan names the document
	})
	if err != nil {
		return fmt.Sprintf("The outputs could not be sealed: %v.", err)
	}
	if err := r.send(ctx, version, []upload{u}); err != nil {
		return fmt.Sprintf("The outputs could not be uploaded: %v.", err)
	}
	return ""
}

// objectKeys answers the key of the run's object of each name in state
// at state version version, or the note of why the run's specification
// names none.
func (r *run) objectKeys(state kernel.RunState, version int64) (func(string) string, string) {
	acct, err := kernel.ParseAccountID(r.h.Spec.Run.Account)
	if err != nil {
		return nil, fmt.Sprintf("The run's specification names no account: %v.", err)
	}
	id, err := kernel.ParseULID(r.h.Run)
	if err != nil {
		return nil, fmt.Sprintf("The run's ID is not a ULID: %v.", err)
	}
	return func(name string) string {
		return kernel.RunObjectKey(acct, id, state, version, name)
	}, ""
}

// changes reports whether a plan with delta d changes anything, as the
// server's plan decision counts it: a tracked run with changes waits for
// confirmation or applies, and any other finishes.
func changes(d plan.Delta) bool {
	return d.Add > 0 || d.Change > 0 || d.Delete > 0 || d.Import > 0 || d.Move > 0 ||
		d.Forget > 0 || d.Outputs
}

// copyFile copies the file at path to w.
func copyFile(w io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err //nolint:wrapcheck // names the path
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err //nolint:wrapcheck // the caller names the artifact
}

// sealArtifact writes name's content, sealed in the object stream under
// the content key of its object key, to a file of the run's temporary
// directory, and answers its upload.
func (r *run) sealArtifact(object, name string, write func(io.Writer) error) (upload, error) {
	content, err := seal.ArtifactKey(r.h.Secrets.ArtifactKey, object)
	if err != nil {
		return upload{}, err //nolint:wrapcheck // seal names the key
	}
	return r.sealed(wire.UploadKindArtifact, name, func(w io.Writer) error {
		sw, err := seal.NewWriter(w, content)
		if err != nil {
			return err //nolint:wrapcheck // seal names the key
		}
		if err := write(sw); err != nil {
			return err
		}
		return sw.Close() //nolint:wrapcheck // seal names the write
	})
}

// sealWorkspace saves the whole workspace, checkout and mounted files
// alike, sealed to the pool's key for the run
// at version, leaving out what workspace.Write does and naming each such
// entry in the run's log, and answers its upload. No file of it may hold
// the run token or an OIDC federation
// token the run's phases held, whose own file workspace.Write leaves out.
func (r *run) sealWorkspace(version int64) (upload, error) {
	pool, err := ecdh.P256().NewPublicKey(r.h.PoolKey)
	if err != nil {
		return upload{}, fmt.Errorf("the pool's key: %w", err)
	}
	banned := append([][]byte{[]byte(r.h.RunToken)}, r.oidcTokens()...)
	var left []string
	u, err := r.sealed(wire.UploadKindWorkspace, WorkspaceName, func(w io.Writer) error {
		var err error
		left, err = workspace.Write(w, r.d.Workspace, workspace.Options{
			Pool: pool, Run: r.h.Run, StateVersion: version, Forbidden: banned,
		})
		return err //nolint:wrapcheck // workspace names the entry
	})
	for _, p := range left {
		_, _ = fmt.Fprintf(r.log, "infraweave: the workspace's %s is not saved: it is a link "+
			"that leaves the workspace, a device, a pipe or a socket\n", p)
	}
	if err == nil {
		_, _ = fmt.Fprintf(r.log, "infraweave: saved the workspace for the plan's "+
			"confirmation, %d bytes sealed to the pool's key\n", u.size)
	}
	return u, err
}

// sealed writes what write writes to a new file of the run's temporary
// directory, counting and hashing it, and answers its upload of kind as
// name.
func (r *run) sealed(kind wire.UploadKind, name string, write func(io.Writer) error) (upload, error) {
	path := filepath.Join(r.temp, name+".sealed")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return upload{}, err //nolint:wrapcheck // names the path
	}
	sum := sha256.New()
	c := &counter{w: io.MultiWriter(f, sum)}
	err = write(c)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return upload{}, err
	}
	return upload{kind: kind, name: name, path: path, size: c.n, sum: digest(sum)}, nil
}

// digest is h's sum in hex.
func digest(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// counter counts what it writes to w.
type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err //nolint:wrapcheck // the caller's writer
}

// send declares, puts and records ups at version, taking each step again
// while the worker API or the store cannot take it for now, for up to
// reportRetry, as a report is: a declaration again, which signs the same
// objects, every PUT again after a new declaration, and a record alone,
// which skips what was recorded.
func (r *run) send(ctx context.Context, version int64, ups []upload) error {
	decl := wire.UploadURLsRequest{StateVersion: version, Uploads: make([]wire.Upload, len(ups))}
	rec := wire.ArtifactsRequest{
		StateVersion: version, Artifacts: make([]wire.ArtifactRecord, len(ups)),
	}
	for i, u := range ups {
		decl.Uploads[i] = wire.Upload{Kind: u.kind, Name: u.name, Size: u.size, Sha256: u.sum}
		rec.Artifacts[i] = wire.ArtifactRecord{Kind: wire.ArtifactRecordKind(u.kind), Name: u.name}
		if u.kind == wire.UploadKindArtifact && u.name == PlanArtifact && r.h.Spec.PlanSanitization != nil {
			decl.Uploads[i].PlanSanitization = r.h.Spec.PlanSanitization
			rec.Artifacts[i].PlanSanitization = r.h.Spec.PlanSanitization
		}
	}
	deadline := time.Now().Add(reportRetry)
	wait := reportWait
	uploaded := false
	for {
		err := r.transfer(ctx, decl, rec, ups, &uploaded)
		switch {
		case err == nil:
			return nil
		case !transient(ctx, err), time.Now().Add(wait).After(deadline):
			return err
		}
		r.d.Log.WarnContext(ctx, "artifacts not taken", "run", r.h.Run, "stateVersion", version,
			"error", err, "retry", wait)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("upload the artifacts: %w", ctx.Err())
		case <-t.C:
		}
		wait = min(wait*2, reportWaitMax)
	}
}

// transfer takes ups through the worker API once: their declaration and
// PUTs, unless uploaded says they were taken, and their record.
func (r *run) transfer(ctx context.Context, decl wire.UploadURLsRequest, rec wire.ArtifactsRequest, ups []upload, uploaded *bool) error {
	if !*uploaded {
		signed, err := r.d.Uploads.UploadURLs(ctx, r.h.RunToken, r.h.Run, decl)
		if err != nil {
			return err //nolint:wrapcheck // client names the call
		}
		if len(signed) != len(ups) {
			return errUpload
		}
		for i, s := range signed {
			if s.Kind != ups[i].kind || s.Name != ups[i].name {
				return errUpload
			}
			if err := r.d.Uploads.PutFile(ctx, s, ups[i].path); err != nil {
				return err //nolint:wrapcheck // client names the upload
			}
		}
		*uploaded = true
	}
	err := r.d.Uploads.Artifacts(ctx, r.h.RunToken, r.h.Run, rec)
	return err //nolint:wrapcheck // client names the call
}

// writePlan transforms a copy for the server-readable artifact. The tool's
// source JSON and binary workspace remain available to resume apply.
func (r *run) writePlan(w io.Writer) error {
	file, err := os.Open(r.options.PlanJSON)
	if err != nil {
		return fmt.Errorf("open plan JSON: %w", err)
	}
	defer file.Close()
	mode := sanitize.Default
	if r.h.Spec.PlanSanitization != nil {
		mode = sanitize.Mode(*r.h.Spec.PlanSanitization)
	}
	if err := sanitize.Plan(w, file, mode); err != nil {
		return fmt.Errorf("sanitize plan JSON: %w", err)
	}
	return nil
}
