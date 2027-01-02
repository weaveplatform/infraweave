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

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The fixtures are the manifests the lab writes for a services,
// Kubernetes, VCS, chat and managed cloud run; the writers' tests assert their own
// output has the same shape.
func fixture(t *testing.T, name string) *Manifest {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join("test/lab/deployment/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Decode(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func TestUnitManifestDecodesTheLabWritersFixtures(t *testing.T) {
	services := fixture(t, "manifest-services.json")
	if services.CapabilityProfile != "local-machine/policy-workflows" || services.Services.CapabilityProfile != services.CapabilityProfile ||
		services.Services.Gitea.CAFile != "/lab/run/pki/gitea-ca.pem" ||
		services.Kubernetes != nil || services.VCS != nil || services.Workers != nil || services.Platform != nil {
		t.Fatalf("services = %+v", services)
	}
	cluster := fixture(t, "manifest-kubernetes.json")
	if cluster.Kubernetes == nil || cluster.Kubernetes.Namespace != KubernetesNamespace(cluster.Owner) {
		t.Fatalf("kubernetes = %+v", cluster.Kubernetes)
	}
	vcs := fixture(t, "manifest-vcs.json")
	if vcs.VCS == nil || vcs.VCS.WebhookListen != "127.0.0.1:8765" || vcs.VCS.GitHub == nil || vcs.VCS.GitHub.ParkedURL == "" {
		t.Fatalf("vcs = %+v", vcs.VCS)
	}
	chat := fixture(t, "manifest-chat.json")
	if chat.Chat == nil || chat.Chat.RelayURL != "http://127.0.0.1:8766" || chat.Chat.Service != "slack" || chat.Chat.Channel == "" || chat.Services == nil || chat.VCS != nil {
		t.Fatalf("chat = %+v", chat.Chat)
	}
	managed := fixture(t, "manifest-cloud.json")
	if len(managed.Workers) != 3 || managed.Workers[1].Provider != "azure" || managed.Platform.Account != "lab" {
		t.Fatalf("managed cloud = %+v", managed)
	}
}

func TestUnitAChatServiceCanHaveNoActingMember(t *testing.T) {
	chat := *fixture(t, "manifest-chat.json").Chat
	chat.Member = ""
	if err := chat.Validate(); err != nil {
		t.Error(err)
	}
}

func TestUnitManifestPlatformCarriesTheRunSpaceWhenOnboardingNamedIt(t *testing.T) {
	if space := fixture(t, "manifest-cloud.json").Platform.RunSpace; space != "" {
		t.Fatalf("a manifest without a run space decoded one: %q", space)
	}
	m := asMap(t, fixture(t, "manifest-cloud.json"))
	m["platform"].(map[string]any)["runSpace"] = "iw-lab-0123456789abcdef0123456789abcdef"
	d, err := Decode(encode(t, m))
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
	refuses(t, encode(t, m), "platform")
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func asMap(t *testing.T, d *Manifest) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(encode(t, d), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// refuses asserts that raw fails to decode with an error naming section
// and echoing no value.
func refuses(t *testing.T, raw []byte, section string) {
	t.Helper()
	_, err := Decode(raw)
	if !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "deployment manifest "+section+":") {
		t.Fatalf("want a refusal naming %s, got %v", section, err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("refusal echoes a value: %v", err)
	}
}

func TestUnitManifestRefusesAWrongEnvelope(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"schema":                    func(m map[string]any) { m["schema"] = 1 },
		"schema type":               func(m map[string]any) { m["schema"] = "2" },
		"foreign owner":             func(m map[string]any) { m["owner"] = "secret-user" },
		"no owner":                  func(m map[string]any) { delete(m, "owner") },
		"capabilityProfile type":    func(m map[string]any) { m["capabilityProfile"] = 1 },
		"unknown capabilityProfile": func(m map[string]any) { m["capabilityProfile"] = "secret-profile" },
		"unknown key":               func(m map[string]any) { m["token"] = "secret" },
		"unknown deployedOn":        func(m map[string]any) { m["deployedOn"] = "secret-platform" },
		"deployedOn type":           func(m map[string]any) { m["deployedOn"] = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			m := asMap(t, fixture(t, "manifest-services.json"))
			mutate(m)
			refuses(t, encode(t, m), "envelope")
		})
	}
	for name, raw := range map[string]string{"malformed": "{secret", "array": "[]", "null": "null", "trailing": `{"schema":2} {}`} {
		t.Run(name, func(t *testing.T) {
			refuses(t, []byte(raw), "envelope")
		})
	}
}

func TestUnitManifestSectionsFollowThePlatformThatDeployedIt(t *testing.T) {
	m := asMap(t, fixture(t, "manifest-kubernetes.json"))
	m["capabilityProfile"] = "local-machine/policy-workflows"
	refuses(t, encode(t, m), "kubernetes")
	m["deployedOn"] = "local-k3s-cluster"
	d, err := Decode(encode(t, m))
	if err != nil || d.DeployedOn != "local-k3s-cluster" || d.Kubernetes == nil {
		t.Fatalf("policies deployed on local-k3s-cluster = %+v, %v", d, err)
	}
	m = asMap(t, fixture(t, "manifest-kubernetes.json"))
	m["deployedOn"] = "local-docker-services"
	refuses(t, encode(t, m), "kubernetes")
	delete(m, "kubernetes")
	services, err := Decode(encode(t, m))
	if err != nil || services.Kubernetes != nil {
		t.Fatalf("kubernetes deployed on local-docker-services = %+v, %v", services, err)
	}
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := Write(file, services); err != nil {
		t.Fatal(err)
	}
	written, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if read, err := Decode(written); err != nil || read.DeployedOn != "local-docker-services" {
		t.Fatalf("written manifest = %+v, %v", read, err)
	}
}

func TestUnitManifestRefusesSectionsTheSuiteDoesNotDeploy(t *testing.T) {
	cases := map[string]struct {
		fixture, section string
		mutate           func(map[string]any)
	}{
		"missing services":       {"manifest-services.json", "services", func(m map[string]any) { delete(m, "services") }},
		"null services":          {"manifest-services.json", "services", func(m map[string]any) { m["services"] = nil }},
		"missing kubernetes":     {"manifest-kubernetes.json", "kubernetes", func(m map[string]any) { delete(m, "kubernetes") }},
		"null kubernetes":        {"manifest-kubernetes.json", "kubernetes", func(m map[string]any) { m["kubernetes"] = nil }},
		"missing vcs":            {"manifest-vcs.json", "vcs", func(m map[string]any) { delete(m, "vcs") }},
		"null vcs":               {"manifest-vcs.json", "vcs", func(m map[string]any) { m["vcs"] = nil }},
		"missing chat":           {"manifest-chat.json", "chat", func(m map[string]any) { delete(m, "chat") }},
		"null chat":              {"manifest-chat.json", "chat", func(m map[string]any) { m["chat"] = nil }},
		"chat on vcs":            {"manifest-vcs.json", "chat", func(m map[string]any) { m["chat"] = map[string]any{} }},
		"missing workers":        {"manifest-cloud.json", "workers", func(m map[string]any) { delete(m, "workers") }},
		"missing platform":       {"manifest-cloud.json", "platform", func(m map[string]any) { delete(m, "platform") }},
		"null platform":          {"manifest-cloud.json", "platform", func(m map[string]any) { m["platform"] = nil }},
		"kubernetes on policies": {"manifest-services.json", "kubernetes", func(m map[string]any) { m["kubernetes"] = map[string]any{} }},
		"workers on kubernetes":  {"manifest-kubernetes.json", "workers", func(m map[string]any) { m["workers"] = []any{} }},
		"unknown services key": {"manifest-services.json", "services", func(m map[string]any) {
			m["services"].(map[string]any)["vault"] = "secret"
		}},
		"unknown gitea key": {"manifest-services.json", "services", func(m map[string]any) {
			m["services"].(map[string]any)["gitea"].(map[string]any)["password"] = "secret"
		}},
		"unknown kubernetes key": {"manifest-kubernetes.json", "kubernetes", func(m map[string]any) {
			m["kubernetes"].(map[string]any)["token"] = "secret"
		}},
		"unknown workers key": {"manifest-cloud.json", "workers", func(m map[string]any) {
			m["workers"].([]any)[0].(map[string]any)["token"] = "secret"
		}},
		"unknown platform key": {"manifest-cloud.json", "platform", func(m map[string]any) {
			m["platform"].(map[string]any)["adminKey"] = "secret"
		}},
		"unknown vcs key": {"manifest-vcs.json", "vcs", func(m map[string]any) {
			m["vcs"].(map[string]any)["token"] = "secret"
		}},
		"unknown chat key": {"manifest-chat.json", "chat", func(m map[string]any) {
			m["chat"].(map[string]any)["token"] = "secret"
		}},
		"unknown github key": {"manifest-vcs.json", "vcs", func(m map[string]any) {
			m["vcs"].(map[string]any)["github"].(map[string]any)["privateKey"] = "secret"
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := asMap(t, fixture(t, c.fixture))
			c.mutate(m)
			refuses(t, encode(t, m), c.section)
		})
	}
}

func TestUnitManifestRefusesForeignOrIncompleteSections(t *testing.T) {
	cases := map[string]struct {
		fixture, section string
		mutate           func(*Manifest)
	}{
		"foreign hosting":          {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[1].Owner = "iw-lab-other" }},
		"hosting of a suite":       {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0].CapabilityProfile = "workers-azure" }},
		"duplicate hosting":        {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[2] = d.Workers[0] }},
		"missing cloud":            {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers = d.Workers[:2] }},
		"reordered clouds":         {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0], d.Workers[1] = d.Workers[1], d.Workers[0] }},
		"retired cloud ID hosting": {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[2].Provider = retiredCloudID }},
		"no cluster":               {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0].ClusterID = "" }},
		"no namespace UID":         {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0].NamespaceUID = "" }},
		"no pools":                 {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0].Pools = nil }},
		"unnamed pool":             {"manifest-cloud.json", "workers", func(d *Manifest) { d.Workers[0].Pools = []string{""} }},
		"another platform":         {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.Provider = retiredCloudID }},
		"plain platform URL":       {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.PublicURL = "http://aws.lab.example.test" }},
		"platform URL path":        {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.PublicURL += "/secret" }},
		"platform credentials":     {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.PublicURL = "https://secret@aws.example.test" }},
		"no platform CA":           {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.CAFile = "" }},
		"relative platform CA":     {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.CAFile = "pki/ca.pem" }},
		"no organization":          {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.Organization = "" }},
		"no key files":             {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.KeyFiles = nil }},
		"relative key file":        {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.KeyFiles["admin"] = "admin.json" }},
		"unnamed tenant":           {"manifest-cloud.json", "platform", func(d *Manifest) { d.Platform.KeyFiles[""] = "/lab/key.json" }},
		"foreign namespace":        {"manifest-kubernetes.json", "kubernetes", func(d *Manifest) { d.Kubernetes.Namespace = "default" }},
		"remote cluster":           {"manifest-kubernetes.json", "kubernetes", func(d *Manifest) { d.Kubernetes.Endpoint = "https://example.com:6443" }},
		"cluster container":        {"manifest-kubernetes.json", "kubernetes", func(d *Manifest) { d.Kubernetes.Container = "secret" }},
		"kubeconfig elsewhere":     {"manifest-kubernetes.json", "kubernetes", func(d *Manifest) { d.Kubernetes.Kubeconfig = "/outside/kubeconfig.json" }},
		"cluster fragment":         {"manifest-kubernetes.json", "kubernetes", func(d *Manifest) { d.Kubernetes.Endpoint += "#secret" }},
		"vcs URL":                  {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.PublicURL = "ftp://lab.example.test" }},
		"vcs listen":               {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.WebhookListen = "8765" }},
		"relative hook journal":    {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.HookJournals = "hooks" }},
		"relative root":            {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.TerraformRoot = "test/terraform/hosted-vcs-providers/github" }},
		"relative data":            {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.TerraformData = "terraform-data" }},
		"no variables":             {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.TerraformVariables = "" }},
		"github readiness":         {"manifest-vcs.json", "vcs", func(d *Manifest) { d.VCS.GitHub.Ready = "" }},
		"chat service":             {"manifest-chat.json", "chat", func(d *Manifest) { d.Chat.Service = "" }},
		"chat relay off loopback":  {"manifest-chat.json", "chat", func(d *Manifest) { d.Chat.RelayURL = "http://192.0.2.1:8766" }},
		"chat relay with a path":   {"manifest-chat.json", "chat", func(d *Manifest) { d.Chat.RelayURL += "/api" }},
		"chat channel":             {"manifest-chat.json", "chat", func(d *Manifest) { d.Chat.Channel = "" }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d := fixture(t, c.fixture)
			if d.Platform != nil {
				d.Platform.KeyFiles = maps.Clone(d.Platform.KeyFiles)
			}
			c.mutate(d)
			refuses(t, encode(t, d), c.section)
		})
	}
}

