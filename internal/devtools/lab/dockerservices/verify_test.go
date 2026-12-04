package dockerservices_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// deployed brings the services up and writes their manifest, as up does.
func deployed(t *testing.T, h *host, p *dockerservices.Platform) platform.Run {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports no owner-only mode, so no manifest is read there")
	}
	r := up(t, h, p)
	d, err := p.Attach(t.Context(), journal.Deployment{Owner: r.Owner})
	if err != nil {
		t.Fatal(err)
	}
	if err := deployment.WriteDeployment(filepath.Join(r.Directory, scenario.ManifestFile), &d); err != nil {
		t.Fatal(err)
	}
	return r
}

// controls are the names of v's controls, each marked by its outcome.
func controls(v dockerservices.Verification) string {
	out := make([]string, 0, len(v.Controls))
	for _, c := range v.Controls {
		mark := "ok"
		if !c.Passed {
			mark = "failed"
		}
		out = append(out, c.Name+" "+mark)
	}
	return strings.Join(out, ", ")
}

func TestUnitVerifyChecksEveryControlWithoutProvisioning(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := deployed(t, h, p)
	before := len(h.verbs())
	v, err := p.Verify(t.Context(), platform.Run{Directory: r.Directory})
	if err != nil || !v.Passed || v.Owner != r.Owner ||
		controls(v) != "manifest ok, readiness ok, stateOwnership ok, ownedResources ok" {
		t.Fatalf("Verify = %+v, %v", v, err)
	}
	for _, verb := range h.verbs()[before:] {
		if verb == "terraform apply" || verb == "terraform destroy" || verb == "terraform plan" || verb == "terraform init" {
			t.Errorf("verify ran %s", verb)
		}
	}
	var record dockerservices.Verification
	readJSON(t, filepath.Join(r.Directory, dockerservices.VerifyFile), &record)
	if !record.Passed || len(record.Controls) != 4 {
		t.Errorf("verify.json = %+v", record)
	}
	if _, err := os.Stat(filepath.Join(r.Directory, journal.CleanupFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("verify wrote a cleanup record: %v", err)
	}
}

func TestUnitVerifyFailsNamingTheFirstFailedControl(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *host, *dockerservices.Platform, platform.Run)
		want   string
	}{
		{"no manifest", func(t *testing.T, _ *host, _ *dockerservices.Platform, r platform.Run) {
			if err := os.Remove(filepath.Join(r.Directory, scenario.ManifestFile)); err != nil {
				t.Fatal(err)
			}
		}, "manifest failed"},
		{"another owner's manifest", func(t *testing.T, h *host, p *dockerservices.Platform, r platform.Run) {
			other := deployed(t, h, p)
			if err := os.Rename(filepath.Join(other.Directory, scenario.ManifestFile), filepath.Join(r.Directory, scenario.ManifestFile)); err != nil {
				t.Fatal(err)
			}
		}, "manifest failed"},
		{"a service that stopped answering", func(_ *testing.T, h *host, p *dockerservices.Platform, _ platform.Run) {
			h.services.mu.Lock()
			h.services.answers = []string{"503"}
			h.services.attempts = nil
			h.services.mu.Unlock()
			p.ReadyBound = 20 * time.Millisecond
		}, "manifest ok, readiness failed"},
		{"another owner's state", func(_ *testing.T, h *host, _ *dockerservices.Platform, _ platform.Run) {
			h.owner = journal.NewOwner()
		}, "readiness ok, stateOwnership failed"},
		{"a destroyed state", func(t *testing.T, _ *host, p *dockerservices.Platform, r platform.Run) {
			if _, err := p.Down(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}, "stateOwnership failed"},
		{"a container gone", func(_ *testing.T, h *host, _ *dockerservices.Platform, _ platform.Run) { h.lose = true }, "ownedResources failed"},
		{"Docker gone", func(_ *testing.T, h *host, p *dockerservices.Platform, _ platform.Run) {
			h.dockerDown = true
			p.ReadyBound = 20 * time.Millisecond
		}, "readiness failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t)
			p := h.platform(root(t))
			r := deployed(t, h, p)
			tc.change(t, h, p, r)
			v, err := p.Verify(t.Context(), platform.Run{Directory: r.Directory})
			if !errors.Is(err, dockerservices.ErrControl) || v.Passed || !strings.Contains(controls(v), tc.want) ||
				!strings.HasSuffix(controls(v), "failed") {
				t.Errorf("Verify = %s, %v; want %q", controls(v), err, tc.want)
			}
			var record dockerservices.Verification
			readJSON(t, filepath.Join(r.Directory, dockerservices.VerifyFile), &record)
			if record.Passed || controls(record) != controls(v) || record.Controls[len(record.Controls)-1].Error == "" {
				t.Errorf("verify.json = %+v", record)
			}
		})
	}
}

func TestUnitVerifyReadsOnlyALocalPlatformsJournal(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	if _, err := p.Verify(t.Context(), platform.Run{Directory: t.TempDir()}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Verify without a journal = %v", err)
	}
	managed := t.TempDir()
	if err := journal.Write(managed, &journal.Deployment{Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: journal.NewOwner()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Verify(t.Context(), platform.Run{Directory: managed}); !errors.Is(err, dockerservices.ErrForeign) {
		t.Errorf("Verify of a managed cloud journal = %v", err)
	}
	if len(h.verbs()) != 0 {
		t.Errorf("commands ran: %v", h.verbs())
	}
}

func TestUnitVerifyFailsWhenItsRecordCannotBeWritten(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := deployed(t, h, p)
	if err := os.Mkdir(filepath.Join(r.Directory, dockerservices.VerifyFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Verify(t.Context(), platform.Run{Directory: r.Directory}); err == nil || errors.Is(err, dockerservices.ErrControl) {
		t.Errorf("Verify = %v", err)
	}
}
