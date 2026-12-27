package vcslive

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hookApplies is a terraform that fails each apply with the output of its
// turn, and passes once its outputs run out, on a fake clock.
type hookApplies struct {
	outputs []string
	applies int
	now     time.Time
	waited  time.Duration
}

func (h *hookApplies) hooks(t *testing.T) TerraformHooks {
	t.Helper()
	h.now = time.Date(2026, 12, 15, 23, 58, 0, 0, time.UTC)
	return TerraformHooks{
		Root: "root", Data: "data", Variables: "stage.tfvars.json", Directory: t.TempDir(),
		Run: func(cmd *exec.Cmd) error {
			if !slices.Contains(cmd.Args, "apply") || !slices.Contains(cmd.Args, "-chdir=root") || !slices.Contains(cmd.Env, "TF_DATA_DIR=data") {
				t.Errorf("ran %v", cmd.Args)
			}
			h.applies++
			if h.applies > len(h.outputs) {
				_, _ = io.WriteString(cmd.Stdout, "Apply complete!\n")
				return nil
			}
			_, _ = io.WriteString(cmd.Stdout, h.outputs[h.applies-1])
			return errors.New("exit status 1")
		},
		Now: func() time.Time { return h.now },
		Wait: func(_ context.Context, d time.Duration) error {
			h.now = h.now.Add(d)
			h.waited += d
			return nil
		},
	}
}

// refused is Bitbucket Cloud's answer to a hook whose URL it cannot
// resolve yet, as Terraform prints it.
const refused = "bitbucket_hook.lab[0]: Creating...\n\nError: API Error: 400 2.0/repositories/lab/infraweave-lab-1/hooks Bad request " +
	`{"url": ["Not an allowed webhook destination: URL resolution failed"]}` + "\n"

func TestUnitAHookBitbucketCannotResolveYetIsAppliedAgain(t *testing.T) {
	h := &hookApplies{outputs: []string{refused, refused}}
	hooks := h.hooks(t)
	if err := hooks.Set(t.Context(), "https://unit.trycloudflare.com/webhooks/vcs/bitbucket_cloud/1", "secret"); err != nil {
		t.Fatalf("Set = %v", err)
	}
	if h.applies != 3 || h.waited != 2*resolutionRetry {
		t.Errorf("applied %d times, waiting %s; want three applies, two waits", h.applies, h.waited)
	}
	log, err := os.ReadFile(filepath.Join(hooks.Directory, "terraform-hooks.log")) //nolint:forbidigo // the private log the test just wrote
	if err != nil || strings.Count(string(log), UnresolvedDestination) != 2 || !strings.Contains(string(log), "Apply complete!") {
		t.Errorf("the private log keeps every apply: %q, %v", log, err)
	}
}

// TestUnitAHookAzureAnswersWithHTMLIsAppliedAgain checks the removal of the
// hooks, which has neither a destination nor a secret.
func TestUnitAHookAzureAnswersWithHTMLIsAppliedAgain(t *testing.T) {
	h := &hookApplies{outputs: []string{"Error: Error deleting service hook subscription: invalid character '<' looking for beginning of value\n"}}
	hooks := h.hooks(t)
	if err := hooks.Set(t.Context(), "", ""); err != nil || h.applies != 2 {
		t.Errorf("Set = %v after %d applies; want success on the second", err, h.applies)
	}
}

func TestUnitAHookBitbucketKeepsRefusingFailsAtTheBound(t *testing.T) {
	outputs := make([]string, 1000)
	for i := range outputs {
		outputs[i] = refused
	}
	h := &hookApplies{outputs: outputs}
	hooks := h.hooks(t)
	err := hooks.Set(t.Context(), "https://unit.trycloudflare.com/webhooks/vcs/bitbucket_cloud/1", "secret")
	if !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "still failing after 10m0s: Error: API Error: 400") {
		t.Fatalf("Set = %v; want ErrHook naming the bound and the provider's answer", err)
	}
	if h.waited < ResolutionBound-resolutionRetry || h.waited > ResolutionBound {
		t.Errorf("waited %s; want the bound, %s", h.waited, ResolutionBound)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "trycloudflare") {
		t.Errorf("Set = %v; its error carries private material", err)
	}
}