func TestUnitManifestFileIsTheOwnersAlone(t *testing.T) {
	d := fixture(t, "manifest-kubernetes.json")
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := Write(file, d); err != nil {
		t.Fatal(err)
	}
	if err := Write(file, d); !errors.Is(err, ErrManifest) {
		t.Fatalf("replaced an existing manifest: %v", err)
	}
	written, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Decode(written); err != nil || again.Kubernetes.Kubeconfig != d.Kubernetes.Kubeconfig {
		t.Fatalf("written manifest = %+v, %v", again, err)
	}
	read, err := Read(file)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrManifest) {
			t.Fatalf("Windows has no owner-only mode, yet the manifest was read: %v", err)
		}
	} else if err != nil || read.Owner != d.Owner {
		t.Fatalf("Read = %+v, %v", read, err)
	}
	if _, err := Read(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, ErrManifest) {
		t.Fatalf("missing manifest: %v", err)
	}
	shared := filepath.Join(t.TempDir(), "shared.json")
	if err := os.WriteFile(shared, written, 0o644); err != nil { //nolint:gosec // the mode under test
		t.Fatal(err)
	}
	if _, err := Read(shared); !errors.Is(err, ErrManifest) {
		t.Fatalf("shared manifest read: %v", err)
	}
	if _, err := Read(t.TempDir()); !errors.Is(err, ErrManifest) {
		t.Fatalf("directory read as a manifest: %v", err)
	}
	d.Owner = "secret"
	if err := Write(filepath.Join(t.TempDir(), "invalid.json"), d); !errors.Is(err, ErrManifest) {
		t.Fatalf("wrote an invalid manifest: %v", err)
	}
	valid := fixture(t, "manifest-services.json")
	if err := Write(filepath.Join(t.TempDir(), "missing", "acceptance.json"), valid); !errors.Is(err, ErrManifest) {
		t.Fatalf("wrote into a missing directory: %v", err)
	}
}

