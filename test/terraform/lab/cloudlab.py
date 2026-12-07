"""Managed cloud worker batches: owned per-cloud Terraform stages around one cloud platform.

The batch's platform cloud first applies `test/terraform/cloud/<cloud>`, the
infraweave server and its lab identity provider at a public HTTPS origin, and
onboards the batch's organization, account and pool keys through that origin
alone (onboard.py). Each selected cloud then applies its committed
`test/terraform/cloud/workers/<cloud>` `cluster/` then `deployment/` root,
whose pools register with that server. Every stage has an independent private
state, provider directory, variables file and log. The Docker services root,
`test/terraform/dockerservices`, supplies the acceptance runner's own
services on the runner. Required clouds are never skipped: missing roots,
inputs, credentials, quota or an inaccessible cluster fail preflight before
any billable apply.

`cloudlab.py run --batch <name>` provisions a batch, runs its scenarios
through TestE2EFeatures against the deployment manifest it writes, and cleans
up on every exit; `down --directory <run>` retries cleanup from the run's
journal; `preflight --batch <name>` checks the inputs without provisioning.
"""

import argparse
import base64
import concurrent.futures
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import secrets as tokens
import signal
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

import onboard as onboarding

HERE = Path(__file__).resolve().parent
BATCHES = HERE / "batches"
REPO = HERE.parents[2]
SERVICES_ROOT = REPO / "test/terraform/dockerservices"
OWNER_LABEL = "io.infraweave.lab.owner"
OWNER_PATTERN = re.compile(r"iw-lab-[a-z0-9-]{1,60}\Z")
TERRAFORM_TIMEOUT = 600
# The deployment manifest's schema; test/lab/deployment.Schema is the same.
MANIFEST_SCHEMA = 2
MANIFEST = "acceptance.json"
# What every batch definition selects for the acceptance run.
SELECTION = ("partition", "tags", "features")
CLOUDS = ("aws", "azure", "google")
ROOTS = REPO / "test/terraform/cloud/workers"
PLATFORM_ROOTS = REPO / "test/terraform/cloud"
STAGES = ("cluster", "deployment")
STAGE_OUTPUTS = {"cluster": "cluster", "deployment": "hosting", "platform": "platform"}
# Platform variables only the coordinator sets: the batch's ownership, the
# credentials it generates and the server image the run pins.
PLATFORM_RESERVED = ("ownership", "operator_keys", "idp", "idp_image", "image")
# Deployment variables only the coordinator sets: the batch's ownership and
# cloud, the cluster stage's output, the platform's origin, and what changes
# with each commit or publish, so a fixed inputs file never pins it.
DEPLOYMENT_RESERVED = ("ownership", "cloud", "cluster_stage", "server", "module_revision", "artifacts")
# Managed pool fields onboarding supplies: the account's ID, which the
# controller compares with its management key's, and its top space.
POOL_RESERVED = ("account", "space")
# The worker-artifacts.json fields the deployment stage's artifacts variable
# takes.
ARTIFACT_KEYS = ("revision", "controller_image", "bootstrap_image", "runner_images", "chart")
# The trust onboarding verifies the platform's origin with; None is the
# system roots, which every cloud's public certificate chains to.
TLS_CONTEXT = None
LAB_USER = "lab-user@example.com"
IDENTIFIERS = {
    "aws": {"account_id": r"[0-9]{12}", "region": r"[a-z]{2}(-[a-z]+)+-[0-9]"},
    "azure": {"tenant_id": r"[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}",
              "subscription_id": r"[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}",
              "location": r"[a-z0-9]{2,40}", "resource_group_name": r"[A-Za-z0-9._()-]{1,90}"},
    "google": {"project_id": r"[a-z][a-z0-9-]{4,28}[a-z0-9]", "project_number": r"[0-9]{6,20}",
               "location": r"[a-z]+-[a-z]+[0-9]"},
}
# Account-naming values never reach published evidence.
REDACTED = ("account_id", "tenant_id", "subscription_id", "project_id", "project_number")
# Google label keys admit no dots, so its roots encode the owner key with
# underscores; every other provider keeps the lab's Docker label key.
OWNER_KEYS = (OWNER_LABEL, "io_infraweave_lab_owner")
# Inclusive ranges a committed batch definition may request. They cap what a
# reviewer approves before billable provisioning.
BOUND_LIMITS = {"parallelism": (1, 3), "ttl_minutes": (30, 720), "vcpus": (2, 64), "pool_capacity": (1, 4),
                "provision_seconds": (60, 5400), "readiness_seconds": (5, 1800), "cleanup_seconds": (60, 5400)}
INPUT_LIMIT = 65536
COMMAND_TIMEOUT = 60
READBACK_INTERVAL = 15
PRIVATE_KEY = re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")
DIGEST = re.compile(r"[^@\s]+@sha256:[0-9a-f]{64}")
LABEL = re.compile(r"[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?")
ULID = re.compile(r"[0-9A-HJKMNP-TV-Z]{26}")
LIFECYCLES = ("cluster", "deployment", "setup", "external")
POOL_MODES = ("Managed", "Existing", "Public")
PRIVATE_FILES = ("deployment.tfplan", "terraform.tfstate.backup", "variables.tfvars.json", "secrets.json")
# Clouds whose Kubernetes setup the coordinator performs: it needs the
# cloud's token command for the cluster's kubeconfig.
SETUP_CLOUDS = ("aws", "azure", "google")
# The AKS Entra ID server application: the audience of every token an AKS
# API server with Entra ID authentication accepts.
# ref: https://learn.microsoft.com/en-us/azure/aks/kubelogin-authentication
AKS_SERVER_ID = "6dae42f8-4368-4678-94ff-3960e28e3630"
# Google networks, subnetworks, routers and node pools take no labels, so
# the owner search cannot find them; readback describes each owned one by
# its recorded resource ID instead. Each maps to its gcloud describe command.
GOOGLE_UNLABELLED = {"compute:network": ("compute", "networks"), "compute:subnetwork": ("compute", "networks", "subnets"),
                     "compute:router": ("compute", "routers"), "container:node-pool": ("container", "node-pools")}
SETUP_FILE_LIMIT = 16384
# Cleanup's per-cloud threads share one journal file.
CLEANUP_JOURNAL = threading.Lock()


class Unavailable(RuntimeError):
    """A cloud command could not answer; its outcome is unknown, never absent."""


def write_json(path, value):
    with open(path, "w", opener=lambda name, flags: os.open(name, flags, 0o600)) as output:
        json.dump(value, output, indent=2)
        output.write("\n")


def read_json(path):
    return json.loads(path.read_text())


def output(*args, **kwargs):
    kwargs.setdefault("timeout", 60)
    return subprocess.check_output(args, text=True, **kwargs).strip()


def pinned_image(constant):
    """The digest-pinned image test/deps/images.go names constant."""
    source = (REPO / "test/deps/images.go").read_text()
    match = re.search(r"\b" + constant + r'\s*=\s*"([^\"]+@sha256:[0-9a-f]{64})"', source)
    if not match:
        raise ValueError("missing immutable service image: " + constant)
    return match[1]


def pins():
    """The services root's images, as its variables name them."""
    return {key: pinned_image(constant) for key, constant in (("postgres_image", "ImagePostgres"), ("objectstore_image", "ImageObjectStore"),
                                                        ("gitea_image", "ImageGitea"), ("k3s_image", "ImageK3s"))}


def read_batch(name):
    """The committed definition batches/<name>.json: the acceptance selection,
    the clouds, the bounds and optionally the platform cloud."""
    if not re.fullmatch(r"[a-z0-9-]+", name):
        raise ValueError("invalid batch name")
    result = read_json(BATCHES / (name + ".json"))
    selection = set(SELECTION)
    if set(result) not in (selection | {"clouds", "bounds"}, selection | {"clouds", "bounds", "platform"}) or \
            not all(isinstance(result[key], str) for key in selection):
        raise ValueError(name + " is not a managed cloud batch definition")
    return result


def definition(name):
    """Return the validated cloud batch definition and its content digest."""
    result = read_batch(name)
    clouds, bounds = result.get("clouds"), result.get("bounds")
    if (not isinstance(clouds, list) or not clouds or len(set(clouds)) != len(clouds) or
            any(cloud not in CLOUDS for cloud in clouds)):
        raise ValueError("a cloud batch must select distinct known clouds")
    if not isinstance(bounds, dict) or set(bounds) != set(BOUND_LIMITS):
        raise ValueError("a cloud batch must declare every resource, cost and time bound")
    for key, (low, high) in BOUND_LIMITS.items():
        value = bounds[key]
        if type(value) is not int or not low <= value <= high:
            raise ValueError("cloud batch bound " + key + " is outside " + str(low) + ".." + str(high))
    if bounds["parallelism"] > len(clouds):
        raise ValueError("cloud batch parallelism exceeds its clouds")
    # Each committed batch selects every cloud and names the one whose server
    # every cloud's pools register with; a batch of one cloud hosts its own.
    platform = result.get("platform", clouds[0] if len(clouds) == 1 else None)
    if platform not in clouds:
        raise ValueError("a cloud batch's platform must be one of its clouds")
    digest = hashlib.sha256((BATCHES / (name + ".json")).read_bytes()).hexdigest()
    return dict(result, platform=platform, digest=digest)


def parse_inputs(values):
    """Map repeated CLOUD=/absolute/path arguments to their private input files."""
    result = {}
    for value in values or ():
        cloud, separator, path = value.partition("=")
        if not separator or cloud not in CLOUDS or cloud in result or not os.path.isabs(path):
            raise ValueError("--inputs takes one CLOUD=/absolute/path per known cloud")
        result[cloud] = Path(path)
    return result


def exact(value, keys, where):
    if not isinstance(value, dict) or set(value) != set(keys):
        raise ValueError(where + " must have exactly " + ", ".join(sorted(keys)))
    return value


def text(value, where, pattern=None):
    if not isinstance(value, str) or not value or (pattern and not re.fullmatch(pattern, value)):
        raise ValueError(where + " is missing or malformed")
    return value


def read_inputs(cloud, path, bounds, platform=False):
    """Read one cloud's operator inputs, which name accounts but hold no secret.

    The platform cloud's inputs add a platform section: its root's
    variables, less those the coordinator sets. Another cloud's inputs may
    carry one too, so one file per cloud serves both the batches where that
    cloud hosts the platform and those where it does not; it is dropped
    unread there.
    """
    if path is None:
        raise ValueError("no private inputs file was supplied")
    try:
        status = path.stat()
    except OSError:
        raise ValueError("the private inputs file is unreadable") from None
    if not path.is_file() or status.st_mode & 0o077 or status.st_size > INPUT_LIMIT:
        raise ValueError("the inputs file must be a private (0600) regular file of at most 64 KiB")
    raw = path.read_text()
    if PRIVATE_KEY.search(raw):
        raise ValueError("the inputs file carries private key material; reference Secrets instead")
    try:
        inputs = json.loads(raw)
    except json.JSONDecodeError:
        raise ValueError("the inputs file is not JSON") from None
    required = {"cloud", "cluster", "deployment"} | ({"platform"} if platform else set())
    optional = {"setup"} | (set() if platform else {"platform"})
    if not isinstance(inputs, dict) or set(inputs) - optional != required:
        raise ValueError("inputs must have exactly " + ", ".join(sorted(required)) + " and optionally " +
                         " and ".join(sorted(optional)))
    if not platform:
        inputs.pop("platform", None)
    provider = exact(inputs["cloud"], ("provider", "identifiers"), "inputs.cloud")
    if provider["provider"] != cloud:
        raise ValueError("inputs.cloud.provider names another cloud")
    identifiers = exact(provider["identifiers"], IDENTIFIERS[cloud], "inputs.cloud.identifiers")
    for key, pattern in IDENTIFIERS[cloud].items():
        text(identifiers[key], "inputs.cloud.identifiers." + key, pattern)
    for stage in STAGES:
        if not isinstance(inputs[stage], dict):
            raise ValueError("inputs." + stage + " must be an object of stage variables")
        reserved = set(DEPLOYMENT_RESERVED if stage == "deployment" else ("ownership", "cloud", "cluster_stage"))
        reserved &= set(inputs[stage])
        if reserved:
            raise ValueError("inputs." + stage + " may not set coordinator variables " + ", ".join(sorted(reserved)))
    if platform:
        if not isinstance(inputs["platform"], dict):
            raise ValueError("inputs.platform must be an object of platform variables")
        reserved = set(PLATFORM_RESERVED) & set(inputs["platform"])
        if reserved:
            raise ValueError("inputs.platform may not set coordinator variables " + ", ".join(sorted(reserved)))
    deployment = inputs["deployment"]
    cluster = deployment.get("cluster")
    if not isinstance(cluster, dict) or cluster.get("mode") not in ("create", "existing"):
        raise ValueError("inputs.deployment.cluster.mode must be create or existing")
    text(cluster.get("name"), "inputs.deployment.cluster.name", r"[A-Za-z0-9][A-Za-z0-9_-]{0,62}")
    if (cluster["mode"] == "existing") != isinstance(cluster.get("existing_id"), str):
        raise ValueError("inputs.deployment.cluster.existing_id is required for, and only for, existing mode")
    pools = deployment.get("pools")
    if not isinstance(pools, list) or not pools or any(not isinstance(p, dict) or type(p.get("capacity")) is not int or
                                                         p["capacity"] < 0 for p in pools):
        raise ValueError("inputs.deployment.pools must list pools with explicit capacity")
    for pool in pools:
        reserved = set(POOL_RESERVED) & set(pool) if pool.get("mode") == "Managed" else set()
        if reserved:
            raise ValueError("inputs.deployment.pools: a Managed pool may not set " + ", ".join(sorted(reserved)) +
                             "; the coordinator sets them from onboarding")
    if sum(pool["capacity"] for pool in pools) > bounds["pool_capacity"]:
        raise ValueError("requested pool capacity exceeds the batch bound of " + str(bounds["pool_capacity"]))
    if "setup" in inputs:
        read_setup(cloud, inputs)
    return inputs


