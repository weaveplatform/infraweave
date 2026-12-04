package deployment

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// The fixtures are the manifests test/terraform/lab's writers produce for a
// services, Kubernetes, VCS and multicloud run; its tests assert their own
// output has the same shape.
func fixtureDeployment(t *testing.T, name string) *Deployment {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join("test/lab/deployment/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDeployment(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func TestUnitDeploymentDecodesTheLabWritersFixtures(t *testing.T) {
	services := fixtureDeployment(t, "deployment-services.json")
	if services.Suite != "policies" || services.Services.Gitea.CAFile != "/lab/run/pki/gitea-ca.pem" ||
		services.Kubernetes != nil || services.VCS != nil || services.Workers != nil || services.Platform != nil {
		t.Fatalf("services = %+v", services)
	}
	cluster := fixtureDeployment(t, "deployment-kubernetes.json")
	if cluster.Kubernetes == nil || cluster.Kubernetes.Namespace != KubernetesNamespace(cluster.Owner) {
		t.Fatalf("kubernetes = %+v", cluster.Kubernetes)
	}
	vcs := fixtureDeployment(t, "deployment-vcs.json")
	if vcs.VCS == nil || vcs.VCS.WebhookListen != "127.0.0.1:8765" || vcs.VCS.GitHub == nil || vcs.VCS.GitHub.ParkedURL == "" {
		t.Fatalf("vcs = %+v", vcs.VCS)
	}
	multicloud := fixtureDeployment(t, "deployment-multicloud.json")
	if len(multicloud.Workers) != 3 || multicloud.Workers[1].Provider != "azure" || multicloud.Platform.Account != "lab" {
		t.Fatalf("multicloud = %+v", multicloud)
	}
}

func TestUnitDeploymentPlatformCarriesTheRunSpaceWhenOnboardingNamedIt(t *testing.T) {
	if space := fixtureDeployment(t, "deployment-multicloud.json").Platform.RunSpace; space != "" {
		t.Fatalf("a manifest without a run space decoded one: %q", space)
	}
	m := asMap(t, fixtureDeployment(t, "deployment-multicloud.json"))
	m["platform"].(map[string]any)["runSpace"] = "iw-lab-0123456789abcdef0123456789abcdef"
	d, err := DecodeDeployment(encodeDeployment(t, m))
	if err != nil || d.Platform.RunSpace != "iw-lab-0123456789abcdef0123456789abcdef" {
		t.Fatalf("runSpace = %+v, %v", d, err)
	}
	if again := asMap(t, d); again["platform"].(map[string]any)["runSpace"] != d.Platform.RunSpace {
		t.Fatalf("re-encoded platform = %v", again["platform"])
	}
	d.Platform.RunSpace = ""
	if _, present := asMap(t, d)["platform"].(map[string]any)["runSpace"]; present {
		t.Fatal("an empty run space was written")
	}
	m["platform"].(map[string]any)["runSpace"] = 7
	refuses(t, encodeDeployment(t, m), "platform")
}

func encodeDeployment(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func asMap(t *testing.T, d *Deployment) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(encodeDeployment(t, d), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// refuses asserts that raw fails to decode with an error naming section
// and echoing no value.
func refuses(t *testing.T, raw []byte, section string) {
	t.Helper()
	_, err := DecodeDeployment(raw)
	if !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "deployment manifest "+section+":") {
		t.Fatalf("want a refusal naming %s, got %v", section, err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("refusal echoes a value: %v", err)
	}
}

func TestUnitDeploymentRefusesAWrongEnvelope(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"schema":             func(m map[string]any) { m["schema"] = 1 },
		"schema type":        func(m map[string]any) { m["schema"] = "2" },
		"foreign owner":      func(m map[string]any) { m["owner"] = "secret-user" },
		"no owner":           func(m map[string]any) { delete(m, "owner") },
		"suite type":         func(m map[string]any) { m["suite"] = 1 },
		"unknown suite":      func(m map[string]any) { m["suite"] = "secret-suite" },
		"unknown key":        func(m map[string]any) { m["kubeconfig"] = "secret" },
		"unknown deployedOn": func(m map[string]any) { m["deployedOn"] = "secret-platform" },
		"deployedOn type":    func(m map[string]any) { m["deployedOn"] = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			m := asMap(t, fixtureDeployment(t, "deployment-services.json"))
			mutate(m)
			refuses(t, encodeDeployment(t, m), "envelope")
		})
	}
	for name, raw := range map[string]string{"malformed": "{secret", "array": "[]", "null": "null", "trailing": `{"schema":2} {}`} {
		t.Run(name, func(t *testing.T) {
			refuses(t, []byte(raw), "envelope")
		})
	}
}

func TestUnitDeploymentSectionsFollowThePlatformThatDeployedIt(t *testing.T) {
	m := asMap(t, fixtureDeployment(t, "deployment-kubernetes.json"))
	m["suite"] = "policies"
	refuses(t, encodeDeployment(t, m), "kubernetes")
	m["deployedOn"] = "kubecluster"
	d, err := DecodeDeployment(encodeDeployment(t, m))
	if err != nil || d.DeployedOn != "kubecluster" || d.Kubernetes == nil {
		t.Fatalf("policies deployed on kubecluster = %+v, %v", d, err)
	}
	m = asMap(t, fixtureDeployment(t, "deployment-kubernetes.json"))
	m["deployedOn"] = "dockerservices"
	refuses(t, encodeDeployment(t, m), "kubernetes")
	delete(m, "kubernetes")
	services, err := DecodeDeployment(encodeDeployment(t, m))
	if err != nil || services.Kubernetes != nil {
		t.Fatalf("kubernetes deployed on dockerservices = %+v, %v", services, err)
	}
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := WriteDeployment(file, services); err != nil {
		t.Fatal(err)
	}
	written, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if read, err := DecodeDeployment(written); err != nil || read.DeployedOn != "dockerservices" {
		t.Fatalf("written manifest = %+v, %v", read, err)
	}
}

func TestUnitDeploymentRefusesSectionsTheSuiteDoesNotDeploy(t *testing.T) {
	cases := map[string]struct {
		fixture, section string
		mutate           func(map[string]any)
	}{
		"missing services":       {"deployment-services.json", "services", func(m map[string]any) { delete(m, "services") }},
		"null services":          {"deployment-services.json", "services", func(m map[string]any) { m["services"] = nil }},
		"missing kubernetes":     {"deployment-kubernetes.json", "kubernetes", func(m map[string]any) { delete(m, "kubernetes") }},
		"null kubernetes":        {"deployment-kubernetes.json", "kubernetes", func(m map[string]any) { m["kubernetes"] = nil }},
		"missing vcs":            {"deployment-vcs.json", "vcs", func(m map[string]any) { delete(m, "vcs") }},
		"null vcs":               {"deployment-vcs.json", "vcs", func(m map[string]any) { m["vcs"] = nil }},
		"missing workers":        {"deployment-multicloud.json", "workers", func(m map[string]any) { delete(m, "workers") }},
		"missing platform":       {"deployment-multicloud.json", "platform", func(m map[string]any) { delete(m, "platform") }},
		"null platform":          {"deployment-multicloud.json", "platform", func(m map[string]any) { m["platform"] = nil }},
		"kubernetes on policies": {"deployment-services.json", "kubernetes", func(m map[string]any) { m["kubernetes"] = map[string]any{} }},
		"workers on kubernetes":  {"deployment-kubernetes.json", "workers", func(m map[string]any) { m["workers"] = []any{} }},
		"unknown services key": {"deployment-services.json", "services", func(m map[string]any) {
			m["services"].(map[string]any)["vault"] = "secret"
		}},
		"unknown gitea key": {"deployment-services.json", "services", func(m map[string]any) {
			m["services"].(map[string]any)["gitea"].(map[string]any)["password"] = "secret"
		}},
		"unknown kubernetes key": {"deployment-kubernetes.json", "kubernetes", func(m map[string]any) {
			m["kubernetes"].(map[string]any)["token"] = "secret"
		}},
		"unknown workers key": {"deployment-multicloud.json", "workers", func(m map[string]any) {
			m["workers"].([]any)[0].(map[string]any)["kubeconfig"] = "secret"
		}},
		"unknown platform key": {"deployment-multicloud.json", "platform", func(m map[string]any) {
			m["platform"].(map[string]any)["adminKey"] = "secret"
		}},
		"unknown vcs key": {"deployment-vcs.json", "vcs", func(m map[string]any) {
			m["vcs"].(map[string]any)["token"] = "secret"
		}},
		"unknown github key": {"deployment-vcs.json", "vcs", func(m map[string]any) {
			m["vcs"].(map[string]any)["github"].(map[string]any)["privateKey"] = "secret"
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := asMap(t, fixtureDeployment(t, c.fixture))
			c.mutate(m)
			refuses(t, encodeDeployment(t, m), c.section)
		})
	}
}

func TestUnitDeploymentRefusesForeignOrIncompleteSections(t *testing.T) {
	cases := map[string]struct {
		fixture, section string
		mutate           func(*Deployment)
	}{
		"foreign hosting":       {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[1].Owner = "iw-lab-other" }},
		"hosting of a suite":    {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0].Suite = "workers-aws" }},
		"duplicate hosting":     {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[2] = d.Workers[0] }},
		"missing cloud":         {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers = d.Workers[:2] }},
		"reordered clouds":      {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0], d.Workers[1] = d.Workers[1], d.Workers[0] }},
		"no cluster":            {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0].ClusterID = "" }},
		"no namespace UID":      {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0].NamespaceUID = "" }},
		"no pools":              {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0].Pools = nil }},
		"unnamed pool":          {"deployment-multicloud.json", "workers", func(d *Deployment) { d.Workers[0].Pools = []string{""} }},
		"another platform":      {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.Provider = "google" }},
		"plain platform URL":    {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.PublicURL = "http://aws.lab.example.test" }},
		"platform URL path":     {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.PublicURL += "/secret" }},
		"platform credentials":  {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.PublicURL = "https://secret@aws.example.test" }},
		"no platform CA":        {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.CAFile = "" }},
		"relative platform CA":  {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.CAFile = "pki/ca.pem" }},
		"no organization":       {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.Organization = "" }},
		"no key files":          {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.KeyFiles = nil }},
		"relative key file":     {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.KeyFiles["admin"] = "admin.json" }},
		"unnamed tenant":        {"deployment-multicloud.json", "platform", func(d *Deployment) { d.Platform.KeyFiles[""] = "/lab/key.json" }},
		"foreign namespace":     {"deployment-kubernetes.json", "kubernetes", func(d *Deployment) { d.Kubernetes.Namespace = "default" }},
		"remote cluster":        {"deployment-kubernetes.json", "kubernetes", func(d *Deployment) { d.Kubernetes.Endpoint = "https://example.com:6443" }},
		"cluster container":     {"deployment-kubernetes.json", "kubernetes", func(d *Deployment) { d.Kubernetes.Container = "secret" }},
		"kubeconfig elsewhere":  {"deployment-kubernetes.json", "kubernetes", func(d *Deployment) { d.Kubernetes.Kubeconfig = "/outside/kubeconfig.json" }},
		"vcs URL":               {"deployment-vcs.json", "vcs", func(d *Deployment) { d.VCS.PublicURL = "ftp://lab.example.test" }},
		"vcs listen":            {"deployment-vcs.json", "vcs", func(d *Deployment) { d.VCS.WebhookListen = "8765" }},
		"relative hook journal": {"deployment-vcs.json", "vcs", func(d *Deployment) { d.VCS.HookJournals = "hooks" }},
		"relative root":         {"deployment-vcs.json", "vcs", func(d *Deployment) { d.VCS.TerraformRoot = "test/terraform/vcs/github" }},
		"github readiness":      {"deployment-vcs.json", "vcs", func(d *Deployment) { d.VCS.GitHub.Ready = "" }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d := fixtureDeployment(t, c.fixture)
			if d.Platform != nil {
				d.Platform.KeyFiles = maps.Clone(d.Platform.KeyFiles)
			}
			c.mutate(d)
			refuses(t, encodeDeployment(t, d), c.section)
		})
	}
}

