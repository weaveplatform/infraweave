package provider_test

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// answer is what the runner's command does: its output, its exit status,
// or -1 for one that never ends, and a start error.
type answer struct {
	stdout, stderr string
	code           int
	startErr       error
}

// runner records the specs it starts and answers each with its answer.
type runner struct {
	mu     sync.Mutex
	specs  []command.Spec
	answer answer
}

func (r *runner) Start(s command.Spec) (command.Process, error) {
	r.mu.Lock()
	r.specs = append(r.specs, s)
	r.mu.Unlock()
	if r.answer.startErr != nil {
		return nil, r.answer.startErr
	}
	_, _ = io.WriteString(s.Stdout, r.answer.stdout)
	_, _ = io.WriteString(s.Stderr, r.answer.stderr)
	p := &process{done: make(chan struct{})}
	if r.answer.code < 0 {
		return p, nil
	}
	if r.answer.code > 0 {
		p.err = &command.ExitError{Code: r.answer.code}
	}
	close(p.done)
	return p, nil
}

type process struct {
	done chan struct{}
	err  error
	once sync.Once
}

func (p *process) Done() <-chan struct{} { return p.done }
func (p *process) Wait() error           { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() {
		select {
		case <-p.done:
		default:
			close(p.done)
		}
	})
	return nil
}

const secret = "lab-secret-0123456789"

func scrubbing() *evidence.Redactor {
	r := &evidence.Redactor{}
	r.Secret(secret, "[redacted]")
	return r
}

func TestUnitCLIBoundsAndScrubsACommand(t *testing.T) {
	t.Run("a command runs within the bound in the provider's environment", func(t *testing.T) {
		r := &runner{answer: answer{stdout: `{"ok":true}`}}
		cli := provider.CLI{Commands: r, Environ: func() []string { return []string{"PATH=/bin", "CLOUD=1"} }}
		var got struct{ OK bool }
		if err := cli.JSON(t.Context(), &got, "cloud", "whoami", "--output", "json"); err != nil || !got.OK {
			t.Fatalf("JSON = %+v, %v", got, err)
		}
		s := r.specs[0]
		if s.Bound != provider.CommandBound || s.Path != "cloud" || strings.Join(s.Args, " ") != "whoami --output json" {
			t.Errorf("spec = %+v", s)
		}
		if strings.Join(s.Env, " ") != "PATH=/bin CLOUD=1" {
			t.Errorf("environment = %v", s.Env)
		}
	})
	t.Run("a failure is scrubbed and names the tool and its verb only", func(t *testing.T) {
		r := &runner{answer: answer{stderr: "NotFound: the key " + secret + " in account-42\n", code: 3}}
		_, stderr, err := provider.CLI{Commands: r, Redactor: scrubbing()}.Run(t.Context(), "cloud", "describe", "account-42")
		if !errors.Is(err, command.ErrExit) || errors.Is(err, provider.ErrUnavailable) {
			t.Fatalf("err = %v, want an exit that is not unavailable", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(stderr, secret) {
			t.Errorf("err = %v, stderr = %q carry the secret", err, stderr)
		}
		if !strings.Contains(err.Error(), "cloud describe exit status 3: NotFound") || !strings.Contains(stderr, "NotFound") {
			t.Errorf("err = %v, stderr = %q", err, stderr)
		}
	})
	t.Run("a long standard error is cut", func(t *testing.T) {
		r := &runner{answer: answer{stderr: strings.Repeat("x", 2000), code: 1}}
		_, _, err := provider.CLI{Commands: r}.Run(t.Context(), "cloud")
		if len(err.Error()) > 600 || !strings.HasPrefix(err.Error(), "cloud exit status 1: xxx") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a refused JSON request is unavailable", func(t *testing.T) {
		r := &runner{answer: answer{code: 1}}
		err := provider.CLI{Commands: r}.JSON(t.Context(), &struct{}{}, "cloud", "list")
		if !errors.Is(err, provider.ErrUnavailable) || err.Error() != "cloud unavailable: cloud list exit status 1" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a malformed JSON answer is unavailable", func(t *testing.T) {
		r := &runner{answer: answer{stdout: "not json"}}
		err := provider.CLI{Commands: r}.JSON(t.Context(), &struct{}{}, "cloud", "list")
		if !errors.Is(err, provider.ErrUnavailable) || !strings.Contains(err.Error(), "cloud list answered malformed JSON") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a tool that cannot start is unavailable", func(t *testing.T) {
		r := &runner{answer: answer{startErr: errors.New("executable " + secret + " not found")}}
		err := provider.CLI{Commands: r, Redactor: scrubbing()}.JSON(t.Context(), &struct{}{}, "cloud", "list")
		if !errors.Is(err, provider.ErrUnavailable) || strings.Contains(err.Error(), secret) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a command that does not answer is unavailable", func(t *testing.T) {
		r := &runner{answer: answer{code: -1}}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err := provider.CLI{Commands: r}.Run(ctx, "cloud", "list")
		if !errors.Is(err, provider.ErrUnavailable) || !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("the process's runner is the default", func(t *testing.T) {
		_, _, err := provider.CLI{}.Run(t.Context(), "infraweave-lab-no-such-tool-0123")
		if !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
	})
}

func keys() []provider.Key {
	return []provider.Key{
		{Name: "account", Pattern: regexp.MustCompile(`^[0-9]{6}$`)},
		{Name: "region", Pattern: regexp.MustCompile(`^[a-z]+-[0-9]$`)},
		{Name: "zone", Pattern: regexp.MustCompile(`^[a-z]$`), Optional: true},
		{Name: "unpatterned"},
	}
}

func TestUnitCheckIdentifiersNamesKeysOnly(t *testing.T) {
	valid := provider.Identifiers{"account": "123456", "region": "north-1", "unpatterned": ""}
	tests := []struct {
		name  string
		ids   provider.Identifiers
		want  string
		value string
	}{
		{"valid without the optional key", valid, "", ""},
		{"valid with the optional key", with(valid, "zone", "a"), "", ""},
		{"a required key missing", without(valid, "account"), "account is missing", ""},
		{"a value malformed", with(valid, "region", "north 1 654321"), "region is malformed", "654321"},
		{"an optional value malformed", with(valid, "zone", "zz-987654"), "zone is malformed", "987654"},
		{"an unknown key", with(valid, "tenant", "secret-tenant-42"), "tenant is not an identifier of this cloud", "secret-tenant-42"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := keys()
			k[3].Pattern = regexp.MustCompile(`^$`)
			err := provider.CheckIdentifiers(k, tt.ids)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("CheckIdentifiers = %v", err)
				}
				return
			}
			if !errors.Is(err, provider.ErrIdentifiers) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("CheckIdentifiers = %v, want %q", err, tt.want)
			}
			for _, v := range append([]string{tt.value}, "123456", "north-1") {
				if v != "" && strings.Contains(err.Error(), v) {
					t.Errorf("CheckIdentifiers = %v names the value %q", err, v)
				}
			}
		})
	}
	t.Run("a key without a pattern refuses every value", func(t *testing.T) {
		if err := provider.CheckIdentifiers(keys(), valid); err == nil || !strings.Contains(err.Error(), "unpatterned is malformed") {
			t.Errorf("CheckIdentifiers = %v", err)
		}
	})
}

