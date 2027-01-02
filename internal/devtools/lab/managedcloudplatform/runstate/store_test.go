package runstate_test

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// openS3 opens the S3 store on the fake with environ's credentials and
// role.
func openS3(t *testing.T, url, role string, extra ...string) runstate.Store {
	t.Helper()
	s, err := runstate.Open(t.Context(), "s3://"+bucket, role, region, environ(t, url, extra...))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// underRuns fails for every key outside runs/ a request named.
func underRuns(t *testing.T, f *s3Fake) {
	t.Helper()
	keys, _, _ := f.seen()
	for _, k := range keys {
		if !strings.HasPrefix(k, runstate.Prefix) {
			t.Errorf("a request named %q, outside %s", k, runstate.Prefix)
		}
	}
}

func TestUnitS3StoreRoundTripsUnderRunsOnly(t *testing.T) {
	f, url := newS3Fake(t)
	s := openS3(t, url, "")
	key := runstate.StageKey(owner, "east", "worker-cluster") + "/variables.tfvars.json"
	if err := s.Put(t.Context(), key, []byte(`{"owner":"`+owner+`"}`)); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Get(t.Context(), key)
	if err != nil || !found || string(got) != `{"owner":"`+owner+`"}` {
		t.Errorf("Get = %q %v %v", got, found, err)
	}
	if _, found, err := s.Get(t.Context(), runstate.JournalKey(owner)); err != nil || found {
		t.Errorf("Get of a missing key = %v %v, want not found", found, err)
	}
	if err := s.Probe(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.object(path.Join(runstate.OwnerKey(owner), runstate.ProbeObject)); ok {
		t.Error("the probe object outlived the probe")
	}
	keys, signers, _ := f.seen()
	if want := []string{key, key, runstate.JournalKey(owner)}; !slices.Equal(keys[:3], want) {
		t.Errorf("keys %q, want %q first", keys, want)
	}
	for _, signer := range signers {
		if signer != staticKey {
			t.Errorf("a request was signed by %q, want the environment's key %q", signer, staticKey)
		}
	}
	if f.encrypted[0] != "AES256" {
		t.Errorf("PutObject asked for encryption %q, want AES256", f.encrypted[0])
	}
	underRuns(t, f)
}

func TestUnitS3StoreListsOwnersAndDeletesOneOwnersObjects(t *testing.T) {
	f, url := newS3Fake(t)
	f.pageSize = 2
	mine := []string{
		runstate.JournalKey(owner),
		"runs/" + owner + "/hosting/terraform.tfstate",
		"runs/" + owner + "/hosting/terraform.tfstate.tflock",
		"runs/" + owner + "/east/cluster/variables.tfvars.json",
		"runs/" + owner + "/east/cluster/terraform.tfstate.tflock",
	}
	kept := []string{
		runstate.JournalKey(other),
		"runs/" + other + "/hosting/terraform.tfstate",
		"runs/not-an-owner/journal.json",
		"landing-zone/aws/terraform.tfstate",
	}
	f.seed(append(slices.Clone(mine), kept...)...)
	s := openS3(t, url, "")
	owners, err := s.Owners(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{owner, other}; !slices.Equal(owners, slices.Sorted(slices.Values(want))) {
		t.Errorf("owners %q, want %q", owners, want)
	}
	if err := s.Delete(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	for _, k := range mine {
		if _, ok := f.object(k); ok {
			t.Errorf("%s outlived its owner's delete", k)
		}
	}
	for _, k := range kept {
		if _, ok := f.object(k); !ok {
			t.Errorf("deleting %s removed %s", owner, k)
		}
	}
	underRuns(t, f)

	f.seed("runs/" + other + "/held")
	f.undeletable["runs/"+other+"/held"] = true
	if err := s.Delete(t.Context(), other); !errors.Is(err, runstate.ErrUndeleted) || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("a delete S3 refused returned %v", err)
	}
}

func TestUnitS3StoreRefusesAKeyOutsideRuns(t *testing.T) {
	f, url := newS3Fake(t)
	s := openS3(t, url, "")
	ctx := t.Context()
	for _, key := range []string{
		"landing-zone/aws/terraform.tfstate",
		"runs/",
		"runs/" + owner,
		"runs/" + owner + "/",
		"runs/" + owner + "/../" + other + "/journal.json",
		"runs/" + owner + "/./journal.json",
		"runs/" + owner + "//journal.json",
		"runs/not-an-owner/journal.json",
		"/runs/" + owner + "/journal.json",
		"runs/" + owner + `\journal.json`,
		"runs/" + owner + "/C:/journal.json",
	} {
		if err := s.Put(ctx, key, nil); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Put %q = %v, want ErrKey", key, err)
		}
		if _, _, err := s.Get(ctx, key); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Get %q = %v, want ErrKey", key, err)
		}
		if _, err := s.Backend(key, t.TempDir()); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Backend %q = %v, want ErrKey", key, err)
		}
	}
	for _, o := range []string{"", "..", "not-an-owner", owner + "/east", "iw-lab-*"} {
		if err := s.Delete(ctx, o); !errors.Is(err, journal.ErrOwner) {
			t.Errorf("Delete %q = %v, want ErrOwner", o, err)
		}
		if err := s.Probe(ctx, o); !errors.Is(err, journal.ErrOwner) {
			t.Errorf("Probe %q = %v, want ErrOwner", o, err)
		}
	}
	if keys, _, _ := f.seen(); len(keys) != 0 {
		t.Errorf("refused keys still reached S3: %q", keys)
	}
}