func TestUnitDeploymentFileIsTheOwnersAlone(t *testing.T) {
	d := fixtureDeployment(t, "deployment-kubernetes.json")
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := WriteDeployment(file, d); err != nil {
		t.Fatal(err)
	}
	if err := WriteDeployment(file, d); !errors.Is(err, ErrLab) {
		t.Fatalf("replaced an existing manifest: %v", err)
	}
	written, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := DecodeDeployment(written); err != nil || again.Kubernetes.Kubeconfig != d.Kubernetes.Kubeconfig {
		t.Fatalf("written manifest = %+v, %v", again, err)
	}
	read, err := ReadDeployment(file)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrLab) {
			t.Fatalf("Windows has no owner-only mode, yet the manifest was read: %v", err)
		}
	} else if err != nil || read.Owner != d.Owner {
		t.Fatalf("ReadDeployment = %+v, %v", read, err)
	}
	if _, err := ReadDeployment(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, ErrLab) {
		t.Fatalf("missing manifest: %v", err)
	}
	shared := filepath.Join(t.TempDir(), "shared.json")
	if err := os.WriteFile(shared, written, 0o644); err != nil { //nolint:gosec // the mode under test
		t.Fatal(err)
	}
	if _, err := ReadDeployment(shared); !errors.Is(err, ErrLab) {
		t.Fatalf("shared manifest read: %v", err)
	}
	if _, err := ReadDeployment(t.TempDir()); !errors.Is(err, ErrLab) {
		t.Fatalf("directory read as a manifest: %v", err)
	}
	d.Owner = "secret"
	if err := WriteDeployment(filepath.Join(t.TempDir(), "invalid.json"), d); !errors.Is(err, ErrLab) {
		t.Fatalf("wrote an invalid manifest: %v", err)
	}
	valid := fixtureDeployment(t, "deployment-services.json")
	if err := WriteDeployment(filepath.Join(t.TempDir(), "missing", "acceptance.json"), valid); !errors.Is(err, ErrLab) {
		t.Fatalf("wrote into a missing directory: %v", err)
	}
}