def read_release(artifacts, server_image):
    """Read what each run pins afresh: the checkout's commit, the published
    worker-artifacts.json at path artifacts, and the server image reference.

    The deployment stages take the first two as module_revision and
    artifacts, the platform stage the image.
    """
    if artifacts is None:
        raise ValueError("no --artifacts worker-artifacts.json was supplied")
    try:
        published = json.loads(Path(artifacts).read_text())
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        raise ValueError("--artifacts is not a readable worker-artifacts.json") from None
    if not isinstance(published, dict) or published.get("schema") != 1 or published.get("kind") != "worker-artifacts":
        raise ValueError("--artifacts is not a worker-artifacts.json of schema 1")
    text(published.get("revision"), "worker-artifacts.json revision", r"[0-9a-f]{40}")
    runners = published.get("runner_images")
    if not isinstance(runners, dict) or not runners:
        raise ValueError("worker-artifacts.json runner_images are missing")
    images = [published.get("controller_image"), published.get("bootstrap_image"), *runners.values()]
    if any(not isinstance(image, str) or not DIGEST.fullmatch(image) for image in images):
        raise ValueError("worker-artifacts.json images must be immutable @sha256 references")
    chart = exact(published.get("chart"), ("source", "version", "digest", "sha256"), "worker-artifacts.json chart")
    text(chart["source"], "worker-artifacts.json chart source", r"oci://[^\s]+")
    text(chart["version"], "worker-artifacts.json chart version")
    text(chart["digest"], "worker-artifacts.json chart digest", r"sha256:[0-9a-f]{64}")
    text(chart["sha256"], "worker-artifacts.json chart sha256", r"(sha256:)?[0-9a-f]{64}")
    if server_image is None:
        raise ValueError("no --server-image was supplied")
    text(server_image, "--server-image, an @sha256 server image reference,", DIGEST.pattern)
    try:
        revision = output("git", "-C", str(REPO), "rev-parse", "HEAD")
    except (OSError, subprocess.SubprocessError):
        raise ValueError("the checkout's HEAD commit could not be read") from None
    text(revision, "the checkout's HEAD commit", r"[0-9a-f]{40}")
    return {"module_revision": revision, "artifacts": {key: published[key] for key in ARTIFACT_KEYS},
            "image": server_image}


def read_setup(cloud, inputs):
    """Check the setup section: which private files hold the Secrets it creates."""
    if cloud not in SETUP_CLOUDS:
        raise ValueError("inputs.setup: Kubernetes setup for " + cloud + " ships with its cloud delivery")
    setup = inputs["setup"]
    # The worker-pool-controller key is minted by onboarding, never supplied.
    if not isinstance(setup, dict) or set(setup) - {"pool_credentials"}:
        raise ValueError("inputs.setup takes only pool_credentials")
    deployment = inputs["deployment"]
    namespace = deployment.get("namespace")
    if not isinstance(namespace, dict) or type(namespace.get("setup_owned")) is not bool:
        raise ValueError("inputs.setup needs inputs.deployment.namespace with setup_owned")
    text(namespace.get("name"), "inputs.deployment.namespace.name", LABEL.pattern)
    files = dict(setup.get("pool_credentials") or {})
    for pool in deployment["pools"]:
        text(pool.get("credentials_ref"), "inputs.deployment.pools credentials_ref", LABEL.pattern)
        name = pool.get("resource_name")
        if (pool.get("mode") != "Managed") != (name in files):
            raise ValueError("inputs.setup.pool_credentials names exactly the Existing and Public pools")
    for path in files.values():
        if not isinstance(path, str) or not os.path.isabs(path):
            raise ValueError("inputs.setup names private files by absolute path")


def cloud_command(*args, timeout=COMMAND_TIMEOUT):
    """Run a provider CLI; a missing CLI or timeout is an unknown outcome."""
    try:
        return subprocess.run(args, capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL)
    except (FileNotFoundError, PermissionError):
        raise Unavailable(args[0] + " CLI is not installed") from None
    except subprocess.TimeoutExpired:
        raise Unavailable(args[0] + " did not answer within " + str(timeout) + " seconds") from None


def cloud_json(*args):
    completed = cloud_command(*args)
    if completed.returncode:
        raise Unavailable(args[0] + " " + args[1] + " refused the request")
    try:
        return json.loads(completed.stdout)
    except json.JSONDecodeError:
        raise Unavailable(args[0] + " " + args[1] + " answered malformed JSON") from None


def verify_identity(cloud, ids):
    """Fail closed unless the caller's credentials resolve to the explicit IDs."""
    try:
        if cloud == "aws":
            matched = cloud_json("aws", "sts", "get-caller-identity", "--output", "json").get("Account") == ids["account_id"]
        elif cloud == "azure":
            account = cloud_json("az", "account", "show", "--subscription", ids["subscription_id"], "--output", "json")
            matched = account.get("tenantId") == ids["tenant_id"] and account.get("id") == ids["subscription_id"]
        else:
            project = cloud_json("gcloud", "projects", "describe", ids["project_id"], "--format=json")
            matched = project.get("projectNumber") == ids["project_number"] and project.get("lifecycleState") == "ACTIVE"
    except Unavailable as error:
        raise ValueError("credentials are missing or cannot be verified: " + str(error)) from None
    except AttributeError:
        raise ValueError("credentials could not be verified: the identity answer was incomplete") from None
    if not matched:
        raise ValueError("credentials resolve to a different account than the explicit inputs")


def verify_quota(cloud, ids, vcpus, create):
    """Require headroom for the batch's vCPU bound and, on AWS, one more cluster."""
    clusters = 1
    try:
        if cloud == "aws":
            region = ("--region", ids["region"], "--output", "json")
            # Running On-Demand Standard instance vCPUs and EKS clusters per Region.
            # ref: https://docs.aws.amazon.com/eks/latest/userguide/service-quotas.html
            headroom = cloud_json("aws", "service-quotas", "get-service-quota", "--service-code", "ec2",
                                  "--quota-code", "L-1216C47A", *region)["Quota"]["Value"]
            if create:
                limit = cloud_json("aws", "service-quotas", "get-service-quota", "--service-code", "eks",
                                   "--quota-code", "L-1194D53C", *region)["Quota"]["Value"]
                clusters = limit - len(cloud_json("aws", "eks", "list-clusters", *region)["clusters"])
        elif cloud == "azure":
            usage = cloud_json("az", "vm", "list-usage", "--location", ids["location"],
                               "--subscription", ids["subscription_id"], "--output", "json")
            cores = [entry for entry in usage if entry.get("name", {}).get("value") == "cores"]
            headroom = int(cores[0]["limit"]) - int(cores[0]["currentValue"]) if len(cores) == 1 else None
        else:
            region = cloud_json("gcloud", "compute", "regions", "describe", ids["location"],
                                "--project", ids["project_id"], "--format=json")
            cpus = [entry for entry in region.get("quotas", []) if entry.get("metric") == "CPUS"]
            headroom = cpus[0]["limit"] - cpus[0]["usage"] if len(cpus) == 1 else None
    except Unavailable as error:
        raise ValueError("quota could not be read: " + str(error)) from None
    except (KeyError, TypeError, ValueError, AttributeError):
        raise ValueError("quota could not be read: the answer was incomplete") from None
    if headroom is None:
        raise ValueError("quota could not be read: no regional vCPU quota was reported")
    if clusters < 1:
        raise ValueError("the EKS cluster quota has no headroom")
    if headroom < vcpus:
        raise ValueError("vCPU quota headroom is below the batch bound of " + str(vcpus))


def cluster_state(cloud, ids, name, existing_id=None):
    """Return ready, present or absent for one exact cluster, or raise Unavailable."""
    if cloud == "aws":
        completed = cloud_command("aws", "eks", "describe-cluster", "--name", name, "--region", ids["region"], "--output", "json")
        missing = ("ResourceNotFoundException",)
    elif cloud == "azure":
        # az aks show takes no --ids; it reads one cluster by subscription,
        # group and name, each read out of the resource ID.
        parts = re.fullmatch(r"/subscriptions/([^/]+)/resourceGroups/([^/]+)/providers/"
                             r"Microsoft\.ContainerService/managedClusters/([^/]+)",
                             existing_id or cluster_id(cloud, ids, name), re.IGNORECASE)
        if parts is None:
            raise Unavailable("azure cluster ID is not an AKS resource ID")
        completed = cloud_command("az", "aks", "show", "--subscription", parts[1], "--resource-group", parts[2],
                                  "--name", parts[3], "--output", "json")
        missing = ("ResourceNotFound", "ResourceGroupNotFound")
    else:
        completed = cloud_command("gcloud", "container", "clusters", "describe", name, "--location", ids["location"],
                                  "--project", ids["project_id"], "--format=json")
        missing = ("NOT_FOUND", "Not found")
    if completed.returncode:
        if any(marker in completed.stderr for marker in missing):
            return "absent"
        raise Unavailable(cloud + " cluster readback was refused")
    try:
        body = json.loads(completed.stdout)
        ready = {"aws": body.get("cluster", {}).get("status") == "ACTIVE",
                 "azure": body.get("provisioningState") == "Succeeded" and body.get("powerState", {}).get("code") == "Running",
                 "google": body.get("status") == "RUNNING"}[cloud]
    except (json.JSONDecodeError, AttributeError):
        raise Unavailable(cloud + " cluster readback answered malformed JSON") from None
    return "ready" if ready else "present"


def cluster_id(cloud, ids, name):
    if cloud == "aws":
        return "arn:aws:eks:" + ids["region"] + ":" + ids["account_id"] + ":cluster/" + name
    if cloud == "azure":
        return ("/subscriptions/" + ids["subscription_id"] + "/resourceGroups/" + ids["resource_group_name"] +
                "/providers/Microsoft.ContainerService/managedClusters/" + name)
    return "projects/" + ids["project_id"] + "/locations/" + ids["location"] + "/clusters/" + name


def owner_search(cloud, ids, owner):
    """List cloud resources still carrying the owner's tag or label."""
    if cloud == "aws":
        found = cloud_json("aws", "resourcegroupstaggingapi", "get-resources", "--region", ids["region"],
                           "--tag-filters", "Key=" + OWNER_LABEL + ",Values=" + owner, "--output", "json")
        return [arn for arn in (entry["ResourceARN"] for entry in found.get("ResourceTagMappingList", []))
                if aws_present(ids["region"], arn)]
    if cloud == "azure":
        tag = ("--subscription", ids["subscription_id"], "--tag", OWNER_LABEL + "=" + owner, "--output", "json")
        return [entry["id"] for entry in cloud_json("az", "resource", "list", *tag) + cloud_json("az", "group", "list", *tag)]
    found = cloud_json("gcloud", "asset", "search-all-resources", "--scope=projects/" + ids["project_id"],
                       "--query=labels." + OWNER_KEYS[1] + "=" + owner, "--format=json")
    return [entry["name"] for entry in found]


# AWS's tag search goes on listing a resource for hours or days after it is
# deleted, or while its deletion is pending: an INACTIVE ECS cluster,
# service or task definition stays listed indefinitely, a KMS key until its deletion date,
# and a deleted NAT gateway, VPC endpoint or security group rule until the
# search catches up. Each such kind is read back from its own service, by
# (service, resource type): the describe command, the error markers that
# mean the resource is gone, and the test that its answer describes a
# deleted or deleting resource.
AWS_READBACK = {
    ("ecs", "cluster"): (lambda arn, _name: ["ecs", "describe-clusters", "--clusters", arn], (),
                         lambda body: all(c.get("status") == "INACTIVE" for c in body.get("clusters", []))),
    ("ecs", "service"): (lambda arn, name: ["ecs", "describe-services", "--cluster", name.split("/")[0],
                                            "--services", arn],
                         ("ClusterNotFoundException",),
                         lambda body: all(s.get("status") == "INACTIVE" for s in body.get("services", []))
                         and all(f.get("reason") == "MISSING" for f in body.get("failures", []))),
    ("ecs", "task-definition"): (lambda arn, _name: ["ecs", "describe-task-definition", "--task-definition", arn],
                                 ("Unable to describe task definition",),
                                 lambda body: body["taskDefinition"]["status"] in ("INACTIVE", "DELETE_IN_PROGRESS")),
    ("kms", "key"): (lambda arn, _name: ["kms", "describe-key", "--key-id", arn], ("NotFoundException",),
                     lambda body: body["KeyMetadata"]["KeyState"] in ("PendingDeletion", "PendingReplicaDeletion")),
    ("ec2", "natgateway"): (lambda _arn, name: ["ec2", "describe-nat-gateways", "--nat-gateway-ids", name],
                            ("NatGatewayNotFound",),
                            lambda body: all(n.get("State") == "deleted" for n in body.get("NatGateways", []))),
    ("ec2", "vpc-endpoint"): (lambda _arn, name: ["ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", name],
                              ("InvalidVpcEndpointId.NotFound",),
                              lambda body: all(str(e.get("State", "")).lower() == "deleted"
                                               for e in body.get("VpcEndpoints", []))),
    ("ec2", "security-group-rule"): (lambda _arn, name: ["ec2", "describe-security-group-rules",
                                                         "--security-group-rule-ids", name],
                                     ("InvalidSecurityGroupRuleId.NotFound",),
                                     lambda body: not body.get("SecurityGroupRules")),
}


