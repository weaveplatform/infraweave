package bootstrap_test

import (
	"bytes"
	"context"
	"crypto/fips140"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/nacl/box"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The values the fakes hold. None may appear in anything bootstrap prints,
// logs or records.
const (
	token       = "gho_fixtureTokenValue0123456789"
	bucketValue = "iw-lab-fixture-objects-7f3a"
	writerValue = "arn:aws:iam::210987654321:role/iw-lab-fixture-writer"
	accountID   = "210987654321"
	operatorARN = "arn:aws:iam::" + accountID + ":user/infraweave-lab-operator"
	fixtureRoot = "fixture/aws"
	fixtureEnv  = "fixture-cloud"
	stateBucket = "iw-lab-fixture-state"
	// secondStateBucket is the state bucket of a fork's test infrastructure.
	secondStateBucket = "iw-lab-second-state"
	terraformBin      = "terraform"
)

// call is one command the fake runner started.
type call struct {
	path string
	args []string
}

// runner stands in for Terraform and gh. Terraform keeps outputs in
// state; plan writes the saved plan, show describes changes, and apply
// prints the outputs' values to the log as Terraform does.
type runner struct {
	mu    sync.Mutex
	calls []call

	// outputs is the state's outputs; applied replaces it on apply.
	outputs, applied map[string]any
	// changes are the resource changes plan finds.
	changes []string
	// fail names a verb that exits 1, after printing an error.
	fail string
	// ghToken is what gh auth token prints; ghFails makes it exit 1.
	ghToken string
	ghFails bool
}

func newRunner() *runner {
	return &runner{
		outputs: map[string]any{},
		applied: map[string]any{
			"bucket": bucketValue,
			"roles":  map[string]any{"writer": writerValue},
			"region": "eu-north-1",
		},
		changes: []string{"terraform_data.bucket"},
		ghToken: token,
	}
}

func (r *runner) Start(s command.Spec) (command.Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call{path: s.Path, args: s.Args})
	stdout, stderr := orDiscard(s.Stdout), orDiscard(s.Stderr)
	p := &process{done: make(chan struct{})}
	defer close(p.done)
	if s.Path != terraformBin {
		if r.ghFails {
			_, _ = io.WriteString(stderr, "not logged in\n")
			p.err = &command.ExitError{Code: 1}
			return p, nil
		}
		_, _ = io.WriteString(stdout, r.ghToken+"\n")
		return p, nil
	}
	verb := s.Args[1]
	if verb == r.fail {
		_, _ = io.WriteString(stderr, "Error: "+verb+" failed\n\n  on main.tf line 1\n")
		p.err = &command.ExitError{Code: 1}
		return p, nil
	}
	switch verb {
	case "plan":
		out := ""
		for _, a := range s.Args {
			if v, ok := strings.CutPrefix(a, "-out="); ok {
				out = v
			}
		}
		_ = os.WriteFile(out, []byte("saved plan holding "+bucketValue), 0o600)
		_, _ = fmt.Fprintf(stdout, "Plan: %d to add\n", len(r.changes))
	case "show":
		changes := make([]map[string]any, 0, len(r.changes))
		for _, c := range r.changes {
			changes = append(changes, map[string]any{"address": c, "change": map[string]any{"actions": []string{"create"}}})
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"resource_changes": changes})
	case "apply":
		r.outputs = r.applied
		_, _ = io.WriteString(stdout, "Apply complete!\n\nOutputs:\n\nbucket = \""+bucketValue+"\"\nroles = <sensitive>\n")
	case "output":
		wrapped := map[string]any{}
		for name, v := range r.outputs {
			wrapped[name] = map[string]any{"sensitive": name == "roles", "value": v}
		}
		_ = json.NewEncoder(stdout).Encode(wrapped)
	}
	return p, nil
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// verbs are the Terraform commands run, in order, and gh for each gh.
func (r *runner) verbs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if c.path == terraformBin {
			out = append(out, c.args[1])
		} else {
			out = append(out, "gh "+strings.Join(c.args, " "))
		}
	}
	return out
}

// argv is every argument of every command run, joined.
func (r *runner) argv() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, c := range r.calls {
		b.WriteString(c.path + " " + strings.Join(c.args, " ") + "\n")
	}
	return b.String()
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// awsFake is STS's GetCallerIdentity and S3's HeadBucket and HeadObject,
// path-style, on chi.
type awsFake struct {
	mu  sync.Mutex
	arn string
	// name is the one bucket that exists; every other answers 404.
	name    string
	bucket  int
	objects map[string]bool
}

