package runnerimage

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// release is one GitHub release as the GraphQL API lists it.
type release struct {
	TagName      string `json:"tagName"`
	IsDraft      bool   `json:"isDraft"`
	IsPrerelease bool   `json:"isPrerelease"`
	PublishedAt  string `json:"publishedAt"`
}

// fakeUpstream stands in for GitHub, its GraphQL API, HashiCorp's
// releases, PyPI and Docker Hub on one chi router.
type fakeUpstream struct {
	t  *testing.T
	mu sync.Mutex
	// seen is each request as "METHOD path", and auth each request's
	// Authorization header by path.
	seen []string
	auth map[string]string
	// pages are each repository's release pages, keyed owner/name: page
	// i+1 follows the cursor "page-<i+1>". stuck makes every page after
	// the first end on the cursor it was asked for.
	pages map[string][][]release
	stuck bool
	// errors, when set, is the GraphQL response's errors.
	errors any
	// ansible is ansible-core's releases on PyPI, and wheels each
	// name/version's urls.
	ansible map[string][]map[string]any
	wheels  map[string][]map[string]any
	// files are the checksum files by path, and alpine the tag names
	// Docker Hub lists.
	files  map[string]string
	alpine []string
	// statuses are answered, in turn, to the requests of a path before
	// it is served; "/graphql?owner/name" names one repository's queries.
	statuses map[string][]int
	// slept is every wait of the Upstream.
	slept []time.Duration
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	return &fakeUpstream{
		t: t, auth: map[string]string{}, pages: map[string][][]release{},
		ansible: map[string][]map[string]any{}, wheels: map[string][]map[string]any{},
		files: map[string]string{}, statuses: map[string][]int{},
	}
}

// upstream starts the fake and returns an Upstream of it with token. Each
// service has a base URL of its own below the one server, so a request
// the Upstream sends to the wrong service is not served, and a token sent
// beyond the GitHub API's base URL shows on the other services' requests.
// The services' routes see the path below their base URL.
func (f *fakeUpstream) upstream(token string) Upstream {
	f.t.Helper()
	services := map[string]func(chi.Router){
		"/api.github.com": func(r chi.Router) { r.Post("/graphql", f.graphql) },
		"/github.com": func(r chi.Router) {
			r.Get("/{owner}/{repo}/releases/download/{tag}/{file}", f.file)
		},
		"/releases.hashicorp.com": func(r chi.Router) { r.Get("/terraform/{version}/{file}", f.file) },
		"/pypi.org": func(r chi.Router) {
			r.Get("/pypi/{name}/json", f.project)
			r.Get("/pypi/{name}/{version}/json", f.wheelsOf)
		},
		"/hub.docker.com": func(r chi.Router) { r.Get("/v2/repositories/library/alpine/tags", f.tags) },
	}
	root := chi.NewRouter()
	for base, routes := range services {
		sub := chi.NewRouter()
		sub.Use(f.record)
		routes(sub)
		root.Mount(base, http.StripPrefix(base, sub))
	}
	srv := httptest.NewServer(root)
	f.t.Cleanup(srv.Close)
	return Upstream{
		Client: srv.Client(), GitHubAPI: srv.URL + "/api.github.com", GitHub: srv.URL + "/github.com",
		HashiCorp: srv.URL + "/releases.hashicorp.com", PyPI: srv.URL + "/pypi.org", DockerHub: srv.URL + "/hub.docker.com",
		Token: token, Sleep: func(d time.Duration) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.slept = append(f.slept, d)
		},
	}
}

// record notes each request and answers it with the next status queued
// for its path, if any.
func (f *fakeUpstream) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.Path)
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		if r.Header.Get("User-Agent") != "infraweave-runner-image-updater" {
			f.t.Errorf("%s: User-Agent %q", r.URL.Path, r.Header.Get("User-Agent"))
		}
		key := r.URL.Path
		if r.URL.Path == "/graphql" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var q query
			_ = json.Unmarshal(raw, &q)
			key += "?" + q.Variables.Owner + "/" + q.Variables.Name
		}
		if queued := f.statuses[key]; len(queued) > 0 {
			f.statuses[key] = queued[1:]
			f.mu.Unlock()
			w.WriteHeader(queued[0])
			return
		}
		f.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

type query struct {
	Query     string `json:"query"`
	Variables struct {
		Owner string  `json:"owner"`
		Name  string  `json:"name"`
		After *string `json:"after"`
	} `json:"variables"`
}

func (f *fakeUpstream) graphql(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/json" {
		f.t.Errorf("graphql: Content-Type %q", r.Header.Get("Content-Type"))
	}
	var q query
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Query != releasesQuery {
		f.t.Errorf("graphql: %v: query %q", err, q.Query)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errors != nil {
		writeJSON(f.t, w, map[string]any{"errors": f.errors})
		return
	}
	pages := f.pages[q.Variables.Owner+"/"+q.Variables.Name]
	page := 0
	if q.Variables.After != nil {
		_, _ = fmt.Sscanf(*q.Variables.After, "page-%d", &page)
	}
	nodes := []release{}
	if page < len(pages) {
		nodes = pages[page]
	}
	var end any
	switch {
	case f.stuck && q.Variables.After != nil:
		end = *q.Variables.After
	case page+1 < len(pages) || f.stuck:
		end = fmt.Sprintf("page-%d", page+1)
	}
	writeJSON(f.t, w, map[string]any{"data": map[string]any{"repository": map[string]any{"releases": map[string]any{
		"nodes":    nodes,
		"pageInfo": map[string]any{"hasNextPage": page+1 < len(pages) || f.stuck, "endCursor": end},
	}}}})
}

