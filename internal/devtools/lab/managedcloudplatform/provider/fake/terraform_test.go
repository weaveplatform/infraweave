package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	owner     = "iw-lab-fixture-owner"
	bound     = time.Minute
	clusterOf = "workers-north"
)

// variablesOf are a stage's variables for the fixture root of kind, as
// the managed cloud platform writes them.
func variablesOf(p *fake.Provider, kind, owner string) map[string]any {
	ownership := map[string]any{
		"owner": owner, "hosting_environment": "contract", "expires_at": "2026-12-08T12:00:00Z",
		"labels": map[string]string{fake.OwnerLabel: owner, "io.infraweave.lab.workflow-run": "4242"},
	}
	cloud := map[string]any{"provider": "fake", "identifiers": ids}
	switch kind {
	case fake.RootHosting:
		return map[string]any{
			"ownership": ownership, "provider_name": "fake", "domain_name": "zone.example.test", "operator_keys": []any{},
			"image": "infraweave@sha256:bb",
		}
	case fake.RootCluster:
		return map[string]any{
			"ownership": ownership, "cloud": cloud, "cluster_id": p.ClusterID(ids, clusterOf), "name": clusterOf,
			"endpoint": "https://cluster.example.test", "ca_certificate": "-----BEGIN CERTIFICATE-----",
		}
	case fake.RootRunSources:
		return map[string]any{"ownership": ownership}
	case fake.RootCredentialFederation:
		return map[string]any{
			"ownership": ownership, "issuer": "https://platform.example.test", "audience": "platform.example.test/lab",
			"space_id": "01JFAKESPACE", fake.RelyingPartyVariable: "fake",
		}
	}
	return map[string]any{
		"ownership": ownership, "cloud": cloud,
		"cluster_stage":   map[string]any{"id": p.ClusterID(ids, clusterOf), "name": clusterOf, "owned": true},
		"cluster":         map[string]any{"cluster_id": clusterOf},
		"server":          map[string]any{"endpoint": "https://platform.example.test", "tls": map[string]bool{"system_roots": true}},
		"pools":           []any{map[string]any{"resource_name": "pool-a", "capacity": 2}},
		"module_revision": "0123456789abcdef",
		"launcher": map[string]any{
			"role_arn": "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher", "web_identity_issuer": "https://fake.tokens.sts.global.api.aws",
		},
		"artifacts": map[string]any{
			"controller_image": "controller@sha256:cc", "bootstrap_image": "bootstrap@sha256:dd",
			"runner_images": map[string]string{"terraform": "runner@sha256:ee"},
		},
	}
}

// outputOf is the output each fixture root's stage returns.
var outputOf = map[string]string{
	fake.RootHosting: "platform", fake.RootCluster: "cluster", fake.RootPoolDeployment: "hosting", fake.RootRunSources: "sources",
	fake.RootCredentialFederation: "relying_parties",
}

// organization is the test GitHub organization every stage's
// TF_VAR_organization names, which the run-sources root reads.
const organization = "run-org"

// stage is a stage of the fixture root of kind, run by tf, in a new
// directory.
func stage(t *testing.T, tf *fake.Terraform, kind string) *terraform.Stage {
	t.Helper()
	return &terraform.Stage{
		Directory: t.TempDir(), Root: filepath.Join(repofiles.Root(t), fake.Root(kind)),
		Terraform: "terraform", Runner: tf, Name: kind, Env: []string{"PATH=/usr/bin", "TF_VAR_organization=" + organization},
	}
}

func up(t *testing.T, st *terraform.Stage, p *fake.Provider, kind string) json.RawMessage {
	t.Helper()
	out, err := st.Up(t.Context(), terraform.Up{Variables: variablesOf(p, kind, owner), Bound: bound, Output: outputOf[kind]})
	if err != nil {
		t.Fatalf("%s up: %v", kind, err)
	}
	return out
}