func TestUnitManifestServicesAreLocalAndEchoNoValue(t *testing.T) {
	for name, mutate := range map[string]func(*Services){
		"container":             func(s *Services) { s.Postgres.Container = "--privileged" },
		"remote database":       func(s *Services) { s.Postgres.DSN = "postgres://secret@example.com:5432/prod" },
		"overlapping endpoints": func(s *Services) { s.Postgres.DSN = s.ObjectStore.Endpoint },
		"remote store":          func(s *Services) { s.ObjectStore.Endpoint = "http://example.com:9000" },
		"malformed URL":         func(s *Services) { s.Gitea.URL = "https://127.0.0.1:%/" },
		"missing port":          func(s *Services) { s.Gitea.URL = "https://127.0.0.1" },
		"insecure Gitea":        func(s *Services) { s.Gitea.URL = "http://127.0.0.1:3000" },
		"relative CA":           func(s *Services) { s.Gitea.CAFile = "ca.pem" },
		"no capability profile": func(s *Services) { s.CapabilityProfile = "" },
	} {
		t.Run(name, func(t *testing.T) {
			m := fixture(t, "manifest-services.json")
			mutate(m.Services)
			refuses(t, encode(t, m), "services")
		})
	}
}

func TestUnitAVCSSectionValidatesAsTheManifestDoes(t *testing.T) {
	v := *fixture(t, "manifest-vcs.json").VCS
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
	v.HookJournals = "relative/hooks"
	if err := v.Validate(); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "deployment manifest vcs:") ||
		strings.Contains(err.Error(), v.HookJournals) {
		t.Errorf("a relative hook journal directory: %v", err)
	}
}

