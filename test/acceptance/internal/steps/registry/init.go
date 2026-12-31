package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// initSteps run terraform init and tofu init in a container against the
// scenario's servers, which serve the registry host behind an HTTPS
// front: Terraform and OpenTofu discover a registry over HTTPS only.
//
// ref: decision 0014 § "Verification"
type initSteps struct {
	w *harness.World
	// registry is the registry's host and port, which the servers name in
	// server.public_url, and ca the certificate a tool trusts it by; front
	// serves it, unless the runs' front does. host, label and network are
	// the scenario's Docker, the label of the containers its end removes
	// and the network its tools run on.
	registry string
	ca       []byte
	front    *harness.IssuerFront
	host     *harness.Launchers
	label    string
	network  string
	// outputs are each workspace's last output, by name.
	outputs map[string]string
}

// initTools are the pinned releases of the tools a step names, the tag a
// scenario that runs one carries, and the runner image it runs in.
var initTools = map[string]struct {
	tool  deps.Tool
	tag   string
	image string
}{
	"terraform": {deps.Terraform, "@terraform", harness.RunnerTerraform},
	"tofu":      {deps.OpenTofu, "@tofu", harness.RunnerOpenTofu},
}

func (s *initSteps) register(sc *godog.ScenarioContext) {
	s.outputs = map[string]string{}
	sc.After(s.end)
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, behind the registry's HTTPS front$`,
		func(ctx context.Context) error { return s.servers(ctx, "") })
	harness.ProcessOnly(sc,
		`^two infraweave servers, A and B, on one database, behind the registry's HTTPS front, with the settings '([^']*)'$`,
		s.servers)
	sc.Step(`^(terraform|tofu) init of "([^"]+)" version "([^"]+)" with (?:no credential|the API key token of the (\w+) key), `+
		`in the workspace "(\w+)", exits (\d+)$`, s.init)
	sc.Step(`^(terraform|tofu) init of "([^"]+)" version "([^"]+)" with the stored login of token "(\w+)", `+
		`in the workspace "(\w+)", exits (\d+)$`, s.initLogin)
	sc.Step(`^the output of the workspace "(\w+)" holds "([^"]+)"$`, s.holds)
	sc.Step(`^the workspace "(\w+)" installed "([^"]+)" version "([^"]+)" as the module "(\w+)", `+
		`holding the files of "([^"]+)" at "(\w+)"$`, s.installed)
	sc.Step(`^the workspace "(\w+)" installed "([^"]+)" version "([^"]+)" as the module "(\w+)", whose main\.tf reads:$`,
		s.installedMain)
}

// servers binds the HTTPS front, starts the scenario's two servers with
// the front as their public URL, and serves the front to both. settings,
// when not empty, is a JSON object of the sections both servers run with.
func (s *initSteps) servers(ctx context.Context, settings string) error {
	if settings != "" {
		var sections map[string]map[string]any
		if err := json.Unmarshal([]byte(settings), &sections); err != nil {
			return fmt.Errorf("%w: the settings %s: %w", harness.ErrStep, settings, err)
		}
		maps.Copy(s.w.Settings, sections)
	}
	listen, err := harness.ContainerListenHost(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the Docker call
	}
	if s.front, err = harness.ReserveIssuerFront(ctx, listen); err != nil {
		return err //nolint:wrapcheck // names the listener
	}
	s.registry, s.ca = s.front.Host(), s.front.CA
	s.w.IDs[frontOrigin] = s.front.URL
	for range 2 {
		if _, err := s.w.StartServer(ctx, map[string]any{"public_url": s.front.URL}); err != nil {
			return err //nolint:wrapcheck // names the server
		}
	}
	apis := make([]string, 0, len(s.w.Servers))
	for _, srv := range s.w.Servers {
		apis = append(apis, srv.API)
	}
	return s.front.Serve(apis) //nolint:wrapcheck // names the fault
}

// start prepares the scenario's Docker and the network its tools reach
// the object store on, on first use.
func (s *initSteps) start(ctx context.Context) error {
	if s.host != nil {
		return nil
	}
	if s.registry == "" {
		return fmt.Errorf("%w: the scenario's servers have no HTTPS front", harness.ErrStep)
	}
	host, err := s.w.Suite.Launchers(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the Docker call
	}
	_, port, err := net.SplitHostPort(s.registry)
	if err != nil {
		return fmt.Errorf("%w: the registry host: %w", harness.ErrStep, err)
	}
	// The runs' front is among the host's ports already, and one port is
	// forwarded once.
	ports := s.w.Ports(port)
	slices.Sort(ports)
	label := kernel.NewULID().String()
	network, err := host.Network(ctx, label, slices.Compact(ports)...)
	if err != nil {
		return err //nolint:wrapcheck // names the container
	}
	s.host, s.label, s.network = host, label, network
	return nil
}