func newAWSFake(t *testing.T) (*awsFake, string) {
	t.Helper()
	f := &awsFake{arn: operatorARN, name: stateBucket, bucket: http.StatusOK, objects: map[string]bool{"base/aws/terraform.tfstate": true, "fixture/aws/terraform.tfstate": true}}
	r := chi.NewRouter()
	r.Post("/", func(w http.ResponseWriter, req *http.Request) {
		if req.ParseForm() != nil || req.Form.Get("Action") != "GetCallerIdentity" {
			http.Error(w, "unknown action", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">`+
			`<GetCallerIdentityResult><Arn>%s</Arn><UserId>AIDAFIXTURE</UserId><Account>%s</Account></GetCallerIdentityResult>`+
			`<ResponseMetadata><RequestId>fixture</RequestId></ResponseMetadata></GetCallerIdentityResponse>`, f.arn, accountID)
	})
	r.Head("/{bucket}", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if chi.URLParam(req, "bucket") != f.name {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(f.bucket)
	})
	r.Head("/{bucket}/*", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case chi.URLParam(req, "bucket") != f.name:
			w.WriteHeader(http.StatusNotFound)
		case f.objects[chi.URLParam(req, "*")]:
			w.WriteHeader(http.StatusOK)
		case f.bucket != http.StatusOK:
			w.WriteHeader(f.bucket)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// awsFiles writes a shared config with the infraweave-lab profile's static
// key, and an empty credentials file.
func awsFiles(t *testing.T) bootstrap.AWSOptions {
	t.Helper()
	dir := t.TempDir()
	cfg, creds := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	profile := "[profile infraweave-lab]\naws_access_key_id = AKIAFIXTURE\naws_secret_access_key = fixture-secret-key\n"
	if err := os.WriteFile(cfg, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(creds, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return bootstrap.AWSOptions{ConfigFiles: []string{cfg}, CredentialsFiles: []string{creds}}
}

// gitHubFake is the environments and environment secrets of one
// repository of the GitHub REST API, on chi. Put decrypts each secret with
// the environment's private key, as GitHub does.
type gitHubFake struct {
	mu           sync.Mutex
	environments map[string]map[string]string
	// repository is the repository's own secrets.
	repository     map[string]string
	repoListStatus int
	repoKeyStatus  int
	public         *[32]byte
	private        *[32]byte
	publicKey      string
	putStatus      int
	listStatus     int
	envStatus      int
	unauthorized   int
}

func newGitHubFake(t *testing.T) (*gitHubFake, string) {
	t.Helper()
	var public, private *[32]byte
	var err error
	// GitHub's sealed boxes use X25519, which fips140=only refuses.
	fips140.WithoutEnforcement(func() { public, private, err = box.GenerateKey(rand.Reader) })
	if err != nil {
		t.Fatal(err)
	}
	f := &gitHubFake{
		environments: map[string]map[string]string{fixtureEnv: {"FIXTURE_INPUTS": "set by hand"}},
		public:       public, private: private, publicKey: base64.StdEncoding.EncodeToString(public[:]),
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != "Bearer "+token {
				f.mu.Lock()
				f.unauthorized++
				f.mu.Unlock()
				http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/repos/weaveplatform/infraweave/actions/secrets", f.listRepository)
	r.Get("/repos/weaveplatform/infraweave/actions/secrets/public-key", f.repositoryKey)
	r.Put("/repos/weaveplatform/infraweave/actions/secrets/{name}", f.putRepository)
	r.Route("/repos/weaveplatform/infraweave/environments/{env}", func(r chi.Router) {
		r.Get("/", f.environment)
		r.Get("/secrets", f.list)
		r.Get("/secrets/public-key", f.key)
		r.Put("/secrets/{name}", f.put)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return f, srv.URL + "/"
}

// env returns the environment the request names, or writes 404.
func (f *gitHubFake) env(w http.ResponseWriter, req *http.Request) (map[string]string, bool) {
	secrets, ok := f.environments[chi.URLParam(req, "env")]
	if !ok {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}
	return secrets, ok
}

func (f *gitHubFake) environment(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.envStatus != 0 {
		http.Error(w, `{"message":"failure quoting `+token+`"}`, f.envStatus)
		return
	}
	if _, ok := f.env(w, req); ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": chi.URLParam(req, "env")})
	}
}

func (f *gitHubFake) list(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listStatus != 0 {
		http.Error(w, `{"message":"failure"}`, f.listStatus)
		return
	}
	if secrets, ok := f.env(w, req); ok {
		writePage(w, req, secrets)
	}
}

func (f *gitHubFake) listRepository(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repoListStatus != 0 {
		http.Error(w, `{"message":"failure"}`, f.repoListStatus)
		return
	}
	writePage(w, req, f.repository)
}

// writePage writes one of secrets' names per page, so paging is exercised.
func writePage(w http.ResponseWriter, req *http.Request, secrets map[string]string) {
	names := make([]string, 0, len(secrets))
	for n := range secrets {
		names = append(names, n)
	}
	slices.Sort(names)
	page := 1
	_, _ = fmt.Sscanf(req.URL.Query().Get("page"), "%d", &page)
	var out []map[string]any
	if page-1 < len(names) {
		out = append(out, map[string]any{"name": names[page-1], "created_at": "2026-12-03T00:00:00Z", "updated_at": "2026-12-03T00:00:00Z"})
	}
	if page < len(names) {
		next := *req.URL
		q := next.Query()
		q.Set("page", fmt.Sprint(page+1))
		next.RawQuery = q.Encode()
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s>; rel="next"`, req.Host, next.RequestURI()))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(names), "secrets": out})
}

func (f *gitHubFake) key(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.env(w, req); ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"key_id": "fixture-key", "key": f.publicKey})
	}
}

func (f *gitHubFake) repositoryKey(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repoKeyStatus != 0 {
		http.Error(w, `{"message":"failure"}`, f.repoKeyStatus)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"key_id": "fixture-key", "key": f.publicKey})
}

func (f *gitHubFake) put(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putStatus != 0 {
		http.Error(w, `{"message":"failure"}`, f.putStatus)
		return
	}
	if secrets, ok := f.env(w, req); ok {
		f.open(w, req, secrets)
	}
}

func (f *gitHubFake) putRepository(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putStatus != 0 {
		http.Error(w, `{"message":"failure"}`, f.putStatus)
		return
	}
	if f.repository == nil {
		f.repository = map[string]string{}
	}
	f.open(w, req, f.repository)
}

// open decrypts the request's sealed secret into secrets under the name
// the path gives it.
func (f *gitHubFake) open(w http.ResponseWriter, req *http.Request, secrets map[string]string) {
	var body struct {
		KeyID          string `json:"key_id"`          //nolint:tagliatelle // GitHub's key
		EncryptedValue string `json:"encrypted_value"` //nolint:tagliatelle // GitHub's key
	}
	raw, _ := io.ReadAll(req.Body)
	sealed, err := func() ([]byte, error) {
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		return base64.StdEncoding.DecodeString(body.EncryptedValue)
	}()
	var plain []byte
	var opened bool
	fips140.WithoutEnforcement(func() { plain, opened = box.OpenAnonymous(nil, sealed, f.public, f.private) })
	if err != nil || body.KeyID != "fixture-key" || !opened {
		http.Error(w, `{"message":"bad secret"}`, http.StatusUnprocessableEntity)
		return
	}
	secrets[chi.URLParam(req, "name")] = string(plain)
	w.WriteHeader(http.StatusCreated)
}

// secret returns the value GitHub holds for env's name.
func (f *gitHubFake) secret(env, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.environments[env][name]
}

// repositorySecret returns the value GitHub holds for the repository's
// secret name.
func (f *gitHubFake) repositorySecret(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.repository[name]
}

// fixtureRepository copies testdata/repo to a new directory and writes the
// fixture root's terraform.tfvars, which a repository never holds.
func fixtureRepository(t *testing.T, tfvars string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, repofiles.FS(t, "internal/devtools/lab/bootstrap/testdata/repo")); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"fixture/aws", "base/aws"} {
		path := filepath.Join(dir, bootstrap.RootsDirectory, root, bootstrap.VariablesFile)
		if err := os.WriteFile(path, []byte(tfvars), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const fixtureTFVars = "bucket = \"" + bucketValue + "\"\nrole = \"" + writerValue + "\"\n"

// harness is one bootstrap command with every fake.
type harness struct {
	runner     *runner
	aws        *awsFake
	github     *gitHubFake
	tools      bootstrap.Tools
	repository string
	directory  string
	env        map[string]string
	// settings are the command's; an empty Directory is directory.
	settings       bootstrap.Settings
	stdout, stderr bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{runner: newRunner(), env: map[string]string{}}
	var awsURL, gitHubURL string
	h.aws, awsURL = newAWSFake(t)
	h.github, gitHubURL = newGitHubFake(t)
	h.repository = fixtureRepository(t, fixtureTFVars)
	h.directory = filepath.Join(t.TempDir(), "bootstrap")
	files := awsFiles(t)
	h.tools = bootstrap.Tools{
		Runner:     h.runner,
		Repository: func() (string, error) { return h.repository, nil },
		Getenv:     func(k string) string { return h.env[k] },
		AWS: func(ctx context.Context, s bootstrap.State) (bootstrap.Backend, error) {
			o := files
			o.Endpoint = awsURL
			return bootstrap.NewAWS(ctx, s, o)
		},
		GitHub: func(tok, repository string) (bootstrap.Secrets, error) {
			return bootstrap.NewGitHub(tok, repository, gitHubURL)
		},
		GH: "gh",
	}
	return h
}

// run runs bootstrap with args, stdin as its input, and the harness's
// directory unless args name one.
func (h *harness) run(t *testing.T, stdin string, args ...string) error {
	t.Helper()
	h.stdout.Reset()
	h.stderr.Reset()
	settings := h.settings
	if settings.Directory == "" {
		settings.Directory = h.directory
	}
	cmd := bootstrap.NewCommand(func(*cobra.Command) (bootstrap.Settings, error) { return settings, nil }, h.tools)
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&h.stdout)
	cmd.SetErr(&h.stderr)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.ExecuteContext(t.Context())
}

// leaks returns each fixture value found in text.
func leaks(text string) []string {
	var found []string
	for _, v := range []string{token, bucketValue, writerValue, accountID, "fixture-secret-key"} {
		if strings.Contains(text, v) {
			found = append(found, v)
		}
	}
	return found
}
