package vcsplatform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// github is a GitHub run's VCS lab file.
const github = `{"publicUrl": "https://lab.trycloudflare.com", "webhookListen": "127.0.0.1:8765",
 "hookJournals": "/lab/vcs-lab-hooks", "terraformRoot": "/lab/test/terraform/vcs/github",
 "github": {"ready": "v1:readiness", "parkedUrl": "https://parked.example.test/hook"}}`

func write(t *testing.T, content string) vcsplatform.File {
	t.Helper()
	file := filepath.Join(t.TempDir(), "vcs-lab.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return vcsplatform.File(file)
}

func TestUnitAVCSLabFileIsTheManifestsVCSSection(t *testing.T) {
	v, err := write(t, github).Section()
	if err != nil {
		t.Fatal(err)
	}
	want := deployment.VCS{
		PublicURL: "https://lab.trycloudflare.com", WebhookListen: "127.0.0.1:8765",
		HookJournals: "/lab/vcs-lab-hooks", TerraformRoot: "/lab/test/terraform/vcs/github",
		GitHub: &deployment.GitHubApp{Ready: "v1:readiness", ParkedURL: "https://parked.example.test/hook"},
	}
	if v.PublicURL != want.PublicURL || v.WebhookListen != want.WebhookListen || v.HookJournals != want.HookJournals ||
		v.TerraformRoot != want.TerraformRoot || v.GitHub == nil || *v.GitHub != *want.GitHub {
		t.Errorf("section %+v", v)
	}
}

func TestUnitAVCSLabFileItCannotUseIsRefused(t *testing.T) {
	for name, file := range map[string]vcsplatform.File{
		"no file named":           "",
		"an absent file":          vcsplatform.File(filepath.Join(t.TempDir(), "absent.json")),
		"not JSON":                write(t, "publicUrl: https://lab"),
		"an unknown key":          write(t, strings.Replace(github, `"publicUrl"`, `"tunnel": "x", "publicUrl"`, 1)),
		"two values":              write(t, github+"\n{}"),
		"a relative root":         write(t, strings.Replace(github, `"/lab/test/terraform/vcs/github"`, `"test/terraform/vcs/github"`, 1)),
		"an incomplete App":       write(t, strings.Replace(github, `"ready": "v1:readiness", `, ``, 1)),
		"larger than 64 KiB":      write(t, github+strings.Repeat(" ", 64<<10)),
		"a directory, not a file": vcsplatform.File(t.TempDir()),
	} {
		if _, err := file.Section(); !errors.Is(err, vcsplatform.ErrFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitNewIsTheDockerServicesPlatformNamedVCS(t *testing.T) {
	p := vcsplatform.New(dockerservices.Settings{}, t.TempDir(), "/lab/vcs-lab.json")
	if p.Name() != suite.PlatformVCS || p.VCS != vcsplatform.File("/lab/vcs-lab.json") || p.Cluster != nil {
		t.Errorf("platform %s with %v", p.Name(), p.VCS)
	}
}