def aws_present(region, arn):
    """Whether a resource the tag search lists still exists: a kind
    AWS_READBACK names is read back from its service, and any other kind is
    present, since an unknown never counts as absent."""
    parts = arn.split(":", 5)
    if len(parts) != 6:
        return True
    service, resource = parts[2], parts[5]
    kind, _, name = resource.partition("/")
    readback = AWS_READBACK.get((service, kind))
    if readback is None or not name:
        return True
    command, missing, gone = readback
    completed = cloud_command("aws", *command(arn, name), "--region", region, "--output", "json")
    if completed.returncode:
        if any(marker in completed.stderr for marker in missing):
            return False
        raise Unavailable("aws " + service + " " + kind + " readback was refused")
    try:
        return not gone(json.loads(completed.stdout))
    except (json.JSONDecodeError, AttributeError, KeyError, TypeError):
        raise Unavailable("aws " + service + " " + kind + " readback answered malformed JSON") from None


def google_present(ids, item):
    """Describe one owned Google resource the owner search cannot see by its
    recorded ID: projects/P/global/networks/N, projects/P/regions/R/<kind>/N
    or projects/P/locations/L/clusters/C/nodePools/N."""
    parts = item["id"].split("/")
    shape = {"compute:network": ["global", "networks"], "compute:subnetwork": ["regions", None, "subnetworks"],
             "compute:router": ["regions", None, "routers"],
             "container:node-pool": ["locations", None, "clusters", None, "nodePools"]}[item["kind"]]
    if (len(parts) != len(shape) + 3 or parts[:2] != ["projects", ids["project_id"]] or not all(parts) or
            any(fixed and fixed != part for fixed, part in zip(shape, parts[2:]))):
        raise Unavailable("a Google inventory ID is malformed or names another project")
    command = ["gcloud", *GOOGLE_UNLABELLED[item["kind"]], "describe", parts[-1], "--project", ids["project_id"]]
    if item["kind"] == "container:node-pool":
        command += ["--cluster", parts[5], "--location", parts[3]]
    elif parts[2] == "regions":
        command += ["--region", parts[3]]
    completed = cloud_command(*command, "--format=json")
    if not completed.returncode:
        return True
    if any(marker in completed.stderr for marker in ("was not found", "NOT_FOUND", "Not found")):
        return False
    raise Unavailable("gcloud " + item["kind"] + " readback was refused")


def preflight(name, inputs, artifacts=None, server_image=None):
    """Check every required cloud and the run's pins before any mutation and report all problems.

    Answers the review, each passing cloud's inputs, the batch definition and
    the release read_release reads, None when it fails.
    """
    batch = definition(name)
    bounds = batch["bounds"]
    review = {"schema": 1, "batch": name, "definitionSHA256": batch["digest"], "bounds": bounds,
              "release": {"problems": []}, "clouds": {}, "passed": False}
    configs = {}
    release = None
    try:
        release = read_release(artifacts, server_image)
        review["release"].update(moduleRevision=release["module_revision"],
                                 artifactsRevision=release["artifacts"]["revision"], serverImage=release["image"])
    except ValueError as error:
        review["release"]["problems"].append(str(error))
    for cloud in batch["clouds"]:
        finding = {"root": False, "inputs": False, "credentials": False, "quota": False, "cluster": False, "problems": []}
        review["clouds"][cloud] = finding
        root = ROOTS / cloud
        missing = [stage for stage in STAGES
                   if not (root / stage / "versions.tf").is_file() or not (root / stage / ".terraform.lock.hcl").is_file()]
        if missing:
            finding["problems"].append("committed root stages with provider locks are missing: " + ", ".join(missing))
        else:
            finding["root"] = True
        if cloud == batch["platform"]:
            platform = PLATFORM_ROOTS / cloud
            if not (platform / "versions.tf").is_file() or not (platform / ".terraform.lock.hcl").is_file():
                finding["problems"].append("the committed platform root with its provider lock is missing")
                finding["root"] = False
        try:
            config = read_inputs(cloud, inputs.get(cloud), bounds, platform=cloud == batch["platform"])
            finding["inputs"] = True
            ids = config["cloud"]["identifiers"]
            cluster = config["deployment"]["cluster"]
            verify_identity(cloud, ids)
            finding["credentials"] = True
            verify_quota(cloud, ids, bounds["vcpus"], cluster["mode"] == "create")
            finding["quota"] = True
            if cluster["mode"] == "existing":
                try:
                    state = cluster_state(cloud, ids, cluster["name"], cluster["existing_id"])
                except Unavailable as error:
                    raise ValueError("the existing cluster is inaccessible: " + str(error)) from None
                if state != "ready":
                    raise ValueError("the existing cluster is not accessible and ready")
            finding["cluster"] = True
            configs[cloud] = config
        except ValueError as error:
            finding["problems"].append(str(error))
    for cloud in sorted(set(inputs) - set(batch["clouds"])):
        review["clouds"][cloud] = {"problems": ["inputs name a cloud this batch does not select"]}
    review["passed"] = all(not finding["problems"] for finding in [review["release"], *review["clouds"].values()])
    return review, configs, batch, release


STARTED = time.monotonic()
PROGRESS = threading.Lock()
HEARTBEAT_SECONDS = 300
# Replaced by the batch's redaction once its journal exists, so a progress
# line never carries an account identifier.
SCRUB = [lambda value: value]
PRIVATE_KEY_BLOCK = re.compile(r"-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----", re.DOTALL)


def scrub(value):
    return SCRUB[0](PRIVATE_KEY_BLOCK.sub("[redacted private key]", value))


