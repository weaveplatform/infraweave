package runs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// traceSteps record a run's spans as its worker does and read them back.
type traceSteps struct {
	w    *harness.World
	logs *logSteps
}

func (s *traceSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" uploads the spans of ([A-Z_]+) of the run "(\w+)" in state version (\d+) through ([AB]):$`, s.upload)
	sc.Step(`^token "(\w+)" reads the spans of the run "(\w+)"(?: that match '([^']*)')? through ([AB])$`, s.read)
	sc.Step(`^the answer's spans are "([^"]*)"(?:, (\d+) in all)?$`, s.are)
	sc.Step(`^the answer's spans hold "([^"]+)" of the type ([A-Z_]+) in the state ([A-Z_]+)$`, s.hold)
	sc.Step(`^token "(\w+)" eventually downloads the Jaeger file of the run "(\w+)" through ([AB]), which holds (\d+) spans, "([^"]+)" below "([^"]+)" among them$`, s.jaeger)
	sc.Step(`^every span of the answer is in the trace "([^"]+)"$`, s.within)
}

// spanID is the ID of the span a scenario calls name; empty for none.
func spanID(name string) []byte {
	if name == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(name))
	return sum[:8]
}

// upload records a state's trace of the spans the table lists: each its
// name, which {n} numbers when the row stands for many, its parent's name,
// the second it starts in, its seconds, its error, if any, and its
// attributes, one after another with "; " between them.
func (s *traceSteps) upload(ctx context.Context, token, state, run string, version int64, replica string, t *godog.Table) error {
	trace := sha256.Sum256([]byte(run))
	var spans []*tracev1.Span
	for _, row := range t.Rows[1:] {
		v := map[string]string{}
		for i, c := range row.Cells {
			v[t.Rows[0].Cells[i].Value] = c.Value
		}
		start, err := strconv.ParseInt(v["start"], 10, 64)
		if err != nil {
			return fmt.Errorf("%w: a span's start: %w", harness.ErrStep, err)
		}
		lasts, err := time.ParseDuration(v["lasts"])
		if err != nil {
			return fmt.Errorf("%w: a span's length: %w", harness.ErrStep, err)
		}
		count := 1
		if v["count"] != "" {
			if count, err = strconv.Atoi(v["count"]); err != nil {
				return fmt.Errorf("%w: a span's count: %w", harness.ErrStep, err)
			}
		}
		for n := range count {
			name := strings.ReplaceAll(v["name"], "{n}", strconv.Itoa(n))
			from := time.Unix(start, int64(n))
			span := &tracev1.Span{
				Name: name, TraceId: trace[:16], SpanId: spanID(name), ParentSpanId: spanID(v["parent"]),
				StartTimeUnixNano: uint64(from.UnixNano()), EndTimeUnixNano: uint64(from.Add(lasts).UnixNano()), //nolint:gosec // times of today
			}
			if v["error"] != "" {
				span.Status = &tracev1.Status{Code: tracev1.Status_STATUS_CODE_ERROR, Message: v["error"]}
			}
			for a := range strings.SplitSeq(v["attribute"], "; ") {
				if key, value, ok := strings.Cut(a, "="); ok {
					span.Attributes = append(span.Attributes, &commonv1.KeyValue{Key: key, Value: &commonv1.AnyValue{
						Value: &commonv1.AnyValue_StringValue{StringValue: value},
					}})
				}
			}
			spans = append(spans, span)
		}
	}
	body, err := proto.Marshal(&tracev1.TracesData{ResourceSpans: []*tracev1.ResourceSpans{{
		ScopeSpans: []*tracev1.ScopeSpans{{Scope: &commonv1.InstrumentationScope{Name: "scenario"}, Spans: spans}},
	}}})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return s.logs.recordBytes(ctx, token, "observability", kernel.TraceName(kernel.RunState(state)), run, version, string(body), replica)
}

func (s *traceSteps) read(ctx context.Context, token, run, filter, replica string) error {
	path := "/api/v1/runs/" + s.w.Resolve("{"+run+"}") + "/trace-spans"
	if filter != "" {
		path += "?input=" + url.QueryEscape(s.w.Resolve(filter))
	}
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, path, nil)
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // names the request
	}
	return nil
}

// listed is a page of a run's spans as the API answers it.
type listed struct {
	Spans      []listedSpan `json:"spans"`
	TotalCount int          `json:"totalCount"`
}