func with(ids provider.Identifiers, k, v string) provider.Identifiers {
	out := provider.Identifiers{k: v}
	for key, value := range ids {
		if key != k {
			out[key] = value
		}
	}
	return out
}

func without(ids provider.Identifiers, k string) provider.Identifiers {
	out := provider.Identifiers{}
	for key, value := range ids {
		if key != k {
			out[key] = value
		}
	}
	return out
}

// named is a provider of nothing but its ID.
type named struct {
	provider.Provider
	id string
}

func (n named) ID() string { return n.id }

func TestUnitRegistryRefusesAnUnregisteredCloud(t *testing.T) {
	var r provider.Registry
	if _, err := r.Lookup("north"); !errors.Is(err, provider.ErrUnregistered) {
		t.Errorf("Lookup on an empty registry = %v", err)
	}
	r.Register(named{id: "north"})
	r.Register(named{id: "east"})
	if got, err := r.Lookup("north"); err != nil || got.ID() != "north" {
		t.Errorf("Lookup(north) = %v, %v", got, err)
	}
	_, err := r.Lookup("west")
	if !errors.Is(err, provider.ErrUnregistered) || !strings.Contains(err.Error(), `"west" (registered: east, north)`) {
		t.Errorf("Lookup(west) = %v", err)
	}
	if got := strings.Join(r.IDs(), ","); got != "east,north" {
		t.Errorf("IDs = %s", got)
	}
}

func TestUnitClusterStatesNameThemselves(t *testing.T) {
	for state, want := range map[provider.ClusterState]string{
		provider.ClusterAbsent: "absent", provider.ClusterNotReady: "not ready", provider.ClusterReady: "ready", 7: "ClusterState(7)",
	} {
		if state.String() != want {
			t.Errorf("%d = %s, want %s", int(state), state, want)
		}
	}
}
