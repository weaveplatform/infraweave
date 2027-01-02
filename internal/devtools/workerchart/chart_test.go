package workerchart_test

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/weaveplatform/infraweave/internal/agent/controller"
)

const (
	releaseNamespace = "infraweave"
	digest           = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	poolAccount      = "01KACME0000000000000000003"
	poolID           = "01KQ0000000000000000000001"
)

var kubeVersion = func() *common.KubeVersion {
	v, err := common.ParseKubeVersion("v1.37.2")
	if err != nil {
		panic(err)
	}
	return v
}()

// values are a release's values: two watch namespaces, a Managed pool in
// one and an Existing pool in the other, and every reference set.
func values(namespaces ...string) map[string]any {
	if len(namespaces) == 0 {
		namespaces = []string{"pools-a", "pools-b"}
	}
	pod := map[string]any{
		"resources": map[string]any{
			"requests": map[string]any{"cpu": "500m", "memory": "1Gi", "ephemeral-storage": "2Gi"},
			"limits":   map[string]any{"cpu": "2", "memory": "4Gi", "ephemeral-storage": "12Gi"},
		},
		"storageSize": "12Gi",
	}
	return map[string]any{
		"clusterID":       "cluster-one",
		"watchNamespaces": toAny(namespaces),
		"controller":      map[string]any{"image": map[string]any{"digest": digest}},
		"toolMirror":      "https://mirror.example/tools",
		"managementCredentialsRef": map[string]any{
			"name": "management", "idKey": "id", "secretKey": "secret",
		},
		"trust":                   map[string]any{"caSecretRef": map[string]any{"name": "trust", "key": "ca.pem"}},
		"initializationPolicyRef": map[string]any{"kind": "ConfigMap", "name": "policy", "key": "initialization.rego"},
		"pools": []any{
			map[string]any{"name": "build", "namespace": namespaces[0], "spec": map[string]any{
				"endpoint": "https://infraweave.example", "account": poolAccount, "space": "team", "mode": "Managed",
				"credentialsRef": map[string]any{"name": "build-credentials"}, "capacity": 2, "workerPoolName": "Build", "pod": pod,
			}},
			map[string]any{"name": "existing", "namespace": namespaces[len(namespaces)-1], "spec": map[string]any{
				"endpoint": "https://infraweave.example", "account": poolAccount, "space": "team", "mode": "Existing",
				"poolID": poolID, "credentialsRef": map[string]any{"name": "existing-credentials"}, "capacity": 1, "pod": pod,
			}},
		},
	}
}

func toAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// render renders the chart offline as name in namespace, as helm template
// does, with its CRDs and hooks.
func render(t *testing.T, name, namespace string, vals map[string]any) (*release.Release, error) {
	t.Helper()
	ch, err := loader.Load(chartDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &action.Configuration{
		Releases:     storage.Init(driver.NewMemory()),
		KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
		Capabilities: common.DefaultCapabilities,
	}
	in := action.NewInstall(cfg)
	in.DryRunStrategy = action.DryRunClient
	in.ReleaseName, in.Namespace, in.Replace, in.IncludeCRDs = name, namespace, true, true
	in.KubeVersion = kubeVersion
	r, err := in.Run(ch, vals)
	if err != nil {
		return nil, err //nolint:wrapcheck // the test reads Helm's error
	}
	rel, ok := r.(*release.Release)
	if !ok {
		t.Fatalf("release = %T", r)
	}
	return rel, nil
}

// object is one rendered manifest.
type object struct {
	kind, namespace, name string
	raw                   []byte
	hook                  bool
}

func objects(t *testing.T, rel *release.Release) []object {
	t.Helper()
	var out []object
	add := func(manifest string, hook bool) {
		for doc := range strings.SplitSeq(manifest, "\n---") {
			if strings.TrimSpace(strings.TrimPrefix(doc, "---")) == "" {
				continue
			}
			var meta struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
			}
			if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
				t.Fatalf("%v: %s", err, doc)
			}
			if meta.Kind == "" {
				continue
			}
			out = append(out, object{meta.Kind, meta.Metadata.Namespace, meta.Metadata.Name, []byte(doc), hook})
		}
	}
	add(rel.Manifest, false)
	for _, h := range rel.Hooks {
		add(h.Manifest, true)
	}
	return out
}

// decode decodes raw strictly into a typed object of client-go's scheme,
// refusing an unknown or duplicated field as kubeconform would.
var strict = serializer.NewCodecFactory(scheme.Scheme, serializer.EnableStrict).UniversalDeserializer()

