package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// capturesRoot is absolute, so that the harness, which takes paths
// relative to this package, and test/repofiles, which takes them relative
// to the module root, read the same directory.
var capturesRoot = func() string {
	abs, err := filepath.Abs(filepath.Join(harness.RepoRoot, "test", "fixtures", "captures"))
	if err != nil {
		panic(err)
	}
	return abs
}()

// captureEntries reads the capture records of the open-questions register.
//
// ref: report 30
func captureEntries(t *testing.T) map[string]bool {
	t.Helper()
	data, err := repofiles.Read(t, "docs/data/open-questions.json")
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		Records []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"records"`
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, r := range reg.Records {
		if r.Kind == "capture" {
			out[r.ID] = true
		}
	}
	if len(out) == 0 {
		t.Fatal("the register has no capture records")
	}
	return out
}

// awaited are the captures features stand in for until each is
// recorded, by the features that assert the choices made meanwhile: a
// capture whose question spans two operations, such as import and
// rollback, names the feature of each. TestAccCaptures runs each one
// missing from the fixtures as a skipped subtest, so a run names what it
// still waits for.
var awaited = map[string][]string{
	"C10": {"runs/lifecycle.feature"},
	"C17": {"runs/terraform.feature"},
	"C34": {"runs/lifecycle.feature"},
	"C36": {"runs/lifecycle.feature"},
	"C39": {"runs/lifecycle.feature"},
	"C42": {"runs/lifecycle.feature"},
	"C44": {"runs/lifecycle.feature"},
	"C72": {"vcs/feedback.feature#The checkout label preserves the integration source behavior when useGitCheckout is false"},
	"C75": {"vcs/feedback.feature#Labelled plans recover one masked comment per run and follow current shared heads"},
	"C76": {"vcs/webhooks.feature#GitHub repository and owner rename events repoint only their integration without changing local tenancy"},
	"C79": {"vcs/feedback.feature#Signed GitHub check buttons create fresh runs without promoting source pointers"},
	"C80": {
		"vcs/webhooks.feature#An admin recovers failed GitLab processing and preserves both active and ended runs",
		"vcs/feedback.feature#Native individual checks follow real proposed and tracked plans and honor both options",
	},
	"C285": {"vcs/feedback.feature#A real GitLab push posts the admitted run and failed checks for every capped stack"},
	"C98":  {"runs/terraform.feature"},
	"C101": {"runs/terraform.feature"},
	"C102": {"runs/terraform.feature"},
	"C103": {"runs/terraform.feature"},
	"C104": {"runs/terraform.feature"},
	"C105": {"state/backend.feature"},
	"C106": {"state/external_access.feature"},
	"C107": {"state/import.feature"},
	"C108": {"state/urls.feature"},
	"C109": {"state/import.feature", "state/rollback.feature"},
	"C110": {"state/rollback.feature", "state/retention.feature"},
	"C111": {"state/backend.feature"},
	"C112": {"state/import.feature"},
	"C113": {"vendors/terragrunt.feature", "state/terragrunt_units.feature"},
	"C114": {"state/terragrunt_units.feature"},
}

// TestAccCaptures replays every capture's calls against infraweave serve on
// a database of its own. A failure is a parity bug in infraweave, named by
// its capture.
func TestAccCaptures(t *testing.T) {
	captures, err := harness.LoadCaptures(capturesRoot, captureEntries(t))
	if err != nil {
		t.Fatal(err)
	}
	replayers, subsetReplayers := captureReplayRegistry(t)
	if err := validateCaptureReplayers(captures, replayers); err != nil {
		t.Fatal(err)
	}
	if err := validateCaptureSubsetReplayers(captures, subsetReplayers); err != nil {
		t.Fatal(err)
	}
	for _, c := range captures {
		if slices.Contains(policyToolingCaptures, c.Name) {
			t.Run(c.Name+"/recorded", func(t *testing.T) { checkPolicyToolingCapture(t, c.Name) })
		}
		if slices.Contains(policyCaptures, c.Name) {
			t.Run(c.Name+"/recorded", func(t *testing.T) { checkPolicyCapture(t, c.Name) })
		}
	}
	bin, err := harness.Binary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DockerReachable(t.Context()); err != nil {
		if os.Getenv(harness.EnvRequireDocker) == "1" {
			t.Fatalf("%s=1, and no Docker daemon answers: %v", harness.EnvRequireDocker, err)
		}
		t.Skipf("the server needs PostgreSQL: %v", err)
	}
	cover, _ := harness.CoverDir(t)
	deps := &deps.Dependencies{Migrate: func(ctx context.Context, dsn string) error {
		return harness.Migrate(ctx, bin, cover, dsn)
	}}
	t.Cleanup(func() {
		if err := deps.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	db, err := deps.Postgres(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	config, err := harness.ServerConfig(db.DSN, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := harness.StartServer(t.Context(), bin, t.TempDir(), cover, "all", config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := srv.Stop(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	api, _, err := harness.Authenticated(t.Context(), db, "http://"+srv.API, harness.Home)
	if err != nil {
		t.Fatal(err)
	}
	real, replayed, subsets := 0, 0, 0
	recorded := map[string]bool{}
	for _, c := range captures {
		recorded[c.Meta.Entry] = true
		if !c.Meta.Example {
			real++
		}
		t.Run(c.Name, func(t *testing.T) {
			if c.ReplaySubset != "" {
				executed := subsetReplayers[c.ReplaySubset](t, api)
				if err := c.CheckSubset(executed); err != nil {
					t.Fatal(err)
				}
				if !t.Failed() {
					subsets++
				}
				for _, ptr := range slices.Sorted(maps.Keys(c.Handoffs)) {
					h := c.Handoffs[ptr]
					if h.Classification != "rest" {
						t.Logf("%s %s: %s; owner %s; %s", c.Name, ptr, h.Classification, h.Owner, h.Detail)
					}
				}
				return
			}
			if c.ReplayWith != "" {
				run, ok := replayers[c.ReplayWith]
				if !ok {
					t.Fatalf("capture %s names unknown REST replayer %q", c.Name, c.ReplayWith)
				}
				run(t, api)
				if !t.Failed() {
					replayed++
				}
				return
			}
			if c.ReplayAfter != "" {
				t.Skipf("recorded evidence verified; REST replay awaits %s", c.ReplayAfter)
			}
			for i, call := range c.Calls {
				if err := harness.Replay(t.Context(), api, call); err != nil {
					t.Errorf("%s call %d: %v", c.Name, i+1, err)
				}
			}
			if !t.Failed() {
				replayed++
			}
		})
	}
	for _, id := range slices.Sorted(maps.Keys(awaited)) {
		if !recorded[id] {
			t.Run(id, func(t *testing.T) {
				t.Skipf("not recorded; %s the choices made until it is", asserting(awaited[id]))
			})
		}
	}
	deferred, handoffs := 0, 0
	for _, c := range captures {
		if c.ReplayAfter != "" {
			deferred++
		}
		for _, h := range c.Handoffs {
			if h.Classification != "rest" {
				handoffs++
			}
		}
	}
	t.Logf(
		"loaded %d captures (%d real); completed %d full REST replays; executed %d REST subsets; %d captures await REST implementation; %d assertion handoffs remain",
		len(captures),
		real,
		replayed,
		subsets,
		deferred,
		handoffs,
	)
}

// asserting names the features that assert an awaited capture's choices,
// as the subject of "assert".
func asserting(features []string) string {
	if len(features) == 1 {
		return features[0] + " asserts"
	}
	return strings.Join(features[:len(features)-1], ", ") + " and " + features[len(features)-1] +
		" assert"
}

// TestUnitAwaitedCaptures holds each awaited capture to a capture record
// of the register and at least one feature, each of which exists.
func TestUnitAwaitedCaptures(t *testing.T) {
	entries := captureEntries(t)
	for id, features := range awaited {
		if !entries[id] {
			t.Errorf("%s is no capture record of the register", id)
		}
		if len(features) == 0 {
			t.Errorf("%s awaits with no feature", id)
		}
		for _, feature := range features {
			path, scenario, _ := strings.Cut(feature, "#")
			data, err := repofiles.Read(t, filepath.Join("test/acceptance/features", path))
			if err != nil {
				t.Errorf("%s awaits with %s: %v", id, feature, err)
				continue
			}
			content := strings.ReplaceAll(string(data), "\r\n", "\n")
			if scenario != "" && !strings.Contains(content, "Scenario: "+scenario+"\n") && !strings.Contains(content, "Scenario Outline: "+scenario+"\n") {
				t.Errorf("%s awaits a missing scenario: %s", id, feature)
			}
		}
	}
	for features, want := range map[string]string{
		"state/urls.feature": "state/urls.feature asserts",
		"state/import.feature,state/rollback.feature": "state/import.feature and " +
			"state/rollback.feature assert",
	} {
		if got := asserting(strings.Split(features, ",")); got != want {
			t.Errorf("asserting(%s) = %q, want %q", features, got, want)
		}
	}
}

// TestUnitCaptureRedaction holds the checked-in fixtures, and planted leaks
// of each kind, to the redaction rules. The planted values are assembled
// here rather than committed, so no credential-shaped string sits in the
// repository for a secret scanner to report.
func TestUnitCaptureRedaction(t *testing.T) {
	found, err := harness.Leaks(capturesRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("the capture fixtures leak %s", f)
	}
	jwtPart := "eyJ" + strings.Repeat("hbGciOiJSUzI1NiJ9", 2)
	for _, tc := range []struct {
		name, content, want string
	}{
		{"jwt", `{"token": "` + jwtPart + "." + jwtPart + `.c2lnbmF0dXJl"}`, "a JWT"},
		{"aws", "aws_access_key_id = AKIA" + "ABCDEFGHIJKLMNOP", "an AWS access key"},
		{"pem", "-----BEGIN RSA " + "PRIVATE KEY-----", "a private key block"},
		{"secret", `"apiKeySecret": "` + strings.Repeat("0123456789abcdef", 2) + `"`, "an API key secret"},
		{"mail", "owner: someone@" + "spacelift.io", "an e-mail address outside example.com"},
		{"clean", "owner: someone@example.com\ntoken: <redacted>\nid: AKIA-shaped but short", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(
				filepath.Join(dir, "response.json"),
				[]byte(tc.content),
				0o600,
			); err != nil {
				t.Fatal(err)
			}
			found, err := harness.Leaks(dir)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want == "" && len(found) > 0:
				t.Errorf("a clean file leaks: %q", found)
			case tc.want != "" && !containsSuffix(found, ": "+tc.want):
				t.Errorf("found %q, want %s", found, tc.want)
			}
		})
	}
}

func containsSuffix(found []string, suffix string) bool {
	for _, f := range found {
		if strings.HasSuffix(f, suffix) {
			return true
		}
	}
	return false
}

// TestUnitLoadCaptures holds a capture directory to the layout: every file
// present, both YAML files strict, and the entry a register record.
func TestUnitLoadCaptures(t *testing.T) {
	captures, err := harness.LoadCaptures(capturesRoot, captureEntries(t))
	if err != nil || len(captures) == 0 || captures[0].Name != harness.ExampleCapture {
		t.Fatalf("LoadCaptures = %v, %v", captures, err)
	}
	example, err := fs.ReadDir(repofiles.FS(t, filepath.Join(capturesRoot, harness.ExampleCapture)), ".")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := repofiles.Read(t, filepath.Join(capturesRoot, harness.ExampleCapture, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	meta, expect := read(harness.MetaFile), read(harness.ExpectFile)
	asReal := strings.Replace(
		strings.Replace(meta, "entry: C0", "entry: C7", 1),
		"example: true",
		"example: false",
		1,
	)
	const real = "real-capture"
	for _, tc := range []struct {
		name, dir string
		files     map[string]string
		want      string
	}{
		{"unknown meta key", harness.ExampleCapture, map[string]string{harness.MetaFile: meta + "notes: hello\n"}, "field notes not found"},
		{"unknown expect key", harness.ExampleCapture, map[string]string{harness.ExpectFile: expect + "extra: 1\n"}, "field extra not found"},
		{"entry not a register ID", real, map[string]string{harness.MetaFile: strings.Replace(asReal, "entry: C7", "entry: "+real, 1)}, "is not a register ID"},
		{"real capture marked example", real, map[string]string{harness.MetaFile: strings.Replace(meta, "entry: C0", "entry: C7", 1)}, "only example is the example"},
		{"example not marked example", harness.ExampleCapture, map[string]string{harness.MetaFile: asReal}, "only example is the example"},
		{"entry not in the register", real, map[string]string{harness.MetaFile: strings.Replace(asReal, "C7", "C99999", 1)}, "no capture record"},
		{"directory name", "Real_Capture", nil, "lower-case words joined by hyphens"},
		{"directory not its replayer", real, map[string]string{harness.MetaFile: asReal, harness.ExpectFile: "replayWith: policy-timestamps\nobserved:\n  /data/stack: null\n"}, `not named for its replayer "policy-timestamps"`},
		{"bad date", harness.ExampleCapture, map[string]string{harness.MetaFile: strings.Replace(meta, "2026-11-05", "05/11/2026", 1)}, "captured"},
		{"bad hash", harness.ExampleCapture, map[string]string{harness.MetaFile: strings.Replace(meta, "sha256:1fc7", "sha1:1fc7", 1)}, "introspection"},
		{"no calls", harness.ExampleCapture, map[string]string{harness.ExpectFile: "calls: []\n"}, "no calls"},
		{"deferral without observations", harness.ExampleCapture, map[string]string{harness.ExpectFile: "replayAfter: issue\n"}, "no calls"},
		{"observations without deferral", harness.ExampleCapture, map[string]string{harness.ExpectFile: "observed:\n  /data/stack: null\n"}, "no calls"},
		{"calls with deferral", harness.ExampleCapture, map[string]string{harness.ExpectFile: expect + "replayAfter: issue\n"}, "cannot defer"},
		{"stateful without observations", "policy-timestamps", map[string]string{harness.MetaFile: asReal, harness.ExpectFile: "replayWith: policy-timestamps\n"}, "no calls"},
		{"calls with stateful replayer", "policy-timestamps", map[string]string{harness.MetaFile: asReal, harness.ExpectFile: expect + "replayWith: policy-timestamps\n"}, "cannot mix"},
		{"stateful and deferral", "policy-timestamps", map[string]string{harness.MetaFile: asReal, harness.ExpectFile: "replayWith: policy-timestamps\nreplayAfter: issue\nobserved:\n  /data/stack: null\n"}, "cannot mix"},
		{"observation mismatch", harness.ExampleCapture, map[string]string{harness.ExpectFile: "replayAfter: issue\nobserved:\n  /data/stack: wrong\n"}, "observed"},
		{"observation pointer missing", harness.ExampleCapture, map[string]string{harness.ExpectFile: "replayAfter: issue\nobserved:\n  /data/missing: null\n"}, "observed"},
		{"observation pointer invalid", harness.ExampleCapture, map[string]string{harness.ExpectFile: "replayAfter: issue\nobserved:\n  data: null\n"}, "observed"},
		{"bad method", harness.ExampleCapture, map[string]string{harness.ExpectFile: strings.Replace(expect, "method: GET", "method: FETCH", 1)}, "method"},
		{"relative path", harness.ExampleCapture, map[string]string{harness.ExpectFile: strings.Replace(expect, "path: /api", "path: api", 1)}, "does not start with /"},
		{"bad status", harness.ExampleCapture, map[string]string{harness.ExpectFile: strings.Replace(expect, "status: 404", "status: 999", 1)}, "status 999"},
		{"unregistered problem", harness.ExampleCapture, map[string]string{harness.ExpectFile: strings.Replace(expect, "problem: not-found", "problem: teapot", 1)}, "teapot"},
		{"not a pointer", harness.ExampleCapture, map[string]string{harness.ExpectFile: strings.Replace(expect, "/title:", "title:", 1)}, "JSON Pointer"},
		{"response not JSON", harness.ExampleCapture, map[string]string{harness.ResponseFile: "{"}, "not JSON"},
		{"request missing", harness.ExampleCapture, map[string]string{harness.RequestFile: ""}, harness.RequestFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.dir)
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			for _, e := range example {
				content, ok := tc.files[e.Name()]
				if !ok {
					content = read(e.Name())
				} else if content == "" {
					continue
				}
				if err := os.WriteFile(
					filepath.Join(dir, e.Name()),
					[]byte(content),
					0o600,
				); err != nil {
					t.Fatal(err)
				}
			}
			_, err := harness.LoadCaptures(filepath.Dir(dir), map[string]bool{"C7": true})
			if !errors.Is(err, harness.ErrCapture) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("LoadCaptures = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestUnitLoadCapturesRefusesSharedEntry keeps one fixture per register
// record, so a renamed copy of a capture cannot count it twice.
func TestUnitLoadCapturesRefusesSharedEntry(t *testing.T) {
	root := t.TempDir()
	example, err := fs.ReadDir(repofiles.FS(t, filepath.Join(capturesRoot, harness.ExampleCapture)), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"first-capture", "second-capture"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatal(err)
		}
		for _, e := range example {
			b, err := repofiles.Read(t, filepath.Join(capturesRoot, harness.ExampleCapture, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if e.Name() == harness.MetaFile {
				b = []byte(strings.Replace(strings.Replace(string(b), "entry: C0", "entry: C7", 1), "example: true", "example: false", 1))
			}
			if err := os.WriteFile(filepath.Join(root, dir, e.Name()), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, err = harness.LoadCaptures(root, map[string]bool{"C7": true})
	if !errors.Is(err, harness.ErrCapture) || !strings.Contains(err.Error(), "entry C7 is also first-capture's") {
		t.Errorf("LoadCaptures = %v, want the shared entry refused", err)
	}
}

// TestUnitReplay checks each assertion against a server that answers a
// known problem, and that a wrong expectation is reported as a parity bug.
func TestUnitReplay(t *testing.T) {
	r := chi.NewRouter()
	r.Post("/api/v1/things", func(w http.ResponseWriter, req *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(req.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "urn:infraweave:problem:already-exists", "status": 409,
			"echo": in["name"], "header": req.Header.Get("X-Test"),
			"items": []any{map[string]any{"a/b": "slash", "c~d": "tilde"}},
		})
	})
	r.Get(
		"/api/v1/text",
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("plain")) },
	)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	client := func(base string) *sdk.Client {
		c, err := sdk.New(base, sdk.WithRetry(sdk.NoRetry))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	api := client(srv.URL)
	call := harness.CaptureCall{
		Method: http.MethodPost, Path: "/api/v1/things",
		Headers: map[string]string{"X-Test": "yes"},
		Body:    map[string]any{"name": "n1"},
		Expect: harness.CaptureExpect{Status: 409, Problem: "already-exists", Body: map[string]any{
			"/status": 409, "/echo": "n1", "/header": "yes",
			"/items/0/a~1b": "slash", "/items/0/c~0d": "tilde",
		}},
	}
	if err := harness.Replay(t.Context(), api, call); err != nil {
		t.Fatalf("Replay = %v", err)
	}
	for name, mutate := range map[string]func(c *harness.CaptureCall){
		"status":  func(c *harness.CaptureCall) { c.Expect.Status = 501 },
		"problem": func(c *harness.CaptureCall) { c.Expect.Problem = "not-found" },
		"no problem": func(c *harness.CaptureCall) {
			*c = harness.CaptureCall{Method: http.MethodGet, Path: "/api/v1/text", Expect: harness.CaptureExpect{Status: 200, Problem: "not-found"}}
		},
		"body value":     func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/status": 500} },
		"missing field":  func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/nope": 1} },
		"index range":    func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/items/5": 1} },
		"index not int":  func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/items/x": 1} },
		"through scalar": func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/status/x": 1} },
		"unencodable":    func(c *harness.CaptureCall) { c.Expect.Body = map[string]any{"/status": func() {}} },
		"not JSON answer": func(c *harness.CaptureCall) {
			*c = harness.CaptureCall{Method: http.MethodGet, Path: "/api/v1/text", Expect: harness.CaptureExpect{
				Status: 200, Body: map[string]any{"/a": 1},
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := call
			mutate(&c)
			if err := harness.Replay(t.Context(), api, c); !errors.Is(err, harness.ErrParity) {
				t.Errorf("Replay = %v, want a parity error", err)
			}
		})
	}
	if err := harness.Replay(t.Context(), api, harness.CaptureCall{
		Method: http.MethodGet, Path: "/api/v1/text", Expect: harness.CaptureExpect{Status: 200},
	}); err != nil {
		t.Errorf("a status-only expectation on a non-JSON answer: %v", err)
	}
	if err := harness.Replay(
		t.Context(),
		client("http://127.0.0.1:0"),
		call,
	); err == nil ||
		errors.Is(err, harness.ErrParity) {
		t.Errorf("an unreachable server: %v", err)
	}
}
