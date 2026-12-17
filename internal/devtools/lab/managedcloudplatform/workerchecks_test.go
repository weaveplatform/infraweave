package managedcloudplatform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// checkCase is a change to a valid output and the problem the check
// names for it; an empty problem is an output the check accepts.
type checkCase struct {
	edit    func(map[string]any)
	problem string
}

func encode(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func validCluster(ca string) map[string]any {
	return map[string]any{
		"schema": 1, "kind": "worker-cluster", "owner": "iw-lab-owner", "hosting_environment": "aws", "provider": "aws",
		"id": "arn:aws:eks:eu-north-1:000000000000:cluster/iw-workers-x", "name": "iw-workers-x",
		"endpoint": "https://cluster.example.test", "ca_certificate": ca, "owned": true, "inventory": []any{},
	}
}

func TestUnitACheckedClusterOutputRefusesEveryMismatch(t *testing.T) {
	_, ca := selfSigned(t)
	want := clusterWant{
		owner: "iw-lab-owner", environment: "aws", provider: "aws",
		id: "arn:aws:eks:eu-north-1:000000000000:cluster/iw-workers-x", name: "iw-workers-x", owned: true,
	}
	for name, c := range map[string]checkCase{
		"valid":               {func(map[string]any) {}, ""},
		"an uppercase ID":     {func(v map[string]any) { v["id"] = strings.ToUpper(want.id) }, ""},
		"a final slash":       {func(v map[string]any) { v["endpoint"] = "https://cluster.example.test:443/" }, ""},
		"an extra key":        {func(v map[string]any) { v["extra"] = 1 }, "exactly the keys"},
		"a missing key":       {func(v map[string]any) { delete(v, "inventory") }, "exactly the keys"},
		"a wrong type":        {func(v map[string]any) { v["schema"] = "1" }, "wrong type"},
		"schema 2":            {func(v map[string]any) { v["schema"] = 2 }, "schema 1 of kind worker-cluster"},
		"another kind":        {func(v map[string]any) { v["kind"] = "cluster" }, "schema 1 of kind worker-cluster"},
		"another environment": {func(v map[string]any) { v["hosting_environment"] = "gcp" }, "another owner"},
		"another provider":    {func(v map[string]any) { v["provider"] = "azure" }, "another owner"},
		"another name":        {func(v map[string]any) { v["name"] = "iw-workers-y" }, "a cluster other than"},
		"another ID":          {func(v map[string]any) { v["id"] = "arn:aws:eks:eu-north-1:000000000000:cluster/other" }, "a cluster other than"},
		"owned null":          {func(v map[string]any) { v["owned"] = nil }, "contradicts the cluster's mode"},
		"not owned":           {func(v map[string]any) { v["owned"] = false }, "contradicts the cluster's mode"},
		"plain HTTP":          {func(v map[string]any) { v["endpoint"] = "http://cluster.example.test" }, "not an https origin"},
		"a path":              {func(v map[string]any) { v["endpoint"] = "https://cluster.example.test/api" }, "not an https origin"},
		"credentials":         {func(v map[string]any) { v["endpoint"] = "https://u:p@cluster.example.test" }, "not an https origin"},
		"a query":             {func(v map[string]any) { v["endpoint"] = "https://cluster.example.test?x=1" }, "not an https origin"},
		"no PEM":              {func(v map[string]any) { v["ca_certificate"] = "not a certificate" }, "not a PEM certificate"},
		"a key as the CA": {func(v map[string]any) {
			v["ca_certificate"] = "-----BEGIN PUBLIC KEY-----\nAA==\n-----END PUBLIC KEY-----\n"
		}, "not a PEM certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			v := validCluster(ca)
			c.edit(v)
			_, err := checkCluster(encode(t, v), want)
			check(t, err, c.problem)
		})
	}
	if _, err := checkCluster(json.RawMessage(`[]`), want); !errors.Is(err, ErrWorkers) {
		t.Errorf("a list: %v", err)
	}
}

func check(t *testing.T, err error, problem string) {
	t.Helper()
	switch {
	case problem == "" && err != nil:
		t.Errorf("a valid output was refused: %v", err)
	case problem != "" && (!errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), problem)):
		t.Errorf("got %v; want %q", err, problem)
	}
}