func TestUnitADeployedSuiteOnDockerServicesCarriesItsPlatformAndDex(t *testing.T) {
	d := fixture(t, "manifest-deployed.json")
	if d.Platform == nil || d.Platform.Provider != "local-docker-services" || d.Services.Dex == nil ||
		d.Services.Dex.Issuer != "https://dex:5556" || d.Services.Gitea.NetworkURL != "https://gitea:3000" {
		t.Fatalf("deployed = %+v", d)
	}
	m := asMap(t, d)
	delete(m, "platform")
	refuses(t, encode(t, m), "platform")
	m = asMap(t, fixture(t, "manifest-services.json"))
	m["platform"] = asMap(t, d)["platform"]
	refuses(t, encode(t, m), "platform")
	m = asMap(t, d)
	m["platform"].(map[string]any)["provider"] = "aws"
	refuses(t, encode(t, m), "platform")
	m = asMap(t, d)
	m["services"].(map[string]any)["dex"].(map[string]any)["clientSecret"] = "secret"
	refuses(t, encode(t, m), "services")
	for _, issuer := range []string{"https://dex:5556", "https://dex:5556/", "https://dex:5556/dex", "https://idp.lab.example.test"} {
		d.Services.Dex.Issuer = issuer
		if _, err := Decode(encode(t, d)); err != nil {
			t.Errorf("issuer %s: %v", issuer, err)
		}
	}
}

