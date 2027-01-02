# infraweave-workers

Runs infraweave private workers in a Kubernetes cluster. The chart installs
the `workers.infraweave.io` CRDs, a replicated `infraweave worker-controller`
Deployment, its Lease, service account, namespaced Roles and network
policies, and the WorkerPools of its `pools` value. Each WorkerPool's
capacity becomes registered worker slots that execute runs in Pods of the
watch namespace.

```sh
helm install workers oci://ghcr.io/weaveplatform/charts/infraweave-workers \
  --version <version> --namespace infraweave-workers -f values.yaml
```

A published chart's default `controller.image` is the
`ghcr.io/weaveplatform/infraweave-worker` image of the same release, pinned
by digest. Verify both before installing:

```sh
identity=https://github.com/weaveplatform/infraweave/.github/workflows/worker-artifacts.yml@refs/heads/main
issuer=https://token.actions.githubusercontent.com
cosign verify --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" \
  ghcr.io/weaveplatform/charts/infraweave-workers@<chart digest>
cosign verify --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" \
  ghcr.io/weaveplatform/infraweave-worker@<image digest>
```

Each release's `worker-artifacts.json` asset lists both digests, the
binaries' SHA-256 and the runner images the release pins.

## Values

`values.schema.json` refuses every key it does not name, and each pool's
`spec` is the WorkerPool spec exactly as the CRD defines it. The values
hold no secret: create these first, or the install fails naming what is
missing.

| Reference | Where | Keys |
|---|---|---|
| `managementCredentialsRef` | Each watch namespace | `idKey` and `secretKey`, the worker-pool-controller API key Managed pools need |
| A pool's `spec.credentialsRef` | The pool's namespace | `privateKey`; `token` too for Existing and Public pools |
| `trust.caSecretRef` | The release namespace | A PEM bundle of a private authority certifying an endpoint |
| `initializationPolicyRef` | The release namespace | A Rego initialization policy in a ConfigMap or Secret |

`coverage.enabled`, false by default, is for an instrumented (`-cover`)
worker image alone, which `infraweave-lab` deploys to measure the
controller's coverage. It adds a `coverage` container beside the
controller, running `infraweave-coverflush hold` from the same image
with the controller's security context, shares the Pod's process
namespace between the two, and has the controller write `GOCOVERDIR` to
an `emptyDir` both mount at `/coverage`. A release image carries no
`infraweave-coverflush`, so with it the sidecar cannot start. False
renders the chart exactly as without the key.

`metrics.enabled`, false by default, adds the headless Service
`<release>-worker-controller-metrics`, through which a scraper finds
`GET /metrics` on port 9091 of every controller replica.
`telemetry.otlpEndpoint` names an OpenTelemetry collector, which the
controller sends its metrics, unless `telemetry.metrics` is false, and its
logs when `telemetry.logs` is true, never a run's output; allow the address
in `networkPolicy.controllerEgress`.

Minimal values:

```yaml
clusterID: prod-eu-1
watchNamespaces: [infraweave-workers]
managementCredentialsRef: {name: management, idKey: id, secretKey: secret}
pools:
  - name: build
    namespace: infraweave-workers
    spec:
      endpoint: https://infraweave.example.com
      account: <account ID>
      space: <space ID>
      mode: Managed
      workerPoolName: Build
      capacity: 2
      credentialsRef: {name: build-credentials}
      pod:
        storageSize: 12Gi
        resources:
          requests: {cpu: 500m, memory: 1Gi, ephemeral-storage: 12Gi}
          limits: {cpu: "2", memory: 4Gi, ephemeral-storage: 12Gi}
```

## Run Pods and node consolidation

A run cannot move to another Pod, so a run whose Pod is evicted fails with
the note "container evicted". The controller therefore creates every run's
Pods, the helper Pods of an initialization policy included, with two
annotations that ask the cluster not to remove their node to save
capacity:

