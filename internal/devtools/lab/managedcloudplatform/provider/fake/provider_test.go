package fake_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
)

func TestUnitLagReturnsARemovedResourceUntilItSettles(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	p.Lag(fake.KindCluster, 2)
	cluster := fake.Record{Kind: fake.KindCluster, ID: "accounts/a/clusters/c", Scope: "region", Labels: labels(owner)}
	platform := fake.Record{Kind: fake.KindPlatform, ID: "platform/" + owner, Scope: "region", Labels: labels(owner)}
	for _, r := range []fake.Record{cluster, platform} {
		if err := cloud.Put(r); err != nil {
			t.Fatal(err)
		}
		if err := cloud.Remove(r.Kind, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func() []string {
		t.Helper()
		got, err := p.Owned(t.Context(), ids, owner)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(got))
		for _, r := range got {
			out = append(out, r.Kind)
		}
		return out
	}
	for i, want := range [][]string{{fake.KindCluster}, {fake.KindCluster}, nil, nil} {
		if got := kinds(); !slices.Equal(got, want) {
			t.Errorf("Owned call %d returns %v, want %v", i+1, got, want)
		}
	}
	if ok, err := p.Present(t.Context(), ids, cluster.Resource()); err != nil || ok {
		t.Errorf("Present of the removed cluster = %t, %v; want false", ok, err)
	}
	if err := cloud.Put(cluster); err != nil {
		t.Fatal(err)
	}
	if err := cloud.Remove(cluster.Kind, cluster.ID); err != nil {
		t.Fatal(err)
	}
	if got := kinds(); !slices.Equal(got, []string{fake.KindCluster}) {
		t.Errorf("Owned after a second removal returns %v, want the cluster again", got)
	}
}

func TestUnitHiddenKindsAreReadBackOnlyByPresent(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	if got := p.UnlabelledKinds(); len(got) != 0 {
		t.Errorf("UnlabelledKinds before Hide = %v", got)
	}
	p.Hide(fake.KindNamespace)
	p.Hide(fake.KindCluster)
	if got := p.UnlabelledKinds(); !slices.Equal(got, []string{fake.KindCluster, fake.KindNamespace}) {
		t.Errorf("UnlabelledKinds = %v, want the hidden kinds", got)
	}
	ns := fake.Record{Kind: fake.KindNamespace, ID: "accounts/a/clusters/c/namespace/iw-workers", Labels: labels(owner)}
	if err := cloud.Put(ns); err != nil {
		t.Fatal(err)
	}
	if got, err := p.Owned(t.Context(), ids, owner); err != nil || len(got) != 0 {
		t.Errorf("Owned = %v, %v; want the hidden kind left out", got, err)
	}
	if got, err := p.LabResources(t.Context(), ids); err != nil || len(got) != 0 {
		t.Errorf("LabResources = %v, %v; want the hidden kind left out", got, err)
	}
	if ok, err := p.Present(t.Context(), ids, ns.Resource()); err != nil || !ok {
		t.Errorf("Present = %t, %v; want true", ok, err)
	}
	r := ns.Resource()
	if r.Owner != owner || r.ExpiresAt == "" || r.WorkflowRun != "4242" {
		t.Errorf("Resource = %+v, want its labels read", r)
	}
}

func TestUnitFakeFaultsAndCounts(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("north", cloud)
	if p.ID() != "north" || p.TerraformName() != "north" || len(p.Tools()) != 0 {
		t.Errorf("names = %s, %s, %v", p.ID(), p.TerraformName(), p.Tools())
	}
	p.VCPUs(16, 6)
	if n, err := p.RunningVCPUs(t.Context(), ids, owner); err != nil || n != 6 {
		t.Errorf("RunningVCPUs = %d, %v", n, err)
	}
	for _, method := range []string{"AvailableVCPUs", "RunningVCPUs", "DeclaredVCPUs", "VerifyIdentity", "LabResources", "Delete", "Refresh"} {
		p.Unavailable(method)
	}
	p.SignIn(ids)
	_, errA := p.AvailableVCPUs(t.Context(), ids)
	_, errR := p.RunningVCPUs(t.Context(), ids, owner)
	_, _, errD := p.DeclaredVCPUs(t.Context(), ids, nil)
	errV := p.VerifyIdentity(t.Context(), ids)
	_, errL := p.LabResources(t.Context(), ids)
	errX := p.Delete(t.Context(), ids, provider.Resource{Kind: fake.KindPlatform, ID: "p"})
	errF := p.Refresh(t.Context())
	for i, err := range []error{errA, errR, errD, errV, errL, errX, errF} {
		if !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("fault %d = %v, want ErrUnavailable", i, err)
		}
	}
	if err := p.VerifyIdentity(t.Context(), ids); err != nil {
		t.Errorf("VerifyIdentity once the fault is spent = %v", err)
	}
	if err := p.VerifyIdentity(t.Context(), provider.Identifiers{"tenant": "x"}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("VerifyIdentity of invalid identifiers = %v", err)
	}
	t.Run("declared vCPUs", func(t *testing.T) {
		if n, ok, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"name": json.RawMessage(`"c"`)}); err != nil || ok || n != 0 {
			t.Errorf("DeclaredVCPUs of a cluster declaring none = %d, %t, %v", n, ok, err)
		}
		if n, ok, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"vcpus": json.RawMessage(`8`)}); err != nil || !ok || n != 8 {
			t.Errorf("DeclaredVCPUs = %d, %t, %v", n, ok, err)
		}
		if _, _, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"vcpus": json.RawMessage(`"eight"`)}); err == nil {
			t.Error("DeclaredVCPUs of a malformed count succeeds")
		}
	})
	t.Run("environment", func(t *testing.T) {
		got := p.Environment([]string{"PATH=/bin", `TF_VAR_fake_cloud_directories={"other":"/elsewhere","` + p.ID() + `":"/stale"}`})
		directories, _ := json.Marshal(map[string]string{"other": "/elsewhere", p.ID(): cloud.Directory})
		want := []string{"PATH=/bin", "TF_VAR_fake_cloud_directories=" + string(directories)}
		if !slices.Equal(got, want) {
			t.Errorf("Environment = %v, want %v", got, want)
		}
		if got := p.Environment([]string{"PATH=/bin"}); len(got) != 2 || !strings.HasPrefix(got[1], "TF_VAR_fake_cloud_directories={") {
			t.Errorf("Environment of a base without the variable = %v", got)
		}
	})
	t.Run("credential", func(t *testing.T) {
		c := p.ClusterCredential(ids, "c")
		if c.Command == "" || !slices.Contains(c.Args, "c") {
			t.Errorf("ClusterCredential = %+v", c)
		}
	})
}