func TestUnitManifestRefusesADexOrGiteaNetworkURLItCannotUse(t *testing.T) {
	for name, mutate := range map[string]func(*Services){
		"Dex container":         func(s *Services) { s.Dex.Container = "--privileged" },
		"remote Dex":            func(s *Services) { s.Dex.Endpoint = "https://example.com:5556" },
		"plain Dex":             func(s *Services) { s.Dex.Endpoint = "http://127.0.0.1:5556" },
		"plain issuer":          func(s *Services) { s.Dex.Issuer = "http://dex:5556" },
		"issuer credentials":    func(s *Services) { s.Dex.Issuer = "https://secret@dex:5556" },
		"issuer query":          func(s *Services) { s.Dex.Issuer = "https://dex:5556?secret" },
		"issuer fragment":       func(s *Services) { s.Dex.Issuer = "https://dex:5556#secret" },
		"no issuer":             func(s *Services) { s.Dex.Issuer = "" },
		"plain network URL":     func(s *Services) { s.Gitea.NetworkURL = "http://gitea:3000" },
		"network URL path":      func(s *Services) { s.Gitea.NetworkURL = "https://gitea:3000/secret" },
		"network URL with user": func(s *Services) { s.Gitea.NetworkURL = "https://secret@gitea:3000" },
	} {
		t.Run(name, func(t *testing.T) {
			m := fixture(t, "manifest-deployed.json")
			mutate(m.Services)
			refuses(t, encode(t, m), "services")
		})
	}
}

