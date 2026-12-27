package vcslive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/private"
)

// ResolutionBound is how long Set applies the hooks again after a failure a
// later apply can pass. Its length is for Bitbucket Cloud, which refuses a
// hook URL it cannot resolve. It is infraweave-lab's
// tunnel.ReachBound: the lab has proved the tunnel's hostname resolves
// through public resolvers before any scenario runs, so a refusal after
// that is the provider's own resolver still catching up, which the same
// bound covers.
const ResolutionBound = 10 * time.Minute

// resolutionRetry is the wait between applies of a refused hook.
const resolutionRetry = 15 * time.Second

// The failures a later apply can pass: Bitbucket Cloud's refusal of a hook
// URL whose hostname its resolver cannot resolve yet, and a page of HTML in
// place of an API's JSON, which Azure DevOps answers when a request fails in
// front of its API.
const (
	UnresolvedDestination = "Not an allowed webhook destination: URL resolution failed"
	HTMLAnswer            = "invalid character '<' looking for beginning of value"
)

// TerraformHooks applies only the provider root's optional hook
// configuration after the served API creates an integration. It applies
// the stage the vcs platform applied: Root with the stage's data
// directory, Data, which holds its initialized providers and its state's
// location, and the stage's variables file, Variables, which names the
// run's owner and repository suffix. Its private variable file never
// reaches a command-line argument value, and a step error carries
// Terraform's error without the hook's host and secret.
type TerraformHooks struct {
	Root, Data, Variables, Directory string
	// Run runs one terraform apply; nil is the command's own Run.
	Run func(*exec.Cmd) error
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Wait waits between applies; nil waits on a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Created lists, in order, each resource an apply of Set created, with
	// the ID its provider gave it, failed applies included, since what they
	// created exists on the provider.
	Created []CreatedHook
}

// CreatedHook is one resource a hook apply created: its Terraform address,
// such as azuredevops_servicehook_webhook_tfs.lab["commented"], and its ID.
type CreatedHook struct {
	Address string `json:"address"`
	ID      string `json:"id"`
}

// creationComplete is the line Terraform prints for each resource an apply
// created.
var creationComplete = regexp.MustCompile(`(?m)^(\S+): Creation complete after \S+ \[id=([^\]\s]+)\]$`)

// created reads the resources an apply's output says it created.
func created(output string) []CreatedHook {
	matches := creationComplete.FindAllStringSubmatch(strings.ReplaceAll(output, "\r\n", "\n"), -1)
	out := make([]CreatedHook, 0, len(matches))
	for _, m := range matches {
		out = append(out, CreatedHook{Address: m[1], ID: m[2]})
	}
	return out
}

// Set supplies the current integration destination; an empty destination
// removes all hooks. The provider's credentials remain in the environment
// the platform started the scenarios with. An apply that fails with
// UnresolvedDestination or HTMLAnswer is applied again for up to
// ResolutionBound; any other failure fails at once, with Terraform's error. What each apply created is added to Created.
func (t *TerraformHooks) Set(ctx context.Context, destination, secret string) error {
	if err := os.MkdirAll(t.Directory, 0o700); err != nil {
		return fmt.Errorf("%w: create private Terraform directory", ErrHook)
	}
	variables, err := json.Marshal(map[string]string{"hook_url": destination, "hook_secret": secret})
	if err != nil {
		return fmt.Errorf("%w: encode hook variables", ErrHook)
	}
	defer clear(variables)
	file, err := os.CreateTemp(t.Directory, "hooks-*.tfvars.json")
	if err != nil {
		return fmt.Errorf("%w: create private hook variables", ErrHook)
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	if err := private.Restrict(name); err != nil {
		_ = file.Close()
		return fmt.Errorf("%w: restrict hook variables", ErrHook)
	}
	_, writeErr := file.Write(variables)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return fmt.Errorf("%w: write hook variables", ErrHook)
	}
	log, err := os.OpenFile(filepath.Join(t.Directory, "terraform-hooks.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%w: create private hook diagnostics", ErrHook)
	}
	defer func() { _ = log.Close() }()
	if err := private.Restrict(log.Name()); err != nil {
		return fmt.Errorf("%w: restrict hook diagnostics", ErrHook)
	}
	deadline := t.now().Add(ResolutionBound)
	for {
		var output bytes.Buffer
		cmd := exec.CommandContext(ctx, "terraform", "-chdir="+t.Root, "apply", "-input=false", "-auto-approve", "-no-color",
			"-var-file="+t.Variables, "-var-file="+name)
		cmd.Env = append(os.Environ(), "TF_DATA_DIR="+t.Data, "TF_IN_AUTOMATION=1", "TF_INPUT=0")
		cmd.Stdout = io.MultiWriter(log, &output)
		cmd.Stderr = cmd.Stdout
		err := t.run(cmd)
		t.Created = append(t.Created, created(output.String())...)
		if err == nil {
			return nil
		}
		cause := failure(output.String(), destination, secret)
		if !passing(output.String()) {
			return fmt.Errorf("%w: apply repository hooks: %s", ErrHook, cause)
		}
		if !t.now().Before(deadline) {
			return fmt.Errorf("%w: apply repository hooks: still failing after %s: %s", ErrHook, ResolutionBound, cause)
		}
		if err := t.wait(ctx, resolutionRetry); err != nil {
			return fmt.Errorf("%w: apply repository hooks again after %s: %w", ErrHook, cause, err)
		}
	}
}

// passing reports whether an apply's output carries a failure a later apply
// can pass, however Terraform wrapped its lines.
func passing(output string) bool {
	text := strings.Join(strings.Fields(output), " ")
	return strings.Contains(text, UnresolvedDestination) || strings.Contains(text, HTMLAnswer)
}

// maxFailure bounds the Terraform output a step error carries.
const maxFailure = 2000

// failure is what an apply's output says from its first error on, without the
// hook's secret and host, which reaches the lab while its scenarios run.
func failure(output, destination, secret string) string {
	i := strings.Index(output, "Error: ")
	if i < 0 {
		return "Terraform printed no error; its output is in terraform-hooks.log"
	}
	private := []string{}
	if secret != "" {
		private = append(private, secret, "<hook secret>")
	}
	if u, err := url.Parse(destination); err == nil && u.Host != "" {
		private = append(private, u.Host, "<hook host>")
	}
	text := strings.NewReplacer(private...).Replace(strings.Join(strings.Fields(output[i:]), " "))
	return strings.ToValidUTF8(text[:min(len(text), maxFailure)], "")
}

func (t TerraformHooks) run(cmd *exec.Cmd) error {
	if t.Run != nil {
		return t.Run(cmd)
	}
	return cmd.Run() //nolint:wrapcheck // Set names the failure
}

func (t TerraformHooks) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t TerraformHooks) wait(ctx context.Context, d time.Duration) error {
	if t.Wait != nil {
		return t.Wait(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}
