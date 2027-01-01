package http

import (
	"context"
	"encoding/csv"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/usage"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// WithUsage is s reporting usage through u.
func (s Server) WithUsage(u *usage.Service) Server {
	s.usage = u
	return s
}

// Usage answers what the caller's account used over the 30 days before today.
func (s Server) Usage(ctx context.Context, _ api.UsageRequestObject) (api.UsageResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	u, err := s.usage.Account(ctx, p.OrganizationID, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the service names the read
	}
	out := api.Usage{
		UsedMinutes: whole(u.Minutes), UsedPublicMinutes: whole(u.PublicMinutes),
		UsedPrivateMinutes: whole(u.PrivateMinutes), UsedWorkers: whole(u.Workers),
		UsedSeats: whole(u.Seats), Logins: make([]api.UserLogin, len(u.Logins)),
	}
	if u.SeatLimit != nil {
		n := whole(*u.SeatLimit)
		out.AllowedSeats = &n
	}
	for i, l := range u.Logins {
		out.Logins[i] = api.UserLogin{Username: l.Username, Timestamp: unix(l.At.Unix())}
	}
	return api.Usage200JSONResponse{Body: out}, nil
}

// whole is n as the API's int32 counts.
func whole(n int64) int32 { return int32(min(n, math.MaxInt32)) } //nolint:gosec // clamped

// RunMinutesUsage answers the caller's account's run minutes over the window
// its input names.
func (s Server) RunMinutesUsage(ctx context.Context, req api.RunMinutesUsageRequestObject) (api.RunMinutesUsageResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := req.Params.Input
	m, err := s.usage.RunMinutes(ctx, p.AccountID, time.Unix(int64(in.StartTime), 0), time.Unix(int64(in.EndTime), 0))
	if err != nil {
		return nil, windowError(err, "#/query/input")
	}
	out := api.RunMinutesUsage{
		Window:         api.RunMinutesUsageWindow{Start: unix(m.From.Unix()), End: unix(m.To.Unix())},
		DailyByRunType: make([]api.RunMinutesDailyByRunType, len(m.Types)), DailyByRunState: make([]api.RunMinutesDailyByRunState, len(m.States)),
		Totals: api.RunMinutesTotals{PublicMinutes: float32(m.Public), PrivateMinutes: float32(m.Private)},
	}
	for i, v := range m.Types {
		out.DailyByRunType[i] = api.RunMinutesDailyByRunType{
			Day: unix(v.Day.Unix()), RunType: api.RunType(v.Type), Minutes: float32(v.Minutes),
		}
	}
	for i, v := range m.States {
		out.DailyByRunState[i] = api.RunMinutesDailyByRunState{
			Day: unix(v.Day.Unix()), RunState: api.RunState(v.State), Minutes: float32(v.Minutes),
		}
	}
	return api.RunMinutesUsage200JSONResponse{Body: out}, nil
}

// windowError is err naming the field at pointer when it refuses a window.
func windowError(err error, pointer string) error {
	var w *usage.WindowError
	if !errors.As(err, &w) {
		return err
	}
	return refuse(pointer, kernel.ReasonRule, w.Error())
}

func refuse(pointer, reason, message string) error {
	return &kernel.Invalid{
		Detail: message, Errors: []kernel.FieldError{{Pointer: pointer, Reason: reason, Message: message}},
	}
}

// UsageExportPattern is where the usage export is served, beside the API as
// it is on Spacelift, whose client reads it there.
//
// ref: report 19 § "CSV export"
const UsageExportPattern = "/usageanalytics/csv"

// Routes mounts the usage export on r.
func (s Server) Routes(r chi.Router) { r.Get(UsageExportPattern, s.exportUsage) }

// The columns of the export's two aspects, as Spacelift's load script names
// them.
var (
	workerColumns = []string{"id", "count", "timestamp_unix", "worker_pool_name"}
	minuteColumns = []string{
		"timestamp_unix", "state_duration_minutes", "public", "run_state", "run_type", "run_ulid",
		"stack_name", "stack_slug", "stack_ulid", "is_stack", "worker_pool_name", "worker_pool_ulid",
	}
)

// exportUsage answers the caller's account's private workers, or run minutes,
// as CSV. A failure once the first day is out aborts the response, so that a
// client never takes a part of the export for the whole.
func (s Server) exportUsage(w http.ResponseWriter, r *http.Request) {
	out := &export{w: w, csv: csv.NewWriter(w)}
	err := s.export(r.Context(), r.URL.Query(), out)
	switch {
	case err == nil:
	case out.begun:
		panic(http.ErrAbortHandler)
	default:
		problem.ResponseError(w, r, err)
	}
}

func (s Server) export(ctx context.Context, q url.Values, out *export) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	aspect, err := oneOf(q, "aspect", "worker-count", "run-minutes")
	if err != nil {
		return err
	}
	group, err := oneOf(q, "groupBy", "run-type", "run-state")
	if err != nil {
		return err
	}
	since, err := date(q, "since")
	if err != nil {
		return err
	}
	until, err := date(q, "until")
	if err != nil {
		return err
	}
	from, to, err := s.usage.Window(since, until)
	if err != nil {
		return windowError(err, "#/query/since")
	}
	if aspect == "run-minutes" {
		out.columns = minuteColumns
		err = s.usage.Runs(ctx, p.AccountID, from, to, group == "run-state", out.minutes)
	} else {
		out.columns = workerColumns
		err = s.usage.Workers(ctx, p.AccountID, from, to, out.workers)
	}
	if err != nil {
		return err //nolint:wrapcheck // the service names the read
	}
	return out.write(nil)
}