func TestUnitS3BackendFileNamesBucketKeyLockAndRole(t *testing.T) {
	_, url := newS3Fake(t)
	key := runstate.StageKey(owner, "", "hosting-deployment")
	for _, c := range []struct {
		role, want string
	}{
		{role, `bucket       = "` + bucket + `"
key          = "runs/` + owner + `/hosting/terraform.tfstate"
region       = "` + region + `"
encrypt      = true
use_lockfile = true
assume_role  = { role_arn = "` + role + `" }
`},
		{"", `bucket       = "` + bucket + `"
key          = "runs/` + owner + `/hosting/terraform.tfstate"
region       = "` + region + `"
encrypt      = true
use_lockfile = true
`},
	} {
		dir := t.TempDir()
		backend, err := openS3(t, url, c.role).Backend(key, dir)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, runstate.BackendFile)
		if !slices.Equal(backend, []string{file}) {
			t.Errorf("backend %q, want the file %s alone", backend, file)
		}
		got, err := repofiles.Read(t, file)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(c.want, string(got)); diff != "" {
			t.Errorf("backend file with role %q (-want +got):\n%s", c.role, diff)
		}
	}
}

func TestUnitBackendFileIsPrivate(t *testing.T) {
	_, url := newS3Fake(t)
	dir := t.TempDir()
	if _, err := openS3(t, url, role).Backend(runstate.StageKey(owner, "east", "worker-cluster"), dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, runstate.BackendFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the backend file is %v, want 0600", info.Mode().Perm())
	}
	if _, err := openS3(t, url, role).Backend(runstate.StageKey(owner, "east", "worker-cluster"), filepath.Join(dir, "missing")); err == nil {
		t.Error("Backend passed without writing its file")
	}
}