func decode[T runtime.Object](t *testing.T, o object) T {
	t.Helper()
	obj, _, err := strict.Decode(o.raw, nil, nil)
	if err != nil {
		t.Fatalf("%s %s/%s: %v", o.kind, o.namespace, o.name, err)
	}
	typed, ok := obj.(T)
	if !ok {
		t.Fatalf("%s %s/%s decodes as %T", o.kind, o.namespace, o.name, obj)
	}
	return typed
}

func find(t *testing.T, objs []object, kind, namespace, name string) object {
	t.Helper()
	for _, o := range objs {
		if o.kind == kind && o.namespace == namespace && o.name == name {
			return o
		}
	}
	t.Fatalf("no %s %s/%s rendered", kind, namespace, name)
	return object{}
}

func TestUnitWorkerChartLints(t *testing.T) {
	lint := action.NewLint()
	lint.Strict, lint.Namespace, lint.KubeVersion = true, releaseNamespace, kubeVersion
	result := lint.Run([]string{chartDir}, values())
	for _, m := range result.Messages {
		t.Logf("%s", m.Error())
	}
	if len(result.Errors) > 0 {
		t.Fatalf("helm lint: %v", result.Errors)
	}
	bare := action.NewLint()
	bare.KubeVersion = kubeVersion
	if result := bare.Run([]string{chartDir}, nil); len(result.Errors) == 0 {
		t.Fatal("helm lint passes the chart without a cluster ID or an image digest")
	}
}

func TestUnitWorkerChartRendersEveryKindStrictly(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, rel)
	kinds := map[string]int{}
	for _, o := range objs {
		kinds[o.kind]++
		switch o.kind {
		case "ClusterRole", "ClusterRoleBinding", "Secret":
			t.Fatalf("the chart renders a %s %s", o.kind, o.name)
		case "CustomResourceDefinition":
			continue
		case "WorkerPool":
			var wp controller.WorkerPool
			if err := yaml.UnmarshalStrict(o.raw, &wp); err != nil {
				t.Fatalf("WorkerPool %s: %v", o.name, err)
			}
			if wp.Labels["app.kubernetes.io/instance"] != "alpha" || wp.Labels["app.kubernetes.io/name"] != "infraweave-workers" {
				t.Fatalf("WorkerPool %s is labelled %v", o.name, wp.Labels)
			}
		default:
			decode[runtime.Object](t, o)
		}
	}
	want := map[string]int{
		"CustomResourceDefinition": 2, "ServiceAccount": 2, "ConfigMap": 1, "Deployment": 1, "PodDisruptionBudget": 1,
		"Role": 5, "RoleBinding": 5, "NetworkPolicy": 3, "WorkerPool": 2, "Job": 1, "Lease": 1,
	}
	if !maps.Equal(kinds, want) {
		t.Fatalf("rendered kinds = %v, want %v", kinds, want)
	}
}

func TestUnitWorkerChartScopesTheControllerToItsNamespaces(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, rel)
	for _, ns := range []string{"pools-a", "pools-b"} {
		role := decode[*rbacv1.Role](t, find(t, objs, "Role", ns, "infraweave-worker-controller"))
		for _, rule := range role.Rules {
			if slices.Contains(rule.Resources, "secrets") && (slices.Contains(rule.Verbs, "list") || slices.Contains(rule.Verbs, "watch")) {
				t.Fatalf("the controller lists Secrets in %s", ns)
			}
			if slices.Contains(rule.Verbs, "*") || slices.Contains(rule.Resources, "*") {
				t.Fatalf("the controller holds a wildcard rule in %s: %+v", ns, rule)
			}
		}
		binding := decode[*rbacv1.RoleBinding](t, find(t, objs, "RoleBinding", ns, "infraweave-worker-controller"))
		if len(binding.Subjects) != 1 || binding.Subjects[0].Name != "alpha-worker-controller" || binding.Subjects[0].Namespace != releaseNamespace {
			t.Fatalf("the controller binding in %s names %+v", ns, binding.Subjects)
		}
		runs := decode[*networkingv1.NetworkPolicy](t, find(t, objs, "NetworkPolicy", ns, "infraweave-worker-runs"))
		if len(runs.Spec.Ingress) != 0 || runs.Spec.PodSelector.MatchLabels["app.kubernetes.io/managed-by"] != "infraweave-worker-controller" {
			t.Fatalf("the run Pods' policy in %s = %+v", ns, runs.Spec)
		}
	}
	lease := decode[*rbacv1.Role](t, find(t, objs, "Role", releaseNamespace, "alpha-worker-controller-lease"))
	if len(lease.Rules) != 1 || !slices.Equal(lease.Rules[0].ResourceNames, []string{"alpha-worker-controller"}) ||
		slices.Contains(lease.Rules[0].Verbs, "create") {
		t.Fatalf("the Lease role = %+v", lease.Rules)
	}
}

