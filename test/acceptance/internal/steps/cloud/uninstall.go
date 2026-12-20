package cloud

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/pkg/client/operator"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// secondSecret is the second installation's operator application's
// client secret.
const secondSecret = "acceptance-entra-second-client-secret" //nolint:gosec // a test credential

// uninstallSteps run infraweave uninstall against the scenario's
// installation, whose servers are A and B, and serve a second
// installation, on a database of its own, against the same Entra ID and
// Google Cloud, whose principals the uninstall must leave.
type uninstallSteps struct {
	w     *harness.World
	entra *entraSteps
	gcp   *gcpIntegrationSteps
	// second is the second installation's server, its operator
	// application and its integration project.
	second         *harness.Server
	secondApp      string
	secondProject  string
	installProject string
	// out and exit are the last uninstall's output and exit code.
	out  string
	exit int
}

func (u *uninstallSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if u.second != nil {
			return ctx, u.second.Stop(ctx)
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^a second installation, on a database of its own, signs in to Entra ID as the operator application `+
		`"([0-9a-f-]{36})" and creates stacks' Google Cloud service accounts in the project "([a-z][a-z0-9-]+)", and its `+
		`account "acme" holds the stack "Infra" with a Google Cloud integration and the Azure integration "Second"$`, u.secondInstallation)
	harness.ProcessOnly(sc, `^the operator runs infraweave uninstall( --delete)? through ([AB])$`, u.run)
	sc.Step(`^the uninstall exits (\d+) and prints exactly:$`, u.printsExactly)
	sc.Step(`^the uninstall exits (\d+) and prints, among its lines:$`, u.printsAmong)
	sc.Step(`^the (installation's|second installation's) operator application owns (\d+) Entra applications?$`, u.owns)
	sc.Step(`^the (installation's|second installation's) integration project holds (\d+) iw- service accounts?$`, u.holds)
	harness.ProcessOnly(sc, `^a failed call left the Entra application "([^"]+)", kept as "(\w+)", owned by the installation's `+
		`operator application, and the service account "(iw-[a-z0-9-]+)" in its integration project$`, u.leftBehind)
	sc.Step(`^the operator API through ([AB]) with token "(\w+)" lists no organization$`, u.noOrganization)
}

// operatorApp and project are the operator application and the
// integration project of the installation the step names.
func (u *uninstallSteps) operatorApp(which string) string {
	if which == "second installation's" {
		return u.secondApp
	}
	return operatorClient
}

func (u *uninstallSteps) project(which string) string {
	if which == "second installation's" {
		return u.secondProject
	}
	return u.installProject
}

// need refuses a step before the scenario's installation has both fakes.
func (u *uninstallSteps) need() error {
	if u.entra.fake == nil || u.gcp.fake == nil {
		return fmt.Errorf("%w: the installation has no Entra application or Google Cloud project", harness.ErrStep)
	}
	if u.installProject == "" {
		gcp, _ := u.w.Settings["cloud"]["gcp"].(map[string]any)
		u.installProject, _ = gcp["project"].(string)
	}
	return nil
}

// secondInstallation starts one more infraweave all, on a new database,
// with the scenario's cloud settings but the operator application app,
// registered in the operator's tenant with a secret of its own, and the
// project, which the installation's Google Cloud identity administers as
// well; seeds the accountAdmin tenant there and creates its stack, the
// stack's Google Cloud integration and an Azure integration.
func (u *uninstallSteps) secondInstallation(ctx context.Context, app, project string) error {
	if err := u.need(); err != nil {
		return err
	}
	u.entra.fake.AddSecret(operatorTenant, app, secondSecret)
	u.gcp.fake.AddProject(project)
	u.secondApp, u.secondProject = app, project
	db, err := u.w.Suite.Deps.Postgres(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @postgres
	}
	dir := filepath.Join(u.w.Dir, "second-installation")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	config, err := harness.ServerConfig(db.DSN, filepath.Join(dir, "objects"), nil)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	if config, err = u.withCloud(config, app, project); err != nil {
		return err
	}
	bin, err := harness.Binary(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	env := append(u.w.Environment(), "AZURE_CLIENT_ID="+app, "AZURE_CLIENT_SECRET="+secondSecret)
	if u.second, err = harness.StartServer(ctx, bin, dir, u.w.CoverDir, "all", config, env...); err != nil {
		return err //nolint:wrapcheck // names itself
	}
	api, _, err := harness.Authenticated(ctx, db, "http://"+u.second.API, harness.AccountAdmin)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/stacks", `{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}`},
		{http.MethodPut, "/api/v1/stacks/infra/gcp-service-account", `{"tokenScopes":["https://www.googleapis.com/auth/compute"]}`},
		{http.MethodPost, "/api/v1/azure-integrations", `{"name":"Second","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}`},
	} {
		if _, err := api.Do(ctx, r.method, r.path, rawJSON(r.body)); err != nil {
			return fmt.Errorf("%w: the second installation's %s %s: %w", harness.ErrStep, r.method, r.path, err)
		}
	}
	return nil
}

