package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// RefusalsFile is, in a failed capability profile's directory, what the
// clouds and providers refused while it ran. It is the one part of the
// profile's evidence that leaves the runner of a public repository, so it
// holds no identifier: an issuer or audience only as whether it matches.
const RefusalsFile = "refusals.json"

// ServerLogFile is, in the evidence of a failed capability profile, what
// the deployed server's replicas logged while it ran, each request with its
// route, status and duration, without identifiers: the hosting deployment's
// destroy deletes the cloud's own copy.
const ServerLogFile = "server.log"

// preparationFailedMessage is the message of the line a worker controller
// logs for a run whose preparation failed, and must match the launcher's.
const preparationFailedMessage = "preparation failed"

// The sources of a Refusal.
const (
	refusalFromWorkers = "worker controller"
	refusalFromTests   = "test output"
)

// The answers of a Refusal's comparisons.
const (
	comparisonMatches = "matches"
	comparisonDiffers = "differs"
	// comparisonUnknown is a token or a configuration that names none.
	comparisonUnknown = "unknown"
	// comparisonEntraV2 and comparisonEntraV1 are an issuer that is a
	// tenant's of Entra ID where the pool declares another: a pool on AKS
	// declares its cluster, and its launcher signs in to AWS as a managed
	// identity, whose token has the tenant's v2.0 issuer.
	comparisonEntraV2 = "entra v2.0"
	comparisonEntraV1 = "entra v1.0"
)

// Refusal is one distinct refusal, seen Count times.
type Refusal struct {
	Source string `json:"source"`
	// Cloud is the worker pool cloud whose workers were refused.
	Cloud string `json:"cloud,omitempty"`
	// Message is the refusal with the refusing cloud's own message.
	Message string `json:"message"`
	// Issuer is whether the refused token's issuer is the one the worker
	// pools' identity declares, or which version of a tenant's issuer of
	// Entra ID it is instead, and Audience whether its audience is the one the worker asked for. AuthorizedParty
	// is whether its azp is that audience, which AWS STS matches instead of
	// the audience when a token has one, and TokenVersion its ver. All are
	// empty for a refusal that presented no token.
	Issuer          string `json:"issuer,omitempty"`
	Audience        string `json:"audience,omitempty"`
	AuthorizedParty string `json:"authorized_party,omitempty"` //nolint:tagliatelle // the evidence's spelling
	TokenVersion    string `json:"token_version,omitempty"`    //nolint:tagliatelle // as above
	Count           int    `json:"count"`
}

// Refusals is RefusalsFile.
type Refusals struct {
	Refusals []Refusal `json:"refusals"`
	// Unread names each source that could not be read, so an empty list is
	// not taken for no refusal.
	Unread []string `json:"unread,omitempty"`
}

var (
	// testRefusals find a refusal in a capability profile's test output: the
	// native verifier's, Microsoft Graph's and a cloud integration's.
	testRefusals = []*regexp.Regexp{
		regexp.MustCompile(`native provider verification failed: status\d+(?: \([^)\n]*\))?`),
		regexp.MustCompile(`(?:Microsoft Graph failed|(?:Entra ID|AWS STS) refused the installation's own [\w-]+): (?:[^"\\\n]|\\")+`),
		regexp.MustCompile(`(?:AWS|Azure|Google Cloud) integration [^"\n]+? could not (?:[^"\\\n]|\\")+`),
	}
	// anyGUID and accountNumber find what no configuration
	// names, such as another tenant a cloud's message quotes.
	anyGUID       = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	entraV2Issuer = regexp.MustCompile(`^https://login\.microsoftonline\.com/[^/]+/v2\.0$`)
	entraV1Issuer = regexp.MustCompile(`^https://sts\.windows\.net/[^/]+/$`)
	accountNumber = regexp.MustCompile(`\b[0-9]{12,}\b`)
)

// refusalLog collects distinct refusals in the order first seen.
type refusalLog struct {
	out      Refusals
	redactor *evidence.Redactor
}

func (l *refusalLog) add(r Refusal) {
	r.Message = l.clean(r.Message)
	i := slices.IndexFunc(l.out.Refusals, func(o Refusal) bool {
		o.Count = r.Count
		return o == r
	})
	if i < 0 {
		l.out.Refusals = append(l.out.Refusals, r)
		i = len(l.out.Refusals) - 1
	}
	l.out.Refusals[i].Count++
}

func (l *refusalLog) unread(source string, err error) {
	l.out.Unread = append(l.out.Unread, l.clean(source+": "+err.Error()))
}

func (l *refusalLog) clean(text string) string {
	return accountNumber.ReplaceAllString(anyGUID.ReplaceAllString(l.redactor.Scrub(text), "[id]"), "[number]")
}