func (f *fakeUpstream) project(w http.ResponseWriter, r *http.Request) {
	if chi.URLParam(r, "name") != "ansible-core" {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	writeJSON(f.t, w, map[string]any{"releases": f.ansible})
}

func (f *fakeUpstream) wheelsOf(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	urls, ok := f.wheels[chi.URLParam(r, "name")+"/"+chi.URLParam(r, "version")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(f.t, w, map[string]any{"urls": urls})
}

func (f *fakeUpstream) file(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.files[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = io.WriteString(w, body)
}

func (f *fakeUpstream) tags(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("page_size") != "100" || r.URL.Query().Get("ordering") != "last_updated" {
		f.t.Errorf("alpine tags: query %s", r.URL.RawQuery)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	results := make([]map[string]string, len(f.alpine))
	for i, name := range f.alpine {
		results[i] = map[string]string{"name": name}
	}
	writeJSON(f.t, w, map[string]any{"results": results})
}

// requests are the requests the fake served, in order.
func (f *fakeUpstream) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

// sums serves tool's checksum file of version, with sum for both of its
// architectures' files.
func (f *fakeUpstream) sums(tool, version, sum string) {
	path, names := checksumFile(tool, version)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, sum+"  "+name)
	}
	f.files[path] = strings.Join(lines, "\n") + "\n"
}

// checksumFile is the path of tool's checksum file of version and the
// names the images install from.
func checksumFile(tool, version string) (string, []string) {
	switch tool {
	case "terraform":
		return "/terraform/" + version + "/terraform_" + version + "_SHA256SUMS",
			[]string{"terraform_" + version + "_linux_amd64.zip", "terraform_" + version + "_linux_arm64.zip"}
	case "opentofu":
		return "/opentofu/opentofu/releases/download/v" + version + "/tofu_" + version + "_SHA256SUMS",
			[]string{"tofu_" + version + "_linux_amd64.zip", "tofu_" + version + "_linux_arm64.zip"}
	case "terragrunt":
		return "/gruntwork-io/terragrunt/releases/download/v" + version + "/SHA256SUMS",
			[]string{"terragrunt_linux_amd64", "terragrunt_linux_arm64"}
	}
	return "/pulumi/pulumi/releases/download/v" + version + "/pulumi-" + version + "-checksums.txt",
		[]string{"pulumi-v" + version + "-linux-x64.tar.gz", "pulumi-v" + version + "-linux-arm64.tar.gz"}
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Error(err)
	}
}

// dockerFake stands in for the Docker CLI: it records each command and
// answers it with answer, which writes its output.
type dockerFake struct {
	mu     sync.Mutex
	calls  [][]string
	stdins []string
	answer func(args []string, stdout, stderr io.Writer) error
}

func (d *dockerFake) Start(s command.Spec) (command.Process, error) {
	d.mu.Lock()
	d.calls = append(d.calls, append([]string{filepath.Base(s.Path)}, s.Args...))
	if s.Stdin != nil {
		raw, _ := io.ReadAll(s.Stdin)
		d.stdins = append(d.stdins, string(raw))
	}
	answer := d.answer
	d.mu.Unlock()
	var err error
	if answer != nil {
		err = answer(s.Args, orDiscard(s.Stdout), orDiscard(s.Stderr))
	}
	return exited(err), nil
}

// lines are the commands the fake ran, each joined by spaces.
func (d *dockerFake) lines() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.calls))
	for i, c := range d.calls {
		out[i] = strings.Join(c, " ")
	}
	return out
}

// tools are tools rooted at root whose commands d runs, printing to
// stdout.
func (d *dockerFake) tools(root string, stdout io.Writer) image.Tools {
	return image.Tools{Root: root, Runner: d, Docker: "docker", Git: "git", Stdout: stdout, Stderr: io.Discard}
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

type process struct {
	done chan struct{}
	err  error
}

func exited(err error) *process {
	p := &process{done: make(chan struct{}), err: err}
	close(p.done)
	return p
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// wheel is a wheel whose METADATA names name at version.
func wheel(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for file, content := range map[string]string{
		strings.ToLower(name) + "/__init__.py": "",
		strings.ToLower(name) + "-" + version + ".dist-info/METADATA": "Metadata-Version: 2.1\nName: " + name +
			"\nVersion: " + version + "\nSummary: a package\n\nThe description.\n",
	} {
		w, err := z.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// wheelTar is the tar the resolving container writes: each wheel under
// ./, with a file name pip normalises, beside a directory entry.
func wheelTar(t *testing.T, packages map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	if err := w.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range packages {
			if !yield(k) {
				return
			}
		}
	}) {
		raw := wheel(t, name, packages[name])
		file := "./" + strings.ToLower(name) + "-" + packages[name] + "-py3-none-any.whl"
		if err := w.WriteHeader(&tar.Header{Name: file, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(raw))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
