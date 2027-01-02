package hostedchatservices_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const (
	token   = "the-services-real-token"
	channel = "C0LIVE"
	member  = "U0ADA"
	name    = "Ada Example"
)

var errRefused = errors.New("the service answered refused")

// service is a chat service whose channel holds left messages, and which
// events tells what the run did in which order.
type service struct {
	events *[]string
	left   int
	// refuses names the calls that fail.
	refuses map[string]bool
	// unlicensed is why the service has nothing to run against.
	unlicensed string
	// channel is the one the service makes for the run, and closes has the
	// session end something.
	channel string
	closes  bool
}

func (s *service) Spec() hostedchatservices.Spec {
	return hostedchatservices.Spec{Name: "talk", Prerequisites: []hostedchatservices.Prerequisite{
		{Env: "LAB_TALK_TOKEN", Setting: "CHAT_TALK_TOKEN"}, {Env: "LAB_TALK_CHANNEL_ID", Setting: "CHAT_TALK_CHANNEL_ID"},
	}, Leaves: "messages"}
}

func (s *service) did(what string) error {
	*s.events = append(*s.events, what)
	if s.refuses[what] {
		return errRefused
	}
	return nil
}

func (s *service) Check(_ context.Context, h hostedchatservices.Host) (hostedchatservices.Target, error) {
	if s.unlicensed != "" {
		return hostedchatservices.Target{}, fmt.Errorf("%w: %s", hostedchatservices.ErrSkipped, s.unlicensed)
	}
	return hostedchatservices.Target{
		Workspace: chatlive.Workspace{ID: "T0TEST", Name: "Test workspace"}, Channel: h.Getenv("LAB_TALK_CHANNEL_ID"), Member: member,
		Identifiers: []evidence.Identifier{{Key: "member", Value: member}, {Key: "workspace", Value: "T0TEST"}},
		Names:       []evidence.Identifier{{Key: "member name", Value: name}},
	}, s.did("check")
}