// rawJSON is a request body already encoded.
type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// withCloud is config with the scenario's cloud settings, but app as
// cloud.azure.client_id and project as cloud.gcp.project when they are
// set.
func (u *uninstallSteps) withCloud(config []byte, app, project string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(config, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	cloud := map[string]any{}
	for k, v := range u.w.Settings["cloud"] {
		section, _ := v.(map[string]any)
		cloud[k] = maps.Clone(section)
	}
	if azure, ok := cloud["azure"].(map[string]any); ok && app != "" {
		azure["client_id"] = app
	}
	if gcp, ok := cloud["gcp"].(map[string]any); ok && project != "" {
		gcp["project"] = project
	}
	doc["cloud"] = cloud
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return out, nil
}

// run runs infraweave uninstall, with --delete when del says so, as the
// operator does: with server.public_url at the replica and the
// scenario's cloud settings and environment, the operator key named by
// --operator-key and its secret on standard input.
func (u *uninstallSteps) run(ctx context.Context, del, replica string) error {
	if err := u.need(); err != nil {
		return err
	}
	i := 0
	if replica == "B" {
		i = 1
	}
	if len(u.w.Servers) <= i {
		return fmt.Errorf("%w: no server %s", harness.ErrStep, replica)
	}
	db, err := u.w.Database(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	// The servers' own configuration file, as an operator passes it,
	// with the replica's listener as the public URL.
	config, err := yaml.Marshal(map[string]any{
		"server":   map[string]any{"public_url": "http://" + u.w.Servers[i].API},
		"database": map[string]any{"url": db.DSN},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if config, err = u.withCloud(config, "", ""); err != nil {
		return err
	}
	path := filepath.Join(u.w.Dir, "uninstall.yaml")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	bin, err := harness.Binary(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	if err := u.keepOrganizations(ctx); err != nil {
		return err
	}
	args := []string{"uninstall", "--config", path, "--operator-key", harness.OperatorKey}
	if del != "" {
		args = append(args, "--delete")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(append(os.Environ(), "GOCOVERDIR="+u.w.CoverDir), u.w.Environment()...)
	cmd.Stdin = strings.NewReader(harness.OperatorSecret() + "\n")
	out, err := cmd.CombinedOutput()
	u.out, u.exit = string(out), 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		u.exit = exit.ExitCode()
	} else if err != nil {
		return fmt.Errorf("%w: infraweave uninstall: %w", harness.ErrStep, err)
	}
	if strings.Contains(u.out, harness.OperatorSecret()) {
		return fmt.Errorf("%w: the uninstall printed the operator key's secret", harness.ErrStep)
	}
	return nil
}

// resolve is the step's text with each {organization:<slug>} the
// organization's ID and name, as the operator API reads it, and every
// other {name} resolved as the scenario's IDs are.
func (u *uninstallSteps) resolve(text string) (string, error) {
	for {
		start := strings.Index(text, "{organization:")
		if start < 0 {
			return u.w.Resolve(text), nil
		}
		end := strings.Index(text[start:], "}")
		if end < 0 {
			return "", fmt.Errorf("%w: an unclosed placeholder in %q", harness.ErrStep, text)
		}
		slug := text[start+len("{organization:") : start+end]
		org, err := u.organization(slug)
		if err != nil {
			return "", err
		}
		text = text[:start] + org + text[start+end+1:]
	}
}

// keepOrganizations keeps the ID and name of every organization the
// operator API of the scenario's first server lists, as
// {organization:<slug>}, before an uninstall deletes them.
func (u *uninstallSteps) keepOrganizations(ctx context.Context) error {
	c, err := sdk.New("http://"+u.w.Servers[0].API, sdk.WithRetry(sdk.NoRetry), sdk.WithAPIKey(harness.OperatorKey, harness.OperatorSecret()))
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	params := &operator.OrganizationsParams{}
	for {
		resp, err := c.Operator.OrganizationsWithResponse(ctx, params)
		if err != nil {
			return fmt.Errorf("%w: list the organizations: %w", harness.ErrStep, err)
		}
		if resp.JSON200 == nil {
			return fmt.Errorf("%w: the organizations answered %d %s", harness.ErrStep, resp.StatusCode(), resp.Body)
		}
		for _, o := range resp.JSON200.Items {
			u.w.IDs["organization:"+o.Slug] = o.Id + " " + o.Name
		}
		if resp.JSON200.NextCursor == nil {
			return nil
		}
		params.Cursor = resp.JSON200.NextCursor
	}
}

// organization is the ID and name of the organization slug that
// keepOrganizations kept.
func (u *uninstallSteps) organization(slug string) (string, error) {
	v, ok := u.w.IDs["organization:"+slug]
	if !ok {
		return "", fmt.Errorf("%w: no organization %s was listed before the uninstall", harness.ErrStep, slug)
	}
	return v, nil
}

// printsExactly checks the last uninstall's exit code and its whole
// output, line by line.
func (u *uninstallSteps) printsExactly(exit int, doc *godog.DocString) error {
	want, err := u.resolve(doc.Content)
	if err != nil {
		return err
	}
	if u.exit != exit || strings.TrimSpace(u.out) != strings.TrimSpace(want) {
		return fmt.Errorf("%w: the uninstall exited %d and printed\n%s\nwant %d and\n%s", harness.ErrStep, u.exit, u.out, exit, want)
	}
	return nil
}

// printsAmong checks the last uninstall's exit code and that each line
// of the step's text starts a line of its output.
func (u *uninstallSteps) printsAmong(exit int, doc *godog.DocString) error {
	want, err := u.resolve(doc.Content)
	if err != nil {
		return err
	}
	if u.exit != exit {
		return fmt.Errorf("%w: the uninstall exited %d, want %d:\n%s", harness.ErrStep, u.exit, exit, u.out)
	}
	lines := strings.Split(u.out, "\n")
	for _, w := range strings.Split(strings.TrimSpace(want), "\n") {
		w = strings.TrimSpace(w)
		found := false
		for _, l := range lines {
			if strings.HasPrefix(l, w) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: the uninstall printed no line starting %q:\n%s", harness.ErrStep, w, u.out)
		}
	}
	return nil
}

// owns checks how many applications the installation's operator
// application owns in Entra ID.
func (u *uninstallSteps) owns(which string, n int) error {
	if err := u.need(); err != nil {
		return err
	}
	app, got := u.operatorApp(which), 0
	for _, a := range u.entra.fake.Applications() {
		if a.Owner == app {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("%w: the operator application %s owns %d applications, want %d", harness.ErrStep, app, got, n)
	}
	return nil
}

// holds checks how many iw- service accounts the installation's
// integration project holds.
func (u *uninstallSteps) holds(which string, n int) error {
	if err := u.need(); err != nil {
		return err
	}
	project, got := u.project(which), 0
	for _, a := range u.gcp.fake.Created() {
		if a.ProjectID == project && strings.HasPrefix(a.Email, "iw-") {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("%w: the project %s holds %d iw- service accounts, want %d", harness.ErrStep, project, got, n)
	}
	return nil
}

// leftBehind gives the installation an Entra application its operator
// application owns and an iw- service account in its project that no
// integration names, as a call that failed after the cloud's write
// leaves them.
func (u *uninstallSteps) leftBehind(name, keep, account string) error {
	if err := u.need(); err != nil {
		return err
	}
	u.w.IDs[keep] = u.entra.fake.AddOwned(operatorClient, name).ID
	u.gcp.fake.AddCreated(u.installProject, account)
	return nil
}

// noOrganization checks that the operator API lists no organization.
func (u *uninstallSteps) noOrganization(ctx context.Context, replica, token string) error {
	c, err := u.w.Client(replica, u.w.Tokens[token])
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	resp, err := c.Operator.OrganizationsWithResponse(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if resp.JSON200 == nil || len(resp.JSON200.Items) != 0 {
		return fmt.Errorf("%w: the organizations answered %d %s", harness.ErrStep, resp.StatusCode(), resp.Body)
	}
	return nil
}