def progress(where, message):
    """Print one timestamped lifecycle line on standard error.

    Lines name steps, stages, durations and counts; a value, a request body
    or an account identifier never reaches them.
    """
    elapsed = int(time.monotonic() - STARTED)
    with PROGRESS:
        print("[+%02d:%02d:%02d] %-8s %s" % (elapsed // 3600, elapsed // 60 % 60, elapsed % 60, where, scrub(message)),
              file=sys.stderr, flush=True)


def group(title, lines):
    """Print lines in a collapsible GitHub Actions group."""
    with PROGRESS:
        print("::group::" + scrub(title), file=sys.stderr)
        for line in lines:
            print(scrub(line.rstrip("\n")), file=sys.stderr)
        print("::endgroup::", file=sys.stderr, flush=True)


def duration(seconds):
    seconds = int(seconds)
    return "%dm%02ds" % (seconds // 60, seconds % 60) if seconds >= 60 else "%ds" % seconds


def terraform_failure(log_path, start):
    """The failing run's Terraform error summary and its log from offset start."""
    try:
        with open(log_path) as log:
            log.seek(start)
            lines = log.read().splitlines()
    except OSError:
        return "", []
    errors = [i for i, line in enumerate(lines) if line.startswith("Error: ")]
    if not errors:
        return "", lines[-40:]
    first = errors[0]
    detail = [line.strip() for line in lines[first + 1:first + 30] if line.strip() and not line.startswith(("  with ", "  on "))
              and not re.match(r"\s*\d+:", line)]
    summary = lines[first][len("Error: "):] + (" (" + detail[-1] + ")" if detail else "")
    return summary, lines[max(0, first - 10):first + 40]


def preflight_error(review):
    findings = [("release", review["release"]), *review["clouds"].items()]
    problems = [where + ": " + problem for where, finding in findings for problem in finding["problems"]]
    return RuntimeError("Managed cloud preflight failed; no cloud was provisioned. " + "; ".join(problems))


def redact(value, journal):
    """Replace account-naming identifiers before evidence can be published."""
    rendered = json.dumps(value, indent=2) if not isinstance(value, str) else value
    for cloud in journal.get("clouds", {}).values():
        for key in REDACTED:
            identifier = cloud.get("identifiers", {}).get(key)
            if identifier:
                rendered = rendered.replace(identifier, "[" + key + "]")
    return rendered


def publish(directory, name, value, journal):
    evidence = directory / "evidence"
    evidence.mkdir(mode=0o700, exist_ok=True)
    with open(evidence / name, "w", opener=lambda path, flags: os.open(path, flags, 0o600)) as output:
        output.write(redact(value, journal))
        if not isinstance(value, str):
            output.write("\n")


def terminate_process_group(process, grace=30, kill_grace=10):
    # A provider can outlive Terraform itself. Wait for the entire private
    # session to stop before a caller starts destroy against the same state.
    for action, budget in ((signal.SIGTERM, grace), (signal.SIGKILL, kill_grace)):
        try:
            os.killpg(process.pid, action)
        except ProcessLookupError:
            process.wait(timeout=kill_grace)
            return
        deadline = time.monotonic() + budget
        while time.monotonic() < deadline:
            process.poll()
            try:
                os.killpg(process.pid, 0)
            except ProcessLookupError:
                process.wait(timeout=kill_grace)
                return
            except PermissionError:
                # Darwin can refuse a group probe while its leader exits.
                # Keep polling; refusal is not evidence that the group is gone.
                pass
            time.sleep(0.05)
    raise RuntimeError("The owned command process group did not terminate")


class Processes:
    """Owned Terraform process groups, stopped together on interruption."""

    def __init__(self):
        self.lock = threading.Lock()
        self.active = set()
        self.cancelled = False

    def start(self, command, **kwargs):
        with self.lock:
            if self.cancelled:
                raise RuntimeError("the batch was interrupted before this Terraform command started")
            process = subprocess.Popen(command, start_new_session=True, **kwargs)
            self.active.add(process)
            return process

    def finish(self, process):
        with self.lock:
            self.active.discard(process)

    def cancel(self):
        with self.lock:
            self.cancelled = True
            processes = list(self.active)
        for process in processes:
            if process.poll() is None:
                terminate_process_group(process)


class Journal:
    """The private deployment journal; worker threads update it under one lock."""

    def __init__(self, directory, value):
        self.path = directory / "deployment.json"
        self.value = value
        self.lock = threading.Lock()
        write_json(self.path, value)

    def record(self, cloud, **fields):
        with self.lock:
            self.value["clouds"][cloud].update(fields)
            write_json(self.path, self.value)

    def stage(self, cloud, stage, status, **fields):
        with self.lock:
            entry = self.value["clouds"][cloud]
            entry["stages"][stage] = status
            entry.update(fields)
            write_json(self.path, self.value)


def terraform(stage_directory, root, executable, *args, timeout, processes=None, capture=False):
    """Run Terraform for one stage with its own provider directory and log."""
    env = dict(os.environ, TF_IN_AUTOMATION="1", TF_INPUT="0", TF_DATA_DIR=str(stage_directory / "terraform-data"))
    # Verbose provider logs can print credentials and request bodies.
    for key in ("TF_LOG", "TF_LOG_CORE", "TF_LOG_PROVIDER", "TF_LOG_PATH"):
        env.pop(key, None)
    command = [executable, "-chdir=" + str(root), *args]
    processes = processes or Processes()
    where, label = stage_directory.parent.name, stage_directory.name + " " + args[0]
    log_path = stage_directory / "terraform.log"
    started = time.monotonic()
    with open(log_path, "a", opener=lambda path, flags: os.open(path, flags, 0o600)) as log:
        start = log.tell()
        process = processes.start(command, env=env, text=True, stdout=subprocess.PIPE if capture else log, stderr=log)
        try:
            with process:
                try:
                    stdout = heartbeat(process, timeout, started, where, label, log_path)
                except BaseException:
                    terminate_process_group(process)
                    raise
        finally:
            processes.finish(process)
    if process.returncode:
        summary, excerpt = terraform_failure(log_path, start)
        progress(where, label + " failed after " + duration(time.monotonic() - started) +
                 (": " + summary if summary else ""))
        if excerpt:
            group(where + " " + label + ": Terraform log excerpt", excerpt)
        raise RuntimeError("Terraform " + args[0] + " failed in " + where + " " + stage_directory.name +
                           (": " + summary if summary else "") + "; its log is in the evidence")
    return stdout if capture else None


def heartbeat(process, timeout, started, where, label, log_path):
    """Wait for Terraform, printing how long it has run and what it is doing
    every HEARTBEAT_SECONDS; the deadline is timeout seconds from started."""
    deadline = started + timeout
    while True:
        try:
            stdout, _stderr = process.communicate(timeout=max(0.0, min(HEARTBEAT_SECONDS, deadline - time.monotonic())))
            return stdout
        except subprocess.TimeoutExpired:
            if time.monotonic() >= deadline:
                raise
            progress(where, label + " still running after " + duration(time.monotonic() - started) +
                     last_activity(log_path))


def last_activity(log_path):
    """The resource Terraform last reported working on, from its log."""
    try:
        with open(log_path, "rb") as log:
            log.seek(max(0, log.seek(0, os.SEEK_END) - 4096))
            tail = log.read().decode(errors="replace").splitlines()
    except OSError:
        return ""
    for line in reversed(tail):
        match = re.match(r"^([\w.\[\]\"-]+): (Still \w+|Creating|Destroying|Modifying|Reading)", line)
        if match:
            return " (" + match.group(1) + ": " + match.group(2).lower() + ")"
    return ""


def ownership(journal):
    return {"owner": journal["owner"], "batch": journal["suite"], "expires_at": journal["expiresAt"],
            "labels": {OWNER_LABEL: journal["owner"], "io.infraweave.lab.batch": journal["suite"],
                       "io.infraweave.lab.managed-by": "terraform"}}


def check_inventory(entries, owner, where):
    if not isinstance(entries, list):
        raise ValueError(where + " inventory must be a list")
    for entry in entries:
        exact(entry, ("kind", "id", "scope", "owned", "owner", "lifecycle"), where + " inventory entry")
        text(entry["kind"], where + " inventory kind")
        text(entry["id"], where + " inventory id")
        if type(entry["owned"]) is not bool or entry["lifecycle"] not in LIFECYCLES:
            raise ValueError(where + " inventory ownership or lifecycle is malformed")
        if entry["owned"] and entry["owner"] != owner:
            raise ValueError(where + " inventory claims a resource of another owner")


def validate_cluster(cloud, output, journal, config):
    """The cluster stage output must name this owner's exact cluster and trust."""
    exact(output, ("schema", "kind", "owner", "batch", "provider", "id", "name", "endpoint", "ca_certificate",
                   "owned", "inventory"), cloud + " cluster output")
    cluster = config["deployment"]["cluster"]
    ids = config["cloud"]["identifiers"]
    expected = cluster.get("existing_id") or cluster_id(cloud, ids, cluster["name"])
    if (output["schema"] != 1 or output["kind"] != "worker-cluster" or output["owner"] != journal["owner"] or
            output["batch"] != journal["suite"] or output["provider"] != cloud):
        raise ValueError(cloud + " cluster output belongs to another owner, batch or cloud")
    if output["name"] != cluster["name"] or output["id"].lower() != expected.lower():
        raise ValueError(cloud + " cluster output names a cluster other than the explicit inputs")
    if output["owned"] is not (cluster["mode"] == "create"):
        raise ValueError(cloud + " cluster ownership contradicts its mode")
    endpoint = urllib.parse.urlsplit(text(output["endpoint"], cloud + " cluster endpoint"))
    if (endpoint.scheme != "https" or not endpoint.hostname or endpoint.username or endpoint.password or
            endpoint.query or endpoint.fragment or endpoint.path not in ("", "/")):
        raise ValueError(cloud + " cluster endpoint must be a bare HTTPS origin")
    if not text(output["ca_certificate"], cloud + " cluster CA").startswith("-----BEGIN CERTIFICATE-----"):
        raise ValueError(cloud + " cluster CA must be a PEM certificate")
    check_inventory(output["inventory"], journal["owner"], cloud + " cluster")
    return output


def reach(cloud, endpoint, ca_certificate, deadline):
    """Complete a verified TLS handshake with the cluster API before attachment."""
    target = urllib.parse.urlsplit(endpoint)
    try:
        context = ssl.create_default_context(cadata=ca_certificate)
    except ssl.SSLError:
        raise ValueError(cloud + " cluster CA is not a usable certificate") from None
    while True:
        try:
            with socket.create_connection((target.hostname, target.port or 443), timeout=10) as connection:
                with context.wrap_socket(connection, server_hostname=target.hostname):
                    return
        except ssl.SSLCertVerificationError:
            raise ValueError(cloud + " cluster API TLS identity does not match its declared CA and name") from None
        except (OSError, ssl.SSLError):
            if time.monotonic() >= deadline:
                raise RuntimeError(cloud + " cluster API was unreachable within the readiness bound") from None
            time.sleep(1)


def validate_hosting(cloud, hosting, journal, config, cluster, bounds):
    """The deployment's `hosting` output must match every explicit input."""
    where = cloud + " hosting"
    exact(hosting, ("schema", "kind", "owner", "batch", "expires_at", "cloud", "cluster", "namespace", "installation",
                    "artifacts", "pools", "resources", "inventory"), where)
    if (hosting["schema"] != 1 or hosting["kind"] != "worker-hosting" or hosting["owner"] != journal["owner"] or
            hosting["batch"] != journal["suite"] or hosting["expires_at"] != journal["expiresAt"]):
        raise ValueError(where + " ownership differs from this batch")
    if hosting["cloud"] != config["cloud"]:
        raise ValueError(where + " cloud identifiers differ from the explicit inputs")
    observed = exact(hosting["cluster"], ("id", "name", "cluster_id", "kubernetes_version", "managed_profile", "owned",
                                          "network_ids"), where + " cluster")
    if observed["id"] != cluster["id"] or observed["name"] != cluster["name"] or observed["owned"] is not cluster["owned"]:
        raise ValueError(where + " cluster differs from the cluster stage")
    text(observed["cluster_id"], where + " controller cluster ID", LABEL.pattern)
    text(observed["kubernetes_version"], where + " Kubernetes version")
    text(observed["managed_profile"], where + " managed profile")
    if not isinstance(observed["network_ids"], list) or not all(isinstance(i, str) and i for i in observed["network_ids"]):
        raise ValueError(where + " network IDs are malformed")
    namespace = exact(hosting["namespace"], ("name", "uid", "owned"), where + " namespace")
    text(namespace["name"], where + " namespace name", LABEL.pattern)
    text(namespace["uid"], where + " namespace UID")
    if type(namespace["owned"]) is not bool:
        raise ValueError(where + " namespace ownership is malformed")
    installation = exact(hosting["installation"], ("release_name", "chart_version", "chart_sha256",
                                                   "controller_service_account", "run_service_account", "crds_owned"),
                         where + " installation")
    text(installation["chart_sha256"], where + " chart digest", r"[0-9a-f]{64}")
    for key in ("release_name", "chart_version", "controller_service_account", "run_service_account"):
        text(installation[key], where + " installation " + key)
    if type(installation["crds_owned"]) is not bool:
        raise ValueError(where + " CRD ownership is malformed")
    artifacts = exact(hosting["artifacts"], ("module_revision", "controller_image", "bootstrap_image", "runner_images"),
                      where + " artifacts")
    text(artifacts["module_revision"], where + " module revision", r"[0-9a-f]{40}")
    pinned = config["deployment"]
    if (artifacts["module_revision"] != pinned["module_revision"] or
            artifacts["controller_image"] != pinned["artifacts"]["controller_image"]):
        raise ValueError(where + " artifacts differ from the revision and worker artifacts this run pins")
    images = [artifacts["controller_image"], artifacts["bootstrap_image"]]
    if not isinstance(artifacts["runner_images"], dict) or not artifacts["runner_images"]:
        raise ValueError(where + " runner images are missing")
    images.extend(artifacts["runner_images"].values())
    if any(not isinstance(image, str) or not DIGEST.fullmatch(image) for image in images):
        raise ValueError(where + " artifacts must be immutable @sha256 references")
    pools = hosting["pools"]
    if not isinstance(pools, list) or not pools:
        raise ValueError(where + " pools are missing")
    names = set()
    for pool in pools:
        exact(pool, ("resource_name", "resource_uid", "mode", "requested_pool_id", "capacity", "credentials_ref"),
              where + " pool")
        text(pool["resource_name"], where + " pool resource name", LABEL.pattern)
        text(pool["resource_uid"], where + " pool resource UID")
        text(pool["credentials_ref"], where + " pool credentials reference", LABEL.pattern)
        if pool["mode"] not in POOL_MODES or type(pool["capacity"]) is not int or pool["capacity"] < 0:
            raise ValueError(where + " pool mode or capacity is malformed")
        if (pool["mode"] == "Managed") != (pool["requested_pool_id"] is None):
            raise ValueError(where + " only Managed pools may omit their requested pool ID")
        if pool["requested_pool_id"] is not None:
            text(pool["requested_pool_id"], where + " requested pool ID", ULID.pattern)
        names.add(pool["resource_name"])
    if len(names) != len(pools):
        raise ValueError(where + " pool resource names must be distinct")
    if sum(pool["capacity"] for pool in pools) > bounds["pool_capacity"]:
        raise ValueError(where + " configured capacity exceeds the batch bound")
    if not isinstance(hosting["resources"], dict):
        raise ValueError(where + " resources are malformed")
    check_inventory(hosting["inventory"], journal["owner"], where)
    if PRIVATE_KEY.search(json.dumps(hosting)):
        raise ValueError(where + " output carries private key material")
    return hosting


def stage_root(journal, cloud, stage):
    """The committed root a stage applies: the cloud's platform, or a worker stage."""
    if stage == "platform":
        return PLATFORM_ROOTS / cloud
    return Path(journal["clouds"][cloud]["root"]) / stage


def apply_stage(directory, cloud, stage, journal, config, executable, bounds, processes, extra=None, variables=None):
    """Initialize, plan, apply and read one stage's output from its private state.

    A worker stage takes its inputs, the ownership and the cloud; the
    platform stage, whose root declares no cloud variable, takes variables.
    """
    stage_directory = directory / "clouds" / cloud / stage
    root = stage_root(journal.value, cloud, stage)
    # The platform's directory already holds the secrets its variables carry.
    stage_directory.mkdir(mode=0o700, parents=True, exist_ok=stage == "platform")
    if variables is None:
        variables = dict(config[stage], ownership=ownership(journal.value), cloud=config["cloud"], **(extra or {}))
    write_json(stage_directory / "variables.tfvars.json", variables)
    step = lambda *args, **kwargs: terraform(stage_directory, root, executable, *args, processes=processes, **kwargs)
    started = time.monotonic()
    progress(cloud, stage + ": init and plan")
    step("init", "-input=false", "-no-color", "-lockfile=readonly",
         "-backend-config=path=" + str(stage_directory / "terraform.tfstate"), timeout=TERRAFORM_TIMEOUT)
    step("plan", "-input=false", "-no-color", "-var-file=" + str(stage_directory / "variables.tfvars.json"),
         "-out=" + str(stage_directory / "deployment.tfplan"), timeout=TERRAFORM_TIMEOUT)
    # Written before apply so cleanup reads the cloud back after any partial apply.
    journal.stage(cloud, stage, "applying")
    progress(cloud, stage + ": apply (bound " + duration(bounds["provision_seconds"]) + ")")
    step("apply", "-input=false", "-no-color", str(stage_directory / "deployment.tfplan"), timeout=bounds["provision_seconds"])
    journal.stage(cloud, stage, "applied")
    progress(cloud, stage + ": applied in " + duration(time.monotonic() - started))
    return json.loads(step("output", "-no-color", "-json", STAGE_OUTPUTS[stage], capture=True, timeout=TERRAFORM_TIMEOUT))


def ulid():
    """A new ULID: 48 bits of milliseconds, then 80 random bits, in Crockford base32."""
    value = (int(time.time() * 1000) << 80) | tokens.randbits(80)
    alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    return "".join(alphabet[(value >> shift) & 31] for shift in range(125, -1, -5))


def hash_password(lab, scheme, password):
    """Hash password with infraweave-lab password hash, which reads it on standard input."""
    try:
        completed = subprocess.run([lab, "password", "hash", "--scheme", scheme], input=password + "\n",
                                   capture_output=True, text=True, timeout=COMMAND_TIMEOUT)
    except (FileNotFoundError, PermissionError, subprocess.TimeoutExpired):
        raise RuntimeError("infraweave-lab could not hash a " + scheme + " password") from None
    if completed.returncode or not completed.stdout.strip():
        raise RuntimeError("infraweave-lab could not hash a " + scheme + " password")
    return completed.stdout.strip()


def generate_secrets(stage_directory, lab):
    """Generate the batch's platform credentials into a private secrets.json.

    The operator key, break-glass password, identity provider client secret
    and test user's password exist only there and, hashed or as sensitive
    Terraform variables, in the platform; none is journaled or published.
    """
    stage_directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    glass, user = tokens.token_urlsafe(24), tokens.token_urlsafe(24)
    value = {
        "operator": {"id": ulid(), "secret": tokens.token_urlsafe(32)},
        "break_glass": {"login": onboarding.BREAK_GLASS_LOGIN, "password": glass,
                        "password_hash": hash_password(lab, "pbkdf2", glass)},
        "idp": {"client_id": "infraweave-lab", "client_secret": tokens.token_urlsafe(32), "user_email": LAB_USER,
                "user_password": user, "user_password_bcrypt": hash_password(lab, "bcrypt", user)},
    }
    write_json(stage_directory / "secrets.json", value)
    (stage_directory / "secrets.json").chmod(0o600)
    return value


def platform_variables(config, journal, value, image):
    operator = value["operator"]
    idp = value["idp"]
    return dict(config["platform"], ownership=ownership(journal), image=image,
                operator_keys=[{"id": operator["id"], "secret_sha256": hashlib.sha256(operator["secret"].encode()).hexdigest()}],
                idp={key: idp[key] for key in ("client_id", "client_secret", "user_email", "user_password_bcrypt")},
                idp_image=pinned_image("ImageDex"))


def validate_platform(cloud, output, journal):
    """The platform output must be this batch's, at bare HTTPS origins."""
    if not isinstance(output, dict) or output.get("schema") != 1 or output.get("kind") != "platform" or \
            output.get("provider") != cloud or output.get("owner") != journal["owner"] or \
            output.get("batch") != journal["suite"]:
        raise ValueError(cloud + " platform output belongs to another owner, batch or cloud")
    origin = r"https://[a-z0-9.-]+(:[0-9]+)?"
    text(output.get("public_url"), cloud + " platform public_url", origin)
    text((output.get("idp") or {}).get("issuer"), cloud + " platform idp.issuer", origin)
    return {"public_url": output["public_url"], "idp": {"issuer": output["idp"]["issuer"]}}


def host_platform(directory, cloud, journal, config, executable, lab, bounds, processes, image):
    """Apply the platform, wait for its public origins, and onboard the batch.

    The platform's address and the onboarding record are journaled before
    each step that could leave something behind, so cleanup offboards and
    destroys a partial platform.
    """
    stage_directory = directory / "clouds" / cloud / "platform"
    value = generate_secrets(stage_directory, lab)
    output = apply_stage(directory, cloud, "platform", journal, config, executable, bounds, processes,
                         variables=platform_variables(config, journal.value, value, image))
    platform = validate_platform(cloud, output, journal.value)
    inventory = json.loads(terraform(stage_directory, stage_root(journal.value, cloud, "platform"), executable, "output",
                                     "-no-color", "-json", "inventory", processes=processes, capture=True,
                                     timeout=TERRAFORM_TIMEOUT))
    check_inventory(inventory, journal.value["owner"], cloud + " platform")
    journal.record(cloud, platform=platform, platformInventory=inventory)
    progress(cloud, "platform: waiting for its public origins (bound " + duration(bounds["readiness_seconds"]) + ")")
    started = time.monotonic()
    onboarding.wait_ready(platform, time.monotonic() + bounds["readiness_seconds"], TLS_CONTEXT)
    progress(cloud, "platform: ready after " + duration(time.monotonic() - started))
    keys = directory / "onboarding"
    keys.mkdir(mode=0o700)
    started = time.monotonic()
    onboarding.onboard(keys, platform, value, journal.value["owner"],
                       journal=lambda record: journal.record(cloud, onboarding=dict(record)), context=TLS_CONTEXT,
                       progress=lambda step: progress(cloud, "onboarding: " + step))
    progress(cloud, "onboarding: organization, account and keys ready in " + duration(time.monotonic() - started))
    return platform


def attach(config, platform, directory, record, release):
    """Point a cloud's deployment at the batch's platform, its onboarded
    account and minted key, and the revision and artifacts this run pins."""
    deployment = config["deployment"]
    deployment.update(server={"endpoint": platform["public_url"], "tls": {"system_roots": True}},
                      module_revision=release["module_revision"], artifacts=release["artifacts"])
    for pool in deployment["pools"]:
        if pool.get("mode") == "Managed":
            pool.update(account=record["accountId"], space=record["space"])
    if "setup" in config and config["deployment"].get("management_credentials_ref"):
        config["setup"]["management_credentials"] = str(directory / "onboarding" / "controller.json")


def read_private(path, where):
    """Read one private setup file: a 0600 regular file of bounded size."""
    path = Path(path)
    try:
        status = path.stat()
    except OSError:
        raise ValueError(where + " is unreadable") from None
    if not path.is_file() or status.st_mode & 0o077 or status.st_size > SETUP_FILE_LIMIT:
        raise ValueError(where + " must be a private (0600) regular file of at most 16 KiB")
    try:
        value = json.loads(path.read_text())
    except json.JSONDecodeError:
        raise ValueError(where + " is not JSON") from None
    if not isinstance(value, dict) or not all(isinstance(item, str) and item for item in value.values()):
        raise ValueError(where + " must map names to nonempty strings")
    return value


def kubeconfig(stage_directory, cloud, config, cluster):
    """Write a private kubeconfig trusting only the cluster stage's CA."""
    ids = config["cloud"]["identifiers"]
    # The token command reads the caller's cloud credentials for each
    # connection; no token is written to disk. AKS takes an Entra ID token
    # that kubelogin mints from the Azure CLI's sign-in.
    if cloud == "aws":
        command = {"command": "aws", "args": ["eks", "get-token", "--cluster-name", cluster["name"], "--region",
                                              ids["region"], "--output", "json"]}
    elif cloud == "azure":
        command = {"command": "kubelogin", "args": ["get-token", "--login", "azurecli", "--server-id", AKS_SERVER_ID]}
    else:
        command = {"command": "gke-gcloud-auth-plugin", "args": [], "provideClusterInfo": True}
    user = {"exec": dict(command, apiVersion="client.authentication.k8s.io/v1beta1", interactiveMode="Never")}
    authority = base64.b64encode(cluster["ca_certificate"].encode()).decode()
    path = stage_directory / "kubeconfig"
    write_json(path, {"apiVersion": "v1", "kind": "Config", "current-context": "lab",
                          "clusters": [{"name": "lab", "cluster": {"server": cluster["endpoint"],
                                                                   "certificate-authority-data": authority}}],
                          "users": [{"name": "lab", "user": user}],
                          "contexts": [{"name": "lab", "context": {"cluster": "lab", "user": "lab"}}]})
    return path


def kubectl(config_path, *args, document=None, timeout=COMMAND_TIMEOUT):
    """Run kubectl against one cluster. A document goes on standard input, so
    no Secret value reaches a command line; a failure's output is withheld,
    because it can quote the document."""
    try:
        return subprocess.run(["kubectl", "--kubeconfig", str(config_path), *args], capture_output=True, text=True,
                              timeout=timeout, input=None if document is None else json.dumps(document),
                              stdin=subprocess.DEVNULL if document is None else None)
    except (FileNotFoundError, PermissionError):
        raise Unavailable("kubectl is not installed") from None
    except subprocess.TimeoutExpired:
        raise Unavailable("kubectl did not answer within " + str(timeout) + " seconds") from None


def kube_apply(config_path, document, what):
    completed = kubectl(config_path, "apply", "--server-side", "--field-manager=infraweave-lab", "-f", "-",
                        document=document)
    if completed.returncode:
        raise RuntimeError("kubectl refused to apply " + what)


def pool_key(path):
    """Generate a pool's P-256 private key into a private file."""
    try:
        completed = subprocess.run(["openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout", "-out", str(path)],
                                   capture_output=True, text=True, timeout=COMMAND_TIMEOUT, stdin=subprocess.DEVNULL)
    except (FileNotFoundError, subprocess.TimeoutExpired):
        raise RuntimeError("openssl could not generate a pool key") from None
    if completed.returncode:
        raise RuntimeError("openssl could not generate a pool key")
    path.chmod(0o600)
    return path.read_text()


def setup(directory, cloud, journal, config, cluster):
    """Create the deployment's namespace and Secrets, or verify a delegated namespace.

    The deployment stage only names them. Values come from the inputs'
    private files, or for a Managed pool's key from openssl; none is
    printed, journaled or passed as an argument.
    """
    stage_directory = directory / "clouds" / cloud / "setup"
    stage_directory.mkdir(mode=0o700, parents=True)
    keys = stage_directory / "keys"
    keys.mkdir(mode=0o700)
    deployment, inputs = config["deployment"], config["setup"]
    namespace = deployment["namespace"]
    labels = {OWNER_LABEL: journal.value["owner"], "io.infraweave.lab.batch": journal.value["suite"],
              "io.infraweave.lab.managed-by": "infraweave-lab"}
    config_path = kubeconfig(stage_directory, cloud, config, cluster)
    # Recorded first, so cleanup removes a partial setup.
    record = {"namespace": namespace["name"], "namespaceOwned": namespace["setup_owned"], "secrets": [],
              "status": "applying"}
    journal.record(cloud, setup=record)
    if namespace["setup_owned"]:
        kube_apply(config_path, {"apiVersion": "v1", "kind": "Namespace",
                                 "metadata": {"name": namespace["name"], "labels": labels}}, "the namespace")
    elif kubectl(config_path, "get", "namespace", namespace["name"], "-o", "name").returncode:
        raise ValueError(cloud + " delegated namespace " + namespace["name"] + " is not readable")
    secrets = []
    management = deployment.get("management_credentials_ref")
    if management:
        value = read_private(inputs["management_credentials"], "the onboarded controller key")
        if set(value) != {"id", "secret"}:
            raise ValueError("the onboarded controller key must hold exactly id and secret")
        secrets.append((management["name"], {management["id_key"]: value["id"], management["secret_key"]: value["secret"]}))
    for pool in deployment["pools"]:
        if pool["mode"] == "Managed":
            data = {"privateKey": pool_key(keys / (pool["resource_name"] + ".pem"))}
        else:
            data = read_private(inputs["pool_credentials"][pool["resource_name"]],
                                "inputs.setup.pool_credentials." + pool["resource_name"])
            if set(data) != {"token", "privateKey"}:
                raise ValueError("an Existing or Public pool's credentials hold exactly token and privateKey")
        secrets.append((pool["credentials_ref"], data))
    for name, data in secrets:
        record["secrets"].append(name)
        journal.record(cloud, setup=record)
        kube_apply(config_path, {"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
                                 "metadata": {"name": name, "namespace": namespace["name"], "labels": labels},
                                 "data": {key: base64.b64encode(item.encode()).decode() for key, item in data.items()}},
                   "Secret " + name)
    record["status"] = "applied"
    journal.record(cloud, setup=record)


KUBE_LOG_TAIL = 300
KUBE_POD_LIMIT = 10
# The job log carries the tail of each controller Pod's log and every
# pool's conditions, so a run cancelled before its evidence uploads still
# shows why a pool never became ready.
KUBE_SUMMARY_LOG_LINES = 40
KUBE_SUMMARY_POD_LIMIT = 4
# Listed by name only, never read.
KUBE_UNREAD = {"secrets", "events", "events.events.k8s.io"}


def kubernetes_diagnostics(directory, cloud, journal, phase):
    """Read a cluster's state after a failed provision or cleanup, publish it
    as evidence and print a summary.

    Every command only reads. Secrets and Helm release records are listed by
    name and label, never read, so no value reaches the evidence. A cluster
    that cannot be read is recorded as such; nothing here raises.
    """
    record = journal["clouds"][cloud].get("setup")
    config_path = directory / "clouds" / cloud / "setup" / "kubeconfig"
    if not record or not config_path.exists():
        return None
    namespace = record["namespace"]
    scope = ("--namespace", namespace)
    sections = []

    def read(title, *args, timeout=60):
        try:
            completed = kubectl(config_path, *args, timeout=timeout)
        except Unavailable as error:
            sections.append((title, "unavailable", str(error)))
            return None
        sections.append((title, completed.returncode, completed.stdout + (completed.stderr if completed.returncode else "")))
        return completed if not completed.returncode else None

    progress(cloud, "kubernetes: collecting " + phase + " diagnostics from namespace " + namespace)
    read("nodes", "get", "nodes", "-o", "wide")
    read("namespace " + namespace, "get", "namespace", namespace, "-o",
         "jsonpath=phase: {.status.phase}{'\\n'}finalizers: {.spec.finalizers} {.metadata.finalizers}{'\\n'}"
         "{range .status.conditions[*]}{.type}={.status}: {.message}{'\\n'}{end}")
    workloads = read("workloads", "get", "deployments,replicasets,statefulsets,jobs,pods,services", *scope, "-o", "wide")
    pools = read("worker pools and workers", "get", "workerpools.workers.infraweave.io,workers.workers.infraweave.io",
                 *scope, "-o", "wide")
    read("worker pool and worker resources", "get", "workerpools.workers.infraweave.io,workers.workers.infraweave.io",
         *scope, "-o", "yaml")
    conditions = read("worker pool conditions", "get", "workerpools.workers.infraweave.io", *scope, "-o",
                      "jsonpath={range .items[*]}{.metadata.name}{'\\n'}{range .status.conditions[*]}"
                      "  {.type}={.status} {.reason}: {.message}{'\\n'}{end}{end}")
    read("Helm release records", "get", "secrets", *scope, "-l", "owner=helm", "-o",
         "custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status,VERSION:.metadata.labels.version")
    read("Secret names", "get", "secrets", *scope, "-o", "name")
    events = read("events", "get", "events", *scope, "--sort-by=.lastTimestamp")
    read("pod descriptions", "describe", "pods", *scope)
    pods = read("pods", "get", "pods", *scope, "-o", "name")
    logs = []
    for pod in (pods.stdout.split() if pods else [])[:KUBE_POD_LIMIT]:
        logs.append((pod, read(pod + " logs", "logs", pod, *scope, "--all-containers", "--timestamps",
                               "--tail=" + str(KUBE_LOG_TAIL))))
        read(pod + " previous logs", "logs", pod, *scope, "--all-containers", "--timestamps", "--previous",
             "--tail=" + str(KUBE_LOG_TAIL))
    kinds = read("namespaced kinds", "api-resources", "--verbs=list", "--namespaced", "-o", "name")
    if kinds:
        listable = [kind for kind in kinds.stdout.split() if kind not in KUBE_UNREAD]
        read("everything the namespace still holds", "get", ",".join(listable), *scope, "-o", "name",
             "--ignore-not-found", timeout=120)
    name = cloud + "-kubernetes-" + phase + ".log"
    publish(directory, name, "".join("==== %s (exit %s)\n%s\n" % section for section in sections), journal)
    summary = []
    for title, completed, limit in (("workloads", workloads, 40), ("worker pools and workers", pools, 20),
                                    ("latest events", events, 25)):
        lines = completed.stdout.splitlines() if completed else ["(could not be read)"]
        summary += ["-- " + title] + (lines if title != "latest events" else lines[:1] + lines[1:][-limit:])[:limit + 1]
    summary += ["-- worker pool conditions"] + (conditions.stdout.splitlines() if conditions else ["(could not be read)"])
    for pod, completed in logs[:KUBE_SUMMARY_POD_LIMIT]:
        lines = completed.stdout.splitlines() if completed else ["(could not be read)"]
        summary += ["-- " + pod + " log, last " + str(KUBE_SUMMARY_LOG_LINES) + " lines"] + lines[-KUBE_SUMMARY_LOG_LINES:]
    group(cloud + " Kubernetes " + phase + " diagnostics: namespace " + namespace + " (full detail in evidence/" + name + ")",
          summary)
    return name


NAMESPACE_POLL_SECONDS = 5
NAMESPACE_REPORT_SECONDS = 60


def await_namespace_deletion(config_path, cloud, namespace, bound):
    """Delete a namespace and wait up to bound seconds for it to be gone,
    reporting what still holds it once a minute.

    A namespace stays Terminating while any resource in it keeps a
    finalizer, such as a WorkerPool whose controller is already gone, so a
    silent wait would hide the one fact cleanup needs.
    """
    completed = kubectl(config_path, "delete", "namespace", namespace, "--ignore-not-found", "--wait=false")
    if completed.returncode:
        blockers = namespace_blockers(config_path, namespace)
        raise RuntimeError(cloud + " setup namespace " + namespace + " could not be deleted" +
                           (": " + blockers if blockers else ""))
    started = time.monotonic()
    reported = started
    while True:
        found = kubectl(config_path, "get", "namespace", namespace, "--ignore-not-found", "-o", "name")
        if not found.returncode and not found.stdout.strip():
            progress(cloud, "setup: namespace " + namespace + " deleted in " + duration(time.monotonic() - started))
            return
        now = time.monotonic()
        if now - started >= bound:
            blockers = namespace_blockers(config_path, namespace)
            progress(cloud, "setup: namespace " + namespace + " could not be deleted" + (": " + blockers if blockers else ""))
            raise RuntimeError(cloud + " setup namespace " + namespace + " could not be deleted within " + duration(bound) +
                               (": " + blockers if blockers else ""))
        if now - reported >= NAMESPACE_REPORT_SECONDS:
            reported = now
            blockers = namespace_blockers(config_path, namespace)
            progress(cloud, "setup: namespace " + namespace + " still terminating after " + duration(now - started) +
                     (": " + blockers if blockers else ""))
        time.sleep(NAMESPACE_POLL_SECONDS)


def namespace_blockers(config_path, namespace):
    """What keeps a namespace from being deleted, from its status conditions."""
    try:
        completed = kubectl(config_path, "get", "namespace", namespace, "-o",
                            "jsonpath={range .status.conditions[?(@.status==\"True\")]}{.message}{'; '}{end}")
    except Unavailable as error:
        return str(error)
    if completed.returncode:
        return "its status could not be read"
    return completed.stdout.strip().rstrip(";").strip() or "no blocking condition is reported"


def teardown_setup(directory, cloud, journal):
    """Remove what setup created, after the deployment and before the cluster.

    A setup-owned namespace goes whole; a delegated one loses only the
    Secrets setup created and survives. Absence is read back; an
    unreachable cluster is unknown, so the cluster stage is not destroyed.
    """
    record = journal["clouds"][cloud].get("setup")
    if not record or record.get("status") == "removed":
        return {"state": "none" if not record else "removed"}
    stage_directory = directory / "clouds" / cloud / "setup"
    config_path = stage_directory / "kubeconfig"
    if record["namespaceOwned"]:
        targets = [("namespace", record["namespace"], ())]
    else:
        targets = [("secret", name, ("--namespace", record["namespace"])) for name in record["secrets"]]
    for kind, name, scope in targets:
        progress(cloud, "setup: deleting " + kind + " " + name)
        if kind == "namespace":
            await_namespace_deletion(config_path, cloud, name, journal["cleanupSeconds"])
            continue
        completed = kubectl(config_path, "delete", kind, name, *scope, "--ignore-not-found", "--wait=true",
                            "--timeout=" + str(journal["cleanupSeconds"]) + "s", timeout=journal["cleanupSeconds"] + 30)
        if completed.returncode:
            blockers = namespace_blockers(config_path, name) if kind == "namespace" else ""
            progress(cloud, "setup: " + kind + " " + name + " could not be deleted" + (": " + blockers if blockers else ""))
            raise RuntimeError(cloud + " setup " + kind + " " + name + " could not be deleted" +
                               (": " + blockers if blockers else ""))
        found = kubectl(config_path, "get", kind, name, *scope, "--ignore-not-found", "-o", "name")
        if found.returncode or found.stdout.strip():
            raise RuntimeError(cloud + " setup " + kind + " " + name + " is not verified absent")
    for path in (stage_directory / "keys").glob("*.pem"):
        path.unlink()
    record["status"] = "removed"
    return {"state": "removed", "namespace": record["namespace"], "namespaceOwned": record["namespaceOwned"],
            "secrets": len(record["secrets"])}


def provision(directory, cloud, journal, config, executable, bounds, processes):
    """Apply one cloud's cluster then deployment stage and validate attachment."""
    output = apply_stage(directory, cloud, "cluster", journal, config, executable, bounds, processes)
    cluster = validate_cluster(cloud, output, journal.value, config)
    journal.stage(cloud, "cluster", "applied", cluster={"id": cluster["id"], "name": cluster["name"], "owned": cluster["owned"]},
                  inventory=cluster["inventory"])
    progress(cloud, "cluster: waiting for the API server")
    reach(cloud, cluster["endpoint"], cluster["ca_certificate"], time.monotonic() + bounds["readiness_seconds"])
    if "setup" in config:
        progress(cloud, "setup: namespace and Secrets")
        setup(directory, cloud, journal, config, cluster)
        progress(cloud, "setup: applied")
    hosting = apply_stage(directory, cloud, "deployment", journal, config, executable, bounds, processes,
                          extra={"cluster_stage": cluster})
    hosting = validate_hosting(cloud, hosting, journal.value, config, cluster, bounds)
    journal.stage(cloud, "deployment", "applied", inventory=cluster["inventory"] + hosting["inventory"])
    progress(cloud, "deployment: hosting validated; workers attached")
    return hosting


def bounded(clouds, parallelism, work, processes):
    """Run work per cloud with bounded parallelism; every cloud finishes or is stopped."""
    results, errors = {}, {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=parallelism) as pool:
        futures = {pool.submit(work, cloud): cloud for cloud in clouds}
        try:
            for future in concurrent.futures.as_completed(futures):
                cloud = futures[future]
                try:
                    results[cloud] = future.result()
                except Exception as error:
                    errors[cloud] = type(error).__name__ + ": " + str(error)
                    progress(cloud, "failed: " + errors[cloud])
        except BaseException:
            # Interruption stops every owned Terraform process before cleanup
            # can run destroy against the same state.
            processes.cancel()
            raise
    return results, errors


def up(directory, name, executable, lab, owner, inputs, processes=None, artifacts=None, server_image=None):
    """Provision the control plane and every selected cloud for one new owner.

    artifacts and server_image are read_release's: the published
    worker-artifacts.json path and the server image reference.
    """
    processes = processes or Processes()
    directory.mkdir(mode=0o700, parents=True, exist_ok=False)
    review, configs, batch, release = preflight(name, inputs, artifacts, server_image)
    expires = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(minutes=batch["bounds"]["ttl_minutes"])
    journal = Journal(directory, {
        "schema": 1, "kind": "managed-cloud-workers", "owner": owner, "suite": name, "terraform": executable,
        "definitionSHA256": batch["digest"], "parallelism": batch["bounds"]["parallelism"],
        "cleanupSeconds": batch["bounds"]["cleanup_seconds"],
        "expiresAt": expires.replace(microsecond=0).isoformat().replace("+00:00", "Z"),
        "platform": batch["platform"],
        "clouds": {cloud: {"root": str(ROOTS / cloud),
                           "stages": {stage: "pending" for stage in
                                      (("platform",) if cloud == batch["platform"] else ()) + STAGES},
                           "identifiers": configs[cloud]["cloud"]["identifiers"] if cloud in configs else {},
                           "cluster": ({"name": configs[cloud]["deployment"]["cluster"]["name"],
                                        "owned": configs[cloud]["deployment"]["cluster"]["mode"] == "create"}
                                       if cloud in configs else {}),
                           "inventory": []} for cloud in batch["clouds"]}})
    SCRUB[0] = lambda value: redact(value, journal.value)
    write_json(directory / "review.json", review)
    publish(directory, "review.json", review, journal.value)
    if not review["passed"]:
        progress("batch", "preflight failed")
        raise preflight_error(review)
    progress("batch", name + ": preflight passed; owner " + owner + ", clouds " + ", ".join(batch["clouds"]) +
             ", platform on " + batch["platform"])
    services = services_up(directory / "platform", name, executable, lab, owner)
    host = batch["platform"]
    platform = host_platform(directory, host, journal, configs[host], executable, lab, batch["bounds"], processes,
                             release["image"])
    record = journal.value["clouds"][host]["onboarding"]
    for cloud in batch["clouds"]:
        attach(configs[cloud], platform, directory, record, release)
    hosting, errors = bounded(batch["clouds"], batch["bounds"]["parallelism"],
                              lambda cloud: provision(directory, cloud, journal, configs[cloud], executable, batch["bounds"],
                                                      processes), processes)
    if errors:
        raise RuntimeError("Managed cloud provisioning failed; every owned cloud enters cleanup. " +
                           "; ".join(cloud + ": " + error for cloud, error in sorted(errors.items())))
    manifest = dict(services_manifest(services), workers=[worker_hosting(hosting[cloud]) for cloud in batch["clouds"]],
                    platform={"provider": host, "publicUrl": platform["public_url"],
                              "caFile": services["gitea"]["caFile"],
                              "organization": record["organization"], "account": record["account"],
                              "keyFiles": {"admin": str(directory / "onboarding" / "admin.json")}})
    write_json(directory / MANIFEST, manifest)
    verify_manifest(directory / MANIFEST, journal.value)
    return manifest


def worker_hosting(entry):
    """A deployment stage's hosting output as the manifest's workers entry."""
    return {"provider": entry["cloud"]["provider"], "owner": entry["owner"], "suite": entry["batch"],
            "clusterId": entry["cluster"]["id"], "namespace": entry["namespace"]["name"],
            "namespaceUid": entry["namespace"]["uid"], "pools": [pool["resource_name"] for pool in entry["pools"]]}


def verify_manifest(path, journal):
    """The deployment manifest carries each required cloud exactly once for this owner."""
    manifest = exact(read_json(path), ("schema", "owner", "suite", "services", "workers", "platform"),
                     "deployment manifest")
    if manifest["platform"].get("provider") != journal["platform"]:
        raise ValueError("deployment manifest names another platform")
    if manifest["schema"] != MANIFEST_SCHEMA or manifest["owner"] != journal["owner"] or \
            manifest["suite"] != journal["suite"]:
        raise ValueError("deployment manifest belongs to another owner or suite")
    if [entry.get("provider") for entry in manifest["workers"]] != list(journal["clouds"]):
        raise ValueError("deployment manifest does not attach exactly the required clouds")
    for entry in manifest["workers"]:
        if entry.get("owner") != journal["owner"] or entry.get("suite") != journal["suite"]:
            raise ValueError("deployment manifest attaches hosting of another owner")
    return manifest


def state_owners(value):
    """Yield every owner tag or label value recorded in a state value."""
    if isinstance(value, dict):
        for key, item in value.items():
            if key in OWNER_KEYS and isinstance(item, str):
                yield item
            else:
                yield from state_owners(item)
    elif isinstance(value, list):
        for item in value:
            yield from state_owners(item)


def managed_values(module):
    """Yield managed resource values; data sources may read borrowed resources."""
    for resource in module.get("resources", []):
        if resource.get("mode") == "managed":
            yield resource.get("values")
    for child in module.get("child_modules", []):
        yield from managed_values(child)


def verify_state_owner(stage_directory, root, journal):
    """Refuse destroy when the stage's tags or recorded variables name another owner.

    Outputs are reports a faulty root can misstate, which hosting validation
    rejects; ownership evidence is what Terraform applied to resources.
    """
    shown = json.loads(terraform(stage_directory, root, journal["terraform"], "show", "-no-color", "-json",
                                 capture=True, timeout=TERRAFORM_TIMEOUT))
    owners = set(state_owners(list(managed_values(shown.get("values", {}).get("root_module", {})))))
    variables = stage_directory / "variables.tfvars.json"
    if variables.exists():
        owners.add(read_json(variables).get("ownership", {}).get("owner"))
    if owners - {journal["owner"]}:
        raise RuntimeError("Terraform state ownership differs from the cleanup journal; refusing destroy")


def destroy_stage(directory, cloud, stage, journal):
    stage_directory = directory / "clouds" / cloud / stage
    root = stage_root(journal, cloud, stage)
    if not (stage_directory / "terraform.tfstate").exists():
        return {"state": "never-applied", "emptyState": True}
    step = lambda *args, **kwargs: terraform(stage_directory, root, journal["terraform"], *args, **kwargs)
    listed = step("state", "list", capture=True, timeout=TERRAFORM_TIMEOUT).strip()
    if not listed:
        return {"state": "empty", "emptyState": True}
    verify_state_owner(stage_directory, root, journal)
    variables = stage_directory / "variables.tfvars.json"
    if not variables.exists():
        raise RuntimeError(cloud + " " + stage + " state is not empty but its variables were removed")
    progress(cloud, stage + ": destroy (" + str(len(listed.splitlines())) + " resources in state)")
    started = time.monotonic()
    step("destroy", "-input=false", "-auto-approve", "-no-color", "-var-file=" + str(variables),
         timeout=journal["cleanupSeconds"])
    listed = step("state", "list", capture=True, timeout=TERRAFORM_TIMEOUT).strip()
    progress(cloud, stage + ": destroyed in " + duration(time.monotonic() - started) +
             ("" if not listed else "; " + str(len(listed.splitlines())) + " resources remain in state"))
    return {"state": "destroyed", "emptyState": not listed}


def readback(cloud, journal, deadline):
    """Read the cloud back until every owned resource is absent or the bound expires."""
    entry = journal["clouds"][cloud]
    ids, owner = entry["identifiers"], journal["owner"]
    while True:
        result = {"checks": [], "inventory": [], "passed": False}
        try:
            remaining = owner_search(cloud, ids, owner)
            result["checks"].append({"check": "owner-search", "outcome": "present" if remaining else "absent",
                                     "remaining": len(remaining)})
            cluster = entry.get("cluster", {})
            if cluster.get("owned") and cluster.get("name"):
                state = cluster_state(cloud, ids, cluster["name"])
                result["checks"].append({"check": "cluster", "outcome": "absent" if state == "absent" else "present"})
            cluster_present = any(check["check"] == "cluster" and check["outcome"] == "present"
                                  for check in result["checks"])
            unlabelled = []
            for item in entry.get("inventory", []) + entry.get("platformInventory", []):
                if not item["owned"]:
                    outcome = "borrowed"
                elif cloud == "google" and item["kind"] in GOOGLE_UNLABELLED:
                    outcome = "present" if google_present(ids, item) else "absent"
                    unlabelled.append(outcome)
                elif (item["kind"] == "cluster" and cluster_present) or any(
                        found.lower().endswith(item["id"].lower()) for found in remaining):
                    outcome = "present"
                else:
                    outcome = "absent"
                result["inventory"].append({"kind": item["kind"], "id": item["id"], "owned": item["owned"],
                                            "lifecycle": item["lifecycle"], "outcome": outcome})
            if unlabelled:
                result["checks"].append({"check": "unlabelled", "outcome": "present" if "present" in unlabelled else "absent",
                                         "remaining": unlabelled.count("present")})
        except Unavailable as error:
            # Permission denied, a missing CLI or a timeout is never absence.
            result["checks"].append({"check": "readback", "outcome": "unknown", "error": str(error)})
            progress(cloud, "readback: unknown: " + str(error))
            return result
        if all(check["outcome"] == "absent" for check in result["checks"]):
            result["passed"] = True
            progress(cloud, "readback: every owned resource is absent")
            return result
        if time.monotonic() >= deadline:
            progress(cloud, "readback: still present at the deadline: " + ", ".join(
                item["kind"] + " " + item["id"] for item in result["inventory"] if item["outcome"] == "present"))
            return result
        time.sleep(READBACK_INTERVAL)


def cleanup_cloud(directory, cloud, journal, read_back=True):
    """Destroy deployment before cluster, then read the cloud back.

    The platform cloud's readback waits for its platform's teardown, after
    every cloud's pools have left the server.
    """
    result = {"stages": {}, "passed": False}
    try:
        for stage in ("deployment", "cluster"):
            result["stages"][stage] = destroy_stage(directory, cloud, stage, journal)
            if not result["stages"][stage]["emptyState"]:
                raise RuntimeError(cloud + " " + stage + " state is not empty after destroy")
            if stage == "deployment":
                result["setup"] = teardown_setup(directory, cloud, journal)
                with CLEANUP_JOURNAL:
                    write_json(directory / "deployment.json", journal)
    except Exception as error:
        result["error"] = type(error).__name__ + ": " + str(error)
        return result
    if not read_back:
        result["passed"] = True
        return result
    return read_cloud_back(cloud, journal, result)


def read_cloud_back(cloud, journal, result):
    stages = journal["clouds"][cloud]["stages"]
    if all(status == "pending" for status in stages.values()):
        result["readback"] = {"checks": [], "inventory": [], "passed": True, "reason": "never applied"}
    else:
        result["readback"] = readback(cloud, journal, time.monotonic() + journal["cleanupSeconds"])
    result["passed"] = result["readback"]["passed"]
    return result


def teardown_platform(directory, cloud, journal, outcome):
    """Offboard the batch's organization, destroy the platform, read the cloud back.

    A failed offboarding still destroys the platform, whose database the
    organization lives in, and fails the batch.
    """
    entry = journal["clouds"][cloud]
    record, platform = entry.get("onboarding"), entry.get("platform")
    secrets_path = directory / "clouds" / cloud / "platform" / "secrets.json"
    if record and record.get("status") == "offboarded":
        outcome["offboarding"] = {"state": "offboarded"}
    elif record and platform and secrets_path.exists():
        try:
            progress(cloud, "offboarding: keys and organization")
            outcome["offboarding"] = onboarding.offboard(platform, read_json(secrets_path), record, TLS_CONTEXT)
            # A repeated teardown, after the secrets are removed, finds it done.
            record["status"] = "offboarded"
            with CLEANUP_JOURNAL:
                write_json(directory / "deployment.json", journal)
        except Exception as error:
            outcome["offboarding"] = {"passed": False, "error": type(error).__name__ + ": " + str(error)}
    else:
        outcome["offboarding"] = {"state": "never-onboarded" if not record else "unreachable"}
    try:
        outcome.setdefault("stages", {})["platform"] = destroy_stage(directory, cloud, "platform", journal)
        if not outcome["stages"]["platform"]["emptyState"]:
            raise RuntimeError(cloud + " platform state is not empty after destroy")
    except Exception as error:
        outcome["passed"] = False
        outcome["error"] = type(error).__name__ + ": " + str(error)
        return outcome
    if outcome.get("error"):
        return outcome
    read_cloud_back(cloud, journal, outcome)
    if outcome["offboarding"].get("passed") is False or outcome["offboarding"].get("state") == "unreachable":
        outcome["passed"] = False
    return outcome


def down(directory):
    """Clean every owned cloud and the platform independently; verify absence."""
    journal = read_json(directory / "deployment.json")
    SCRUB[0] = lambda value: redact(value, journal)
    clouds = list(journal["clouds"])
    host = journal.get("platform")
    progress("batch", "cleanup: " + ", ".join(clouds))
    outcomes, errors = bounded(clouds, journal["parallelism"],
                               lambda cloud: cleanup_cloud(directory, cloud, journal, read_back=cloud != host),
                               Processes())
    for cloud, error in errors.items():
        outcomes[cloud] = {"passed": False, "error": error}
    if host in outcomes:
        outcomes[host] = teardown_platform(directory, host, journal, outcomes[host])
    result = {"owner": journal["owner"], "clouds": {cloud: outcomes[cloud] for cloud in clouds}}
    if (directory / "platform" / "deployment.json").exists():
        try:
            result["platform"] = services_down(directory / "platform")
        except Exception as error:
            result["platform"] = {"passed": False, "error": type(error).__name__ + ": " + str(error)}
    result["passed"] = all(outcome["passed"] for outcome in result["clouds"].values()) and \
        result.get("platform", {"passed": True})["passed"]
    if result["passed"]:
        for cloud in clouds:
            for stage in journal["clouds"][cloud]["stages"]:
                stage_directory = directory / "clouds" / cloud / stage
                # The provider directory stays: a repeated teardown lists the
                # empty state through it without re-initializing.
                for relative in PRIVATE_FILES:
                    (stage_directory / relative).unlink(missing_ok=True)
        for relative in ("controller.json", "admin.json"):
            (directory / "onboarding" / relative).unlink(missing_ok=True)
        result["privateInputsRemoved"] = True
    write_json(directory / "cleanup.json", result)
    publish(directory, "cleanup.json", result, journal)
    for cloud in clouds:
        outcome = result["clouds"][cloud]
        progress(cloud, "cleanup " + ("passed" if outcome["passed"] else "failed" +
                                      (": " + outcome["error"] if outcome.get("error") else "")))
    if not result["passed"]:
        raise RuntimeError("Managed cloud cleanup could not verify absence; deployment journal retained")
    return result


def retain_diagnostics(directory):
    """Publish each stage's Terraform log without private keys or account IDs,
    and each reachable cluster's Kubernetes diagnostics.

    Before cleanup they show why provisioning failed; after a failed cleanup,
    what the cluster still holds.
    """
    journal = read_json(directory / "deployment.json")
    SCRUB[0] = lambda value: redact(value, journal)
    phase = "cleanup" if (directory / "cleanup.json").exists() else "provision"
    for cloud, entry in journal["clouds"].items():
        for stage in entry["stages"]:
            source = directory / "clouds" / cloud / stage / "terraform.log"
            if source.exists():
                publish(directory, cloud + "-" + stage + "-terraform.log", PRIVATE_KEY_BLOCK.sub("[redacted private key]",
                                                                                          source.read_text()), journal)
        kubernetes_diagnostics(directory, cloud, journal, phase)
    if (directory / "platform" / "deployment.json").exists():
        retain_services_diagnostics(directory / "platform")


def services_environment(directory):
    env = dict(os.environ, TF_IN_AUTOMATION="1", TF_DATA_DIR=str(directory / "terraform-data"))
    # Match the Docker CLI's selected daemon, including Docker Desktop contexts.
    if not env.get("DOCKER_HOST"):
        env["DOCKER_HOST"] = output("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
    return env


def services_terraform(directory, executable, *args, capture=False):
    """Run Terraform on the services root with the run's state, data directory and private log."""
    command = [executable, "-chdir=" + str(SERVICES_ROOT), *args]
    with open(directory / "terraform.log", "a", opener=lambda name, flags: os.open(name, flags, 0o600)) as log:
        with subprocess.Popen(command, env=services_environment(directory), text=True, start_new_session=True,
                              stdout=subprocess.PIPE if capture else log, stderr=log) as process:
            try:
                stdout, _stderr = process.communicate(timeout=TERRAFORM_TIMEOUT)
            except BaseException:
                terminate_process_group(process)
                raise
    if process.returncode:
        raise RuntimeError("Terraform " + args[0] + " failed; private diagnostics retained")
    return stdout if capture else None


def owned_resources(owner):
    if not OWNER_PATTERN.fullmatch(owner):
        raise ValueError("invalid deployment owner")
    result = {}
    for kind, args in (("containers", ("ps", "-aq")), ("volumes", ("volume", "ls", "-q")), ("networks", ("network", "ls", "-q"))):
        result[kind] = output("docker", *args, "--filter", "label=" + OWNER_LABEL + "=" + owner).splitlines()
    return result


def absent(resources):
    return all(not items for items in resources.values())


def services_ready(directory, services):
    """Wait for the object store, Gitea and PostgreSQL the services root applied, then create Gitea's admin."""
    targets = [(services["objectstore"]["endpoint"] + "/health/ready", None),
               (services["gitea"]["url"] + "/api/healthz", ssl.create_default_context(cafile=services["gitea"]["caFile"]))]
    deadline = time.monotonic() + 90
    for url, context in targets:
        while True:
            try:
                with urllib.request.urlopen(url, context=context, timeout=2) as response:
                    if response.status == 200:
                        break
            except urllib.error.HTTPError as error:
                error.close()
            except (urllib.error.URLError, TimeoutError, ConnectionError):
                pass
            if time.monotonic() >= deadline:
                raise RuntimeError("Terraform lab services did not become ready")
            time.sleep(0.25)
    container = services["postgres"]["container"]
    while subprocess.run(["docker", "exec", container, "pg_isready", "-U", "infraweave", "-d", "infraweave"],
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5).returncode:
        if time.monotonic() >= deadline:
            raise RuntimeError("Terraform PostgreSQL did not become ready")
        time.sleep(0.25)
    with open(directory / "bootstrap.log", "w", opener=lambda name, flags: os.open(name, flags, 0o600)) as log:
        subprocess.run(["docker", "exec", "--user", "git", services["gitea"]["container"],
                        "gitea", "--config", "/data/gitea/conf/app.ini", "admin", "user", "create", "--admin",
                        "--username", "infraweave", "--password", "infraweave-gitea",
                        "--email", "infraweave@example.invalid", "--must-change-password=false"],
                       check=True, stdout=log, stderr=log, timeout=30)


def verify_services_owner(directory, config):
    """Refuse a destroy whose state holds a container, volume or network another owner labels."""
    state = json.loads(services_terraform(directory, config["terraform"], "show", "-json", capture=True))
    for resource in state.get("values", {}).get("root_module", {}).get("resources", []):
        if resource["type"] not in ("docker_container", "docker_volume", "docker_network"):
            continue
        labels = {entry["label"]: entry["value"] for entry in resource["values"].get("labels", [])}
        if labels.get(OWNER_LABEL) != config["owner"]:
            raise RuntimeError("Terraform state ownership differs from the cleanup journal; refusing destroy")


def services_manifest(services):
    """The deployment manifest's head and services section, from the services root's acceptance output."""
    return {"schema": MANIFEST_SCHEMA, "owner": services["owner"], "suite": services["suite"],
            "services": {"postgres": services["postgres"], "objectStore": services["objectstore"],
                         "gitea": services["gitea"]}}


def services_up(directory, name, executable, lab, owner):
    """Apply the services root for owner and return its acceptance output.

    The journal deployment.json is written first, so cleanup finds a partial
    apply; infraweave-lab tls issue writes the TLS fixture Gitea serves.
    """
    directory.mkdir(mode=0o700, parents=True, exist_ok=False)
    config = {"schema": 1, "owner": owner, "suite": name, "terraform": executable}
    write_json(directory / "deployment.json", config)
    subprocess.run([lab, "tls", "issue", "--directory", str(directory / "pki")], check=True, timeout=30)
    variables = dict(pins(), owner=owner, suite=name, pki_directory=str(directory / "pki"), kubernetes_enabled=False)
    write_json(directory / "variables.tfvars.json", variables)
    services_terraform(directory, executable, "init", "-input=false", "-no-color", "-lockfile=readonly",
                       "-backend-config=path=" + str(directory / "terraform.tfstate"))
    services_terraform(directory, executable, "plan", "-input=false", "-no-color",
                       "-var-file=" + str(directory / "variables.tfvars.json"), "-out=" + str(directory / "deployment.tfplan"))
    services_terraform(directory, executable, "apply", "-input=false", "-no-color", str(directory / "deployment.tfplan"))
    services = json.loads(services_terraform(directory, executable, "output", "-json", "acceptance", capture=True))
    services_ready(directory, services)
    write_json(directory / "readiness.json", {"passed": True, "resources": owned_resources(owner)})
    return services


def services_down(directory):
    """Destroy the services of the journal in directory and verify none of its owner's remain."""
    config = read_json(directory / "deployment.json")
    owner = config["owner"]
    before = owned_resources(owner)
    state = ""
    if (directory / "terraform.tfstate").exists():
        state = services_terraform(directory, config["terraform"], "state", "list", capture=True).strip()
        if state:
            verify_services_owner(directory, config)
            services_terraform(directory, config["terraform"], "destroy", "-input=false", "-auto-approve", "-no-color",
                               "-var-file=" + str(directory / "variables.tfvars.json"))
            state = services_terraform(directory, config["terraform"], "state", "list", capture=True).strip()
    after = owned_resources(owner)
    result = {"owner": owner, "before": before, "after": after, "emptyState": not state,
              "passed": not state and absent(after)}
    if result["passed"]:
        for relative in ("pki/gitea-key.pem", "deployment.tfplan", "terraform.tfstate.backup"):
            (directory / relative).unlink(missing_ok=True)
        result["privateInputsRemoved"] = True
    write_json(directory / "cleanup.json", result)
    if not result["passed"]:
        raise RuntimeError("Terraform lab cleanup could not verify absence; deployment journal retained")
    return result


def retain_services_diagnostics(directory):
    """Keep the services' Terraform log as evidence, with Gitea's key and every private key block redacted."""
    source = directory / "terraform.log"
    if not source.exists():
        return
    content = source.read_text()
    key = directory / "pki/gitea-key.pem"
    if key.exists():
        value = key.read_text()
        for representation in (value, json.dumps(value)[1:-1], base64.b64encode(value.encode()).decode()):
            content = content.replace(representation, "[redacted lab private key]")
    content = re.sub(r"-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----",
                  "[redacted lab private key]", content, flags=re.DOTALL)
    evidence = directory / "evidence"
    evidence.mkdir(mode=0o700, exist_ok=True)
    with open(evidence / "terraform.log", "w", opener=lambda name, flags: os.open(name, flags, 0o600)) as log:
        log.write(content)


class Lifecycle:
    """The run hooks for a managed cloud batch."""

    def __init__(self, args):
        self.args = args
        self.inputs = parse_inputs(getattr(args, "inputs", None))
        self.processes = Processes()
        definition(args.batch)

    def up(self, directory, owner):
        return up(directory, self.args.batch, self.args.terraform, self.args.lab, owner, self.inputs, self.processes,
                  getattr(self.args, "artifacts", None), getattr(self.args, "server_image", None))

    def down(self, directory):
        return down(directory)

    def environment(self, directory):
        return {"INFRAWEAVE_LAB_MANIFEST": str(directory / MANIFEST)}

    def diagnostics(self, directory):
        retain_diagnostics(directory)

    def record(self, directory, result):
        publish(directory, "result.json", result, read_json(directory / "deployment.json"))


def census(path):
    report = read_json(path)
    scenarios = [case for feature in report for case in feature.get("elements", []) if case.get("type") == "scenario"]
    steps = [step for case in scenarios for step in case.get("steps", [])]
    if not scenarios or not steps or any(not case.get("steps") for case in scenarios) or any(s.get("result", {}).get("status") != "passed" for s in steps):
        raise RuntimeError("Acceptance must execute nonempty scenarios with every step passed")
    return {"scenarios": len(scenarios), "steps": len(steps), "passed": True}


def terraform_version(executable):
    version = json.loads(output(executable, "version", "-json"))["terraform_version"]
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError("the control-plane Terraform must be an official stable release")
    return version


def stream_command(command, cwd, env, log):
    with subprocess.Popen(command, cwd=cwd, env=env, text=True, start_new_session=True,
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as process:
        try:
            for line in process.stdout:
                log.write(line)
                print(line, end="", flush=True)
            return process.wait()
        except BaseException:
            terminate_process_group(process)
            raise


def run(args):
    """Provision the batch for a new owner, run its scenarios through
    TestE2EFeatures against the manifest, and clean up on every exit.

    result.json records the revision, the selection, the census and the
    cleanup; a failure keeps the diagnostics and the journal.
    """
    directory = Path(args.directory).resolve()
    selected = definition(args.batch)
    features = args.features or selected["features"]
    feature_path = (REPO / "test/acceptance" / features).resolve()
    if not feature_path.is_relative_to(REPO / "test/acceptance/features") or not feature_path.exists():
        raise ValueError("acceptance features must exist under test/acceptance/features")
    owner = "iw-lab-" + uuid.uuid4().hex
    deployment = Lifecycle(args)
    result = {"suite": args.batch, "revision": output("git", "-C", str(REPO), "rev-parse", "HEAD"),
              "dirty": bool(output("git", "-C", str(REPO), "status", "--porcelain")), "passed": False,
              "terraformVersion": terraform_version(args.terraform)}
    try:
        deployment.up(directory, owner)
        evidence = directory / "evidence"
        coverage = directory / "coverage"
        evidence.mkdir(mode=0o700, exist_ok=True)
        coverage.mkdir()
        tags = selected["tags"]
        if args.tags:
            tags = "(" + tags + ") and (" + args.tags + ")" if tags else args.tags
        env = dict(os.environ, GOWORK="off", INFRAWEAVE_ACCEPT_REQUIRE_DOCKER="1", **deployment.environment(directory),
                   INFRAWEAVE_ACCEPT_PARTITION=selected["partition"], INFRAWEAVE_ACCEPT_TAGS=tags,
                   INFRAWEAVE_ACCEPT_FEATURES=features, INFRAWEAVE_ACCEPT_CUCUMBER=str(evidence / "cucumber.json"),
                   INFRAWEAVE_ACCEPT_OUT=str(evidence))
        env.pop("INFRAWEAVE_ACCEPT_BINARY", None)
        if args.fips:
            env.update(GOFIPS140="certified", GODEBUG="fips140=only")
        command = ["go", "test", "-v", "-count=1", "-run", "^TestE2EFeatures$", "-timeout=20m",
                   "-covermode=atomic", "-cover", "-coverpkg=github.com/weaveplatform/infraweave/...",
                   "./test/acceptance", "-args", "-test.gocoverdir=" + str(coverage)]
        result.update(features=features, tags=tags, partition=selected["partition"], fips=args.fips,
                      images=pins(), opa=output("go", "list", "-m", "-f", "{{.Version}}", "github.com/open-policy-agent/opa", cwd=REPO))
        with (evidence / "acceptance.log").open("w") as log:
            status = stream_command(command, cwd=REPO, env=env, log=log)
        if status:
            raise RuntimeError("Acceptance failed; complete evidence retained in " + str(evidence))
        result.update(census(evidence / "cucumber.json"))
    except BaseException as error:
        result["error"] = type(error).__name__ + ": " + str(error)
        if (directory / "deployment.json").exists() and read_json(directory / "deployment.json")["owner"] == owner:
            deployment.diagnostics(directory)
        raise
    finally:
        if (directory / "deployment.json").exists() and read_json(directory / "deployment.json")["owner"] == owner:
            try:
                result["cleanup"] = deployment.down(directory)
            except BaseException as error:
                result["passed"] = False
                result["cleanupError"] = type(error).__name__ + ": " + str(error)
                deployment.diagnostics(directory)
                raise
            finally:
                write_json(directory / "result.json", result)
                deployment.record(directory, result)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest="command", required=True)
    for verb in ("preflight", "run"):
        cmd = commands.add_parser(verb)
        cmd.add_argument("--batch", required=True)
        # One private operator inputs file per cloud, and the worker
        # artifacts and server image this run pins.
        cmd.add_argument("--inputs", action="append", metavar="CLOUD=PATH")
        cmd.add_argument("--artifacts", metavar="WORKER_ARTIFACTS_JSON")
        cmd.add_argument("--server-image", metavar="REPOSITORY@SHA256:DIGEST")
        if verb == "preflight":
            continue
        cmd.add_argument("--directory", required=True)
        cmd.add_argument("--terraform", default="terraform")
        # The Go lab, tools/infraweave-lab: it issues the services' TLS
        # fixture and hashes the platform's passwords.
        cmd.add_argument("--lab", default="infraweave-lab")
        cmd.add_argument("--tags")
        cmd.add_argument("--features")
        cmd.add_argument("--fips", action="store_true")
    cmd = commands.add_parser("down")
    cmd.add_argument("--directory", required=True)
    args = parser.parse_args()
    if args.command == "preflight":
        result, _configs, _definition, _release = preflight(args.batch, parse_inputs(args.inputs), args.artifacts,
                                                            args.server_image)
        print(json.dumps(result))
        if not result["passed"]:
            raise preflight_error(result)
        return
    if args.command == "run":
        result = run(args)
    else:
        directory = Path(args.directory).resolve()
        if read_json(directory / "deployment.json").get("kind") != "managed-cloud-workers":
            raise ValueError("the deployment journal in " + str(directory) + " is not a managed cloud batch's")
        result = down(directory)
    print(json.dumps(result))


if __name__ == "__main__":
    def terminated(signum, _frame):
        raise SystemExit(128 + signum)
    # SIGTERM becomes an exit, so cleanup's finally blocks run on cancellation.
    signal.signal(signal.SIGTERM, terminated)
    try:
        main()
    except (ValueError, RuntimeError, OSError, subprocess.CalledProcessError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