// init writes a workspace name whose module m is source at version from
// the registry host, with a CLI configuration holding the tenant's API key
// token for the host, none when tenant is empty, and the front's CA, runs
// tool init in it, and checks its exit code.
func (s *initSteps) init(ctx context.Context, tool, source, version, tenant, name string, code int) error {
	if err := s.start(ctx); err != nil {
		return err
	}
	config, err := s.credentials(ctx, tenant)
	if err != nil {
		return err
	}
	return s.run(ctx, tool, s.module(source, version), name, code, map[string]string{".terraformrc": config},
		"TF_CLI_CONFIG_FILE=/mnt/workspace/.terraformrc", "HOME=/tmp")
}

// module is a configuration whose module m is source at version from the
// registry host.
func (s *initSteps) module(source, version string) string {
	return fmt.Sprintf("module \"m\" {\n  source  = %q\n  version = %q\n}\n", s.registry+"/"+source, version)
}

// credentials is a CLI configuration holding tenant's API key token for the
// registry host, empty when tenant is.
func (s *initSteps) credentials(ctx context.Context, tenant string) (string, error) {
	if tenant == "" {
		return "", nil
	}
	t, err := s.w.Tenant(ctx, tenant)
	if err != nil {
		return "", err //nolint:wrapcheck // the harness names the tenant
	}
	return fmt.Sprintf("credentials %q {\n  token = %q\n}\n", s.registry, APIKeyToken(t.Key, t.Secret())), nil
}

// initLogin is init with the scenario's token name stored where
// terraform login and tofu login store it: credentials.tfrc.json in
// ~/.terraform.d, under the registry host, and no CLI configuration.
//
// ref: report 15 § 9.5
func (s *initSteps) initLogin(ctx context.Context, tool, source, version, token, name string, code int) error {
	if err := s.start(ctx); err != nil {
		return err
	}
	tok, ok := s.w.Tokens[token]
	if !ok {
		return fmt.Errorf("%w: no token %q", harness.ErrStep, token)
	}
	stored, err := json.Marshal(map[string]any{
		"credentials": map[string]any{s.registry: map[string]string{"token": tok}},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return s.run(ctx, tool, s.module(source, version), name, code,
		map[string]string{"home/.terraform.d/credentials.tfrc.json": string(stored)},
		"HOME=/mnt/workspace/home")
}

// run writes a workspace name whose configuration is main, with extra files
// and the front's CA, runs tool init in it with env besides the
// automation's, and checks its exit code.
func (s *initSteps) run(ctx context.Context, tool, main, name string, code int, extra map[string]string, env ...string) error {
	pinned := initTools[tool]
	if !slices.Contains(s.w.Tags, pinned.tag) {
		return fmt.Errorf("%w: a scenario that runs %s needs %s", harness.ErrStep, tool, pinned.tag)
	}
	dir := filepath.Join(s.w.Dir, "workspace-"+name)
	files := map[string]string{
		"main.tf": main,
		"ca.pem":  string(s.ca),
	}
	maps.Copy(files, extra)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	for f, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o750); err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o600); err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
	}
	bin, err := s.w.Suite.Deps.Tool(ctx, pinned.tool, s.host.Arch)
	if err != nil {
		return err //nolint:wrapcheck // names the tool
	}
	if err := s.host.EnsureRunnerImage(ctx, pinned.image); err != nil {
		return err //nolint:wrapcheck // names the image
	}
	var hosts []string
	if runtime.GOOS == "linux" {
		// The host network has no name for the host; Docker Desktop's
		// containers resolve it themselves.
		hosts = []string{deps.HostGateway}
	}
	run, err := s.host.RunTool(ctx, harness.ToolRun{
		Scenario: s.label, Network: s.network, Bin: bin, Dir: dir, Image: pinned.image, Hosts: hosts,
		Env: append([]string{
			"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1", "SSL_CERT_FILE=/mnt/workspace/ca.pem",
		}, env...),
		Args: []string{"init", "-no-color"},
	})
	if err != nil {
		return err //nolint:wrapcheck // names the container
	}
	ctx, cancel := context.WithTimeout(ctx, deps.WaitLimit)
	defer cancel()
	got, stdout, stderr, err := run.Wait(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the container
	}
	s.outputs[name] = stdout + stderr
	if got != code {
		return fmt.Errorf("%w: %s init exited %d, want %d: %s%s", harness.ErrStep, tool, got, code, stdout, stderr)
	}
	return nil
}

