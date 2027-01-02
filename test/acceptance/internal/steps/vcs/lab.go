package vcs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// labSteps reach the lab a @vcs-provider-integration scenario's
// @version-control-provider: tag names: the real provider and repository
// the vcs-provider-integration run provisioned and names through labrepo's
// variables. They run only in that run.
type labSteps struct {
	w *harness.World
}

func (l *labSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the version control provider's repository$`, l.repository)
	(&liveLabSteps{w: l.w}).register(sc)
}

// repository keeps the lab as {labHost}, {labUser}, {labToken},
// {labNamespace} and {labRepository}, and the fixed history's commits
// as {labBase} and {labHead}. A lab whose variables are unset is not
// configured, which fails the scenario.
func (l *labSteps) repository() error {
	lab, err := labrepo.FromEnv(labrepo.EnvNamespace, labrepo.EnvRepository)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if slices.Contains(l.w.Tags, "@version-control-provider:github") && lab.Host == "" {
		lab.Host = "https://api.github.com"
	}
	escaped, err := json.Marshal(lab.Token)
	if err != nil {
		return fmt.Errorf("encode lab credential: %w", err)
	}
	l.w.IDs["labKey"] = strings.Trim(string(escaped), `"`)
	for k, v := range map[string]string{
		"labHost": lab.Host, "labUser": lab.User, "labToken": lab.Token,
		"labNamespace": lab.Namespace, "labRepository": lab.Repository,
		"labBase": labrepo.Base, "labHead": labrepo.Head,
	} {
		l.w.IDs[k] = v
	}
	return nil
}

// VCS returns the settings and certificates a @vcs-provider-integration
// scenario's servers need to reach its lab. A deployed server trusts only
// what its deployment trusts, so on the deployed target the lab gives it
// nothing; a deployed server refuses any CA a fake returns. Hosted
// gitlab.com's CA file is the system's roots, which the deployed server
// trusts already.
func (*labSteps) VCS(_ context.Context, w *harness.World) (map[string]any, []byte, error) {
	if w.Deployed() {
		return nil, nil, nil
	}
	vcs := map[string]any{}
	ca, err := labVCS(w.Suite.T, w.Tags, vcs)
	return vcs, ca, err
}

// Stop has nothing to stop: the lab outlives the run.
func (*labSteps) Stop() {}

// labVCS adds to vcs the settings a @vcs-provider-integration scenario's
// servers need to reach its lab, and returns the certificates they must
// trust beyond the system's. Every lab's servers trust its CA file when it
// names one; each scenario registers its account's integration through the
// API.
func labVCS(tb testing.TB, tags []string, _ map[string]any) ([]byte, error) {
	tb.Helper()
	if !slices.Contains(tags, "@vcs-provider-integration") {
		return nil, nil
	}
	f := os.Getenv(labrepo.EnvCAFile)
	if f == "" {
		return nil, nil
	}
	ca, err := repofiles.Read(tb, f)
	if err != nil {
		return nil, fmt.Errorf("lab CA: %w", err)
	}
	return ca, nil
}