func TestUnitRefreshFetchesATokenInAJob(t *testing.T) {
	var audiences []string
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "bearer request-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		audiences = append(audiences, req.URL.Query().Get("audience"))
		_, _ = w.Write([]byte(`{"value":"minted"}`))
	})
	s := httptest.NewServer(r)
	defer s.Close()
	t.Setenv(ciidentity.RequestURLVariable, s.URL+"/token?api-version=2.0")
	t.Setenv(ciidentity.RequestTokenVariable, "request-token")
	p := fake.New("north", &fake.Cloud{Directory: t.TempDir()})
	for range 2 {
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if p.Refreshes() != 2 || !slices.Equal(audiences, []string{"north", "north"}) {
		t.Errorf("refreshes = %d, audiences = %v", p.Refreshes(), audiences)
	}
	t.Setenv(ciidentity.RequestTokenVariable, "wrong")
	if err := p.Refresh(t.Context()); !errors.Is(err, provider.ErrUnavailable) || strings.Contains(err.Error(), "wrong") {
		t.Errorf("Refresh with a refused request token = %v", err)
	}
	if got := len(p.Renewals()); got != 3 {
		t.Errorf("Renewals has %d calls, want all three, the refused one included", got)
	}
}

func TestUnitCloudKeepsOneFilePerResource(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	a := fake.Record{Kind: "platform", ID: "a/b", Labels: labels(owner)}
	b := fake.Record{Kind: "platform", ID: "a_b", Labels: labels(owner)}
	for _, r := range []fake.Record{a, b} {
		if err := cloud.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	if fake.FileName(a.ID) == fake.FileName(b.ID) || !strings.HasPrefix(fake.FileName(a.ID), "a_b-") {
		t.Errorf("FileName = %s and %s", fake.FileName(a.ID), fake.FileName(b.ID))
	}
	if _, err := os.Stat(filepath.Join(cloud.Directory, "platform", fake.FileName(a.ID))); err != nil {
		t.Errorf("the record's file: %v", err)
	}
	if got, err := cloud.List(); err != nil || len(got) != 2 {
		t.Errorf("List = %v, %v", got, err)
	}
	if err := cloud.Put(fake.Record{Kind: "Not/A kind", ID: "x"}); !errors.Is(err, fake.ErrKind) {
		t.Errorf("Put of a bad kind = %v", err)
	}
	if err := cloud.Remove("platform", "never-there"); err != nil {
		t.Errorf("Remove of a resource already gone = %v", err)
	}
	if err := os.WriteFile(filepath.Join(cloud.Directory, "platform", "stray.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cloud.Directory, "loose.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := cloud.List(); err != nil || len(got) != 2 {
		t.Errorf("List beside stray files = %v, %v", got, err)
	}
	t.Run("a corrupt record makes every readback unavailable", func(t *testing.T) {
		p := fake.New("fake", cloud)
		corrupt := filepath.Join(cloud.Directory, "cluster", fake.FileName(p.ClusterID(ids, "c")))
		if err := os.MkdirAll(filepath.Dir(corrupt), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, errC := p.Cluster(t.Context(), ids, "c")
		_, errO := p.Owned(t.Context(), ids, owner)
		_, errP := p.Present(t.Context(), ids, provider.Resource{Kind: "cluster", ID: p.ClusterID(ids, "c")})
		_, errL := p.LabResources(t.Context(), ids)
		errD := p.Delete(t.Context(), ids, provider.Resource{Kind: "cluster", ID: p.ClusterID(ids, "c")})
		for i, err := range []error{errC, errO, errP, errL, errD} {
			if !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("readback %d = %v, want ErrUnavailable", i, err)
			}
		}
	})
	t.Run("a directory that cannot be listed", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		broken := &fake.Cloud{Directory: file}
		if _, err := broken.List(); err == nil {
			t.Error("List of a file succeeds")
		}
		if err := broken.Put(a); err == nil {
			t.Error("Put below a file succeeds")
		}
		if _, err := fake.New("fake", broken).Owned(t.Context(), ids, owner); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Owned = %v", err)
		}
	})
}

func TestUnitFlushCoverageNeedsTheDeploymentsPlatform(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	d := provider.Deployment{Owner: "iw-lab-gone"}
	if err := p.FlushCoverage(t.Context(), d); !errors.Is(err, fake.ErrNoDeployment) {
		t.Errorf("FlushCoverage of a deployment the cloud does not hold = %v", err)
	}
	p.Unavailable("FlushCoverage")
	p.Unavailable("FetchCoverage")
	if err := p.FlushCoverage(t.Context(), d); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("FlushCoverage refused = %v", err)
	}
	if err := p.FetchCoverage(t.Context(), d, t.TempDir()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("FetchCoverage refused = %v", err)
	}
	if err := cloud.PutObject("../escape", "coverage/x", nil); !errors.Is(err, fake.ErrObjectKey) {
		t.Errorf("PutObject outside the store = %v", err)
	}
	if err := cloud.PutObject("owner", "coverage/h/covmeta.1", []byte("m")); err != nil {
		t.Fatal(err)
	}
	if records, err := cloud.List(); err != nil || len(records) != 0 {
		t.Errorf("an object is listed as a resource: %v, %v", records, err)
	}
	if err := cloud.DeleteObject("owner", "coverage/h/covmeta.1"); err != nil {
		t.Fatal(err)
	}
	if err := cloud.DeleteObject("owner", "coverage/h/covmeta.1"); err != nil {
		t.Errorf("a second delete = %v", err)
	}
	if len(fake.CoverageFixture()) != 2 {
		t.Errorf("the fixture holds %d files, want a meta and a counters file", len(fake.CoverageFixture()))
	}
}