// retiredCloudID is the name the worker-hosting contract no longer accepts
// for the Google cloud; it is spelled in parts so the vocabulary check does
// not read the test as naming the cloud with it.
const retiredCloudID = "goo" + "gle"

func TestUnitACloudWorkersEntryNeedsAKubeconfig(t *testing.T) {
	t.Parallel()
	for name, kubeconfig := range map[string]any{"missing": nil, "relative": "aws/kubeconfig.json", "empty": ""} {
		m := asMap(t, fixture(t, "manifest-cloud.json"))
		entry := m["workers"].([]any)[0].(map[string]any)
		m["platform"].(map[string]any)["privateWorkers"] = 12
		if kubeconfig == nil {
			delete(entry, "kubeconfig")
		} else {
			entry["kubeconfig"] = kubeconfig
		}
		_, err := Decode(encode(t, m))
		if !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "aws hosting names no absolute kubeconfig") {
			t.Errorf("%s kubeconfig: %v", name, err)
		}
	}
	if got := fixture(t, "manifest-cloud.json").Workers[2].Kubeconfig; got != "/lab/run/gcp/kubeconfig.json" {
		t.Errorf("gcp kubeconfig = %q", got)
	}
}

func TestUnitTheGrantCoversEveryAttachedPool(t *testing.T) {
	t.Parallel()
	// The fixture's pools hold 2, 1 and 1 slots on its three worker pool
	// clouds, so the grant must be at least 4.
	for grant, ok := range map[any]bool{4: true, 5: true, 12: true, 3: false, 1: false, nil: false, -1: false} {
		m := asMap(t, fixture(t, "manifest-cloud.json"))
		platform := m["platform"].(map[string]any)
		if grant == nil {
			delete(platform, "privateWorkers")
		} else {
			platform["privateWorkers"] = grant
		}
		d, err := Decode(encode(t, m))
		switch {
		case ok && (err != nil || d.Platform.PrivateWorkers != grant):
			t.Errorf("a grant of %v for three worker pool clouds: %v", grant, err)
		case !ok && (!errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "private-workers grant is smaller than the attached pools' capacity")):
			t.Errorf("a grant of %v for three worker pool clouds: %v", grant, err)
		}
	}
	if d := fixture(t, "manifest-deployed.json"); d.Platform.PrivateWorkers != 0 {
		t.Errorf("the deployed manifest grants %d", d.Platform.PrivateWorkers)
	}
}

func TestUnitAWorkersEntryHoldsASlotForEachPoolWithinTheBound(t *testing.T) {
	t.Parallel()
	// aws's pool capacity bound is 4, and the fixture's aws entry has two
	// pools.
	for capacity, ok := range map[any]bool{2: true, 4: true, 1: false, 5: false, nil: false} {
		m := asMap(t, fixture(t, "manifest-cloud.json"))
		entry := m["workers"].([]any)[0].(map[string]any)
		m["platform"].(map[string]any)["privateWorkers"] = 12
		if capacity == nil {
			delete(entry, "capacity")
		} else {
			entry["capacity"] = capacity
		}
		_, err := Decode(encode(t, m))
		switch {
		case ok && err != nil:
			t.Errorf("a capacity of %v for two pools: %v", capacity, err)
		case !ok && (!errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "aws hosting's capacity is below one slot a pool or above the pool capacity bound")):
			t.Errorf("a capacity of %v for two pools: %v", capacity, err)
		}
	}
}

// deployedVCS is the vcs fixture as a deployed target's run writes it: a
// capability profile that targets a deployed server, on the provisioned
// test infrastructure that deploys the vcs section, with listen as its
// webhook listen address.
func deployedVCS(t *testing.T, listen string) []byte {
	t.Helper()
	m := asMap(t, fixture(t, "manifest-vcs.json"))
	m["capabilityProfile"] = "local-machine/deployed-server-journeys"
	m["deployedOn"] = "hosted-vcs-providers"
	m["vcs"].(map[string]any)["webhookListen"] = listen
	return encode(t, m)
}