type listedSpan struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	State   string `json:"state"`
	TraceID string `json:"traceId"`
}

func (s *traceSteps) answer() (listed, error) {
	var out listed
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &out); err != nil || r.Status != http.StatusOK {
		return out, fmt.Errorf("%w: the spans answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return out, nil
}

func (s *traceSteps) are(want string, total string) error {
	got, err := s.answer()
	if err != nil {
		return err
	}
	names := make([]string, len(got.Spans))
	for i, sp := range got.Spans {
		names[i] = sp.Name
	}
	if strings.Join(names, ", ") != want || total != "" && strconv.Itoa(got.TotalCount) != total {
		return fmt.Errorf("%w: the spans are %q, %d in all", harness.ErrStep, names, got.TotalCount)
	}
	return nil
}

func (s *traceSteps) hold(name, kind, state string) error {
	got, err := s.answer()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(got.Spans, func(sp listedSpan) bool {
		return sp.Name == name && sp.Type == kind && sp.State == state
	}) {
		return fmt.Errorf("%w: no span %q of %s in %s: %s", harness.ErrStep, name, kind, state, s.w.Last().Body)
	}
	return nil
}

// jaegerFile is what the scenarios read of a trace in Jaeger's JSON.
type jaegerFile struct {
	Data []struct {
		Spans []struct {
			OperationName string `json:"operationName"`
			SpanID        string `json:"spanID"` //nolint:tagliatelle // Jaeger's spelling
			References    []struct {
				RefType string `json:"refType"`
				SpanID  string `json:"spanID"` //nolint:tagliatelle // as above
			} `json:"references"`
		} `json:"spans"`
	} `json:"data"`
}

// jaeger waits for the run's trace to be written as a file, downloads it with
// no credential and checks how many spans it holds and where one of them is.
func (s *traceSteps) jaeger(ctx context.Context, token, run, replica string, count int, child, parent string) error {
	var link string
	err := deps.Eventually(ctx, "the trace of run "+run+" to download", func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/runs/"+s.w.Resolve("{"+run+"}"), nil)
		if err != nil {
			return false, err //nolint:wrapcheck // names the request
		}
		var got struct {
			File struct {
				URL     string `json:"url"`
				Ongoing bool   `json:"ongoing"`
			} `json:"otelTraceForJaegerDownloadURL"` //nolint:tagliatelle // the API's spelling
		}
		if err := json.Unmarshal(r.Body, &got); err != nil || got.File.URL == "" && !got.File.Ongoing {
			return false, fmt.Errorf("%w: the run has no trace to come: %d %s", harness.ErrStep, r.Status, r.Body)
		}
		link = got.File.URL
		return link != "", nil
	})
	if err != nil {
		return err //nolint:wrapcheck // names what it waited for
	}
	body, err := s.logs.fetch(ctx, link)
	if err != nil {
		return err
	}
	var file jaegerFile
	if err := json.Unmarshal([]byte(body), &file); err != nil {
		return fmt.Errorf("%w: the file: %w: %s", harness.ErrStep, err, body)
	}
	if len(file.Data) != 1 || len(file.Data[0].Spans) != count {
		return fmt.Errorf("%w: the file is not one trace of %d spans: %s", harness.ErrStep, count, body)
	}
	ids, below := map[string]string{}, ""
	for _, sp := range file.Data[0].Spans {
		ids[sp.OperationName] = sp.SpanID
		if sp.OperationName == child && len(sp.References) == 1 && sp.References[0].RefType == "CHILD_OF" {
			below = sp.References[0].SpanID
		}
	}
	if below == "" || below != ids[parent] {
		return fmt.Errorf("%w: %q is not below %q: %s", harness.ErrStep, child, parent, body)
	}
	return nil
}

func (s *traceSteps) within(trace string) error {
	got, err := s.answer()
	if err != nil {
		return err
	}
	want := s.w.Resolve(trace)
	for _, sp := range got.Spans {
		if sp.TraceID != want {
			return fmt.Errorf("%w: the span %q is in the trace %s, not %s", harness.ErrStep, sp.Name, sp.TraceID, want)
		}
	}
	if len(got.Spans) == 0 {
		return fmt.Errorf("%w: there is no span", harness.ErrStep)
	}
	return nil
}