func TestUnitTerraformCreatesAndRemovesWhatARootDeclares(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	tf := &fake.Terraform{Cloud: cloud}
	clusterID := p.ClusterID(ids, clusterOf)
	want := map[string]fake.Record{
		fake.RootHosting:              {Kind: fake.KindPlatform, ID: "platform/" + owner, Scope: "region"},
		fake.RootCluster:              {Kind: fake.KindCluster, ID: clusterID, Scope: "region", State: fake.ClusterReadyState},
		fake.RootPoolDeployment:       {Kind: fake.KindNamespace, ID: clusterID + "/namespace/iw-workers", Scope: clusterID},
		fake.RootRunSources:           {Kind: fake.KindGitHubRepository, ID: organization + "/infraweave-lab-" + owner + "-sources", Scope: "global"},
		fake.RootCredentialFederation: {Kind: fake.KindRelyingParties, ID: "relying-parties/" + owner, Scope: "region"},
	}
	stages := map[string]*terraform.Stage{}
	for _, kind := range fake.RootKinds {
		st := stage(t, tf, kind)
		stages[kind] = st
		out := up(t, st, p, kind)
		if kind == fake.RootCredentialFederation {
			relyingPartiesCreated(t, st, cloud, out)
			continue
		}
		var o struct {
			Inventory []map[string]any `json:"inventory"`
			Owner     string           `json:"owner"`
		}
		if err := json.Unmarshal(out, &o); err != nil || (o.Owner != owner && kind != fake.RootRunSources) {
			t.Fatalf("%s output = %s, %v", kind, out, err)
		}
		got, ok, err := cloud.Get(want[kind].Kind, want[kind].ID)
		if err != nil || !ok || got.Scope != want[kind].Scope || got.State != want[kind].State {
			t.Fatalf("%s created %+v, %t, %v; want %+v", kind, got, ok, err, want[kind])
		}
		if kind == fake.RootRunSources {
			sourcesCreated(t, st, out, got)
			continue
		}
		if got.Labels[fake.OwnerLabel] != owner || got.Labels[fake.ExpiresAtLabel] == "" || got.Labels[fake.WorkflowRunLabel] != "4242" {
			t.Errorf("%s labels = %v", kind, got.Labels)
		}
		if kind != fake.RootHosting && (len(o.Inventory) != 1 || o.Inventory[0]["id"] != want[kind].ID) {
			t.Errorf("%s inventory = %v, want the resource it created", kind, o.Inventory)
		}
		listed, err := st.StateList(t.Context())
		if err != nil || len(listed) != 1 {
			t.Errorf("%s state list = %v, %v", kind, listed, err)
		}
	}
	all, err := stages[fake.RootHosting].Outputs(t.Context())
	if err != nil || len(all) != 2 || all["inventory"] == nil {
		t.Errorf("hosting outputs = %v, %v", all, err)
	}
	if state, err := p.Cluster(t.Context(), ids, clusterOf); err != nil || state != provider.ClusterReady {
		t.Errorf("Cluster after the cluster root = %s, %v", state, err)
	}
	for _, kind := range slices.Backward(fake.RootKinds) {
		d, err := stages[kind].Destroy(t.Context(), owner, bound)
		if err != nil || d.State != "destroyed" || !d.EmptyState {
			t.Fatalf("%s destroy = %+v, %v", kind, d, err)
		}
	}
	if left, err := cloud.List(); err != nil || len(left) != 0 {
		t.Errorf("the cloud holds %v, %v after every destroy", left, err)
	}
	d, err := stages[fake.RootCluster].Destroy(t.Context(), owner, bound)
	if err != nil || d.State != "empty" {
		t.Errorf("a second destroy = %+v, %v", d, err)
	}
	if strings.Join(tf.Ran()[:4], ",") != "hosting init,hosting plan,hosting apply,hosting output" {
		t.Errorf("ran %v", tf.Ran())
	}
}

// sourcesCreated holds the run-sources stage st, which printed sources
// and created got, to the real root's shape: the owner's repository of
// the organization TF_VAR_organization names, at its HTTPS clone URL,
// listed in its inventory, and a record no owner search lists.
func sourcesCreated(t *testing.T, st *terraform.Stage, sources json.RawMessage, got fake.Record) {
	t.Helper()
	name := "infraweave-lab-" + owner + "-sources"
	var s map[string]string
	if err := json.Unmarshal(sources, &s); err != nil || s["provider"] != "github" || s["organization"] != organization ||
		s["name"] != name || s["url"] != "https://github.com/"+organization+"/"+name+".git" {
		t.Errorf("run-sources sources = %s, %v", sources, err)
	}
	if len(got.Labels) != 0 {
		t.Errorf("the repository record carries labels %v, which an owner search of the cloud would list", got.Labels)
	}
	raw, err := st.Output(t.Context(), "inventory")
	var inventory []map[string]any
	if err == nil {
		err = json.Unmarshal(raw, &inventory)
	}
	if err != nil || len(inventory) != 1 || inventory[0]["kind"] != "github:repository" || inventory[0]["id"] != got.ID || inventory[0]["owner"] != owner {
		t.Errorf("run-sources inventory = %s, %v", raw, err)
	}
	if listed, err := st.StateList(t.Context()); err != nil || len(listed) != 1 {
		t.Errorf("run-sources state list = %v, %v", listed, err)
	}
	if err := st.VerifyStateOwner(t.Context(), owner); err != nil {
		t.Errorf("VerifyStateOwner of the owner = %v", err)
	}
	if err := st.VerifyStateOwner(t.Context(), "iw-lab-someone-else"); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("VerifyStateOwner of another owner = %v, want ErrOwner", err)
	}
}