// Only Bitbucket's unresolvable destination is applied again: any other
// failure, a 400 for another reason included, fails at once.
func TestUnitAnyOtherHookFailureIsNotAppliedAgain(t *testing.T) {
	for output, want := range map[string]string{
		"Error: API Error: 400 2.0/repositories/lab/infraweave-lab-1/hooks Bad request {\"url\": [\"Enter a valid URL.\"]}\n": "Enter a valid URL.",
		"Creating...\nError: API Error: 401 Unauthorized\n":                                                                   ": Error: API Error: 401 Unauthorized",
		"Error: hook https://unit.trycloudflare.com/webhooks refused token s3cr3t\n":                                          "hook https://<hook host>/webhooks refused token <hook secret>",
		"": "Terraform printed no error",
	} {
		h := &hookApplies{outputs: []string{output}}
		hooks := h.hooks(t)
		err := hooks.Set(t.Context(), "https://unit.trycloudflare.com/webhooks/vcs/bitbucket_cloud/1", "s3cr3t")
		if !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), want) || h.applies != 1 || h.waited != 0 {
			t.Errorf("output %q: Set = %v after %d applies, waiting %s; want one failed apply", output, err, h.applies, h.waited)
		}
	}
}

// Terraform may wrap a long error line; the refusal is still recognized.
func TestUnitAWrappedRefusalIsStillUnresolved(t *testing.T) {
	if !passing("Error: API Error: 400 Bad request {\"url\": [\"Not an allowed webhook\n  destination: URL resolution failed\"]}") {
		t.Error("a wrapped refusal was not recognized")
	}
}

func TestUnitAHookRetryStopsWhenItsWaitIsCancelled(t *testing.T) {
	h := &hookApplies{outputs: []string{refused, refused}}
	hooks := h.hooks(t)
	hooks.Wait = func(context.Context, time.Duration) error { return context.Canceled }
	err := hooks.Set(t.Context(), "https://unit.trycloudflare.com/webhooks/vcs/bitbucket_cloud/1", "secret")
	if !errors.Is(err, ErrHook) || !errors.Is(err, context.Canceled) || h.applies != 1 {
		t.Errorf("Set = %v after %d applies; want the cancellation after one", err, h.applies)
	}
}

func TestUnitAHookWaitOnTheClockEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (TerraformHooks{}).wait(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("wait = %v; want the cancellation", err)
	}
	if err := (TerraformHooks{}).wait(t.Context(), time.Millisecond); err != nil {
		t.Errorf("wait = %v", err)
	}
	if (TerraformHooks{}).now().IsZero() {
		t.Error("the default clock is zero")
	}
}

// Set keeps what each apply created, a failed one's included, read from
// Terraform's output however its lines end.
func TestUnitAHookApplyKeepsWhatItCreated(t *testing.T) {
	partial := "azuredevops_servicehook_webhook_tfs.lab[\"push\"]: Creating...\r\n" +
		"azuredevops_servicehook_webhook_tfs.lab[\"push\"]: Creation complete after 1s [id=push-id]\r\n" + refused
	h := &hookApplies{outputs: []string{partial}}
	hooks := h.hooks(t)
	run := hooks.Run
	hooks.Run = func(cmd *exec.Cmd) error {
		if h.applies == 1 {
			_, _ = io.WriteString(cmd.Stdout, "azuredevops_servicehook_webhook_tfs.lab[\"commented\"]: Creation complete after 0s [id=comment-id]\n"+
				"azuredevops_servicehook_webhook_tfs.lab[\"push\"]: Refreshing state... [id=push-id]\n")
		}
		return run(cmd)
	}
	if err := hooks.Set(t.Context(), "https://unit.trycloudflare.com/webhooks/vcs/azure_devops/1", "secret"); err != nil {
		t.Fatalf("Set = %v", err)
	}
	want := []CreatedHook{
		{Address: `azuredevops_servicehook_webhook_tfs.lab["push"]`, ID: "push-id"},
		{Address: `azuredevops_servicehook_webhook_tfs.lab["commented"]`, ID: "comment-id"},
	}
	if !slices.Equal(hooks.Created, want) {
		t.Errorf("Created = %+v; want %+v", hooks.Created, want)
	}
}