// The controller resolves its pools' endpoints and the run Pods their
// tools' hosts through the cluster's DNS Pods: kube-dns, or the
// NodeLocal DNSCache Pods GKE sends the kube-dns Service's lookups to
// where they run. A dataplane that never matches a CIDR against a Pod it
// manages, as Cilium does, drops every lookup unless a rule selects the
// Pods that answer it.
func TestUnitWorkerChartReachesTheClusterDNSBySelector(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, rel)
	policies := map[string]*networkingv1.NetworkPolicy{
		"controller": decode[*networkingv1.NetworkPolicy](t, find(t, objs, "NetworkPolicy", releaseNamespace, "alpha-worker-controller")),
		"runs":       decode[*networkingv1.NetworkPolicy](t, find(t, objs, "NetworkPolicy", "pools-a", "infraweave-worker-runs")),
	}
	for name, policy := range policies {
		var selected []string
		for _, rule := range policy.Spec.Egress {
			for _, peer := range rule.To {
				if peer.IPBlock != nil || peer.NamespaceSelector == nil || peer.PodSelector == nil {
					continue
				}
				if peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
					t.Fatalf("the %s policy selects %+v", name, peer)
				}
				ports := map[string]bool{}
				for _, p := range rule.Ports {
					ports[string(*p.Protocol)+"/"+p.Port.String()] = true
				}
				if !ports["UDP/53"] || !ports["TCP/53"] || len(ports) != 2 {
					t.Fatalf("the %s policy opens %v to the cluster DNS", name, ports)
				}
				selected = append(selected, peer.PodSelector.MatchLabels["k8s-app"])
			}
		}
		slices.Sort(selected)
		if !slices.Equal(selected, []string{"kube-dns", "node-local-dns"}) {
			t.Fatalf("the %s policy selects the DNS Pods %v, want kube-dns and node-local-dns: %+v", name, selected, policy.Spec.Egress)
		}
	}
}

func TestUnitWorkerChartHardensTheController(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, rel)
	d := decode[*appsv1.Deployment](t, find(t, objs, "Deployment", releaseNamespace, "alpha-worker-controller"))
	pod := d.Spec.Template.Spec
	if *d.Spec.Replicas != 2 || d.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue() != 0 {
		t.Fatalf("replicas and strategy = %d %+v", *d.Spec.Replicas, d.Spec.Strategy)
	}
	c := pod.Containers[0]
	if c.Image != "ghcr.io/weaveplatform/infraweave-worker@"+digest {
		t.Fatalf("image = %s", c.Image)
	}
	sc := c.SecurityContext
	if !*pod.SecurityContext.RunAsNonRoot || *pod.SecurityContext.RunAsUser != 1983 || *sc.AllowPrivilegeEscalation ||
		!*sc.ReadOnlyRootFilesystem || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
		pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("the controller is not restricted: %+v %+v", pod.SecurityContext, sc)
	}
	if c.ReadinessProbe.HTTPGet.Path != "/readyz" || c.LivenessProbe.HTTPGet.Path != "/livez" {
		t.Fatalf("probes = %+v %+v", c.ReadinessProbe, c.LivenessProbe)
	}
	if len(c.Env) != 1 || c.Env[0].Value != "fips140=on" {
		t.Fatalf("env = %+v", c.Env)
	}
	if c.Resources.Limits.Memory().IsZero() || c.Resources.Requests.StorageEphemeral().IsZero() {
		t.Fatalf("resources = %+v", c.Resources)
	}
	for _, v := range pod.Volumes {
		if v.HostPath != nil {
			t.Fatalf("the controller mounts the host path %s", v.HostPath.Path)
		}
	}
	if d.Spec.Template.Annotations["infraweave.io/config-sha256"] == "" {
		t.Fatal("the Pods do not roll when the configuration changes")
	}
}

