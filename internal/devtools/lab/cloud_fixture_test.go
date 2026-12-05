package lab

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitFixtureDownRestoresTheRecordedTerraformOnAReplacementRunner(t *testing.T) {
	t.Run("recorded executable", func(t *testing.T) { verifyFixtureDown(t, "") })
	t.Run("explicit override", func(t *testing.T) { verifyFixtureDown(t, "replacement-terraform") })
}

func verifyFixtureDown(t *testing.T, override string) {
	t.Helper()
	const (
		bucket   = "state-fixture"
		region   = "eu-north-1"
		account  = "123456789012"
		fixture  = "kek-cloud"
		revision = "0123456789abcdef0123456789abcdef01234567"
		pinned   = "pinned-terraform"
	)
	owner := journal.NewOwner()
	prefix := runstate.Prefix + owner + "/"
	root := filepath.Join("test", "terraform", "cloud", "kek", "aws", "run")
	location := journal.StateLocation{Bucket: bucket, Region: region}
	record := journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindCloudFixture, Owner: owner, Suite: fixture, Platform: "aws",
		Revision: revision, Terraform: pinned, CleanupSeconds: 60, State: &location,
		Clouds: map[string]*journal.Cloud{
			"aws": {Root: root, Identifiers: map[string]string{"account_id": account, "region": region}, Stages: map[string]string{fixture: "applying"}},
		},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	stateKey := prefix + "aws/" + fixture + "/" + terraform.StateFile
	inputs := fmt.Sprintf(`{"ownership":{"owner":%q}}`, owner)
	journalKey := prefix + journal.File
	backend := &fixtureDownBackend{bucket: bucket, prefix: prefix, objects: map[string]string{
		journalKey: string(raw), stateKey: `{}`, prefix + "aws/" + fixture + "/" + terraform.VariablesFile: inputs,
	}}
	s3 := httptest.NewServer(backend)
	t.Cleanup(s3.Close)
	t.Setenv("AWS_ENDPOINT_URL_S3", s3.URL)
	credentials := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(credentials, []byte("[fixture-down]\naws_access_key_id = FIXTURE\naws_secret_access_key = fixture-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	recovery := t.TempDir()
	privateInputs := filepath.Join(recovery, "clouds", "aws", fixture, terraform.VariablesFile)
	lab, _ := labTools(t, repository(t))
	executable := pinned
	if override != "" {
		executable = override
	}
	var initialized, readback bool
	lab.commands = fixtureDownCommands(func(spec command.Spec) error {
		switch {
		case spec.Path == "git" && slices.Equal(spec.Args, []string{"rev-parse", "HEAD"}):
			_, err := fmt.Fprintln(spec.Stdout, revision)
			return err
		case spec.Path == "git" && slices.Equal(spec.Args, []string{"status", "--porcelain", "-z", "--untracked-files=all", "--ignored=matching", "--", root}):
			return nil
		case spec.Path == "aws" && slices.Equal(spec.Args, []string{"sts", "get-caller-identity", "--region", region, "--output", "json", "--no-cli-pager"}):
			_, err := fmt.Fprintf(spec.Stdout, `{"Account":%q}`, account)
			return err
		case spec.Path == "aws" && slices.Equal(spec.Args, []string{
			"resourcegroupstaggingapi", "get-resources", "--region", region,
			"--tag-filters", "Key=" + journal.OwnerLabel + ",Values=" + owner, "--output", "json", "--no-cli-pager",
		}):
			readback = true
			_, err := io.WriteString(spec.Stdout, `{"ResourceTagMappingList":[]}`)
			return err
		case spec.Path == executable && slices.Contains(spec.Args, "init") && slices.Contains(spec.Args, "-backend-config=key="+stateKey) &&
			slices.Contains(spec.Args, "-backend-config=use_lockfile=true"):
			got, err := repofiles.Read(t, privateInputs)
			if err != nil {
				return fmt.Errorf("read the restored private inputs: %w", err)
			}
			if string(got) != inputs {
				return fmt.Errorf("the restored private inputs differ from the saved ones")
			}
			initialized = true
			return nil
		case spec.Path == executable && initialized && len(spec.Args) == 3 && slices.Equal(spec.Args[1:], []string{"state", "list"}):
			return nil
		default:
			return fmt.Errorf("unexpected recovery command %s %v", spec.Path, spec.Args)
		}
	})
	args := []string{
		"down", "--owner", owner, "--directory", recovery, "--state-bucket", bucket,
		"--state-region", region, "--state-profile", "fixture-down",
	}
	if override != "" {
		args = append(args, "--terraform", override)
	}
	for range 2 {
		out, diagnostics, code := runWith(t, lab, args...)
		var cleanup journal.Cleanup
		if code != 0 || json.Unmarshal([]byte(out), &cleanup) != nil || !cleanup.Passed || !cleanup.PrivateInputsRemoved || cleanup.Owner != owner {
			t.Fatalf("replacement runner cleanup: %d\n%s\n%s", code, out, diagnostics)
		}
	}
	if !initialized || !readback {
		t.Fatal("cleanup omitted Terraform initialization or provider readback")
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.objects) != 0 || len(backend.deleted) != 3 || backend.deleted[2] != journalKey {
		t.Fatalf("cleanup left %d objects and deleted %v", len(backend.objects), backend.deleted)
	}
	if _, err := os.Stat(filepath.Join(recovery, evidence.Directory, "cloud-readback.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(privateInputs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restored private inputs remain after teardown: %v", err)
	}
}

type fixtureDownCommands func(command.Spec) error

func (f fixtureDownCommands) Start(spec command.Spec) (command.Process, error) {
	if err := f(spec); err != nil {
		return nil, err
	}
	return done{}, nil
}

type fixtureDownBackend struct {
	mu             sync.Mutex
	bucket, prefix string
	objects        map[string]string
	deleted        []string
}

func (b *fixtureDownBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/"+b.bucket+"/")
	if r.URL.Query().Get("list-type") == "2" {
		prefix := r.URL.Query().Get("prefix")
		if !strings.HasPrefix(prefix, b.prefix) {
			http.Error(w, "unexpected run prefix", http.StatusBadRequest)
			return
		}
		b.list(w, prefix)
		return
	}
	if !strings.HasPrefix(key, b.prefix) {
		http.Error(w, "unexpected object key", http.StatusBadRequest)
		return
	}
	const tag = `"fixture-tag"`
	value, exists := b.objects[key]
	switch {
	case r.Method == http.MethodGet && exists:
		w.Header().Set("ETag", tag)
		w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
		_, _ = io.WriteString(w, value)
	case r.Method == http.MethodGet:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
	case r.Method == http.MethodPut && exists && r.Header.Get("If-Match") == tag:
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable checkpoint", http.StatusBadRequest)
			return
		}
		b.objects[key] = string(raw)
		w.Header().Set("ETag", tag)
	case r.Method == http.MethodDelete && exists && r.Header.Get("If-Match") == tag:
		b.deleted = append(b.deleted, key)
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusPreconditionFailed)
	}
}

func (b *fixtureDownBackend) list(w http.ResponseWriter, prefix string) {
	type object struct {
		Key string `xml:"Key"`
		Tag string `xml:"ETag"`
	}
	listing := struct {
		XMLName xml.Name `xml:"ListBucketResult"`
		Objects []object `xml:"Contents"`
	}{}
	for key := range b.objects {
		if strings.HasPrefix(key, prefix) {
			listing.Objects = append(listing.Objects, object{Key: key, Tag: `"fixture-tag"`})
		}
	}
	_ = xml.NewEncoder(w).Encode(listing)
}
