package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/google/pprof/profile"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// logSteps write a run's log as its worker does, through the worker API
// and the store's signed URLs, and read it back.
type logSteps struct {
	w *harness.World
}

// quoted is a step's string with Go's escapes, such as \n and \x1b,
// which a log's lines and escape sequences need.
const quoted = `"((?:[^"\\]|\\.)*)"`

// store is the client of the object store's signed URLs, which take no
// credential.
var store = &http.Client{Timeout: 30 * time.Second}

func (l *logSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" writes log chunk (\d+) of the run "(\w+)" in state version (\d+) `+
		`at (\d+) holding `+quoted+` through ([AB])$`, l.write)
	sc.Step(`^token "(\w+)" uploads the (observability object|workspace) "([\w.-]+)" of the run "(\w+)" `+
		`in state version (\d+) holding `+quoted+` through ([AB])$`, l.record)
	harness.ProcessOnly(sc, `^the saved workspace of the run "(\w+)" expires$`, l.expire)
	sc.Step(`^the answer's nextToken is kept as "(\w+)"$`, l.keep)
	sc.Step(`^the answer's messages are '([^']*)' and then the server's line `+quoted+`$`, l.serverLine)
	sc.Step(`^token "(\w+)" eventually reads a download URL of the run "(\w+)"'s ([A-Z_]+) log `+
		`through ([AB])$`, l.eventually)
	sc.Step(`^the answer's url downloads `+quoted+`$`, l.downloads)
	sc.Step(`^the answer's url downloads a log that holds `+quoted+` and not `+quoted+`$`,
		l.downloadsHolding)
	sc.Step(`^the answer's url downloads a CPU profile whose samples each name one of the `+
		`commands "([^"]+)"$`, l.downloadsProfile)
	sc.Step(`^token "(\w+)" reads the run "(\w+)"'s ([A-Z_]+) log through ([AB]), which `+
		`holds `+quoted+` and not `+quoted+`$`, l.holds)
	sc.Step(`^token "(\w+)" reads the run "(\w+)"'s ([A-Z_]+) log through ([AB]), which `+
		`holds (\d+) occurrences of `+quoted+`$`, l.occurrences)
}

// unquote is s, a step's quoted string, with its escapes applied.
func unquote(s string) (string, error) {
	out, err := strconv.Unquote(`"` + s + `"`)
	if err != nil {
		return "", fmt.Errorf("%w: the string %q: %w", harness.ErrStep, s, err)
	}
	return out, nil
}

