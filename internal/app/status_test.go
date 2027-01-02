package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	operatorapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/heartbeat"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// integrations is an IntegrationHealth that answers of, or err.
type integrations struct {
	of  map[string]health.Health
	err error
}

func (i integrations) Of(_ context.Context, _ kernel.AccountID, kind string, _ ...kernel.ULID) (map[kernel.ULID]health.Health, error) {
	return map[kernel.ULID]health.Health{{}: i.of[kind]}, i.err
}

func TestUnitInstallationStatus(t *testing.T) {
	at, acct := time.Unix(1_700_000_000, 0), kernel.NewAccountID()
	server := heartbeat.Process{
		ID: kernel.NewULID(), Mode: "serve", Version: "1.2.0", Commit: "abc", StartedAt: at, SeenAt: at.Add(time.Minute),
		Checks: []observe.Result{{Name: "objectstore", Status: observe.CheckDegraded, Error: "no answer"}, {Name: "postgres", Status: observe.CheckOK}},
	}
	other := server
	other.Commit = "def"
	processes := []heartbeat.Process{server, server}
	p := Platform{
		Queues:    fakeStats{stats: []queue.Stat{{Queue: queue.Default, Visible: 2, InFlight: 3, Dead: 4, Oldest: 90 * time.Second}}},
		Processes: func(context.Context) ([]heartbeat.Process, error) { return processes, nil },
		Dependencies: integrations{of: map[string]health.Health{
			"objectstore": {Status: health.Failing, LastSuccess: &at, LastFailure: &at, Code: "503", Message: "busy"},
			"kek":         {Status: health.Unknown}, "signer": {Status: health.Healthy, LastSuccess: &at},
		}},
		Pools: func(context.Context) ([]workersassembly.PoolStatus, error) {
			return []workersassembly.PoolStatus{
				{Account: acct, ID: "p", Name: "builders", Idle: 1, Busy: 2, Drained: 3, Offline: 4}, {ID: "public", Name: "public", Public: true},
			}, nil
		},
	}
	read := func(p Platform) (operatorapi.InstallationStatus, *httptest.ResponseRecorder) {
		rec := request(t, operatorAPI(p), http.MethodGet, OperatorBaseURL+"/status")
		var body operatorapi.InstallationStatus
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body, rec
	}
	got, rec := read(p)
	if rec.Code != http.StatusOK || !got.VersionsAgree || len(got.Processes) != 2 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if c := got.Processes[0].Checks; len(c) != 2 || c[0].Status != "degraded" || c[0].Error == nil || *c[0].Error != "no answer" || c[1].Error != nil {
		t.Errorf("checks %+v", c)
	}
	if d := got.Dependencies; len(d) != 3 || d[0].Name != "objectstore" || d[0].Status != "FAILING" || d[0].LastError == nil ||
		d[0].LastError.Code != "503" || d[1].LastFailureAt != nil || d[1].LastError != nil || d[2].LastSuccessAt == nil || *d[2].LastSuccessAt != at.Unix() {
		t.Errorf("dependencies %+v", d)
	}
	if q := got.Queues; len(q) != 1 || q[0] != (operatorapi.QueueStatus{Name: "default", Pending: 2, Running: 3, Dead: 4, OldestPendingSeconds: 90}) {
		t.Errorf("queues %+v", q)
	}
	if w := got.WorkerPools; len(w) != 2 || w[0].Account == nil || *w[0].Account != acct.String() || w[0].Offline != 4 || w[1].Account != nil {
		t.Errorf("worker pools %+v", w)
	}
	processes = []heartbeat.Process{server, other}
	if got, _ := read(p); got.VersionsAgree {
		t.Error("two commits agree")
	}

	down := fmt.Errorf("read: %w", kernel.ErrUnavailable)
	for name, broken := range map[string]func(*Platform){
		"processes": func(p *Platform) {
			p.Processes = func(context.Context) ([]heartbeat.Process, error) { return nil, down }
		},
		"queues":       func(p *Platform) { p.Queues = fakeStats{err: down} },
		"dependencies": func(p *Platform) { p.Dependencies = integrations{err: down} },
		"pools": func(p *Platform) {
			p.Pools = func(context.Context) ([]workersassembly.PoolStatus, error) { return nil, down }
		},
	} {
		without := p
		broken(&without)
		if _, rec := read(without); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("without its %s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// TestUnitAllJobKinds holds allJobKinds to the kinds the code declares, so a
// kind added without a handler keeps a scheduler from starting.
func TestUnitAllJobKinds(t *testing.T) {
	t.Parallel()
	var declared []string
	err := filepath.WalkDir("..", func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			declared = append(declared, kindName(n)...)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(declared)
	if !slices.Equal(declared, allJobKinds) {
		t.Errorf("the code declares the kinds\n%q, allJobKinds lists\n%q", declared, allJobKinds)
	}

	c := config.Defaults()
	if !slices.Contains(jobKinds(c), accessassembly.RotateKeys.Name) {
		t.Error("no handler rotates the signing keys")
	}
	c.Auth.Signing.Rotation = accessassembly.RotationManual
	if got := jobKinds(c); slices.Contains(got, accessassembly.RotateKeys.Name) || len(got) != len(allJobKinds)-1 {
		t.Errorf("keys rotated by hand need the handlers %q", got)
	}
}

// kindName is the name that n gives a queue.Kind, if n is the literal of one.
func kindName(n ast.Node) []string {
	lit, ok := n.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	typ, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "Kind" {
		return nil
	}
	if pkg, ok := typ.X.(*ast.Ident); !ok || pkg.Name != "queue" {
		return nil
	}
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, isIdent := kv.Key.(*ast.Ident)
		value, isLit := kv.Value.(*ast.BasicLit)
		if isIdent && isLit && key.Name == "Name" {
			name, err := strconv.Unquote(value.Value)
			if err == nil {
				return []string{name}
			}
		}
	}
	return nil
}

// unreached is an object store none of whose buckets answers.
type unreached struct{ objectstore.Store }

var errUnreached = errors.New("no bucket answers")

func (unreached) Reach(context.Context) error { return errUnreached }

func TestUnitStoreChecks(t *testing.T) {
	h := observe.NewHealth(time.Now)
	storeChecks(h, unreached{})
	rec := httptest.NewRecorder()
	observe.Probes(discard(), h).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/startupz?verbose", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), errUnreached.Error()) {
		t.Errorf("/startupz %d %s", rec.Code, rec.Body)
	}
}