func TestUnitWorkerChartConfiguresTheController(t *testing.T) {
	v := values()
	v["telemetry"] = map[string]any{"otlpEndpoint": "http://collector.example:4318", "logs": true}
	rel, err := render(t, "alpha", releaseNamespace, v)
	if err != nil {
		t.Fatal(err)
	}
	cm := decode[*corev1.ConfigMap](t, find(t, objects(t, rel), "ConfigMap", releaseNamespace, "alpha-worker-controller"))
	config := cm.Data["worker-controller.yaml"]
	path := filepath.Join(t.TempDir(), "worker-controller.yaml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	flags := pflag.NewFlagSet("worker-controller", pflag.ContinueOnError)
	controller.ConfigurationFlags(flags)
	if err := flags.Parse([]string{"--config", path}); err != nil {
		t.Fatal(err)
	}
	s, err := controller.LoadSettings(flags)
	if err != nil {
		t.Fatalf("the controller refuses the chart's configuration: %v\n%s", err, config)
	}
	if s.Telemetry.Metrics.Exporter != "otlp" || s.Telemetry.Logs.Exporter != "otlp" || s.Telemetry.OTLP.Endpoint != "http://collector.example:4318" {
		t.Errorf("telemetry: %+v", s.Telemetry)
	}
	if s.ClusterID != "cluster-one" || !slices.Equal(s.WatchNamespaces, []string{"pools-a", "pools-b"}) ||
		s.LeaderElection.Name != "alpha-worker-controller" || s.LeaderElection.Namespace != releaseNamespace ||
		s.BootstrapImage != "ghcr.io/weaveplatform/infraweave-worker@"+digest || s.CAFile == "" || s.InitializationPolicy == "" ||
		s.ManagementCredentialsRef == nil || s.ManagementCredentialsRef.Name != "management" || s.ToolMirror != "https://mirror.example/tools" {
		t.Fatalf("settings = %+v", s)
	}
	bootstrap := values()
	bootstrap["bootstrapImage"] = map[string]any{"repository": "registry.example/infraweave", "digest": digest}
	rel, err = render(t, "alpha", releaseNamespace, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	cm = decode[*corev1.ConfigMap](t, find(t, objects(t, rel), "ConfigMap", releaseNamespace, "alpha-worker-controller"))
	if !strings.Contains(cm.Data["worker-controller.yaml"], `bootstrap_image: "registry.example/infraweave@`+digest+`"`) {
		t.Fatalf("an explicit bootstrap image is not configured: %s", cm.Data["worker-controller.yaml"])
	}
	if s.Cloud.AWS.Identity != "default" || s.Cloud.AWS.RoleARN != "" {
		t.Fatalf("the default AWS identity = %+v", s.Cloud.AWS)
	}
	// On GKE the launchers' AWS identity is a role their Google Cloud service
	// account assumes, which the annotation binds.
	gcp := values()
	gcp["cloud"] = map[string]any{"aws": map[string]any{
		"identity": "gcp", "roleArn": "arn:aws:iam::333333333333:role/gcp-workers",
	}}
	gcp["serviceAccount"] = map[string]any{"annotations": map[string]any{
		"iam.gke.io/gcp-service-account": "workers@project.iam.gserviceaccount.com",
	}}
	rel, err = render(t, "alpha", releaseNamespace, gcp)
	if err != nil {
		t.Fatal(err)
	}
	all := objects(t, rel)
	cm = decode[*corev1.ConfigMap](t, find(t, all, "ConfigMap", releaseNamespace, "alpha-worker-controller"))
	if err := os.WriteFile(path, []byte(cm.Data["worker-controller.yaml"]), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = controller.LoadSettings(flags); err != nil || s.Cloud.AWS.Identity != "gcp" ||
		s.Cloud.AWS.RoleARN != "arn:aws:iam::333333333333:role/gcp-workers" {
		t.Fatalf("the Google Cloud identity = %+v, %v", s.Cloud.AWS, err)
	}
	sa := decode[*corev1.ServiceAccount](t, find(t, all, "ServiceAccount", releaseNamespace, "alpha-worker-controller"))
	if sa.Annotations["iam.gke.io/gcp-service-account"] != "workers@project.iam.gserviceaccount.com" {
		t.Fatalf("service account annotations = %v", sa.Annotations)
	}
	// On AKS the role is one the controller's workload identity assumes,
	// for the application the audience names, and the Pod carries the
	// webhook's label.
	azure := values()
	azure["cloud"] = map[string]any{"aws": map[string]any{
		"identity": "azure", "roleArn": "arn:aws:iam::333333333333:role/azure-workers", "audience": "api://infraweave-aws",
	}}
	rel, err = render(t, "alpha", releaseNamespace, azure)
	if err != nil {
		t.Fatal(err)
	}
	all = objects(t, rel)
	cm = decode[*corev1.ConfigMap](t, find(t, all, "ConfigMap", releaseNamespace, "alpha-worker-controller"))
	if err := os.WriteFile(path, []byte(cm.Data["worker-controller.yaml"]), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = controller.LoadSettings(flags); err != nil || s.Cloud.AWS.Identity != "azure" ||
		s.Cloud.AWS.Audience != "api://infraweave-aws" {
		t.Fatalf("the Azure identity = %+v, %v", s.Cloud.AWS, err)
	}
	dep := decode[*appsv1.Deployment](t, find(t, all, "Deployment", releaseNamespace, "alpha-worker-controller"))
	if dep.Spec.Template.Labels["azure.workload.identity/use"] != "true" {
		t.Fatalf("pod labels = %v", dep.Spec.Template.Labels)
	}
	// A worker-generated Google Cloud integration's exchange reaches the
	// endpoints the chart names, and only over https.
	endpoints := values()
	endpoints["cloud"] = map[string]any{
		"aws": map[string]any{"identity": "default", "roleArn": ""},
		"gcp": map[string]any{"stsEndpoint": "https://sts.example", "iamCredentialsEndpoint": "https://iamcredentials.example"},
	}
	rel, err = render(t, "alpha", releaseNamespace, endpoints)
	if err != nil {
		t.Fatal(err)
	}
	cm = decode[*corev1.ConfigMap](t, find(t, objects(t, rel), "ConfigMap", releaseNamespace, "alpha-worker-controller"))
	if err := os.WriteFile(path, []byte(cm.Data["worker-controller.yaml"]), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = controller.LoadSettings(flags); err != nil || s.Cloud.GCP.STSEndpoint != "https://sts.example" ||
		s.Cloud.GCP.IAMCredentialsEndpoint != "https://iamcredentials.example" {
		t.Fatalf("the Google Cloud endpoints = %+v, %v", s.Cloud.GCP, err)
	}
	endpoints["cloud"] = map[string]any{
		"aws": map[string]any{"identity": "default", "roleArn": ""},
		"gcp": map[string]any{"stsEndpoint": "http://sts.example"},
	}
	if _, err := render(t, "alpha", releaseNamespace, endpoints); err == nil {
		t.Fatal("an http Security Token Service endpoint rendered")
	}
	gcp["cloud"] = map[string]any{"aws": map[string]any{"identity": "aws", "roleArn": ""}}
	if _, err := render(t, "alpha", releaseNamespace, gcp); err == nil {
		t.Fatal("an unknown AWS identity rendered")
	}
}

func TestUnitWorkerChartUninstallsThroughItsController(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, rel)
	job := find(t, objs, "Job", releaseNamespace, "alpha-worker-uninstall")
	if !job.hook {
		t.Fatal("the uninstall Job is not a hook")
	}
	j := decode[*batchv1.Job](t, job)
	args := j.Spec.Template.Spec.Containers[0].Args
	if !slices.Equal(args[:2], []string{"worker-controller", "uninstall"}) ||
		!slices.Contains(args, "app.kubernetes.io/name=infraweave-workers,app.kubernetes.io/instance=alpha") {
		t.Fatalf("the uninstall Job runs %v", args)
	}
	for _, h := range rel.Hooks {
		if len(h.Events) != 1 || h.Events[0] != release.HookPreDelete {
			t.Fatalf("the hook %s %s runs on %v", h.Kind, h.Name, h.Events)
		}
	}
	for _, ns := range []string{"pools-a", "pools-b"} {
		role := decode[*rbacv1.Role](t, find(t, objs, "Role", ns, "alpha-worker-uninstall"))
		if !slices.Equal(role.Rules[0].Verbs, []string{"get", "list", "delete"}) {
			t.Fatalf("the uninstall role in %s = %+v", ns, role.Rules)
		}
	}
}

func TestUnitTwoWorkerChartReleasesShareNoName(t *testing.T) {
	alpha, err := render(t, "alpha", releaseNamespace, values("alpha-pools"))
	if err != nil {
		t.Fatal(err)
	}
	beta, err := render(t, "beta", releaseNamespace, values("beta-pools"))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, o := range objects(t, alpha) {
		names[o.kind+" "+o.namespace+"/"+o.name] = true
	}
	for _, o := range objects(t, beta) {
		if o.kind != "CustomResourceDefinition" && names[o.kind+" "+o.namespace+"/"+o.name] {
			t.Fatalf("both releases render %s %s/%s", o.kind, o.namespace, o.name)
		}
	}
	overlap, err := render(t, "beta", releaseNamespace, values("alpha-pools"))
	if err != nil {
		t.Fatal(err)
	}
	shared := false
	for _, o := range objects(t, overlap) {
		shared = shared || o.kind == "Role" && names["Role "+o.namespace+"/"+o.name]
	}
	if !shared {
		t.Fatal("two releases watching one namespace render no object Helm refuses to share")
	}
}

func TestUnitWorkerChartRefusesInvalidValues(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"an unknown key":                {func(v map[string]any) { v["privileged"] = true }, "privileged"},
		"an unknown controller key":     {func(v map[string]any) { ctl(v)["securityContext"] = map[string]any{} }, "securityContext"},
		"an unknown pool spec key":      {func(v map[string]any) { spec(v)["pod"].(map[string]any)["privileged"] = true }, "privileged"},
		"an image without a digest":     {func(v map[string]any) { ctl(v)["image"] = map[string]any{"digest": ""} }, "digest"},
		"a tag for a digest":            {func(v map[string]any) { ctl(v)["image"] = map[string]any{"digest": "latest"} }, "digest"},
		"no cluster ID":                 {func(v map[string]any) { delete(v, "clusterID") }, "clusterID"},
		"no watch namespace":            {func(v map[string]any) { v["watchNamespaces"] = []any{} }, "watchNamespaces"},
		"a repeated watch namespace":    {func(v map[string]any) { v["watchNamespaces"] = []any{"pools-a", "pools-a"} }, "watchNamespaces"},
		"no replica":                    {func(v map[string]any) { ctl(v)["replicas"] = 0 }, "replicas"},
		"a FIPS mode off":               {func(v map[string]any) { ctl(v)["fips140"] = "off" }, "fips140"},
		"a resource quantity":           {func(v map[string]any) { ctl(v)["cacheSizeLimit"] = "lots" }, "cacheSizeLimit"},
		"a chart label for a Pod label": {func(v map[string]any) { ctl(v)["podLabels"] = map[string]any{"app.kubernetes.io/name": "other"} }, "invalid propertyName 'app.kubernetes.io/name'"},
		"a Helm label for a Pod label":  {func(v map[string]any) { ctl(v)["podLabels"] = map[string]any{"helm.sh/chart": "other"} }, "invalid propertyName 'helm.sh/chart'"},
		"a Pod label value":             {func(v map[string]any) { ctl(v)["podLabels"] = map[string]any{"team": "not a value"} }, "podLabels"},
		"a tool mirror scheme":          {func(v map[string]any) { v["toolMirror"] = "ftp://mirror.example" }, "toolMirror"},
		"an egress CIDR": {func(v map[string]any) {
			v["networkPolicy"] = map[string]any{"runEgress": []any{map[string]any{"cidr": "everywhere"}}}
		}, "cidr"},
		"an egress rule with no peer": {func(v map[string]any) {
			v["networkPolicy"] = map[string]any{"runEgress": []any{map[string]any{"ports": []any{}}}}
		}, "runEgress"},
		"an egress rule with a CIDR and a selector": {func(v map[string]any) {
			v["networkPolicy"] = map[string]any{"runEgress": []any{map[string]any{
				"cidr": "10.0.0.0/8", "podSelector": map[string]any{"matchLabels": map[string]any{"app": "dns"}},
			}}}
		}, "runEgress"},
		"an exception to a selector": {func(v map[string]any) {
			v["networkPolicy"] = map[string]any{"runEgress": []any{map[string]any{
				"namespaceSelector": map[string]any{"matchLabels": map[string]any{"name": "dns"}}, "except": []any{"10.0.0.0/8"},
			}}}
		}, "runEgress"},
		"a long initialization":    {func(v map[string]any) { v["initializationTimeoutSeconds"] = 61 }, "initializationTimeoutSeconds"},
		"a bootstrap digest alone": {func(v map[string]any) { v["bootstrapImage"] = map[string]any{"digest": digest} }, "bootstrapImage"},
		"an unwatched pool":        {func(v map[string]any) { pool(v)["namespace"] = "elsewhere" }, "watchNamespaces does not name"},
		"a pool named twice":       {func(v map[string]any) { v["pools"] = append(v["pools"].([]any), pool(v)) }, "named twice"},
		"no management key":        {func(v map[string]any) { v["managementCredentialsRef"] = nil }, "Managed pools need"},
		"a management key one key": {func(v map[string]any) { v["managementCredentialsRef"].(map[string]any)["secretKey"] = "id" }, "distinct"},
		"a Public pool's management": {func(v map[string]any) {
			s := spec(v)
			s["mode"], s["poolID"] = "Public", poolID
			delete(s, "account")
			delete(s, "space")
			delete(s, "workerPoolName")
			v["pools"] = []any{pool(v)}
		}, "only Public pools"},
		"an unknown coverage key":  {func(v map[string]any) { v["coverage"] = map[string]any{"enabled": true, "unknown": 1} }, "unknown"},
		"a coverage switch string": {func(v map[string]any) { v["coverage"] = map[string]any{"enabled": "yes"} }, "enabled"},
		"an unknown metrics key":   {func(v map[string]any) { v["metrics"] = map[string]any{"enabled": true, "port": 1} }, "port"},
		"a metrics switch string":  {func(v map[string]any) { v["metrics"] = map[string]any{"enabled": "yes"} }, "enabled"},
		"a collector with no scheme": {func(v map[string]any) {
			v["telemetry"] = map[string]any{"otlpEndpoint": "collector:4318"}
		}, "otlpEndpoint"},
		"an unknown policy kind": {func(v map[string]any) {
			v["initializationPolicyRef"] = map[string]any{"kind": "File", "name": "policy", "key": "p"}
		}, "initializationPolicyRef"},
	} {
		t.Run(name, func(t *testing.T) {
			v := values()
			tc.change(v)
			_, err := render(t, "alpha", releaseNamespace, v)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("render = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

func ctl(v map[string]any) map[string]any  { return v["controller"].(map[string]any) }
func pool(v map[string]any) map[string]any { return v["pools"].([]any)[0].(map[string]any) }
func spec(v map[string]any) map[string]any { return pool(v)["spec"].(map[string]any) }

func TestUnitWorkerChartRendersWithoutOptionalInputs(t *testing.T) {
	v := values()
	for _, key := range []string{"trust", "initializationPolicyRef", "toolMirror"} {
		delete(v, key)
	}
	v["networkPolicy"] = map[string]any{"enabled": false}
	ctl(v)["replicas"] = 1
	rel, err := render(t, "alpha", releaseNamespace, v)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, o := range objects(t, rel) {
		if o.kind == "NetworkPolicy" || o.kind == "PodDisruptionBudget" {
			t.Fatalf("a disabled %s is rendered", o.kind)
		}
		buf.Write(o.raw)
	}
	for _, path := range []string{"ca_file", "initialization_policy", "tool_mirror"} {
		if strings.Contains(buf.String(), path) {
			t.Fatalf("an unset %s is configured", path)
		}
	}
}

// metrics.enabled adds one Service, which finds every replica's admin port,
// and changes nothing else.
func TestUnitWorkerChartServesMetricsOnlyWhenEnabled(t *testing.T) {
	rendered := func(t *testing.T, metrics any) []object {
		t.Helper()
		v := values()
		if metrics != nil {
			v["metrics"] = metrics
		}
		rel, err := render(t, "alpha", releaseNamespace, v)
		if err != nil {
			t.Fatal(err)
		}
		return objects(t, rel)
	}
	same := func(a, b object) bool { return a.kind == b.kind && a.name == b.name && bytes.Equal(a.raw, b.raw) }
	unset := rendered(t, nil)
	if off := rendered(t, map[string]any{"enabled": false}); !slices.EqualFunc(off, unset, same) {
		t.Fatal("metrics.enabled=false changes what the chart renders")
	}
	on := rendered(t, map[string]any{"enabled": true})
	svc := decode[*corev1.Service](t, find(t, on, "Service", releaseNamespace, "alpha-worker-controller-metrics"))
	rest := slices.DeleteFunc(slices.Clone(on), func(o object) bool { return o.kind == "Service" })
	if !slices.EqualFunc(rest, unset, same) {
		t.Error("metrics.enabled changes more than its Service")
	}
	pod := decode[*appsv1.Deployment](t, find(t, on, "Deployment", releaseNamespace, "alpha-worker-controller")).Spec.Template
	for k, v := range svc.Spec.Selector {
		if pod.Labels[k] != v {
			t.Errorf("the Service selects %s=%s, which the controller's Pod does not carry", k, v)
		}
	}
	if p := svc.Spec.Ports; len(svc.Spec.Selector) == 0 || svc.Spec.ClusterIP != corev1.ClusterIPNone || len(p) != 1 || p[0].Port != 9091 ||
		!slices.ContainsFunc(pod.Spec.Containers[0].Ports, func(c corev1.ContainerPort) bool {
			return c.Name == p[0].TargetPort.String() && c.ContainerPort == 9091
		}) {
		t.Errorf("the Service is %+v", svc.Spec)
	}
}

// With coverage.enabled the controller writes its coverage to a volume a
// coverage sidecar holds in the Pod's one process namespace; without it
// the Deployment renders as it does with no coverage value at all.
func TestUnitWorkerChartCollectsCoverageOnlyWhenEnabled(t *testing.T) {
	deployment := func(t *testing.T, coverage any) object {
		t.Helper()
		v := values()
		if coverage != nil {
			v["coverage"] = coverage
		}
		rel, err := render(t, "alpha", releaseNamespace, v)
		if err != nil {
			t.Fatal(err)
		}
		return find(t, objects(t, rel), "Deployment", releaseNamespace, "alpha-worker-controller")
	}
	unset := deployment(t, nil)
	if off := deployment(t, map[string]any{"enabled": false}); !bytes.Equal(off.raw, unset.raw) {
		t.Fatalf("coverage.enabled=false renders\n%s\nnot\n%s", off.raw, unset.raw)
	}
	plain := decode[*appsv1.Deployment](t, unset).Spec.Template.Spec
	if plain.ShareProcessNamespace != nil || len(plain.Containers) != 1 || slices.ContainsFunc(plain.Volumes, func(v corev1.Volume) bool { return v.Name == "coverage" }) {
		t.Fatalf("the Pod without coverage = %+v", plain)
	}

	pod := decode[*appsv1.Deployment](t, deployment(t, map[string]any{"enabled": true})).Spec.Template.Spec
	if pod.ShareProcessNamespace == nil || !*pod.ShareProcessNamespace || len(pod.Containers) != 2 {
		t.Fatalf("the Pod with coverage shares no process namespace or has %d containers", len(pod.Containers))
	}
	controller, sidecar := pod.Containers[0], pod.Containers[1]
	mounted := func(c corev1.Container) bool {
		return slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == "coverage" && m.MountPath == "/coverage" })
	}
	if !slices.ContainsFunc(controller.Env, func(e corev1.EnvVar) bool { return e.Name == "GOCOVERDIR" && e.Value == "/coverage" }) || !mounted(controller) {
		t.Fatalf("the controller writes no coverage to /coverage: %+v %+v", controller.Env, controller.VolumeMounts)
	}
	if sidecar.Name != "coverage" || sidecar.Image != controller.Image || !mounted(sidecar) ||
		!slices.Equal(sidecar.Command, []string{"/usr/local/bin/infraweave-coverflush", "hold"}) ||
		sidecar.Resources.Requests.Cpu().String() != "10m" || sidecar.Resources.Requests.Memory().String() != "16Mi" {
		t.Fatalf("the coverage sidecar = %+v", sidecar)
	}
	sc := sidecar.SecurityContext
	if *sc.AllowPrivilegeEscalation || !*sc.ReadOnlyRootFilesystem || !*sc.RunAsNonRoot || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
		len(sc.Capabilities.Add) != 0 {
		t.Fatalf("the coverage sidecar is not restricted as the controller is: %+v", sc)
	}
	if !slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == "coverage" && v.EmptyDir != nil }) {
		t.Fatalf("no coverage emptyDir: %+v", pod.Volumes)
	}
}

// controller.podLabels label the controller's Pod beside the chart's own
// labels, and the label AKS's webhook reads is rendered once when both
// podLabels and an azure AWS identity ask for it.
func TestUnitWorkerChartLabelsTheControllerPod(t *testing.T) {
	v := values()
	ctl(v)["podLabels"] = map[string]any{"azure.workload.identity/use": "true", "team": "lab"}
	v["cloud"] = map[string]any{"aws": map[string]any{
		"identity": "azure", "roleArn": "arn:aws:iam::333333333333:role/azure-workers", "audience": "api://infraweave-aws",
	}}
	rel, err := render(t, "alpha", releaseNamespace, v)
	if err != nil {
		t.Fatal(err)
	}
	o := find(t, objects(t, rel), "Deployment", releaseNamespace, "alpha-worker-controller")
	dep := decode[*appsv1.Deployment](t, o)
	labels := dep.Spec.Template.Labels
	if labels["azure.workload.identity/use"] != "true" || labels["team"] != "lab" ||
		labels["app.kubernetes.io/component"] != "worker-controller" || labels["app.kubernetes.io/instance"] != "alpha" {
		t.Fatalf("pod labels = %v", labels)
	}
	if n := bytes.Count(o.raw, []byte("azure.workload.identity/use:")); n != 1 {
		t.Fatalf("the webhook's label is rendered %d times", n)
	}
	rel, err = render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	dep = decode[*appsv1.Deployment](t, find(t, objects(t, rel), "Deployment", releaseNamespace, "alpha-worker-controller"))
	if _, ok := dep.Spec.Template.Labels["team"]; ok || len(dep.Spec.Template.Labels) != 6 {
		t.Fatalf("pod labels without podLabels = %v", dep.Spec.Template.Labels)
	}
}

func TestUnitWorkerChartLetsTheControllerReachItsHostIdentityEndpoints(t *testing.T) {
	rel, err := render(t, "alpha", releaseNamespace, values())
	if err != nil {
		t.Fatal(err)
	}
	policy := decode[*networkingv1.NetworkPolicy](t, find(t, objects(t, rel), "NetworkPolicy", releaseNamespace, "alpha-worker-controller"))
	got := map[string]bool{}
	for _, rule := range policy.Spec.Egress {
		for _, peer := range rule.To {
			if peer.IPBlock == nil {
				continue
			}
			for _, p := range rule.Ports {
				got[peer.IPBlock.CIDR+" "+string(*p.Protocol)+"/"+p.Port.String()] = true
			}
		}
	}
	// The EKS Pod Identity agent, the GKE metadata server, and the GKE
	// metadata server's address under GKE Dataplane V2.
	for _, want := range []string{"169.254.170.23/32 TCP/80", "169.254.169.254/32 TCP/80", "169.254.169.252/32 TCP/988"} {
		if !got[want] {
			t.Errorf("the controller's policy opens no egress %s: %v", want, got)
		}
	}
}