// refusals writes RefusalsFile into the failed capability profile's
// directory: the preparations each worker pool cloud's controllers logged
// as failed since the profile started, and the refusals its test output
// names; and the server's log since then as ServerLogFile. What cannot be read is recorded and fails nothing, since the
// profile has already failed.
func (w *wholeRun) refusals(ctx context.Context, directory string, since time.Time) error {
	j, err := journal.Open(w.r.Directory)
	if err != nil {
		return fmt.Errorf("refusals: %w", err)
	}
	l := &refusalLog{redactor: w.p.evidenceRedactor(w.r.Directory, j.Value()), out: Refusals{Refusals: []Refusal{}}}
	for _, workers := range w.manifest.Workers {
		if err := w.p.workerRefusals(ctx, l, workers, since); err != nil {
			l.unread(workers.Provider+" "+refusalFromWorkers, err)
		}
	}
	if err := testLogRefusals(l, directory); err != nil {
		l.unread(refusalFromTests, err)
	}
	if err := w.serverLog(ctx, l, *j.Value(), filepath.Base(directory), since); err != nil {
		l.unread(w.env.Name+" server log", err)
	}
	if err := journal.WriteJSON(filepath.Join(directory, RefusalsFile), l.out); err != nil {
		return fmt.Errorf("refusals: %w", err)
	}
	return nil
}

// serverLog publishes what the hosting deployment's server logged since
// since as name's ServerLogFile, cleaned as l's refusals are.
func (w *wholeRun) serverLog(ctx context.Context, l *refusalLog, j journal.Deployment, name string, since time.Time) error {
	pr, err := w.p.providers().Lookup(w.env.Name)
	if err != nil {
		return err //nolint:wrapcheck // the registry names the cloud
	}
	r, err := pr.ServerLog(ctx, hostingDeployment(j), since)
	if err != nil {
		return err //nolint:wrapcheck // the caller names the source
	}
	defer func() { _ = r.Close() }()
	raw, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	return evidenceWriter{directory: w.r.Directory, redactor: l.redactor}.text(name+"/"+ServerLogFile, l.clean(string(raw)))
}

// workerRefusals adds what the controller Pods of workers logged since.
func (p *Platform) workerRefusals(ctx context.Context, l *refusalLog, workers deployment.WorkerHosting, since time.Time) error {
	pr, err := p.providers().Lookup(workers.Provider)
	if err != nil {
		return err //nolint:wrapcheck // the registry names the cloud
	}
	k := &kube.Kubectl{Kubeconfig: workers.Kubeconfig, Runner: p.kubeRunner(), Env: pr.Environment(p.environ())}
	pods, err := controllerPods(ctx, k, workers)
	if err != nil {
		return err
	}
	for _, pod := range pods {
		logged, err := k.Run(ctx, "-n", workers.Namespace, "logs", pod, "-c", controllerContainer,
			"--since-time="+since.UTC().Format(time.RFC3339))
		if err == nil && logged.Failed() {
			err = fmt.Errorf("%w: logs exited %d", errKubectl, logged.Code)
		}
		if err != nil {
			return fmt.Errorf("read the log of %s: %w", pod, err)
		}
		for line := range bytes.Lines([]byte(logged.Stdout)) {
			if r, ok := workerRefusal(line, workers); ok {
				l.add(r)
			}
		}
	}
	return nil
}

// workerRefusal is the refusal line records, false for a line that
// records none.
func workerRefusal(line []byte, workers deployment.WorkerHosting) (Refusal, bool) {
	var entry struct {
		Msg      string  `json:"msg"`
		Error    string  `json:"error"`
		Issuer   *string `json:"token_issuer"`           //nolint:tagliatelle // the log attribute's key
		Audience string  `json:"token_audience"`         //nolint:tagliatelle // as above
		Asked    string  `json:"asked_audience"`         //nolint:tagliatelle // as above
		Party    string  `json:"token_authorized_party"` //nolint:tagliatelle // as above
		Version  string  `json:"token_version"`          //nolint:tagliatelle // as above
	}
	if json.Unmarshal(line, &entry) != nil || entry.Msg != preparationFailedMessage {
		return Refusal{}, false
	}
	r := Refusal{Source: refusalFromWorkers, Cloud: workers.Provider, Message: entry.Error}
	if entry.Issuer != nil {
		declared := ""
		// A run's own token, which the worker asked no identity for, is the
		// deployment's, so the pools' identity says nothing of its issuer.
		if workers.Identity != nil && entry.Asked != "" {
			declared = workers.Identity.Issuer
		}
		r.Issuer, r.Audience = compareIssuer(*entry.Issuer, declared), compare(entry.Audience, entry.Asked)
		r.AuthorizedParty, r.TokenVersion = compare(entry.Party, entry.Asked), entry.Version
	}
	return r, true
}

func compareIssuer(presented, declared string) string {
	c := compare(presented, declared)
	switch {
	case c != comparisonDiffers:
	case entraV2Issuer.MatchString(presented):
		return comparisonEntraV2
	case entraV1Issuer.MatchString(presented):
		return comparisonEntraV1
	}
	return c
}

func compare(presented, expected string) string {
	switch {
	case presented == "" || expected == "":
		return comparisonUnknown
	case presented == expected:
		return comparisonMatches
	}
	return comparisonDiffers
}

// testLogRefusals adds the refusals in each log below directory that a
// go test of the capability profile wrote.
func testLogRefusals(l *refusalLog, directory string) error {
	return filepath.WalkDir(directory, func(path string, d fs.DirEntry, err error) error { //nolint:wrapcheck // the caller names the source
		if err != nil || d.IsDir() || filepath.Base(path) != acceptancerun.LogFile {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the run's own log
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		for _, re := range testRefusals {
			for _, m := range re.FindAllString(string(raw), -1) {
				l.add(Refusal{Source: refusalFromTests, Message: strings.TrimSpace(m)})
			}
		}
		return nil
	})
}
