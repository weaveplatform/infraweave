package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// providerInstallSteps pack the stand-in provider for the tools' platform
// and install it with terraform init and tofu init, over the workspaces of
// init and the files of versions.
type providerInstallSteps struct {
	init     *initSteps
	versions *providerVersionSteps
}

func (s *providerInstallSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the provider archive "(\w+)" holds the stand-in provider for the tools' platform as "([^"]+)"$`, s.archive)
	sc.Step(`^(terraform|tofu) init of the provider "([^"]+)" version "([^"]+)" with `+
		`(?:no credential|the API key token of the (\w+) key), in the workspace "(\w+)", exits (\d+)$`, s.install)
	sc.Step(`^the workspace "(\w+)" installed the provider "([^"]+)" version "([^"]+)" from the archive "(\w+)"$`, s.installed)
	sc.Step(`^the workspace "(\w+)" installed no provider, and its output names "([^"]+)"$`, s.refused)
}

// archive keeps as the provider file name a zip archive holding the
// stand-in provider as file, whose SHA-256 is kept under {name.binary} and
// the platform it is built for under {name.arch}.
func (s *providerInstallSteps) archive(ctx context.Context, name, file string) error {
	if err := s.init.start(ctx); err != nil {
		return err
	}
	binary, err := os.ReadFile(s.init.host.StandInProvider) //nolint:forbidigo // a build of this run, not a repository file
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: file, Method: zip.Deflate}
	h.SetMode(0o755)
	f, err := zw.CreateHeader(h)
	if err == nil {
		_, err = f.Write(binary)
	}
	if err = errors.Join(err, zw.Close()); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.versions.keepFile(name, b.Bytes())
	sum := sha256.Sum256(binary)
	s.init.w.IDs[name+".binary"] = hex.EncodeToString(sum[:])
	s.init.w.IDs[name+".arch"] = s.init.host.Arch
	return nil
}

// install writes a workspace name that requires the provider address at
// version from the registry host, runs tool init in it with the tenant's
// API key token, none when tenant is empty, and checks its exit code.
func (s *providerInstallSteps) install(ctx context.Context, tool, address, version, tenant, name string, code int) error {
	if err := s.init.start(ctx); err != nil {
		return err
	}
	config, err := s.init.credentials(ctx, tenant)
	if err != nil {
		return err
	}
	_, typ, _ := strings.Cut(address, "/")
	main := fmt.Sprintf("terraform {\n  required_providers {\n    %s = {\n      source  = %q\n      version = %q\n    }\n  }\n}\n",
		typ, s.init.front.Host()+"/"+address, version)
	return s.init.run(ctx, tool, main, name, code, map[string]string{".terraformrc": config},
		"TF_CLI_CONFIG_FILE=/mnt/workspace/.terraformrc", "HOME=/tmp")
}

// workspace is the files of the workspace name.
func (s *providerInstallSteps) workspace(name string) fs.FS {
	return os.DirFS(filepath.Join(s.init.w.Dir, "workspace-"+name)) //nolint:forbidigo // the scenario's workspace, not a repository file
}

// installed checks that the workspace holds the provider's binary, byte for
// byte as archived, where the tool unpacks it, and that its lock file
// records the archive's SHA-256, which is the tool's own record of what it
// verified.
func (s *providerInstallSteps) installed(name, address, version, archive string) error {
	_, typ, _ := strings.Cut(address, "/")
	ids := s.init.w.IDs
	binary := fmt.Sprintf(".terraform/providers/%s/%s/%s/linux_%s/terraform-provider-%s_v%s",
		s.init.front.Host(), address, version, ids[archive+".arch"], typ, version)
	files := s.workspace(name)
	b, err := fs.ReadFile(files, binary)
	if err != nil {
		return fmt.Errorf("%w: the installed provider: %w", harness.ErrStep, err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != ids[archive+".binary"] {
		return fmt.Errorf("%w: %s is %d bytes that are not the archive's binary", harness.ErrStep, binary, len(b))
	}
	lock, err := fs.ReadFile(files, ".terraform.lock.hcl")
	if err != nil {
		return fmt.Errorf("%w: the lock file: %w", harness.ErrStep, err)
	}
	if want := `"zh:` + ids[archive+".sha256"] + `"`; !strings.Contains(string(lock), want) {
		return fmt.Errorf("%w: the lock file records no %s: %s", harness.ErrStep, want, lock)
	}
	return nil
}

// refused checks that the workspace holds no provider binary and that
// the tool's output names the provider address at the registry host.
// OpenTofu leaves the lock file it took beside the directory it would
// have unpacked into, so the directory alone tells nothing.
func (s *providerInstallSteps) refused(name, address string) error {
	err := fs.WalkDir(s.workspace(name), ".terraform/providers", func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), "terraform-provider-") {
			err = fmt.Errorf("%w: the workspace %s holds %s", harness.ErrStep, name, path)
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return s.init.holds(name, s.init.front.Host()+"/"+address)
}