func (s *service) Open(_ context.Context, h hostedchatservices.Host, _ hostedchatservices.Target) (hostedchatservices.Session, error) {
	if h.Directory == "" {
		return hostedchatservices.Session{}, errRefused
	}
	r := chi.NewRouter()
	r.Get(chatlive.WorkspacePath, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"T0TEST"}`) })
	session := hostedchatservices.Session{Relay: r, Channel: s.channel}
	if s.channel != "" {
		h.Identifier(s.channel, "channel")
	}
	if s.closes {
		session.Close = func(context.Context) error { return s.did("close") }
	}
	return session, s.did("open")
}

func (s *service) Clean(context.Context, hostedchatservices.Host) (int, error) {
	n := s.left
	s.left = 0
	return n, s.did("clean")
}

// docker is the run's Docker services, which exist once their journal does.
type docker struct {
	*service

	chat *deployment.Chat
}

func (d docker) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return testinfrastructure.Prerequisites{TerraformVersion: "1.2.3"}, d.did("docker preflight")
}

func (d docker) Up(_ context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	if d.refuses["docker journal"] {
		return journal.Deployment{}, errRefused
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, journal.File), journal.Deployment{Owner: r.Owner}); err != nil {
		return journal.Deployment{}, err
	}
	return journal.Deployment{Owner: r.Owner}, d.did("docker up")
}

func (d docker) Attach(_ context.Context, r testinfrastructure.Run, j journal.Deployment) (deployment.Manifest, error) {
	id := strings.Repeat("a", 64)
	return deployment.Manifest{
		Schema: deployment.Schema, Owner: j.Owner, CapabilityProfile: r.Suite.ID(), DeployedOn: capabilityprofile.InfrastructureHostedChatServices,
		Services: &deployment.Services{
			CapabilityProfile: r.Suite.ID(), Postgres: deployment.Postgres{Container: id, DSN: "postgres://127.0.0.1:5432/infraweave"},
			ObjectStore: deployment.ObjectStore{Container: id, Endpoint: "http://127.0.0.1:9000"},
			Gitea:       deployment.Gitea{Container: id, URL: "https://127.0.0.1:3000", CAFile: "/lab/ca.pem"},
		},
		Chat: d.chat,
	}, d.did("docker attach")
}

func (d docker) Diagnostics(context.Context, testinfrastructure.Run) error {
	return d.did("diagnostics")
}

func (d docker) Down(_ context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Owner: r.Owner, Passed: true}, d.did("docker down")
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// run is a chat run of the tests, whose commands it answers itself.
type run struct {
	t        *testing.T
	p        *hostedchatservices.Provisioner
	service  *service
	events   []string
	env      []string
	o        acceptancerun.Options
	out      strings.Builder
	tested   command.Spec
	manifest *deployment.Manifest
	relay    *chatlive.Relay
	// fails makes the gherkin feature scenarios fail.
	fails bool
}

func newRun(t *testing.T) *run {
	t.Helper()
	r := &run{t: t, env: []string{"PATH=/bin", "LAB_TALK_TOKEN=" + token, "LAB_TALK_CHANNEL_ID=" + channel, "GITHUB_ACTIONS=true"}}
	r.service = &service{events: &r.events, left: 2, refuses: map[string]bool{}}
	r.p = hostedchatservices.New(hostedchatservices.Settings{Service: "talk"}, "/", hostedchatservices.MustRegistry(r.service))
	r.p.Environ = func() []string { return r.env }
	r.p.Docker = func(chat *deployment.Chat) testinfrastructure.Provisioner { return docker{r.service, chat} }
	r.o = acceptancerun.Options{
		Suite: capabilityprofile.Definition{
			HostingEnvironment: capabilityprofile.HostingEnvironmentLocalMachine, Name: "chat-service-integration", Target: capabilityprofile.TargetProcess,
			ProvisionedTestInfrastructure: capabilityprofile.InfrastructureHostedChatServices, GherkinPlacement: "chat-service-integration", GherkinFeaturePath: "features",
		},
		Platform: capabilityprofile.InfrastructureHostedChatServices, Root: t.TempDir(), Directory: t.TempDir(), Environ: r.env,
	}
	return r
}

// Start answers git and go; go test prints and keeps what a server's log and
// answers hold of the service.
func (r *run) Start(s command.Spec) (command.Process, error) {
	p := &process{done: make(chan struct{})}
	defer close(p.done)
	switch {
	case slices.Contains(s.Args, "rev-parse"):
		_, _ = io.WriteString(s.Stdout, strings.Repeat("0", 40))
	case slices.Contains(s.Args, "list"):
		_, _ = io.WriteString(s.Stdout, "v1.23.0\n")
	case s.Args[0] == "test":
		r.tested = s
		r.events = append(r.events, "test")
		var cucumber, manifest string
		for _, kv := range s.Env {
			if v, ok := strings.CutPrefix(kv, acceptancerun.EnvCucumber+"="); ok {
				cucumber = v
			}
			if v, ok := strings.CutPrefix(kv, deployment.EnvManifest+"="); ok {
				manifest = v
			}
		}
		// Not Read, which refuses every file on Windows: it has no owner-only mode.
		raw, err := repofiles.Read(r.t, manifest)
		if err != nil {
			return nil, err
		}
		m, err := deployment.Decode(raw)
		if err != nil {
			return nil, err
		}
		r.manifest, r.relay = m, chatlive.New(m.Chat.RelayURL)
		if w, err := r.relay.Workspace(r.t.Context()); err != nil || w.ID != "T0TEST" {
			r.t.Errorf("the relay answers %+v, %v", w, err)
		}
		_, _ = io.WriteString(s.Stdout, "posted to "+channel+" as "+member[:2])
		_, _ = io.WriteString(s.Stdout, member[2:]+" ("+name+")\nthe last line names T0TEST")
		if err := os.WriteFile(
			cucumber,
			[]byte(`[{"uri": "features/a.feature", "elements": [{"type": "scenario", "name": "`+name+`", "steps": [{"result": {"status": "passed"}}]}]}]`),
			0o600,
		); err != nil {
			return nil, err
		}
		if r.fails {
			p.err = &command.ExitError{Code: 1}
		}
	}
	return p, nil
}

func (r *run) suite() (journal.Result, error) {
	l := acceptancerun.Lab{Commands: r, Go: "go", Git: "git", Out: &r.out, Progress: evidence.NewProgress(&r.out, &evidence.Redactor{})}
	return r.p.RunSuite(r.t.Context(), l, r.o)
}

func (r *run) cleanup() (journal.Cleanup, hostedchatservices.Cleanup) {
	r.t.Helper()
	var c journal.Cleanup
	var chat hostedchatservices.Cleanup
	if err := errors.Join(journal.ReadJSON(filepath.Join(r.o.Directory, journal.CleanupFile), &c), json.Unmarshal(c.Chat, &chat)); err != nil {
		r.t.Fatal(err)
	}
	return c, chat
}

// publishes checks that no file of the run and no line of its log holds what
// the run keeps to itself.
func (r *run) publishes() {
	r.t.Helper()
	published := map[string]string{}
	var log strings.Builder
	for line := range strings.Lines(r.out.String()) {
		if !strings.HasPrefix(line, "::add-mask::") {
			log.WriteString(line)
		}
	}
	published["the log"] = log.String()
	files := repofiles.FS(r.t, r.o.Directory)
	if err := fs.WalkDir(files, ".", func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(files, path)
		published[path] = string(raw)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	if len(published) < 5 {
		r.t.Errorf("the run left only %d files", len(published))
	}
	for where, text := range published {
		for _, private := range []string{token, channel, member, "T0TEST", name} {
			if strings.Contains(text, private) {
				r.t.Errorf("%s holds %s: %s", where, private, text)
			}
		}
	}
}

func TestUnitAChatRunPostsThroughItsRelayAndLeavesNothing(t *testing.T) {
	for _, fails := range []bool{false, true} {
		r := newRun(t)
		r.fails = fails
		result, err := r.suite()
		if (err != nil) != fails || result.Passed == fails || result.ChatService != "talk" || result.Narrowed != nil || result.TerraformVersion != "1.2.3" {
			t.Fatalf("the run ended with %+v, %v", result, err)
		}
		want := []string{"check", "docker preflight", "clean", "open", "docker up", "docker attach", "test", "clean", "docker down"}
		if fails {
			want = slices.Insert(want, 7, "diagnostics")
		}
		if !slices.Equal(r.events, want) {
			t.Errorf("the run did %q, want %q", r.events, want)
		}
		if !slices.Contains(r.tested.Env, acceptancerun.EnvTags+"=(@chat-service-integration) and (@chat-service:talk)") &&
			!strings.Contains(strings.Join(r.tested.Env, "\n"), "@chat-service:talk") {
			t.Errorf("the scenarios are not the service's: %q", r.tested.Env)
		}
		for _, kv := range r.tested.Env {
			if strings.HasPrefix(kv, "LAB_") || strings.Contains(kv, token) {
				t.Errorf("the test process is handed %s", kv)
			}
		}
		if r.manifest.Chat.Service != "talk" || r.manifest.Chat.Channel != channel || r.manifest.Chat.Member != member {
			t.Errorf("the manifest's chat section is %+v", r.manifest.Chat)
		}
		if _, err := r.relay.Workspace(t.Context()); !errors.Is(err, chatlive.ErrRelay) {
			t.Errorf("the relay outlives its run: %v", err)
		}
		if c, chat := r.cleanup(); !c.Passed || chat.Service != "talk" || chat.Error != "" {
			t.Errorf("cleanup.json = %+v, %+v", c, chat)
		}
		var recorded journal.Result
		if err := journal.ReadJSON(
			filepath.Join(r.o.Directory, journal.ResultFile),
			&recorded,
		); err != nil || recorded.ChatService != "talk" || recorded.Passed == fails || recorded.Narrowed != nil ||
			recorded.Cleanup == nil {
			t.Errorf("result.json = %+v, %v", recorded, err)
		}
		if out := r.out.String(); !strings.Contains(out, "::add-mask::"+token+"\n") || !strings.Contains(out, "::add-mask::T0TEST\n") ||
			!strings.Contains(out, "posted to [credential] as [member] (") ||
			!strings.Contains(out, "the last line names [workspace]") ||
			!strings.Contains(out, "deleted 2 messages an earlier run left") {
			t.Errorf("the log is %s", out)
		}
		r.publishes()
	}
}

func TestUnitANarrowedChatRunSaysSo(t *testing.T) {
	r := newRun(t)
	r.o.Tags = "@case:success"
	result, err := r.suite()
	if err != nil || !slices.Equal(result.Narrowed, []string{"tags"}) || !strings.Contains(result.Tags, "@chat-service:talk") || !strings.Contains(result.Tags, "@case:success") {
		t.Errorf("the run ended with %+v, %v", result, err)
	}
}

func TestUnitAChatRunThatCannotStartSaysWhyAndOwnsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*run)
		want   string
		did    []string
	}{
		"no service":      {func(r *run) { r.p.Service = "" }, `chat service "": --chat-service names one of talk`, nil},
		"unknown service": {func(r *run) { r.p.Service = "shout" }, `chat service "shout": --chat-service names one of talk`, nil},
		"no settings":     {func(r *run) { r.env = []string{"PATH=/bin"} }, "talk needs the hosted-chat-services environment's CHAT_TALK_TOKEN, CHAT_TALK_CHANNEL_ID, which are not set", nil},
		"a refused check": {func(r *run) { r.service.refuses["check"] = true }, "the service answered refused", []string{"check"}},
		"no Docker":       {func(r *run) { r.service.refuses["docker preflight"] = true }, "the Docker services: the service answered refused", []string{"check", "docker preflight"}},
		"no deletion":     {func(r *run) { r.service.refuses["clean"] = true }, "remove what an earlier run left: the service answered refused", []string{"check", "docker preflight", "clean"}},
		"no journal":      {func(r *run) { r.service.refuses["docker journal"] = true }, "the Docker services: the service answered refused", []string{"check", "docker preflight", "clean", "open", "clean", "close"}},
		"no opening":      {func(r *run) { r.service.refuses["open"] = true }, "open talk for the run: the service answered refused", []string{"check", "docker preflight", "clean", "open", "clean", "close"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRun(t)
			r.service.closes = true
			c.change(r)
			result, err := r.suite()
			if err == nil || !strings.Contains(err.Error(), c.want) || result.Passed || !strings.Contains(result.Error, c.want) || result.Skipped != "" {
				t.Errorf("the run ended with %+v, %v", result, err)
			}
			if !slices.Equal(r.events, c.did) {
				t.Errorf("the run did %q, want %q", r.events, c.did)
			}
			var recorded journal.Result
			if err := journal.ReadJSON(filepath.Join(r.o.Directory, journal.ResultFile), &recorded); err != nil || recorded.Passed || !strings.Contains(recorded.Error, c.want) {
				t.Errorf("result.json = %+v, %v", recorded, err)
			}
		})
	}
}

func TestUnitAChatRunWhoseMessagesRemainFails(t *testing.T) {
	r := newRun(t)
	r.service.refuses["docker up"] = true
	if _, err := r.suite(); err == nil || !slices.Contains(r.events, "docker down") {
		t.Errorf("services that do not start: %v after %q", err, r.events)
	}
	r = newRun(t)
	r.p.Docker = func(chat *deployment.Chat) testinfrastructure.Provisioner {
		return lateRefusal{docker{r.service, chat}}
	}
	result, err := r.suite()
	if err == nil || result.Passed || !strings.Contains(result.CleanupError, "remove what the run left at talk: the service answered refused") ||
		r.events[len(r.events)-2] != "docker down" {
		t.Errorf("messages that remain: %+v, %v after %q", result, err, r.events)
	}
	if c, chat := r.cleanup(); c.Passed || chat.Error == "" || c.Owner == "" {
		t.Errorf("cleanup.json = %+v, %+v", c, chat)
	}
}

// lateRefusal has the service refuse a deletion once the run is up.
type lateRefusal struct{ docker }

func (l lateRefusal) Up(ctx context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	l.refuses["clean"] = true
	return l.docker.Up(ctx, r)
}

func TestUnitACleanupInAnotherProcessDeletesTheMessagesToo(t *testing.T) {
	r := newRun(t)
	if _, err := r.suite(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.o.Directory, "left.log"), []byte("a killed run's log names T0TEST and "+channel), 0o600); err != nil {
		t.Fatal(err)
	}
	r.events, r.service.left = nil, 5
	other := hostedchatservices.New(hostedchatservices.Settings{}, "/", hostedchatservices.MustRegistry(r.service))
	other.Environ, other.Docker = r.p.Environ, r.p.Docker
	down := testinfrastructure.Run{Directory: r.o.Directory}
	c, err := other.Down(t.Context(), down)
	if err != nil || !c.Passed || !slices.Equal(r.events, []string{"check", "clean", "docker down"}) {
		t.Errorf("Down = %+v, %v after %q", c, err, r.events)
	}
	if _, chat := r.cleanup(); chat.Deleted != 5 || chat.Service != "talk" {
		t.Errorf("cleanup.json's chat section = %+v", chat)
	}
	r.publishes()

	r.env, r.events = []string{"PATH=/bin"}, nil
	if c, err := other.Down(t.Context(), down); !errors.Is(err, hostedchatservices.ErrPrerequisite) || c.Passed || !slices.Equal(r.events, []string{"docker down"}) {
		t.Errorf("Down without the settings = %+v, %v after %q", c, err, r.events)
	}
	if err := journal.WriteJSON(filepath.Join(r.o.Directory, hostedchatservices.RecordFile), map[string]string{"service": "shout"}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Down(t.Context(), down); !errors.Is(err, hostedchatservices.ErrService) {
		t.Errorf("Down of a service there is not = %v", err)
	}
	if _, err := other.Down(t.Context(), testinfrastructure.Run{Directory: t.TempDir()}); !errors.Is(err, hostedchatservices.ErrPlatform) {
		t.Errorf("Down of a directory without a record = %v", err)
	}
}

func TestUnitOnlyARunProvisionsTheChatServices(t *testing.T) {
	r := newRun(t)
	if _, err := r.p.Up(t.Context(), testinfrastructure.Run{}); !errors.Is(err, hostedchatservices.ErrPlatform) || !strings.Contains(err.Error(), "--chat-service <service>") {
		t.Errorf("Up = %v", err)
	}
	if _, err := r.p.Attach(t.Context(), testinfrastructure.Run{}, journal.Deployment{}); !errors.Is(err, hostedchatservices.ErrPlatform) {
		t.Errorf("Attach = %v", err)
	}
	if pre, err := r.p.Preflight(t.Context(), testinfrastructure.Run{}); err != nil || pre.TerraformVersion != "1.2.3" {
		t.Errorf("Preflight = %+v, %v", pre, err)
	}
	if err := r.p.Diagnostics(t.Context(), testinfrastructure.Run{}); err != nil {
		t.Errorf("Diagnostics = %v", err)
	}
}

func TestUnitAChatServiceWithoutALicenceIsSkipped(t *testing.T) {
	r := newRun(t)
	r.service.unlicensed = "the subscription of " + channel + " has ended"
	const want = "the subscription of [credential] has ended"
	result, err := r.suite()
	if err != nil || result.Passed || result.Error != "" || result.Skipped != want || result.ChatService != "talk" || len(r.events) != 0 {
		t.Errorf("the run ended with %+v, %v after %q", result, err, r.events)
	}
	var recorded journal.Result
	if err := journal.ReadJSON(filepath.Join(r.o.Directory, journal.ResultFile), &recorded); err != nil || recorded.Passed || recorded.Skipped != want || recorded.Error != "" {
		t.Errorf("result.json = %+v, %v", recorded, err)
	}
}

func TestUnitAChatRunPostsToTheChannelMadeForIt(t *testing.T) {
	r := newRun(t)
	r.service.channel, r.service.closes = "C0MADE", true
	result, err := r.suite()
	if err != nil || !result.Passed || r.manifest.Chat.Channel != "C0MADE" {
		t.Fatalf("the run ended with %+v, %v in %+v", result, err, r.manifest)
	}
	if want := []string{"check", "docker preflight", "clean", "open", "docker up", "docker attach", "test", "close", "clean", "docker down"}; !slices.Equal(r.events, want) {
		t.Errorf("the run did %q, want %q", r.events, want)
	}
	if !strings.Contains(r.out.String(), "::add-mask::C0MADE\n") {
		t.Errorf("the log can name the channel: %s", r.out.String())
	}
	r.publishes()
}

// A run that is killed while the service opens has no Docker services yet.
func TestUnitACleanupBeforeTheServicesDeletesWhatTheRunLeft(t *testing.T) {
	r := newRun(t)
	if err := journal.WriteJSON(filepath.Join(r.o.Directory, hostedchatservices.RecordFile), map[string]string{"service": "talk"}); err != nil {
		t.Fatal(err)
	}
	c, err := r.p.Down(t.Context(), testinfrastructure.Run{Directory: r.o.Directory})
	if err != nil || !c.Passed || !slices.Equal(r.events, []string{"check", "clean"}) {
		t.Errorf("Down = %+v, %v after %q", c, err, r.events)
	}
}