// holds checks that the workspace's last output holds want.
func (s *initSteps) holds(name, want string) error {
	if !strings.Contains(s.outputs[name], want) {
		return fmt.Errorf("%w: the output of %s does not hold %q: %s", harness.ErrStep, name, want, s.outputs[name])
	}
	return nil
}

// directory is the directory of the workspace name that its
// .terraform/modules/modules.json gives module key, source at version.
func (s *initSteps) directory(name, source, version, key string) (fs.FS, error) {
	workspace := os.DirFS(filepath.Join(s.w.Dir, "workspace-"+name)) //nolint:forbidigo // the scenario's workspace, not a repository file
	raw, err := fs.ReadFile(workspace, ".terraform/modules/modules.json")
	if err != nil {
		return nil, fmt.Errorf("%w: modules.json: %w", harness.ErrStep, err)
	}
	var manifest struct {
		Modules []struct {
			Key     string `json:"Key"`     //nolint:tagliatelle // Terraform's manifest names
			Source  string `json:"Source"`  //nolint:tagliatelle // as above
			Version string `json:"Version"` //nolint:tagliatelle // as above
			Dir     string `json:"Dir"`     //nolint:tagliatelle // as above
		} `json:"Modules"` //nolint:tagliatelle // as above
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("%w: modules.json: %w", harness.ErrStep, err)
	}
	var installed string
	for _, m := range manifest.Modules {
		if m.Key == key && m.Source == s.registry+"/"+source && m.Version == version {
			installed = m.Dir
		}
	}
	if installed == "" {
		return nil, fmt.Errorf("%w: modules.json names no %s %s %s: %s", harness.ErrStep, key, source, version, raw)
	}
	root, err := fs.Sub(workspace, path.Clean(installed))
	if err != nil {
		return nil, fmt.Errorf("%w: the installed module: %w", harness.ErrStep, err)
	}
	return root, nil
}

// installedMain checks that the workspace's module key is source at version
// and that its main.tf reads want.
func (s *initSteps) installedMain(name, source, version, key string, want *godog.DocString) error {
	root, err := s.directory(name, source, version, key)
	if err != nil {
		return err
	}
	got, err := fs.ReadFile(root, "main.tf")
	if err != nil {
		return fmt.Errorf("%w: the installed module: %w", harness.ErrStep, err)
	}
	if strings.TrimSpace(string(got)) != want.Content {
		return fmt.Errorf("%w: the installed main.tf reads %q, want %q", harness.ErrStep, got, want.Content)
	}
	return nil
}

// installed checks that the workspace's module key is source at version and
// that its directory holds exactly the files of the repository repo at the
// commit kept as commit.
func (s *initSteps) installed(ctx context.Context, name, source, version, key, repo, commit string) error {
	root, err := s.directory(name, source, version, key)
	if err != nil {
		return err
	}
	gitea, err := s.w.Suite.Deps.Gitea(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @vcs
	}
	want, err := gitea.Files(ctx, gitea.Repository(s.w.IDs[repo+".url"]), s.w.IDs[commit])
	if err != nil {
		return err //nolint:wrapcheck // names the repository
	}
	got := map[string]string{}
	if err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, p)
		if err != nil {
			return err //nolint:wrapcheck // names the file
		}
		got[p] = string(b)
		return nil
	}); err != nil {
		return fmt.Errorf("%w: the installed module: %w", harness.ErrStep, err)
	}
	if !maps.Equal(got, want) {
		return fmt.Errorf("%w: the installed module holds %v, want %v", harness.ErrStep,
			slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	return nil
}

// end removes the scenario's tool containers and closes the front.
func (s *initSteps) end(ctx context.Context, _ *godog.Scenario, failed error) (context.Context, error) {
	ctx = context.WithoutCancel(ctx)
	var err error
	if failed != nil && len(s.outputs) > 0 {
		dir := filepath.Join(s.w.Suite.Out, harness.Slug(s.w.Name))
		var b strings.Builder
		for _, n := range slices.Sorted(maps.Keys(s.outputs)) {
			fmt.Fprintf(&b, "$ init in %s\n%s\n", n, s.outputs[n])
		}
		err = errors.Join(os.MkdirAll(dir, 0o750), os.WriteFile(filepath.Join(dir, "tools.log"), []byte(b.String()), 0o600))
	}
	if s.host != nil {
		err = errors.Join(err, s.host.Remove(ctx, harness.LabelScenario, s.label))
	}
	if s.front != nil {
		err = errors.Join(err, s.front.Close(ctx))
	}
	return ctx, err
}