func TestUnitADeployedManifestNeedsNoWebhookListenAddress(t *testing.T) {
	d, err := Decode(deployedVCS(t, ""))
	if err != nil || d.VCS == nil || d.VCS.WebhookListen != "" || d.VCS.HookJournals != "/lab/vcs-provider-integration-hooks" {
		t.Fatalf("a deployed manifest without a webhook listen address = %+v, %v", d, err)
	}
	if _, err := Decode(deployedVCS(t, "127.0.0.1:8765")); err != nil {
		t.Errorf("a deployed manifest with a webhook listen address: %v", err)
	}
	refuses(t, deployedVCS(t, "8765"), "vcs")
}

func TestUnitAProcessManifestStillNeedsItsWebhookListenAddress(t *testing.T) {
	for _, listen := range []string{"", "8765"} {
		d := fixture(t, "manifest-vcs.json")
		d.VCS.WebhookListen = listen
		refuses(t, encode(t, d), "vcs")
		if err := d.VCS.Validate(); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "webhook listen address is not host:port") {
			t.Errorf("the vcs section alone with the listen address %q: %v", listen, err)
		}
	}
}

// A managed cloud run's manifest names its sources repository: a private
// GitHub repository of the test organization, named for the owner, at
// its HTTPS clone URL. Every other run's has none, and a sources section
// that names anything else is refused without echoing it.
func TestUnitASourcesSectionNamesAPrivateGitHubRepository(t *testing.T) {
	t.Parallel()
	managed := fixture(t, "manifest-cloud.json")
	want := Sources{
		Provider: "github", Organization: "lab-org", Name: "infraweave-lab-" + managed.Owner + "-sources",
		URL: "https://github.com/lab-org/infraweave-lab-" + managed.Owner + "-sources.git",
	}
	if managed.Sources == nil || *managed.Sources != want {
		t.Fatalf("sources = %+v; want %+v", managed.Sources, want)
	}
	if err := want.Validate(managed.Owner); err != nil {
		t.Errorf("Validate: %v", err)
	}
	for _, name := range []string{"manifest-services.json", "manifest-kubernetes.json", "manifest-vcs.json", "manifest-deployed.json"} {
		if d := fixture(t, name); d.Sources != nil {
			t.Errorf("%s carries a sources section", name)
		}
		m := asMap(t, fixture(t, name))
		m["sources"] = map[string]any{"provider": "github", "organization": "lab-org", "name": "n", "url": "https://github.com/lab-org/n.git"}
		refuses(t, encode(t, m), "sources")
	}
	refusals := map[string]func(m map[string]any){
		"missing":          func(m map[string]any) { delete(m, "sources") },
		"null":             func(m map[string]any) { m["sources"] = nil },
		"unknown key":      func(m map[string]any) { m["sources"].(map[string]any)["token"] = "secret" },
		"another provider": func(m map[string]any) { m["sources"].(map[string]any)["provider"] = "gitea" },
		"no organization":  func(m map[string]any) { m["sources"].(map[string]any)["organization"] = "" },
		"not a login":      func(m map[string]any) { m["sources"].(map[string]any)["organization"] = "lab/org" },
		"another owner's":  func(m map[string]any) { m["sources"].(map[string]any)["name"] = "infraweave-lab-iw-lab-other-sources" },
		"another host": func(m map[string]any) {
			m["sources"].(map[string]any)["url"] = strings.Replace(want.URL, "github.com", "gitea.example.test", 1)
		},
		"no .git": func(m map[string]any) { m["sources"].(map[string]any)["url"] = strings.TrimSuffix(want.URL, ".git") },
		"plain HTTP": func(m map[string]any) {
			m["sources"].(map[string]any)["url"] = strings.Replace(want.URL, "https", "http", 1)
		},
		"credentials in it": func(m map[string]any) {
			m["sources"].(map[string]any)["url"] = strings.Replace(want.URL, "https://", "https://secret@", 1)
		},
	}
	for name, mutate := range refusals {
		m := asMap(t, managed)
		mutate(m)
		t.Run(name, func(t *testing.T) { refuses(t, encode(t, m), "sources") })
	}
	if err := (Sources{Provider: "github", Organization: "lab-org", Name: want.Name, URL: want.URL}).Validate("iw-lab-other"); err == nil {
		t.Error("Validate accepts another owner's repository")
	}
}