// oneOf is the query's name, which is one of values, the first when absent.
func oneOf(q url.Values, name string, values ...string) (string, error) {
	got := q.Get(name)
	if got == "" {
		return values[0], nil
	}
	for _, v := range values {
		if got == v {
			return v, nil
		}
	}
	return "", refuse("#/query/"+name, kernel.ReasonEnum, name+" must be "+values[0]+" or "+values[1])
}

// date is the query's name as the midnight UTC that begins it, nil when
// absent.
func date(q url.Values, name string) (*time.Time, error) {
	if q.Get(name) == "" {
		return nil, nil //nolint:nilnil // an absent date is none
	}
	at, err := time.Parse(time.DateOnly, q.Get(name))
	if err != nil {
		return nil, refuse("#/query/"+name, kernel.ReasonFormat, name+" must be a date such as 2026-12-31")
	}
	return &at, nil
}

// export writes the rows of an aspect, its header before the first.
type export struct {
	w       http.ResponseWriter
	csv     *csv.Writer
	columns []string
	begun   bool
	n       int
}

func (e *export) write(rows [][]string) error {
	if !e.begun {
		e.w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		e.w.Header().Set("Content-Disposition", `attachment; filename="usage.csv"`)
		e.begun = true
		rows = append([][]string{e.columns}, rows...)
	}
	return e.csv.WriteAll(rows) //nolint:wrapcheck // the caller drops it with the connection
}

func (e *export) workers(workers []workersapi.PoolWorkers) error {
	rows := make([][]string, len(workers))
	for i, v := range workers {
		e.n++
		rows[i] = []string{
			strconv.Itoa(e.n), strconv.FormatInt(v.Workers, 10), strconv.FormatInt(v.At.Unix(), 10), v.Pool,
		}
	}
	return e.write(rows)
}

func (e *export) minutes(runs []usage.RunRow) error {
	rows := make([][]string, len(runs))
	for i, v := range runs {
		pool := ""
		if v.Pool != nil {
			pool = v.Pool.String()
		}
		rows[i] = []string{
			strconv.FormatInt(v.At.Unix(), 10), strconv.FormatFloat(v.Minutes, 'f', -1, 64),
			strconv.FormatBool(v.Public), string(v.State), string(v.Type), v.Run.String(),
			v.StackName, v.StackSlug, v.Stack.String(), strconv.FormatBool(v.IsStack), v.PoolName, pool,
		}
	}
	return e.write(rows)
}