func TestUnitTerraformStateNamesItsOwner(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	tf := &fake.Terraform{Cloud: cloud}
	st := stage(t, tf, fake.RootCluster)
	up(t, st, p, fake.RootCluster)
	if err := st.VerifyStateOwner(t.Context(), owner); err != nil {
		t.Errorf("VerifyStateOwner of the owner = %v", err)
	}
	if err := st.VerifyStateOwner(t.Context(), "iw-lab-someone-else"); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("VerifyStateOwner of another owner = %v, want ErrOwner", err)
	}
	if _, err := st.Destroy(t.Context(), "iw-lab-someone-else", bound); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("Destroy for another owner = %v, want ErrOwner", err)
	}
	if left, _ := cloud.List(); len(left) != 1 {
		t.Errorf("a refused destroy removed %v", left)
	}
}

func TestUnitTerraformFaultsFailBlockAndLeaveBehind(t *testing.T) {
	t.Run("a failed apply leaves its resource for the destroy", func(t *testing.T) {
		cloud := &fake.Cloud{Directory: t.TempDir()}
		p := fake.New("fake", cloud)
		tf := &fake.Terraform{Cloud: cloud}
		tf.FailApply(fake.RootHosting)
		st := stage(t, tf, fake.RootHosting)
		_, err := st.Up(t.Context(), terraform.Up{Variables: variablesOf(p, fake.RootHosting, owner), Bound: bound, Output: "platform"})
		var f *terraform.Failure
		if !errors.As(err, &f) || f.Verb != "apply" || !strings.Contains(f.Summary, "local-exec provisioner error") {
			t.Fatalf("Up = %v, want an apply failure", err)
		}
		if left, _ := cloud.List(); len(left) != 1 {
			t.Fatalf("the failed apply created %v", left)
		}
		if d, err := st.Destroy(t.Context(), owner, bound); err != nil || !d.EmptyState {
			t.Fatalf("Destroy = %+v, %v", d, err)
		}
	})
	t.Run("the fail variable fails an apply", func(t *testing.T) {
		cloud := &fake.Cloud{Directory: t.TempDir()}
		p := fake.New("fake", cloud)
		v := variablesOf(p, fake.RootCluster, owner)
		v["fail"] = true
		_, err := stage(t, &fake.Terraform{Cloud: cloud}, fake.RootCluster).Up(t.Context(), terraform.Up{Variables: v, Bound: bound, Output: "cluster"})
		if !errors.Is(err, terraform.ErrFailed) {
			t.Errorf("Up = %v", err)
		}
	})
	t.Run("a blocked apply waits for its release", func(t *testing.T) {
		cloud := &fake.Cloud{Directory: t.TempDir()}
		p := fake.New("fake", cloud)
		tf := &fake.Terraform{Cloud: cloud}
		release := tf.BlockApply(fake.RootCluster)
		applying := make(chan struct{})
		done := make(chan error, 1)
		st := stage(t, tf, fake.RootCluster)
		go func() {
			_, err := st.Up(t.Context(), terraform.Up{
				Variables: variablesOf(p, fake.RootCluster, owner), Bound: bound, Output: "cluster",
				Applying: func() error { close(applying); return nil },
			})
			done <- err
		}()
		<-applying
		select {
		case err := <-done:
			t.Fatalf("Up finished before its release: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		if left, _ := cloud.List(); len(left) != 0 {
			t.Fatalf("a blocked apply created %v", left)
		}
		release()
		release()
		if err := <-done; err != nil {
			t.Fatalf("Up after the release = %v", err)
		}
		if left, _ := cloud.List(); len(left) != 1 {
			t.Errorf("the released apply created %v", left)
		}
	})
	t.Run("a blocked apply is terminated with its context", func(t *testing.T) {
		cloud := &fake.Cloud{Directory: t.TempDir()}
		p := fake.New("fake", cloud)
		tf := &fake.Terraform{Cloud: cloud}
		defer tf.BlockApply(fake.RootHosting)()
		ctx, cancel := context.WithCancel(t.Context())
		_, err := stage(t, tf, fake.RootHosting).Up(ctx, terraform.Up{
			Variables: variablesOf(p, fake.RootHosting, owner), Bound: bound, Output: "platform",
			Applying: func() error { time.AfterFunc(10*time.Millisecond, cancel); return nil },
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Up = %v, want it cancelled", err)
		}
		if left, _ := cloud.List(); len(left) != 0 {
			t.Errorf("a terminated apply created %v", left)
		}
	})
	t.Run("a destroy can leave a resource behind", func(t *testing.T) {
		cloud := &fake.Cloud{Directory: t.TempDir()}
		p := fake.New("fake", cloud)
		tf := &fake.Terraform{Cloud: cloud}
		tf.LeaveBehind(fake.KindNamespace)
		st := stage(t, tf, fake.RootPoolDeployment)
		up(t, st, p, fake.RootPoolDeployment)
		if d, err := st.Destroy(t.Context(), owner, bound); err != nil || !d.EmptyState {
			t.Fatalf("Destroy = %+v, %v", d, err)
		}
		left, err := p.Owned(t.Context(), ids, owner)
		if err != nil || len(left) != 1 || left[0].Kind != fake.KindNamespace {
			t.Errorf("Owned after the destroy = %v, %v; want the namespace left behind", left, err)
		}
	})
}

func TestUnitTerraformRefusesWhatTerraformRefuses(t *testing.T) {
	cloud := &fake.Cloud{Directory: t.TempDir()}
	tf := &fake.Terraform{Cloud: cloud}
	run := func(env []string, args ...string) (string, error) {
		var out strings.Builder
		err := command.Run(t.Context(), tf, command.Spec{Path: "terraform", Args: args, Env: env, Stdout: &out, Stderr: &out})
		return out.String(), err
	}
	data := "TF_DATA_DIR=" + filepath.Join(t.TempDir(), "terraform-data")
	v, err := terraform.Version(t.Context(), tf, "terraform")
	if err != nil || v != fake.TerraformVersion {
		t.Errorf("Version = %s, %v", v, err)
	}
	for _, tt := range []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"no command", nil, nil, "no Terraform command"},
		{"a root that is not a fixture", []string{data}, []string{"-chdir=roots/elsewhere", "init"}, "is not a fixture root"},
		{"no data directory", nil, []string{"-chdir=roots/cluster", "init"}, "no TF_DATA_DIR"},
		{"an unknown command", []string{data}, []string{"-chdir=roots/cluster", "import"}, `does not answer "import"`},
		{"a plan without its variables", []string{data}, []string{"-chdir=roots/cluster", "plan", "-out=" + filepath.Join(t.TempDir(), "p")}, "No value for required variable: ownership, cloud"},
		{"a missing variables file", []string{data}, []string{"-chdir=roots/cluster", "plan", "-var-file=" + filepath.Join(t.TempDir(), "none")}, "Error:"},
		{"a variables file that is not JSON", []string{data}, []string{"-chdir=roots/cluster", "plan", "-var-file=" + write(t, "{")}, "the variables file"},
		{"a cloud variable that is not an object", []string{data}, []string{"-chdir=roots/cluster", "plan", "-var-file=" + write(t, `{"cloud":1}`)}, "the cloud variable"},
		{"an apply of another root's plan", []string{data}, []string{"-chdir=roots/cluster", "apply", write(t, `{"root":"hosting"}`)}, "not this root's"},
		{"an output never applied", []string{data}, []string{"-chdir=roots/cluster", "output", "-json", "cluster"}, `Output "cluster" not found`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(tt.env, tt.args...)
			if !errors.Is(err, command.ErrExit) || !strings.Contains(out, tt.want) {
				t.Errorf("= %q, %v; want %q", out, err, tt.want)
			}
		})
	}
	t.Run("a stage never applied lists and shows nothing", func(t *testing.T) {
		for _, args := range [][]string{{"state", "list"}, {"output", "-json"}, {"show", "-json"}, {"destroy", "-auto-approve"}} {
			if out, err := run([]string{data}, append([]string{"-chdir=roots/cluster"}, args...)...); err != nil {
				t.Errorf("%v = %q, %v", args, out, err)
			}
		}
	})
	t.Run("a run-sources apply without TF_VAR_organization", func(t *testing.T) {
		plan := filepath.Join(t.TempDir(), "plan")
		vars := write(t, `{"ownership":{"owner":"`+owner+`","hosting_environment":"contract","expires_at":"2026-12-08T12:00:00Z","labels":{}}}`)
		if out, err := run([]string{data}, "-chdir=roots/run-sources", "plan", "-var-file="+vars, "-out="+plan); err != nil {
			t.Fatalf("plan = %q, %v", out, err)
		}
		out, err := run([]string{data}, "-chdir=roots/run-sources", "apply", plan)
		if !errors.Is(err, command.ErrExit) || !strings.Contains(out, "No value for required variable: organization") {
			t.Errorf("apply = %q, %v", out, err)
		}
		if left, _ := cloud.List(); len(left) != 0 {
			t.Errorf("the refused apply created %v", left)
		}
	})
	t.Run("an init without a backend path records nothing", func(t *testing.T) {
		if out, err := run([]string{data}, "-chdir=roots/cluster", "init", "-backend=false"); err != nil {
			t.Errorf("init = %q, %v", out, err)
		}
	})
	t.Run("a corrupt state is refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "terraform.tfstate"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{"TF_DATA_DIR=" + filepath.Join(dir, "terraform-data")}
		for _, args := range [][]string{{"state", "list"}, {"output", "-json"}, {"show", "-json"}, {"destroy"}} {
			if _, err := run(env, append([]string{"-chdir=roots/cluster"}, args...)...); err == nil {
				t.Errorf("%v of a corrupt state succeeded", args)
			}
		}
	})
}

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnitThePoolDeploymentPrintsTheLaunchersIdentityOfItsShape(t *testing.T) {
	const role = "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher"
	for name, c := range map[string]struct {
		launcher map[string]any
		want     string
	}{
		"none": {nil, "null"},
		"aws": {
			map[string]any{"role_arn": "arn:aws:iam::123456789012:role/r", "web_identity_issuer": "https://fake.tokens.sts.global.api.aws"},
			`{"aws_principal_arn":"arn:aws:iam::123456789012:role/r","issuer":"https://fake.tokens.sts.global.api.aws",` +
				`"provider":"AWS_IAM_ROLE","subject":"arn:aws:iam::123456789012:role/r"}`,
		},
		"azure": {
			map[string]any{"identity_id": "/subscriptions/s/resourceGroups/g/providers/Microsoft.ManagedIdentity/userAssignedIdentities/l", "principal_id": "p", "aws_role_arn": role},
			`{"aws_principal_arn":"` + role + `","issuer":"https://oidc.example.test/fake/","provider":"KUBERNETES_SERVICE_ACCOUNT","subject":"system:serviceaccount:iw-workers:workers-worker-controller"}`,
		},
		"gcp": {
			map[string]any{"service_account": "l@p.iam.gserviceaccount.com", "unique_id": "1", "aws_role_arn": role},
			`{"aws_principal_arn":"` + role + `","issuer":"https://accounts.google.com","provider":"GCP_SERVICE_ACCOUNT","subject":"1"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cloud := &fake.Cloud{Directory: t.TempDir()}
			p := fake.New("fake", cloud)
			st := stage(t, &fake.Terraform{Cloud: cloud}, fake.RootPoolDeployment)
			v := variablesOf(p, fake.RootPoolDeployment, owner)
			v["launcher"] = c.launcher
			if _, err := st.Up(t.Context(), terraform.Up{Variables: v, Bound: bound, Output: "hosting"}); err != nil {
				t.Fatal(err)
			}
			raw, err := st.Output(t.Context(), "launcher_identity")
			if err != nil || strings.Join(strings.Fields(string(raw)), "") != c.want {
				t.Errorf("launcher_identity = %s, %v; want %s", raw, err, c.want)
			}
		})
	}
}

// relyingPartiesCreated holds the credential federation root's stage to
// its record, its relying parties and its inventory.
func relyingPartiesCreated(t *testing.T, st *terraform.Stage, cloud *fake.Cloud, out json.RawMessage) {
	t.Helper()
	got, ok, err := cloud.Get(fake.KindRelyingParties, "relying-parties/"+owner)
	if err != nil || !ok || got.Labels[fake.OwnerLabel] != owner || got.Labels[fake.WorkflowRunLabel] != "4242" {
		t.Fatalf("the relying parties' record = %+v, %t, %v", got, ok, err)
	}
	var parties []struct {
		Name  string `json:"name"`
		Value struct {
			SHA256 string `json:"sha256"`
		} `json:"value"`
	}
	if err := json.Unmarshal(out, &parties); err != nil || len(parties) != 8 {
		t.Fatalf("relying_parties = %s, %v", out, err)
	}
	if parties[0].Name != "token" || parties[0].Value.SHA256 != fake.ValueSHA256(owner, "fake", "token") {
		t.Errorf("the first relying party = %+v", parties[0])
	}
	all, err := st.Outputs(t.Context())
	var inventory []map[string]any
	if err != nil || json.Unmarshal(all["inventory"], &inventory) != nil || len(inventory) != 1 || inventory[0]["id"] != got.ID {
		t.Errorf("the relying parties' inventory = %s, %v", all["inventory"], err)
	}
}