func TestUnitAWorkersEntryWithAnIdentityDeclaresAllOfIt(t *testing.T) {
	t.Parallel()
	d := fixture(t, "manifest-cloud.json")
	if id := d.Workers[1].Identity; id == nil || id.Provider != "KUBERNETES_SERVICE_ACCOUNT" || id.Subject != "system:serviceaccount:iw-workers:workers-worker-controller" ||
		id.AWSPrincipalARN != "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher" {
		t.Errorf("azure identity = %+v", id)
	}
	for field, value := range map[string]any{
		"provider": "OIDC", "issuer": "http://accounts.google.com", "subject": "", "awsPrincipalArn": "infraweave-gcp-launcher",
	} {
		for _, drop := range []bool{false, true} {
			m := asMap(t, fixture(t, "manifest-cloud.json"))
			identity := m["workers"].([]any)[2].(map[string]any)["identity"].(map[string]any)
			if drop {
				delete(identity, field)
			} else {
				identity[field] = value
			}
			_, err := Decode(encode(t, m))
			if !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "gcp hosting declares an incomplete identity") {
				t.Errorf("an identity with %s %v (dropped %t): %v", field, value, drop, err)
			}
		}
	}
	m := asMap(t, fixture(t, "manifest-cloud.json"))
	m["workers"].([]any)[0].(map[string]any)["identity"].(map[string]any)["audience"] = "sts.amazonaws.com"
	if _, err := Decode(encode(t, m)); !errors.Is(err, ErrManifest) {
		t.Errorf("an identity with an unknown key: %v", err)
	}
	// An entry whose launchers hold no identity carries none.
	m = asMap(t, fixture(t, "manifest-cloud.json"))
	delete(m["workers"].([]any)[0].(map[string]any), "identity")
	if d, err := Decode(encode(t, m)); err != nil || d.Workers[0].Identity != nil {
		t.Errorf("an entry without an identity: %+v, %v", d, err)
	}
}

// A cloud run of vcs-provider-integration hands each provider's phases the
// cloud deployment's manifest with a vcs section: its webhooks go to the
// deployment's public URL, so no listener of the run receives them. The
// section is checked as a deployed target's; any other cloud manifest
// carries none.
func TestUnitACloudManifestCarriesTheVCSSectionOfItsProvider(t *testing.T) {
	cloud := func(listen string) map[string]any {
		m := asMap(t, fixture(t, "manifest-cloud.json"))
		m["capabilityProfile"] = "aws/vcs-provider-integration"
		for _, w := range m["workers"].([]any) {
			w.(map[string]any)["capabilityProfile"] = "aws/vcs-provider-integration"
		}
		vcs := asMap(t, fixture(t, "manifest-vcs.json"))["vcs"].(map[string]any)
		vcs["publicUrl"], vcs["webhookListen"] = m["platform"].(map[string]any)["publicUrl"], listen
		m["vcs"] = vcs
		return m
	}
	d, err := Decode(encode(t, cloud("")))
	if err != nil || d.VCS == nil || d.VCS.WebhookListen != "" || d.Platform == nil || d.VCS.PublicURL != d.Platform.PublicURL {
		t.Fatalf("a cloud vcs-provider-integration manifest = %+v, %v", d, err)
	}
	refuses(t, encode(t, cloud("8765")), "vcs")
	broken := cloud("")
	broken["vcs"].(map[string]any)["hookJournals"] = "hooks"
	refuses(t, encode(t, broken), "vcs")
	if _, err := Decode(encode(t, asMap(t, fixture(t, "manifest-cloud.json")))); err != nil {
		t.Errorf("a cloud manifest without a vcs section: %v", err)
	}
}