// write uploads text as log chunk seq of the run kept as run, in state
// version version, with the run token kept as token: it declares the
// chunk to upload-urls, PUTs it to the signed URL with the headers the
// answer names, and commits it to log-chunks as written at at, in Unix
// seconds. The commit's answer is the last.
func (l *logSteps) write(ctx context.Context, token string, seq int64, run string, version, at int64, text, replica string) error {
	body, err := unquote(text)
	if err != nil {
		return err
	}
	path := "/worker/v1/runs/" + l.w.IDs[run]
	err = l.put(ctx, token, path, version, "log-chunk", strconv.FormatInt(seq, 10), body, replica)
	if err != nil {
		return err
	}
	commit, err := json.Marshal(map[string]any{
		"stateVersion": version,
		"chunks":       []map[string]any{{"seq": seq, "firstAt": at, "lastAt": at}},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	r, err := l.w.Do(ctx, replica, token, http.MethodPost, path+"/log-chunks",
		json.RawMessage(commit))
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // names the request
	}
	if r.Status != http.StatusNoContent {
		return fmt.Errorf("%w: log-chunks answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// record uploads text as the workspace or observability object name of the
// run kept as run, in state version version, with the run token kept as
// token, as the runner uploads a saved plan or a CPU profile, and records
// it through artifacts. The record's answer is the last.
func (l *logSteps) record(ctx context.Context, token, what, name, run string, version int64, text, replica string) error {
	body, err := unquote(text)
	if err != nil {
		return err
	}
	kind := "workspace"
	if what != kind {
		kind = "observability"
	}
	return l.recordBytes(ctx, token, kind, name, run, version, body, replica)
}

// recordBytes uploads body as record does, and records it.
func (l *logSteps) recordBytes(ctx context.Context, token, kind, name, run string, version int64, body, replica string) error {
	path := "/worker/v1/runs/" + l.w.IDs[run]
	if err := l.put(ctx, token, path, version, kind, name, body, replica); err != nil {
		return err
	}
	record, err := json.Marshal(map[string]any{
		"stateVersion": version,
		"artifacts":    []map[string]any{{"kind": kind, "name": name}},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	r, err := l.w.Do(ctx, replica, token, http.MethodPost, path+"/artifacts",
		json.RawMessage(record))
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // names the request
	}
	if r.Status != http.StatusNoContent {
		return fmt.Errorf("%w: artifacts answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// expire ends the retention of each workspace of the run kept as run. A real
// server's clock cannot be moved, so the objects age instead.
func (l *logSteps) expire(ctx context.Context, run string) error {
	var n int
	if err := l.w.Row(ctx, `WITH o AS (
			UPDATE blob_objects o SET expires_at = now() - interval '1 minute'
			FROM run_artifacts a
			WHERE a.account_id = $1 AND a.run_id = $2 AND a.kind = 'workspace'
				AND o.store = 'workspaces' AND o.key = a.object_key
			RETURNING 1)
		SELECT count(*) FROM o`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Account), harness.UUIDOf(l.w.IDs[run])}, &n); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n == 0 {
		return fmt.Errorf("%w: the run %s saved no workspace", harness.ErrStep, run)
	}
	return nil
}

// put declares body as the upload of kind named name of the run at path
// of the worker API, in state version version, with the run token kept as
// token, and PUTs it to the signed URL with the headers the answer names.
func (l *logSteps) put(ctx context.Context, token, path string, version int64, kind, name, body, replica string) error {
	sum := sha256.Sum256([]byte(body))
	decl, err := json.Marshal(map[string]any{
		"stateVersion": version,
		"uploads": []map[string]any{{
			"kind": kind, "name": name, "size": len(body), "sha256": hex.EncodeToString(sum[:]),
		}},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	r, err := l.w.Do(ctx, replica, token, http.MethodPost, path+"/upload-urls",
		json.RawMessage(decl))
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // names the request
	}
	var signed struct {
		Uploads []struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"uploads"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &signed) != nil ||
		len(signed.Uploads) != 1 {
		return fmt.Errorf("%w: upload-urls answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, signed.Uploads[0].URL,
		strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	for k, v := range signed.Uploads[0].Headers {
		req.Header.Set(k, v)
	}
	resp, err := store.Do(req)
	if err != nil {
		return fmt.Errorf("%w: put the %s %s: %w", harness.ErrStep, kind, name, err)
	}
	answer, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%w: the %s %s's PUT answered %d %s", harness.ErrStep, kind, name,
			resp.StatusCode, answer)
	}
	return nil
}

// keep keeps the last answer's nextToken as name, for a request to name
// as {name}.
func (l *logSteps) keep(name string) error {
	var page struct {
		NextToken string `json:"nextToken"`
	}
	last := l.w.Last()
	if json.Unmarshal(last.Body, &page) != nil || page.NextToken == "" {
		return fmt.Errorf("%w: no nextToken in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	l.w.IDs[name] = page.NextToken
	return nil
}

// serverLine checks the answer's messages: want, then one line of the
// server's own, whose time the scenario cannot know.
func (l *logSteps) serverLine(want, line string) error {
	type message struct {
		Message   string `json:"message"`
		Timestamp int64  `json:"timestamp"`
	}
	var before []message
	if err := json.Unmarshal([]byte(want), &before); err != nil {
		return fmt.Errorf("%w: the messages %q: %w", harness.ErrStep, want, err)
	}
	var page struct {
		Messages []message `json:"messages"`
	}
	last := l.w.Last()
	if json.Unmarshal(last.Body, &page) != nil || len(page.Messages) != len(before)+1 ||
		!slices.Equal(page.Messages[:len(before)], before) || page.Messages[len(before)].Message != line {
		return fmt.Errorf("%w: messages %s, want %s and then %q", harness.ErrStep, last.Body, want, line)
	}
	return nil
}

// eventually reads the download URL of the run kept as run's log of
// state until it holds a URL, which the compaction the run's leaving the
// state enqueued writes.
func (l *logSteps) eventually(ctx context.Context, token, run, state, replica string) error {
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(ctx, "the "+state+" log of run "+run+" to download",
		func(ctx context.Context) (bool, error) {
			if err := l.w.SendAs(ctx, `token "`+token+`"`, http.MethodGet,
				"/api/v1/runs/"+l.w.IDs[run]+"/logs-download-url?state="+state, "",
				replica); err != nil {
				return false, err
			}
			var d struct {
				URL *string `json:"url"`
			}
			last := l.w.Last()
			if last.Status != http.StatusOK || json.Unmarshal(last.Body, &d) != nil {
				return false, fmt.Errorf("%w: no download URL in %d %s", harness.ErrStep,
					last.Status, last.Body)
			}
			return d.URL != nil, nil
		})
}

// downloads checks that the last answer's url serves text, with no
// credential.
func (l *logSteps) downloads(ctx context.Context, text string) error {
	want, err := unquote(text)
	if err != nil {
		return err
	}
	got, err := l.download(ctx)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the download is %q, want %q", harness.ErrStep, got, want)
	}
	return nil
}

// downloadsHolding checks that the log the last answer's url serves, with
// no credential, holds want and not unwanted.
func (l *logSteps) downloadsHolding(ctx context.Context, want, unwanted string) error {
	want, err := unquote(want)
	if err != nil {
		return err
	}
	if unwanted, err = unquote(unwanted); err != nil {
		return err
	}
	got, err := l.download(ctx)
	if err != nil {
		return err
	}
	if !strings.Contains(got, want) || strings.Contains(got, unwanted) {
		return fmt.Errorf("%w: the download is %q, want %q and not %q", harness.ErrStep, got,
			want, unwanted)
	}
	return nil
}

// downloadsProfile checks that the last answer's url serves, with no
// credential, a pprof profile of at least one sample, each labelled
// infraweave.command with one of commands, a comma-separated list.
func (l *logSteps) downloadsProfile(ctx context.Context, commands string) error {
	got, err := l.download(ctx)
	if err != nil {
		return err
	}
	p, err := profile.ParseData([]byte(got))
	if err != nil {
		return fmt.Errorf("%w: the download is no profile: %w", harness.ErrStep, err)
	}
	if len(p.Sample) == 0 {
		return fmt.Errorf("%w: the profile holds no sample", harness.ErrStep)
	}
	allowed := strings.Split(commands, ", ")
	for _, s := range p.Sample {
		if c := s.Label["infraweave.command"]; len(c) != 1 || !slices.Contains(allowed, c[0]) {
			return fmt.Errorf("%w: a sample is labelled %v, want one of %q", harness.ErrStep,
				s.Label, allowed)
		}
	}
	return nil
}

// download is what the last answer's url serves, with no credential.
func (l *logSteps) download(ctx context.Context) (string, error) {
	var d struct {
		URL string `json:"url"`
	}
	last := l.w.Last()
	if json.Unmarshal(last.Body, &d) != nil || d.URL == "" {
		return "", fmt.Errorf("%w: no url in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	return l.fetch(ctx, d.URL)
}

// fetch reads what the signed link serves.
func (l *logSteps) fetch(ctx context.Context, link string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := l.w.SignedClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: download: %w", harness.ErrStep, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: the download answered %d %q: %w", harness.ErrStep,
			resp.StatusCode, got, err)
	}
	return string(got), nil
}

// maxPages bounds the pages text reads of one state's log.
const maxPages = 100

// holds checks that the run kept as run's log of state, as logText reads
// it with token through replica, holds want and not unwanted, each with
// the scenario's keys resolved.
func (l *logSteps) holds(ctx context.Context, token, run, state, replica, want, unwanted string) error {
	want, err := unquote(l.w.Resolve(want))
	if err != nil {
		return err
	}
	if unwanted, err = unquote(l.w.Resolve(unwanted)); err != nil {
		return err
	}
	text, err := logText(ctx, l.w, token, run, state, replica)
	if err != nil {
		return err
	}
	if !strings.Contains(text, want) || strings.Contains(text, unwanted) {
		return fmt.Errorf("%w: the %s log is %q, want %q and not %q", harness.ErrStep, state,
			text, want, unwanted)
	}
	return nil
}

func (l *logSteps) occurrences(ctx context.Context, token, run, state, replica string, count int, want string) error {
	want, err := unquote(l.w.Resolve(want))
	if err != nil {
		return err
	}
	text, err := logText(ctx, l.w, token, run, state, replica)
	if err != nil {
		return err
	}
	if got := strings.Count(text, want); got != count {
		return fmt.Errorf("%w: the %s log holds %d occurrences of %q, want %d", harness.ErrStep,
			state, got, want, count)
	}
	return nil
}

// logText reads every line of the run kept as run's log of state, its
// latest execution, with token through replica, page by page until the
// page that finishes it, and answers the lines joined by newlines.
func logText(ctx context.Context, w *harness.World, token, run, state, replica string) (string, error) {
	var lines []string
	next := ""
	for range maxPages {
		path := "/api/v1/runs/" + w.IDs[run] + "/logs?sanitize=true&state=" + state
		if next != "" {
			path += "&token=" + next
		}
		if err := w.SendAs(ctx, `token "`+token+`"`, http.MethodGet, path, "",
			replica); err != nil {
			return "", err //nolint:wrapcheck // names the request
		}
		var page struct {
			Messages []struct {
				Message string `json:"message"`
			} `json:"messages"`
			NextToken string `json:"nextToken"`
			Finished  bool   `json:"finished"`
		}
		last := w.Last()
		if last.Status != http.StatusOK || json.Unmarshal(last.Body, &page) != nil {
			return "", fmt.Errorf("%w: the log answered %d %s", harness.ErrStep, last.Status,
				last.Body)
		}
		for _, m := range page.Messages {
			lines = append(lines, m.Message)
		}
		if page.Finished {
			return strings.Join(lines, "\n"), nil
		}
		next = page.NextToken
	}
	return "", fmt.Errorf("%w: the %s log did not finish in %d pages", harness.ErrStep, state,
		maxPages)
}