// hostingCase is a hosting output that checks against a valid want: the
// release fixture's pins and two requested pools, one Managed and one
// Existing.
func hostingCase(t *testing.T) (map[string]any, hostingWant) {
	t.Helper()
	a := newAttachment(t)
	ownership := journal.Ownership{Owner: "iw-lab-owner", HostingEnvironment: "aws", ExpiresAt: "2026-12-15T12:00:00Z"}
	owned := true
	w := hostingWant{
		ownership: ownership, cloud: cloudVariable{Provider: "aws", Identifiers: map[string]string{"account_id": "000000000000"}},
		cluster: clusterOutput{ID: "cluster-id", Name: "iw-workers-x", Owned: &owned}, release: a.release,
		pools:        []inputs.Pool{{Name: "stable", Mode: inputs.PoolManaged, Capacity: 2}, {Name: "public", Mode: inputs.PoolExisting, Capacity: 1}},
		poolCapacity: 4,
	}
	var artifacts map[string]any
	_ = json.Unmarshal(encode(t, a.release.Artifacts()), &artifacts)
	v := map[string]any{
		"schema": 1, "kind": "worker-hosting", "owner": ownership.Owner, "hosting_environment": "aws", "expires_at": ownership.ExpiresAt,
		"cloud": map[string]any{"provider": "aws", "identifiers": map[string]string{"account_id": "000000000000"}},
		"cluster": map[string]any{
			"id": "cluster-id", "name": "iw-workers-x", "cluster_id": "fake-aws", "kubernetes_version": "1.34",
			"managed_profile": "eks-auto-mode", "owned": true, "network_ids": []string{"vpc-1"},
		},
		"namespace": map[string]any{"name": "iw-workers", "uid": "uid-1", "owned": true},
		"installation": map[string]any{
			"release_name": "infraweave-workers", "chart_version": "0.1.0", "chart_sha256": strings.Repeat("d", 64),
			"controller_service_account": "controller", "run_service_account": "default", "crds_owned": true,
		},
		"artifacts": map[string]any{
			"module_revision": a.release.ModuleRevision, "controller_image": artifacts["controller_image"],
			"bootstrap_image": artifacts["bootstrap_image"], "runner_images": artifacts["runner_images"],
		},
		"pools": []any{
			map[string]any{"resource_name": "stable", "resource_uid": "uid-s", "mode": "Managed", "requested_pool_id": nil, "capacity": 2, "credentials_ref": "stable-credentials"},
			map[string]any{
				"resource_name":     "public",
				"resource_uid":      "uid-p",
				"mode":              "Existing",
				"requested_pool_id": "01JP00K0000000000000000000",
				"capacity":          1,
				"credentials_ref":   "public-credentials",
			},
		},
		"resources": map[string]any{"controller": map[string]any{}},
		"inventory": []any{},
	}
	return v, w
}