// The store signs with the role it assumes from the environment's
// credentials: the static key, or the web identity token a provider's
// Environment names, which it exchanges first.
func TestUnitS3StoreAssumesTheRunStateRole(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(webToken), 0o600); err != nil {
		t.Fatal(err)
	}
	web := []string{"AWS_ROLE_ARN=" + webRole, "AWS_WEB_IDENTITY_TOKEN_FILE=" + token}
	for _, c := range []struct {
		name    string
		role    string
		extra   []string
		signer  string
		assumed []string
	}{
		{"static key through the role", role, nil, roleKey, []string{"AssumeRole " + role}},
		{"web identity", "", web, webKey, []string{"AssumeRoleWithWebIdentity " + webRole}},
		{"web identity through the role", role, web, roleKey, []string{"AssumeRoleWithWebIdentity " + webRole, "AssumeRole " + role}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url := newS3Fake(t)
			s := openS3(t, url, c.role, c.extra...)
			if err := s.Put(t.Context(), runstate.JournalKey(owner), []byte("{}")); err != nil {
				t.Fatal(err)
			}
			_, signers, assumed := f.seen()
			if !slices.Equal(signers, []string{c.signer}) {
				t.Errorf("signed by %q, want %q", signers, c.signer)
			}
			if !slices.Equal(assumed, c.assumed) {
				t.Errorf("assumed %q, want %q", assumed, c.assumed)
			}
		})
	}
}

// Every S3 failure is the store's error, never a key not found.
func TestUnitS3StoreReportsAnUnreachableBucket(t *testing.T) {
	f, url := newS3Fake(t)
	if _, err := runstate.Open(t.Context(), "s3://"+bucket, "", region, environ(t, url, "AWS_PROFILE=missing")); err == nil {
		t.Error("opened the store with a profile the configuration lacks")
	}
	f.seed(runstate.JournalKey(owner))
	s, err := runstate.Open(t.Context(), "s3://another-bucket", "", region, environ(t, url))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, found, err := s.Get(ctx, runstate.JournalKey(owner)); err == nil || found {
		t.Errorf("Get from a bucket that does not answer = %v %v", found, err)
	}
	for name, call := range map[string]func(context.Context) error{
		"Put":    func(ctx context.Context) error { return s.Put(ctx, runstate.JournalKey(owner), nil) },
		"Owners": func(ctx context.Context) error { _, err := s.Owners(ctx); return err },
		"Delete": func(ctx context.Context) error { return s.Delete(ctx, owner) },
		"Probe":  func(ctx context.Context) error { return s.Probe(ctx, owner) },
	} {
		if err := call(ctx); err == nil {
			t.Errorf("%s passed against a bucket that does not answer", name)
		}
	}
}

func TestUnitDirectoryStoreRoundTrips(t *testing.T) {
	root := t.TempDir()
	s, err := runstate.Open(t.Context(), fileURI(root), "ignored", "ignored", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if owners, err := s.Owners(ctx); err != nil || len(owners) != 0 {
		t.Errorf("an empty store has owners %q %v", owners, err)
	}
	stage := runstate.StageKey(owner, "east", "worker-cluster")
	keys := []string{runstate.JournalKey(owner), stage + "/terraform.tfstate", runstate.JournalKey(other)}
	for _, k := range keys {
		if err := s.Put(ctx, k, []byte(k)); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "runs", owner, "east", "cluster", "terraform.tfstate")
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the stored state is %v %v, want 0600", info, err)
	}
	if got, found, err := s.Get(ctx, keys[1]); err != nil || !found || string(got) != keys[1] {
		t.Errorf("Get = %q %v %v", got, found, err)
	}
	if _, found, err := s.Get(ctx, stage+"/variables.tfvars.json"); err != nil || found {
		t.Errorf("Get of a missing key = %v %v", found, err)
	}
	if backend, err := s.Backend(stage, t.TempDir()); err != nil || backend != nil {
		t.Errorf("Backend = %q %v, want the local backend", backend, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "runs", "not-an-owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if owners, err := s.Owners(ctx); err != nil || !slices.Equal(owners, slices.Sorted(slices.Values([]string{owner, other}))) {
		t.Errorf("owners %q %v", owners, err)
	}
	if err := s.Probe(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "runs", owner)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the owner's directory outlived its delete: %v", err)
	}
	if _, found, _ := s.Get(ctx, keys[2]); !found {
		t.Error("deleting one owner removed another's journal")
	}
	for _, key := range []string{"landing-zone/aws.tfstate", "runs/" + owner + "/../" + other + "/journal.json"} {
		if err := s.Put(ctx, key, nil); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Put %q = %v, want ErrKey", key, err)
		}
		if _, _, err := s.Get(ctx, key); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Get %q = %v, want ErrKey", key, err)
		}
		if _, err := s.Backend(key, ""); !errors.Is(err, runstate.ErrKey) {
			t.Errorf("Backend %q = %v, want ErrKey", key, err)
		}
	}
	if err := s.Delete(ctx, ".."); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("Delete of a malformed owner = %v", err)
	}
	if err := s.Probe(ctx, ".."); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("Probe of a malformed owner = %v", err)
	}
}

