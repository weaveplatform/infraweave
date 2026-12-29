package terraform_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

const createdThen404 = `github_repository.sources: Creating...

Error: PATCH https://api.github.example/repos/acme/run-sources: 404 Not Found []

  with github_repository.sources,
  on main.tf line 6, in resource "github_repository" "sources":
   6: resource "github_repository" "sources" {
`

// failureOf is the failure of an apply that prints output.
func failureOf(t *testing.T, output string) error {
	t.Helper()
	f := &fake{answer: func(args []string, _, stderr io.Writer) int {
		if args[1] != "apply" {
			if out, ok := strings.CutPrefix(args[len(args)-1], "-out="); ok && os.WriteFile(out, []byte("plan"), 0o600) != nil {
				return 9
			}
			return 0
		}
		_, _ = io.WriteString(stderr, output)
		return 1
	}}
	s := &terraform.Stage{Directory: t.TempDir(), Root: "root", Terraform: "terraform", Runner: f}
	if err := s.Plan(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	err := s.Apply(t.Context(), time.Minute)
	if !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("the apply returned %v", err)
	}
	return err
}

func TestUnitOnlyAFailureALaterAttemptCanPassIsRetryable(t *testing.T) {
	for _, c := range []struct {
		name, output string
		retry        bool
		wait         time.Duration
	}{
		{"a 404 on a repository the apply just created", createdThen404, true, 0},
		{"a 404 on the create itself", strings.Replace(createdThen404, "PATCH https://api.github.example/repos/acme/run-sources", "POST https://api.github.example/orgs/acme/repos", 1), false, 0},
		{"a 404 on a resource the apply did not create", strings.Replace(createdThen404, "github_repository.sources: Creating...\n", "", 1), false, 0},
		{"a refusal", strings.Replace(createdThen404, "404 Not Found", "403 Forbidden", 1), false, 0},
		{"an invalid request", strings.Replace(createdThen404, "404 Not Found", "422 Validation Failed", 1), false, 0},
		{"a denied role", "Error: AccessDenied: not authorized to perform sts:AssumeRole\n", false, 0},
		{"a rate limit with its reset", "Error: GET https://api.github.example/x: 403 API rate limit exceeded [rate reset in 2m5s]\n", true, 125 * time.Second},
		{"a rate limit with a retry after", "Error: HTTP 429: Retry-After: 40\n", true, 40 * time.Second},
		{"a rate limit without a wait", "Error: ThrottlingException: Rate exceeded\n", true, 0},
		{"a server error", "Error: 503 Service Unavailable\n", true, 0},
		{"a Cloud Run service whose healthy instances Google did not count", "Error: Error waiting to create Service: Error waiting for Creating Service: Error code 9, message: Container failed to become healthy. Startup probes timed out after 4m (24 attempts with a period of 10s each).\n", true, 0},
		{"a Cloud Run container that exits", "Error: Error waiting to create Service: Error waiting for Creating Service: Error code 9, message: The user-provided container failed to start and listen on the port.\n", false, 0},
		{"a role that has yet to propagate", "Error: InvalidParameterValueException: The role cannot be assumed by Lambda\n", true, 0},
		{"a retryable error beside a final one", createdThen404 + "\nError: Unsupported argument\n", false, 0},
		{"two retryable errors take the longer wait", "Error: 502 Bad Gateway\n\nError: HTTP 429: retry after 50s\n", true, 50 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := terraform.Retryable(failureOf(t, c.output))
			if ok != c.retry || got.Wait != c.wait || ok && got.Reason == "" {
				t.Errorf("Retryable = %+v, %v", got, ok)
			}
		})
	}
	if _, ok := terraform.Retryable(fmt.Errorf("%w: %w", terraform.ErrFinal, failureOf(t, createdThen404))); ok {
		t.Error("a failure marked final is retryable")
	}
	if _, ok := terraform.Retryable(errors.New("503 Service Unavailable")); ok {
		t.Error("an error that is no Terraform failure is retryable")
	}
}

// ticking is a clock its waits advance.
type ticking struct {
	at    time.Time
	waits []time.Duration
	err   error
}

func (c *ticking) retrier(lines *[]string) terraform.Retrier {
	return terraform.Retrier{
		Now: func() time.Time { return c.at },
		Wait: func(_ context.Context, d time.Duration) error {
			c.waits, c.at = append(c.waits, d), c.at.Add(d)
			return c.err
		},
		Line: func(m string) { *lines = append(*lines, m) },
	}
}

func TestUnitARetriedOperationKeepsToItsBound(t *testing.T) {
	transient := failureOf(t, "Error: 503 Service Unavailable\n")
	limited := failureOf(t, "Error: HTTP 429: Retry-After: 600\n")
	stopped := errors.New("stopped")
	for _, c := range []struct {
		name     string
		bound    time.Duration
		failures []error
		waitErr  error
		attempts int
		waits    []time.Duration
		want     error
	}{
		{"passes on the third attempt", time.Hour, []error{transient, transient}, nil, 3, []time.Duration{30 * time.Second, time.Minute}, nil},
		{"gives up after three attempts", 0, []error{transient, transient, transient}, nil, 3, []time.Duration{30 * time.Second, time.Minute}, terraform.ErrFailed},
		{"waits as long as the service asks", time.Hour, []error{limited}, nil, 2, []time.Duration{10 * time.Minute}, nil},
		{"never waits past its bound", 5 * time.Minute, []error{limited}, nil, 1, nil, terraform.ErrRetryWait},
		{"ends with its context", time.Hour, []error{transient}, stopped, 1, []time.Duration{30 * time.Second}, stopped},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk, lines, n := &ticking{at: time.Unix(0, 0), err: c.waitErr}, []string{}, 0
			var left time.Duration
			err := clk.retrier(&lines).Do(t.Context(), c.bound, func(l time.Duration) error {
				n, left = n+1, l
				if n <= len(c.failures) {
					return c.failures[n-1]
				}
				return nil
			})
			if !errors.Is(err, c.want) || n != c.attempts || !slices.Equal(clk.waits, c.waits) {
				t.Errorf("%d attempts, waits %v: %v", n, clk.waits, err)
			}
			if c.bound > 0 && n > 1 && left != c.bound-clk.at.Sub(time.Unix(0, 0)) {
				t.Errorf("the last attempt had %s", left)
			}
			if len(lines) != len(c.waits) {
				t.Errorf("lines %q", lines)
			}
		})
	}
}