func TestUnitACheckedHostingOutputRefusesEveryMalformedSection(t *testing.T) {
	section := func(v map[string]any, key string) map[string]any { return v[key].(map[string]any) }
	pool := func(v map[string]any, i int) map[string]any { return v["pools"].([]any)[i].(map[string]any) }
	for name, c := range map[string]checkCase{
		"valid":                      {func(map[string]any) {}, ""},
		"key material":               {func(v map[string]any) { section(v, "resources")["k"] = "-----BEGIN EC PRIVATE KEY-----" }, "private key material"},
		"an extra key":               {func(v map[string]any) { v["extra"] = 1 }, "exactly the keys"},
		"a wrong type":               {func(v map[string]any) { v["schema"] = "1" }, "wrong type"},
		"another kind":               {func(v map[string]any) { v["kind"] = "hosting" }, "schema 1 of kind worker-hosting"},
		"another expiry":             {func(v map[string]any) { v["expires_at"] = "2027-01-01T00:00:00Z" }, "ownership differs"},
		"other identifiers":          {func(v map[string]any) { section(v, "cloud")["identifiers"] = map[string]string{"account_id": "1"} }, "cloud identifiers"},
		"a cluster key":              {func(v map[string]any) { delete(section(v, "cluster"), "owned") }, "cluster must have exactly"},
		"a cluster type":             {func(v map[string]any) { section(v, "cluster")["network_ids"] = "vpc-1" }, "cluster has a value of the wrong type"},
		"a cluster not owned":        {func(v map[string]any) { section(v, "cluster")["owned"] = false }, "a cluster other than"},
		"a malformed cluster ID":     {func(v map[string]any) { section(v, "cluster")["cluster_id"] = "Lab_AWS" }, "cluster_id"},
		"an empty network ID":        {func(v map[string]any) { section(v, "cluster")["network_ids"] = []string{""} }, "network_ids"},
		"a namespace key":            {func(v map[string]any) { delete(section(v, "namespace"), "uid") }, "namespace must have exactly"},
		"a namespace type":           {func(v map[string]any) { section(v, "namespace")["owned"] = "yes" }, "namespace has a value"},
		"a namespace name":           {func(v map[string]any) { section(v, "namespace")["name"] = "IW" }, "namespace is malformed"},
		"an installation key":        {func(v map[string]any) { delete(section(v, "installation"), "crds_owned") }, "installation must have exactly"},
		"an installation type":       {func(v map[string]any) { section(v, "installation")["crds_owned"] = 1 }, "installation has a value"},
		"a chart digest":             {func(v map[string]any) { section(v, "installation")["chart_sha256"] = "sha256:x" }, "installation is malformed"},
		"an artifacts key":           {func(v map[string]any) { delete(section(v, "artifacts"), "bootstrap_image") }, "artifacts must have exactly"},
		"an artifacts type":          {func(v map[string]any) { section(v, "artifacts")["runner_images"] = []string{} }, "artifacts has a value"},
		"another module revision":    {func(v map[string]any) { section(v, "artifacts")["module_revision"] = strings.Repeat("f", 40) }, "artifacts differ"},
		"another runner image":       {func(v map[string]any) { section(v, "artifacts")["runner_images"] = map[string]string{} }, "artifacts differ"},
		"no pool list":               {func(v map[string]any) { v["pools"] = map[string]any{} }, "exactly the requested pools"},
		"a missing pool":             {func(v map[string]any) { v["pools"] = v["pools"].([]any)[:1] }, "exactly the requested pools"},
		"a pool key":                 {func(v map[string]any) { delete(pool(v, 0), "resource_uid") }, "pools[0] must have exactly"},
		"a pool type":                {func(v map[string]any) { pool(v, 0)["capacity"] = "2" }, "pools[0] has a value"},
		"an unrequested pool":        {func(v map[string]any) { pool(v, 0)["resource_name"] = "other" }, "exactly the requested pools"},
		"a pool twice":               {func(v map[string]any) { v["pools"] = []any{pool(v, 0), pool(v, 0)} }, "exactly the requested pools"},
		"another mode":               {func(v map[string]any) { pool(v, 1)["mode"] = "Public" }, "requested mode or capacity"},
		"a malformed reference":      {func(v map[string]any) { pool(v, 0)["credentials_ref"] = "Stable" }, "pool stable is malformed"},
		"a Managed pool's pool ID":   {func(v map[string]any) { pool(v, 0)["requested_pool_id"] = "01JP00K0000000000000000000" }, "only Managed pools omit"},
		"an Existing pool's pool ID": {func(v map[string]any) { pool(v, 1)["requested_pool_id"] = "pool-1" }, "not a ULID"},
		"resources":                  {func(v map[string]any) { v["resources"] = []any{} }, "resources are not an object"},
	} {
		t.Run(name, func(t *testing.T) {
			v, w := hostingCase(t)
			c.edit(v)
			_, err := checkHosting(encode(t, v), w)
			check(t, err, c.problem)
		})
	}
	v, w := hostingCase(t)
	w.poolCapacity = 2
	if _, err := checkHosting(encode(t, v), w); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "the bound allows at most 2") {
		t.Errorf("pools over the bound: %v", err)
	}
	if _, err := checkHosting(json.RawMessage(`"hosting"`), w); !errors.Is(err, ErrWorkers) {
		t.Errorf("a string: %v", err)
	}
}

func TestUnitAttachPoolsRefusesACloudItCannotAttach(t *testing.T) {
	a := newAttachment(t)
	delete(a.inputs, "gcp")
	if err := a.attach(t); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "no inputs name gcp") {
		t.Errorf("a cloud without inputs: %v", err)
	}

	a = newAttachment(t)
	a.hosted.Record = onboard.Record{}
	if err := a.provision(t, "aws"); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "onboarded account and run space") {
		t.Errorf("a Managed pool without an onboarded account: %v", err)
	}

	a = newAttachment(t)
	if err := os.Remove(onboard.KeyFile(filepath.Join(a.directory, OnboardingDirectory), onboard.WorkerPoolController)); err != nil {
		t.Fatal(err)
	}
	if err := a.provision(t, "aws"); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "key is unreadable") {
		t.Errorf("no onboarded controller key: %v", err)
	}
	if err := os.WriteFile(onboard.KeyFile(filepath.Join(a.directory, OnboardingDirectory), onboard.WorkerPoolController), []byte(`{"id":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.provision(t, "azure"); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "exactly an id and a secret") {
		t.Errorf("a controller key without its secret: %v", err)
	}

	a = newAttachment(t)
	a.platform.Providers = &provider.Registry{}
	if err := a.provision(t, "aws"); !errors.Is(err, ErrWorkers) {
		t.Errorf("a cloud without a provider: %v", err)
	}

	a = newAttachment(t)
	a.platform.Environment = func(string) (capabilityprofile.Environment, error) { return capabilityprofile.Environment{}, nil }
	if err := a.attach(t); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "no managed cloud platform") {
		t.Errorf("an environment without a managed cloud platform: %v", err)
	}

	p := &Platform{}
	if p.clusterReachBound() != ClusterReachBound || p.kubeRunner() == nil || len(p.environ()) == 0 {
		t.Error("the zero Platform has no defaults")
	}
}