// A directory store whose directory is a file fails every write.
func TestUnitDirectoryStoreReportsAnUnusableDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := runstate.Directory(root)
	ctx := t.Context()
	if err := s.Put(ctx, runstate.JournalKey(owner), nil); err == nil {
		t.Error("Put passed into a file")
	}
	if err := s.Probe(ctx, owner); err == nil {
		t.Error("Probe passed into a file")
	}
}

func fileURI(dir string) string { return "file://" + filepath.ToSlash(withSlash(dir)) }

// withSlash starts a Windows path, C:\dir, with the slash a file URI's
// path has.
func withSlash(dir string) string {
	if !strings.HasPrefix(dir, "/") {
		return "/" + dir
	}
	return dir
}

func TestUnitOpenRefusesAMalformedURI(t *testing.T) {
	for _, c := range []struct{ uri, role, region string }{
		{"", "", region},
		{"a-bucket-without-scheme", "", region},
		{"s3://", "", region},
		{"s3://Bad_Bucket", "", region},
		{"s3://" + bucket + "/runs", "", region},
		{"s3://" + bucket + "?versionId=1", "", region},
		{"s3://user@" + bucket, "", region},
		{"s3://" + bucket + "#x", "", region},
		{"s3:" + bucket, "", region},
		{"gs://" + bucket, "", region},
		{"file://relative/dir", "", region},
		{"file:relative", "", region},
		{"s3://" + bucket, "infraweave-planted-run-state", region},
		{"s3://" + bucket, role, ""},
		{"s3://" + bucket, role, "Europe"},
		{"%zz", "", region},
	} {
		if _, err := runstate.Open(t.Context(), c.uri, c.role, c.region, nil); !errors.Is(err, runstate.ErrURI) {
			t.Errorf("Open(%q, %q, %q) = %v, want ErrURI", c.uri, c.role, c.region, err)
		}
		if err := runstate.CheckURI(c.uri, c.role, c.region); !errors.Is(err, runstate.ErrURI) {
			t.Errorf("CheckURI(%q, %q, %q) = %v, want ErrURI", c.uri, c.role, c.region, err)
		}
	}
	for _, uri := range []string{"s3://" + bucket, "s3://" + bucket + "/", fileURI(t.TempDir())} {
		if err := runstate.CheckURI(uri, role, region); err != nil {
			t.Errorf("CheckURI(%q) = %v", uri, err)
		}
	}
}

func TestUnitStagePathsFollowTheRunLayout(t *testing.T) {
	for _, c := range []struct{ cloud, role, want string }{
		{"", "hosting-deployment", "hosting"},
		{"east", "hosting-deployment", "hosting"},
		{"", "runner-services", "runner-services"},
		{"east", "runner-services", "runner-services"},
		{"east", "worker-cluster", "east/cluster"},
		{"east", "worker-pool-deployment", "east/pool-deployment"},
		{"east", "later-role", "east/later-role"},
	} {
		if got := runstate.StagePath(c.cloud, c.role); got != c.want {
			t.Errorf("StagePath(%q, %q) = %q, want %q", c.cloud, c.role, got, c.want)
		}
	}
	if got := runstate.StageKey(owner, "east", "worker-cluster"); got != "runs/"+owner+"/east/cluster" {
		t.Errorf("StageKey = %q", got)
	}
}