| Annotation | Honoured by |
|---|---|
| `karpenter.sh/do-not-disrupt: "true"` | [Karpenter](https://karpenter.sh/docs/concepts/disruption/#pod-level-controls), [EKS Auto Mode](https://docs.aws.amazon.com/eks/latest/userguide/auto-cost-control.html) and [AKS node auto-provisioning](https://learn.microsoft.com/en-us/azure/aks/node-auto-provisioning-disruption#pod-controls) |
| `cluster-autoscaler.kubernetes.io/safe-to-evict: "false"` | The [cluster autoscaler](https://github.com/kubernetes/autoscaler/blob/master/cluster-autoscaler/FAQ.md), which AKS runs, and [GKE](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/extended-duration-pods), Standard and Autopilot |

They ask an autoscaler not to choose the node. They do not hold a node
that goes for another reason, and a run on it still fails:

- the node fails, or the provider repairs it;
- a spot or preemptible node is reclaimed;
- someone deletes the node, or drains it: `kubectl drain`, and a cluster or
  node pool upgrade that drains nodes, evict the Pod whatever its
  annotations say;
- Karpenter replaces a node that reached its maximum age or that no longer
  matches its NodePool, once the termination grace period ends. EKS Auto
  Mode limits a node to 21 days and gives that grace period 24 hours unless
  the NodePool sets another. AKS node auto-provisioning waits as long as the
  NodePool's `terminationGracePeriod` says;
- a Pod of a higher priority preempts it, or the kubelet evicts it because
  the node runs out of memory or disk.

A node stays, and is billed, until its last run ends, so a pool's nodes
scale down later than its load does. Runs last at most the run timeout,
which bounds the delay.

A pool changes these values, or adds annotations of its own, in
`spec.pod.annotations`:

```yaml
spec:
  pod:
    annotations:
      cluster-autoscaler.kubernetes.io/safe-to-evict: "true"
      example.com/team: platform
```

The pool's value wins over the controller's, for run Pods created after the
change. With a protection off, an autoscaler may remove the node in the middle
of a run: the run then fails, and a run stopped while applying can leave
resources changed but not recorded in its state. Keys under
`workers.infraweave.io/` are the controller's own and are refused.

On GKE Autopilot the second annotation makes a run's Pod an extended
duration Pod. GKE protects one from scale-down and automatic upgrades for
at least seven days, raises the minimum resources it requests, prefers a
node of its own for it, admits at most 50 different CPU requests of such
Pods in a cluster, and does not offer it to Spot Pods or to Pods that select a custom
compute class. Do not select either in a pool's `spec.pod.nodeSelector`
there.

A WorkerPool has no field for Pod annotations, so the two cannot be changed
for a pool.

## AWS roles assumed on the worker

An AWS integration with `generateCredentialsInWorker` has the worker,
not the server, assume its role. Each slot's launcher runs in the
controller's process, so it assumes the role when a run is prepared and
hands the run Pod the credentials as write-only variables, which the
run's log masks. How it assumes follows the integration's
`workerAssumeWith`:

- `WORKER_CREDENTIALS`, the default, calls `sts:AssumeRole` as the
  controller Pod's own AWS identity, from the AWS SDK's default chain,
  with the integration's external ID. Bind an IAM role to the release's
  service account, which is named after the release, in the release
  namespace: an EKS Pod Identity association, or for IRSA the
  `eks.amazonaws.com/role-arn` annotation, which
  `serviceAccount.annotations` sets on that service account. On GKE, set
  `cloud.aws.identity: gcp` and `cloud.aws.roleArn` to the launchers'
  own AWS role, bind the service account to an IAM service account with
  the `iam.gke.io/gcp-service-account` annotation, and have that role
  trust `accounts.google.com` with the IAM service account's unique ID:
  the controller assumes it with the account's ID token for
  `sts.amazonaws.com`, and each integration's role from that session,
  chained, so for an hour at most. On AKS, set `cloud.aws.identity:
  azure`, `cloud.aws.roleArn` and `cloud.aws.audience`, the client ID of
  an Entra application that accepts v2.0 tokens, give the service account
  a workload identity with the `azure.workload.identity/client-id`
  annotation (the chart labels the Pod for the webhook, and
  `controller.podLabels` adds any other label the controller Pod needs), and have
  the role trust an IAM OIDC provider of
  `https://login.microsoftonline.com/{tenant}/v2.0`, whose client ID is
  the identity's own, with the identity's object ID as `sub`, its client
  ID as `aud`, which STS matches to the token's `azp`, and the
  application's client ID as `oaud`. Grant
  that IAM role `sts:AssumeRole` and `sts:TagSession` on each
  integration's role, and name it in each integration role's trust policy
  in a statement that allows `sts:AssumeRole` with the `sts:ExternalId`
  condition the integration shows. When the binding is an EKS Pod Identity
  association, whose session tags are transitive, or the integration tags
  its sessions, the trust policy also needs a second statement that allows
  the same role `sts:TagSession` without that condition: `sts:ExternalId`
  is no condition key of `sts:TagSession`, so a single statement with both
  actions refuses the launcher. Without an identity, a run fails in
  preparation, naming the launcher's identity.
- `RUN_TOKEN` calls `sts:AssumeRoleWithWebIdentity` with the run's OIDC
  federation token and needs no binding: the integration role trusts the
  installation's OIDC provider instead.

Either way the controller reaches AWS STS over HTTPS, so with
`networkPolicy.enabled` add the STS endpoints to
`networkPolicy.controllerEgress`: the regional endpoint of each
integration's region, or for one that names none the AWS SDK's region,
`us-east-1` when the Pod has none. With `cloud.aws.identity: gcp` it
also reads the GKE metadata server, which the default
`networkPolicy.controllerEgress` reaches, and with `azure` it reaches
Entra ID's authority; either way it calls the region's STS endpoint once an hour
for its own session. A `WORKER_IDENTITY` Azure integration on a pool
that declares `AWS_IAM_ROLE` calls the region's STS endpoint for
`sts:GetWebIdentityToken` before each phase.

On AKS, a pool that serves `WORKER_IDENTITY` Azure integrations declares
the controller's own service account:

```yaml
controller:
  podLabels:
    azure.workload.identity/use: "true"
serviceAccount:
  annotations:
    azure.workload.identity/service-account-token-expiration: "28800"
pools:
  - name: build
    spec:
      identity:
        provider: KUBERNETES_SERVICE_ACCOUNT
        issuer: https://<region>.oic.prod-aks.azure.com/<tenant>/<id>/
        subject: system:serviceaccount:<namespace>:<release>-worker-controller
```

The issuer is what `az aks show --query oidcIssuerProfile.issuerUrl`
prints, trailing slash included. The label has the workload identity
webhook project the service account's token for
`api://AzureADTokenExchange`, which the controller reads before each phase
and hands the run. The run presents that token until its phase ends, and
the kubelet replaces it once a fifth of its lifetime is left, so the
expiration is at least five times the run timeout: 28800 seconds leave 96
minutes, where the webhook's default hour leaves 12. No managed identity
is needed; one declared as `AZURE_MANAGED_IDENTITY` fails on AKS with
Entra ID's `AADSTS700231`. The controller waits up to 30 seconds for a
trust Entra ID may not have replicated yet, so a run whose application
lacks the credential or the tenant's consent fails that much later, with
Entra ID's code and message. The same token serves Google Cloud
integrations. AWS integrations use the managed identity `cloud.aws` names
above, whatever the pool declares.

A stack's Google Cloud integration that generates its credentials in the
worker has the controller, before each phase, obtain a token of the
identity the pool declares, exchange it at Google's Security Token
Service through the customer's workload identity provider, and
impersonate the customer's service account through IAM Credentials,
handing the run `GOOGLE_OAUTH_ACCESS_TOKEN`, which its log masks. The
customer's provider trusts the pool's identity and the service account
grants it `roles/iam.workloadIdentityUser`; for a pool that declares
`KUBERNETES_SERVICE_ACCOUNT` the provider allows the audience
`api://AzureADTokenExchange`. The chart holds no Google Cloud
credential. `cloud.gcp.stsEndpoint` and `cloud.gcp.iamCredentialsEndpoint`,
https URLs, are Google's `https://sts.googleapis.com` and
`https://iamcredentials.googleapis.com` when empty, and `trust` adds the
roots a private endpoint needs. With `networkPolicy.enabled`, add both
endpoints to `networkPolicy.controllerEgress`.

The default `networkPolicy.controllerEgress` reaches the host identity
endpoints a launcher's cloud identity answers at: the EKS Pod Identity
agent, `169.254.170.23` on TCP port 80; the GKE metadata server,
`169.254.169.254` on TCP port 80; and, under GKE Dataplane V2, the
metadata server's `169.254.169.252` on TCP port 988. A values file that
sets `networkPolicy.controllerEgress` replaces the list, so it keeps
those rules for a pool on EKS or GKE.

With `networkPolicy.enabled`, each egress rule names either a `cidr`
(with optional `except`) or a `namespaceSelector` with an optional
`podSelector`. The default `networkPolicy.dnsEgress` selects the
cluster's DNS Pods (`k8s-app: kube-dns` in `kube-system`) and GKE's
NodeLocal DNSCache Pods (`k8s-app: node-local-dns` in `kube-system`),
which Dataplane V2 sends the kube-dns Service's lookups to where they
run, as well as allowing port 53 to any address. Cilium, the dataplane of AKS and of
GKE Dataplane V2, never matches a CIDR against a Pod it manages, so a
cluster whose DNS Pods carry other labels needs its own selector rule
in `dnsEgress`.

## Several installations

A release names its objects after itself, so several releases share a
namespace. Each watch namespace belongs to one release: Helm refuses a
second release that watches it. Helm installs CRDs once per cluster and
never deletes them; install further releases with `--skip-crds` if you
prefer.

## Health, upgrades and uninstall

A controller replica is ready while the API server answers its Lease and,
on the leader, once it has read every watch namespace and reached every
pool's installation. An upgrade rolls one replica at a time, a
replacement ready before a replica goes, and the new leader resumes each
busy slot. `helm uninstall` first runs a Job that deletes the release's
WorkerPools and waits, up to `uninstall.timeoutSeconds`, while the
controller ends their runs and deregisters their workers. It refuses
while a watch namespace holds a WorkerPool another owner created. The
installation refuses to delete a Managed pool that stacks still name, so
move those stacks to another pool first. A timeout fails the uninstall,
naming each pool that remains and why, and leaves the release to retry.
