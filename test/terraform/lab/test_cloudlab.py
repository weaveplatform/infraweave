"""Managed cloud batches must preflight, isolate owners and clean every cloud.

The lifecycle tests run the real Terraform executable against fixture
platform, cluster and deployment roots built from terraform_data, so init,
plan, apply, output, destroy and state readback are actual. Provider CLIs and
the Go lab, infraweave-lab, are replaced by recorded answers on PATH; the cluster API is a
real local TLS listener. Onboarding is replaced by a recorder here, since
test_onboard.py drives it against a real HTTPS platform and provider.
"""

import argparse
import base64
from contextlib import contextmanager, redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import cloudlab as cloud  # noqa: E402

TERRAFORM = shutil.which("terraform")
IDS = {
    "aws": {"account_id": "123456789012", "region": "eu-west-1"},
    "azure": {"tenant_id": "11111111-1111-1111-1111-111111111111", "subscription_id": "22222222-2222-2222-2222-222222222222",
              "location": "westeurope", "resource_group_name": "iw-lab-workers"},
    "google": {"project_id": "iw-lab-project", "project_number": "987654321", "location": "europe-west1"},
}
IMAGE = "ghcr.io/weaveplatform/fixture@sha256:" + "a" * 64
SERVER_IMAGE = "ghcr.io/weaveplatform/infraweave@sha256:" + "b" * 64
REVISION = "0123456789abcdef0123456789abcdef01234567"
DEPLOYMENT_FIXTURE = Path(__file__).resolve().parents[2] / "lab" / "deployment" / "testdata" / "manifest-cloud.json"
# worker-artifacts.json as worker-artifacts.yml publishes it; the fields
# besides cloud.ARTIFACT_KEYS never reach a stage.
ARTIFACTS = {"schema": 1, "kind": "worker-artifacts", "version": "0.0.0-main.0123456789ab", "revision": REVISION,
             "controller_image": IMAGE, "bootstrap_image": IMAGE, "platforms": ["linux/amd64", "linux/arm64"],
             "binaries": {}, "fips": {}, "runner_images": {"terraform": IMAGE},
             "chart": {"source": "oci://ghcr.io/weaveplatform/charts/infraweave-workers", "version": "0.0.0-main.0123456789ab",
                       "digest": "sha256:" + "c" * 64, "sha256": "sha256:" + "d" * 64},
             "signature": {"identity": "worker-artifacts.yml", "issuer": "https://token.actions.githubusercontent.com"}}
ACCOUNT_ID = "01JACC0VNTS000000000000000"

CLUSTER_ROOT = """
terraform {
  backend "local" {}
}
variable "ownership" {
  type = object({ owner = string, batch = string, expires_at = string, labels = map(string) })
}
variable "cloud" {
  type = object({ provider = string, identifiers = map(string) })
}
variable "cluster_id" { type = string }
variable "name" { type = string }
variable "endpoint" { type = string }
variable "ca_certificate" { type = string }
variable "fail" {
  type    = bool
  default = false
}
resource "terraform_data" "cluster" {
  input = { tags = { "io.infraweave.lab.owner" = var.ownership.owner } }
}
resource "terraform_data" "failure" {
  count      = var.fail ? 1 : 0
  depends_on = [terraform_data.cluster]
  provisioner "local-exec" {
    command = "exit 1"
  }
}
output "cluster" {
  value = {
    schema = 1, kind = "worker-cluster", owner = var.ownership.owner, batch = var.ownership.batch,
    provider = var.cloud.provider, id = var.cluster_id, name = var.name, endpoint = var.endpoint,
    ca_certificate = var.ca_certificate, owned = true,
    inventory = [{ kind = "cluster", id = var.cluster_id, scope = "region", owned = true,
                   owner = var.ownership.owner, lifecycle = "cluster" }]
  }
}
"""

PLATFORM_ROOT = """
terraform {
  backend "local" {}
}
variable "ownership" {
  type = object({ owner = string, batch = string, expires_at = string, labels = map(string) })
}
variable "provider_name" { type = string }
variable "domain_name" { type = string }
variable "operator_keys" { type = list(object({ id = string, secret_sha256 = string })) }
variable "idp" {
  type      = object({ client_id = string, client_secret = string, user_email = string, user_password_bcrypt = string })
  sensitive = true
}
variable "idp_image" { type = string }
variable "image" { type = string }
resource "terraform_data" "platform" {
  input = { tags = { "io.infraweave.lab.owner" = var.ownership.owner }, image = var.image, idp_image = var.idp_image }
}
output "platform" {
  value = {
    schema = 1, kind = "platform", provider = var.provider_name, owner = var.ownership.owner,
    batch = var.ownership.batch, public_url = "https://${var.domain_name}",
    idp = { issuer = "https://idp.${var.domain_name}" }
  }
}
output "inventory" {
  value = [{ kind = "platform", id = "platform/${var.ownership.owner}", scope = "region", owned = true,
             owner = var.ownership.owner, lifecycle = "deployment" }]
}
"""

DEPLOYMENT_ROOT = """
terraform {
  backend "local" {}
}
variable "ownership" {
  type = object({ owner = string, batch = string, expires_at = string, labels = map(string) })
}
variable "cloud" {
  type = object({ provider = string, identifiers = map(string) })
}
variable "cluster_stage" { type = any }
variable "cluster" { type = any }
variable "server" {
  type = object({ endpoint = string, tls = object({ system_roots = bool }) })
}
variable "pools" { type = any }
variable "module_revision" { type = string }
variable "artifacts" { type = any }
variable "reported_owner" {
  type    = string
  default = ""
}
resource "terraform_data" "installation" {
  input = { labels = { "io_infraweave_lab_owner" = var.ownership.owner } }
}
output "hosting" {
  value = {
    schema = 1, kind = "worker-hosting", batch = var.ownership.batch, expires_at = var.ownership.expires_at,
    owner = var.reported_owner != "" ? var.reported_owner : var.ownership.owner,
    cloud = var.cloud,
    cluster = { id = var.cluster_stage.id, name = var.cluster_stage.name, cluster_id = "lab-${var.cloud.provider}",
                kubernetes_version = "1.34", managed_profile = "fixture", owned = var.cluster_stage.owned,
                network_ids = ["network-1"] },
    namespace = { name = "iw-workers", uid = terraform_data.installation.id, owned = true },
    installation = { release_name = "infraweave-workers", chart_version = "0.1.0", chart_sha256 = sha256("chart"),
                     controller_service_account = "controller", run_service_account = "run", crds_owned = true },
    artifacts = { module_revision = var.module_revision, controller_image = var.artifacts.controller_image,
                  bootstrap_image = var.artifacts.bootstrap_image, runner_images = var.artifacts.runner_images },
    pools = [for pool in var.pools : { resource_name = pool.resource_name, resource_uid = "uid-${pool.resource_name}",
             mode = "Managed", requested_pool_id = null, capacity = pool.capacity, credentials_ref = "pool-credentials" }],
    resources = { controller = {} },
    inventory = [{ kind = "namespace", id = "namespace/iw-workers", scope = "cluster", owned = true,
                   owner = var.ownership.owner, lifecycle = "setup" }]
  }
}
"""

FAKE_CLI = """#!%s
import json, os, sys
argv = " ".join(sys.argv[1:])
name = os.path.basename(sys.argv[0])
with open(os.environ["FAKE_CLOUD_LOG"], "a") as log:
    log.write(name + " " + argv + "\\n")
if name == "kubectl":
    # Documents arrive on standard input, apart from the logged arguments.
    with open(os.environ["FAKE_CLOUD_LOG"] + ".stdin", "a") as documents:
        documents.write(sys.stdin.read() + "\\n")
with open(os.environ["FAKE_CLOUD"]) as rules:
    for rule in json.load(rules):
        if rule["cli"] == name and all(part in argv for part in rule["match"]):
            sys.stdout.write(rule.get("stdout", ""))
            sys.stderr.write(rule.get("stderr", ""))
            sys.exit(rule.get("exit", 0))
sys.stderr.write("unexpected command")
sys.exit(2)
""" % sys.executable


def shape(value):
    """The keys of every object in a JSON value, without the values."""
    if isinstance(value, dict):
        return {key: shape(item) for key, item in value.items()}
    if isinstance(value, list):
        return [shape(item) for item in value]
    return None


def answers(overrides=()):
    """Recorded provider answers for an authorized account with free quota."""
    rules = list(overrides) + [
        {"cli": "aws", "match": ["sts get-caller-identity"], "stdout": json.dumps({"Account": IDS["aws"]["account_id"]})},
        {"cli": "aws", "match": ["get-service-quota", "--service-code ec2"], "stdout": json.dumps({"Quota": {"Value": 64}})},
        {"cli": "aws", "match": ["get-service-quota", "--service-code eks"], "stdout": json.dumps({"Quota": {"Value": 100}})},
        {"cli": "aws", "match": ["eks list-clusters"], "stdout": json.dumps({"clusters": []})},
        {"cli": "aws", "match": ["eks describe-cluster"], "exit": 254,
         "stderr": "An error occurred (ResourceNotFoundException) when calling the DescribeCluster operation"},
        {"cli": "aws", "match": ["resourcegroupstaggingapi get-resources"], "stdout": json.dumps({"ResourceTagMappingList": []})},
        {"cli": "az", "match": ["account show"], "stdout": json.dumps({"tenantId": IDS["azure"]["tenant_id"],
                                                                       "id": IDS["azure"]["subscription_id"]})},
        {"cli": "az", "match": ["vm list-usage"], "stdout": json.dumps([{"name": {"value": "cores"}, "limit": "100",
                                                                          "currentValue": "4"}])},
        {"cli": "az", "match": ["aks show --subscription", "--resource-group", "--name"], "exit": 3, "stderr": "(ResourceNotFound) The Resource was not found."},
        {"cli": "az", "match": ["resource list"], "stdout": "[]"},
        {"cli": "az", "match": ["group list"], "stdout": "[]"},
        {"cli": "gcloud", "match": ["projects describe"], "stdout": json.dumps({"projectNumber": IDS["google"]["project_number"],
                                                                                 "lifecycleState": "ACTIVE"})},
        {"cli": "gcloud", "match": ["compute regions describe"], "stdout": json.dumps({"quotas": [
            {"metric": "CPUS", "limit": 72, "usage": 0}]})},
        {"cli": "gcloud", "match": ["container clusters describe"], "exit": 1, "stderr": "ERROR: (gcloud) NOT_FOUND"},
        {"cli": "gcloud", "match": ["asset search-all-resources"], "stdout": "[]"},
        {"cli": "kubectl", "match": ["apply --server-side"]},
        {"cli": "kubectl", "match": ["delete"]},
        {"cli": "kubectl", "match": ["get", "--ignore-not-found"], "stdout": ""},
        {"cli": "kubectl", "match": ["get namespace"], "stdout": "namespace/iw-workers\n"},
        {"cli": "infraweave-lab", "match": ["password hash --scheme pbkdf2"],
         "stdout": "$pbkdf2-sha256$i=600000$c2FsdA$aGFzaA\n"},
        {"cli": "infraweave-lab", "match": ["password hash --scheme bcrypt"], "stdout": "$2a$12$" + "a" * 53 + "\n"},
    ]
    return rules


def certificate(directory, name):
    subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
                    "-days", "1", "-subj", "/CN=" + name, "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", str(directory / (name + "-key.pem")), "-out", str(directory / (name + ".pem"))],
                   check=True, capture_output=True, timeout=30)
    return directory / (name + ".pem"), directory / (name + "-key.pem")


@contextmanager
def cluster_api(cert, key):
    """A real TLS listener standing in for a managed cluster's API endpoint."""
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(cert, key)
    server = socket.create_server(("127.0.0.1", 0))
    server.settimeout(0.1)
    stop = threading.Event()

    def serve():
        while not stop.is_set():
            try:
                connection, _address = server.accept()
            except (socket.timeout, OSError):
                continue
            connection.settimeout(5)
            try:
                with context.wrap_socket(connection, server_side=True):
                    pass
            except (ssl.SSLError, OSError):
                connection.close()

    worker = threading.Thread(target=serve, daemon=True)
    worker.start()
    try:
        yield "https://127.0.0.1:" + str(server.getsockname()[1])
    finally:
        stop.set()
        worker.join(timeout=2)
        server.close()


CONTROLLER = {"id": "01JABCDEFGHJKMNPQRSTVWXYZ0", "secret": "iwk_m4nagement-s3cr3t"}


class Lab:
    """A private workspace: fixture roots, recorded CLIs, inputs and a TLS cluster API."""

    def __init__(self, root, failing=(), reported_owner=None, onboarding=None):
        self.root = root
        self.roots = root / "roots"
        self.platform_roots = root / "platform-roots"
        for name in cloud.CLOUDS:
            path = self.platform_roots / name
            path.mkdir(parents=True)
            (path / "versions.tf").write_text(PLATFORM_ROOT)
            (path / ".terraform.lock.hcl").write_text("")
            for stage, source in (("cluster", CLUSTER_ROOT), ("deployment", DEPLOYMENT_ROOT)):
                path = self.roots / name / stage
                path.mkdir(parents=True)
                (path / "versions.tf").write_text(source)
                (path / ".terraform.lock.hcl").write_text("")
        self.bin = root / "bin"
        self.bin.mkdir()
        for name in ("aws", "az", "gcloud", "kubectl", "infraweave-lab"):
            (self.bin / name).write_text(FAKE_CLI)
            (self.bin / name).chmod(0o700)
        self.rules = root / "answers.json"
        self.calls = root / "calls.log"
        self.answer()
        self.cert, self.key = certificate(root, "cluster")
        self.failing, self.reported_owner = set(failing), reported_owner or {}
        # onboarding, when given, is the exception onboarding raises.
        self.onboarding, self.onboarded, self.offboarded = onboarding, [], []
        self.artifacts = root / "worker-artifacts.json"
        self.artifacts.write_text(json.dumps(ARTIFACTS))
        # read_release's arguments, as run passes them.
        self.release = {"artifacts": str(self.artifacts), "server_image": SERVER_IMAGE}
        # The committed batches each select every cloud; one-<cloud> selects a
        # single cloud, so a test can drive that cloud's stages alone.
        self.batches = root / "fixture-batches"
        shutil.copytree(cloud.BATCHES, self.batches)
        committed = cloud.read_json(cloud.BATCHES / "workers-aws.json")
        for name in cloud.CLOUDS:
            single = dict(committed, clouds=[name], bounds=dict(committed["bounds"], parallelism=1))
            single.pop("platform")
            cloud.write_json(self.batches / ("one-" + name + ".json"), single)

    def onboard(self, directory, platform, secrets, owner, journal=None, context=None, progress=None):
        progress("operator token")
        record = {"organization": "iwlab-" + owner[-10:], "account": "lab", "status": "creating"}
        journal(record)
        self.onboarded.append({"platform": platform, "secrets": secrets, "owner": owner})
        if self.onboarding:
            raise self.onboarding
        for name in ("controller", "admin"):
            with open(directory / (name + ".json"), "x", opener=lambda path, flags: os.open(path, flags, 0o600)) as output:
                json.dump(CONTROLLER, output)
        record.update(status="onboarded", keys={"controller": CONTROLLER["id"], "admin": CONTROLLER["id"]},
                      accountId=ACCOUNT_ID, space="lab")
        journal(record)
        return record

    def offboard(self, platform, secrets, record, context=None):
        self.offboarded.append({"platform": platform, "record": dict(record), "operator": secrets["operator"]["id"]})
        return {"organization": "absent"}

    def answer(self, overrides=()):
        self.rules.write_text(json.dumps(answers(overrides)))

    def inputs(self, clouds, endpoint, capacity=2, mode=0o600, setup=None, platform=None, **extra):
        """Each cloud's inputs; the platform cloud, by default the first, adds its platform section."""
        platform = platform or clouds[0]
        paths = []
        for name in clouds:
            path = self.root / (name + "-inputs.json")
            cluster = {"cluster_id": cloud.cluster_id(name, IDS[name], "lab-workers"), "name": "lab-workers",
                       "endpoint": endpoint, "ca_certificate": self.cert.read_text(), "fail": name in self.failing}
            deployment = {"cluster": {"mode": "create", "name": "lab-workers"},
                          "pools": [{"resource_name": "stable", "capacity": capacity}]}
            if name in self.reported_owner:
                deployment["reported_owner"] = self.reported_owner[name]
            deployment.update(extra)
            value = {"cloud": {"provider": name, "identifiers": IDS[name]}, "cluster": cluster, "deployment": deployment}
            if setup is not None:
                value["setup"] = setup
            if name == platform:
                value["platform"] = {"provider_name": name, "domain_name": name + ".lab.example.test"}
            path.write_text(json.dumps(value))
            path.chmod(mode)
            paths.append(name + "=" + str(path))
        return paths

    @contextmanager
    def active(self):
        environment = {"PATH": str(self.bin) + os.pathsep + os.environ["PATH"], "FAKE_CLOUD": str(self.rules),
                       "FAKE_CLOUD_LOG": str(self.calls)}
        with patch.dict(os.environ, environment), patch.object(cloud, "ROOTS", self.roots), \
                patch.object(cloud, "BATCHES", self.batches), \
                patch.object(cloud, "PLATFORM_ROOTS", self.platform_roots), \
                patch.object(cloud.onboarding, "onboard", side_effect=self.onboard), \
                patch.object(cloud.onboarding, "offboard", side_effect=self.offboard), \
                patch.object(cloud.onboarding, "wait_ready"):
            yield


def platform_up(directory, name, _executable, _lab, owner):
    directory.mkdir(mode=0o700)
    cloud.write_json(directory / "deployment.json", {"owner": owner})
    pki = directory / "pki"
    return {"schema": 1, "owner": owner, "suite": name,
            "postgres": {"container": "a" * 64, "dsn": "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"},
            "objectstore": {"container": "b" * 64, "endpoint": "http://127.0.0.1:9000"},
            "gitea": {"container": "c" * 64, "url": "https://127.0.0.1:3000", "caFile": str(pki / "gitea-ca.pem")}}


def arguments(directory, batch, inputs, release):
    return argparse.Namespace(directory=str(directory), batch=batch, terraform=TERRAFORM, lab="infraweave-lab",
                              features=None, tags=None, fips=False, inputs=inputs, **release)


def passing_report(_command, **kwargs):
    environment = kwargs["env"]
    manifest = cloud.read_json(Path(environment["INFRAWEAVE_LAB_MANIFEST"]))
    assert not any(key.startswith("INFRAWEAVE_LAB_") and key != "INFRAWEAVE_LAB_MANIFEST" for key in environment)
    assert environment["INFRAWEAVE_ACCEPT_PARTITION"] == "managed-cloud-workers"
    assert all(entry["owner"] == manifest["owner"] for entry in manifest["workers"])
    cloud.write_json(Path(environment["INFRAWEAVE_ACCEPT_CUCUMBER"]),
                   [{"elements": [{"type": "scenario", "steps": [{"result": {"status": "passed"}}]}]}])
    return 0


def states(directory, clouds):
    """Count the resources each stage's local state still records."""
    result = {}
    for name in clouds:
        for stage in cloud.STAGES:
            state = directory / "clouds" / name / stage / "terraform.tfstate"
            if state.exists():
                result[name + "/" + stage] = len(cloud.read_json(state)["resources"])
    return result


class CloudBatchTests(unittest.TestCase):
    def setUp(self):
        self.assertIsNotNone(TERRAFORM, "the lifecycle tests require the terraform executable on PATH")
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name).resolve()
        patcher = patch.object(cloud, "READBACK_INTERVAL", 0)
        patcher.start()
        self.addCleanup(patcher.stop)

    def tearDown(self):
        self.temporary.cleanup()

    def run_batch(self, workspace, batch, inputs, report=passing_report):
        directory = self.root / "batch"
        with workspace.active(), patch.object(cloud, "services_up", side_effect=platform_up), \
                patch.object(cloud, "services_down", return_value={"passed": True}) as platform_down, \
                patch.object(cloud, "output", return_value=REVISION), \
                patch.object(cloud, "terraform_version", return_value="1.17.2"), \
                patch.object(cloud, "stream_command", side_effect=report) as acceptance:
            try:
                return directory, cloud.run(arguments(directory, batch, inputs, workspace.release)), acceptance, platform_down
            except BaseException as error:  # noqa: BLE001 - the caller asserts on the failure
                return directory, error, acceptance, platform_down

    def test_definitions_are_immutable_and_bounded(self):
        for name in ("workers-aws", "workers-azure", "workers-google"):
            with self.subTest(batch=name):
                definition = cloud.definition(name)
                self.assertEqual(definition["clouds"], list(cloud.CLOUDS))
                self.assertEqual(definition["platform"], name.removeprefix("workers-"))
                self.assertEqual(definition["partition"], "managed-cloud-workers")
                self.assertRegex(definition["digest"], r"^[0-9a-f]{64}$")
                feature = cloud.REPO / "test/acceptance" / definition["features"]
                self.assertTrue(feature.is_file())
                self.assertIn("@managed-cloud-workers", feature.read_text().splitlines()[0])
        batches = self.root / "batches"
        batches.mkdir()
        valid = cloud.read_json(cloud.BATCHES / "workers-aws.json")
        for name, mutate in (("no-clouds", lambda d: [d.pop(key) for key in ("clouds", "bounds")]),
                             ("unbounded", lambda d: d["bounds"].update(vcpus=1000)),
                             ("missing-bound", lambda d: d["bounds"].pop("ttl_minutes")),
                             ("unknown-cloud", lambda d: d.update(clouds=["other"])),
                             ("duplicate-cloud", lambda d: d.update(clouds=["aws", "aws"])),
                             ("parallelism", lambda d: d.update(clouds=["aws"])),
                             ("boolean-bound", lambda d: d["bounds"].update(parallelism=True)),
                             ("extra-key", lambda d: d.update(region="eu-west-1")),
                             ("foreign-platform", lambda d: d.update(platform="other")),
                             ("unnamed-platform", lambda d: d.pop("platform"))):
            with self.subTest(definition=name):
                candidate = json.loads(json.dumps(valid))
                mutate(candidate)
                cloud.write_json(batches / (name + ".json"), candidate)
                with patch.object(cloud, "BATCHES", batches), self.assertRaises(ValueError):
                    cloud.definition(name)

    def test_services_variables_are_the_services_roots(self):
        directory = self.root / "platform"
        with patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 0)) as issued, \
                patch.object(cloud, "services_terraform", side_effect=RuntimeError("init stopped")), \
                self.assertRaisesRegex(RuntimeError, "init stopped"):
            cloud.services_up(directory, "workers-aws", TERRAFORM, "infraweave-lab", "iw-lab-owned")
        issued.assert_called_once_with(["infraweave-lab", "tls", "issue", "--directory", str(directory / "pki")],
                                       check=True, timeout=30)
        declared = set(re.findall(r'^variable "(\w+)"', (cloud.SERVICES_ROOT / "main.tf").read_text(), re.M))
        variables = cloud.read_json(directory / "variables.tfvars.json")
        self.assertLessEqual(set(variables), declared)
        self.assertEqual(variables["suite"], "workers-aws")
        self.assertEqual(cloud.read_json(directory / "deployment.json")["suite"], "workers-aws")

    def test_run_refuses_a_suite_without_clouds(self):
        (self.root / "batches").mkdir()
        cloud.write_json(self.root / "batches/policies.json", {"partition": "", "tags": "@policies", "features": "features"})
        with patch.object(cloud, "BATCHES", self.root / "batches"), \
                self.assertRaisesRegex(ValueError, "policies is not a managed cloud batch definition"):
            cloud.run(arguments(self.root / "batch", "policies", [], {}))
        self.assertFalse((self.root / "batch").exists())

    def test_the_command_line_runs_and_cleans_cloud_batches_only(self):
        with patch("sys.argv", ["cloudlab.py", "run", "--batch", "workers-aws", "--fips", "--directory", "/run",
                                "--lab", "/bin/infraweave-lab", "--inputs", "aws=/aws.json", "--artifacts", "/artifacts.json",
                                "--server-image", SERVER_IMAGE]), \
                patch.object(cloud, "run", return_value={"passed": True}) as run, redirect_stdout(io.StringIO()):
            cloud.main()
        args = run.call_args.args[0]
        self.assertEqual((args.batch, args.directory, args.lab, args.terraform, args.fips, args.inputs, args.artifacts,
                          args.server_image, args.tags, args.features),
                         ("workers-aws", "/run", "/bin/infraweave-lab", "terraform", True, ["aws=/aws.json"],
                          "/artifacts.json", SERVER_IMAGE, None, None))
        local = self.root / "local"
        local.mkdir()
        cloud.write_json(local / "deployment.json",
                         {"schema": 1, "owner": "iw-lab-local", "suite": "policies", "terraform": "terraform"})
        with patch("sys.argv", ["cloudlab.py", "down", "--directory", str(local)]), \
                patch.object(cloud, "down") as down, self.assertRaisesRegex(ValueError, "not a managed cloud batch"):
            cloud.main()
        down.assert_not_called()

    def test_inputs_are_private_explicit_and_secret_free(self):
        workspace = Lab(self.root)
        bounds = cloud.definition("workers-aws")["bounds"]
        path = Path(workspace.inputs(["aws"], "https://127.0.0.1:1")[0].split("=", 1)[1])
        self.assertEqual(cloud.read_inputs("aws", path, bounds, platform=True)["cloud"]["identifiers"], IDS["aws"])
        original = json.loads(path.read_text())
        for name, mutate, message in (
                ("readable", None, "private"),
                ("key", lambda d: d["deployment"].update(token="-----BEGIN EC PRIVATE KEY-----"), "private key"),
                ("provider", lambda d: d["cloud"].update(provider="google"), "another cloud"),
                ("identifier", lambda d: d["cloud"]["identifiers"].update(account_id="12"), "account_id"),
                ("discovery", lambda d: d["cloud"]["identifiers"].pop("region"), "exactly"),
                ("reserved", lambda d: d["cluster"].update(ownership={}), "coordinator"),
                ("server", lambda d: d["deployment"].update(server={}), "coordinator variables server"),
                ("module-revision", lambda d: d["deployment"].update(module_revision=REVISION),
                 "coordinator variables module_revision"),
                ("artifacts", lambda d: d["deployment"].update(artifacts=ARTIFACTS), "coordinator variables artifacts"),
                ("managed-account", lambda d: d["deployment"]["pools"][0].update(mode="Managed", account=ACCOUNT_ID),
                 "Managed pool may not set account"),
                ("managed-space", lambda d: d["deployment"]["pools"][0].update(mode="Managed", space="lab"),
                 "Managed pool may not set space"),
                ("platform-reserved", lambda d: d["platform"].update(idp={}), "coordinator"),
                ("platform-image", lambda d: d["platform"].update(image=SERVER_IMAGE), "coordinator variables image"),
                ("platform-shape", lambda d: d.update(platform=[]), "object"),
                ("platform-missing", lambda d: d.pop("platform"), "exactly"),
                ("mode", lambda d: d["deployment"]["cluster"].update(mode="adopt"), "create or existing"),
                ("existing", lambda d: d["deployment"]["cluster"].update(existing_id="arn"), "existing_id"),
                ("capacity", lambda d: d["deployment"]["pools"][0].update(capacity=5), "batch bound"),
                ("unbounded", lambda d: d["deployment"]["pools"][0].pop("capacity"), "explicit capacity")):
            with self.subTest(case=name):
                candidate = json.loads(json.dumps(original))
                if mutate:
                    mutate(candidate)
                path.write_text(json.dumps(candidate))
                path.chmod(0o644 if mutate is None else 0o600)
                with self.assertRaisesRegex(ValueError, message):
                    cloud.read_inputs("aws", path, bounds, platform=True)
        # An Existing pool names its own account and space.
        existing = json.loads(json.dumps(original))
        existing["deployment"]["pools"][0].update(mode="Existing", account=ACCOUNT_ID, space="lab")
        path.write_text(json.dumps(existing))
        self.assertEqual(cloud.read_inputs("aws", path, bounds, platform=True)["deployment"]["pools"][0]["space"], "lab")
        # Another cloud's platform section is dropped unread, with or without one.
        path.write_text(json.dumps(original))
        self.assertNotIn("platform", cloud.read_inputs("aws", path, bounds))
        without = json.loads(json.dumps(original))
        without.pop("platform")
        path.write_text(json.dumps(without))
        self.assertNotIn("platform", cloud.read_inputs("aws", path, bounds))
        without["platform"] = {"idp": {}}
        path.write_text(json.dumps(without))
        self.assertNotIn("platform", cloud.read_inputs("aws", path, bounds))
        with self.assertRaisesRegex(ValueError, "no private inputs"):
            cloud.read_inputs("aws", None, bounds)
        for value in (["aws"], ["aws=relative.json"], ["other=/x"], ["aws=/a", "aws=/b"]):
            with self.assertRaises(ValueError):
                cloud.parse_inputs(value)

    def test_release_pins_the_checkout_and_the_published_artifacts(self):
        workspace = Lab(self.root)
        with patch.object(cloud, "output", return_value=REVISION) as git:
            release = cloud.read_release(**workspace.release)
        git.assert_called_once_with("git", "-C", str(cloud.REPO), "rev-parse", "HEAD")
        self.assertEqual(release["module_revision"], REVISION)
        self.assertEqual(release["image"], SERVER_IMAGE)
        self.assertEqual(release["artifacts"], {key: ARTIFACTS[key] for key in cloud.ARTIFACT_KEYS})
        for name, mutate, image, message in (
                ("no artifacts", None, SERVER_IMAGE, "no --artifacts"),
                ("unreadable", "missing", SERVER_IMAGE, "not a readable"),
                ("kind", lambda d: d.update(kind="server-image"), SERVER_IMAGE, "schema 1"),
                ("revision", lambda d: d.update(revision="main"), SERVER_IMAGE, "revision"),
                ("runners", lambda d: d.update(runner_images={}), SERVER_IMAGE, "runner_images"),
                ("tag", lambda d: d.update(controller_image="ghcr.io/weaveplatform/infraweave-worker:latest"),
                 SERVER_IMAGE, "immutable"),
                ("chart", lambda d: d["chart"].pop("digest"), SERVER_IMAGE, "chart must have exactly"),
                ("chart source", lambda d: d["chart"].update(source="https://ghcr.io/charts"), SERVER_IMAGE, "chart source"),
                ("no server image", lambda d: None, None, "no --server-image"),
                ("server tag", lambda d: None, "ghcr.io/weaveplatform/infraweave:latest", "--server-image")):
            with self.subTest(case=name):
                path = None
                if mutate == "missing":
                    path = str(self.root / "missing.json")
                elif mutate:
                    candidate = json.loads(json.dumps(ARTIFACTS))
                    mutate(candidate)
                    path = str(self.root / "candidate.json")
                    Path(path).write_text(json.dumps(candidate))
                with patch.object(cloud, "output", return_value=REVISION), self.assertRaisesRegex(ValueError, message):
                    cloud.read_release(path, image)
        with patch.object(cloud, "output", return_value="dirty"), self.assertRaisesRegex(ValueError, "HEAD commit"):
            cloud.read_release(**workspace.release)
        with patch.object(cloud, "output", side_effect=subprocess.CalledProcessError(128, "git")), \
                self.assertRaisesRegex(ValueError, "HEAD commit could not be read"):
            cloud.read_release(**workspace.release)

    def test_preflight_reports_every_required_cloud_and_never_skips(self):
        workspace = Lab(self.root)
        inputs = cloud.parse_inputs(workspace.inputs(["aws", "azure"], "https://127.0.0.1:1"))
        workspace.answer([
            {"cli": "aws", "match": ["sts get-caller-identity"], "stdout": json.dumps({"Account": "210987654321"})},
            {"cli": "az", "match": ["vm list-usage"], "stdout": json.dumps([{"name": {"value": "cores"}, "limit": "10",
                                                                              "currentValue": "4"}])},
            {"cli": "gcloud", "match": ["projects describe"], "exit": 1, "stderr": "PERMISSION_DENIED"},
        ])
        shutil.rmtree(workspace.roots / "google" / "deployment")
        with workspace.active():
            review, configs, _definition, _release = cloud.preflight("workers-aws", inputs)
        self.assertFalse(review["passed"])
        self.assertEqual(configs, {})
        self.assertIn("different account", " ".join(review["clouds"]["aws"]["problems"]))
        self.assertIn("vCPU quota headroom", " ".join(review["clouds"]["azure"]["problems"]))
        google = " ".join(review["clouds"]["google"]["problems"])
        self.assertIn("deployment", google)
        self.assertIn("no private inputs", google)
        self.assertEqual(review["release"]["problems"], ["no --artifacts worker-artifacts.json was supplied"])
        self.assertNotIn(IDS["aws"]["account_id"], json.dumps(review))
        message = str(cloud.preflight_error(review))
        for name in ("release", "aws", "azure", "google"):
            self.assertIn(name + ":", message)
        # Preflight reads identity and quota only; nothing can mutate.
        for call in workspace.calls.read_text().splitlines():
            self.assertRegex(call, r" (sts get-caller-identity|account show|vm list-usage|service-quotas|eks list-clusters)")

    def test_preflight_detects_missing_credentials_quota_and_inaccessible_clusters(self):
        workspace = Lab(self.root)
        cases = (
            ("missing CLI login", [{"cli": "aws", "match": ["sts"], "exit": 255, "stderr": "Unable to locate credentials"}],
             "credentials are missing"),
            ("cluster quota", [{"cli": "aws", "match": ["eks list-clusters"], "stdout": json.dumps({"clusters": ["x"] * 100})}],
             "cluster quota"),
            ("quota denied", [{"cli": "aws", "match": ["--service-code ec2"], "exit": 254, "stderr": "AccessDenied"}],
             "quota could not be read"),
            ("inaccessible cluster", [{"cli": "aws", "match": ["eks describe-cluster"], "exit": 254, "stderr": "AccessDenied"}],
             "inaccessible"),
            ("cluster not ready", [{"cli": "aws", "match": ["eks describe-cluster"],
                                    "stdout": json.dumps({"cluster": {"status": "CREATING"}})}], "not accessible and ready"),
        )
        for name, overrides, message in cases:
            with self.subTest(case=name):
                existing = name.endswith("cluster") or name == "cluster not ready"
                extra = {"cluster": {"mode": "existing", "name": "lab-workers", "existing_id": "arn"}} if existing else {}
                inputs = cloud.parse_inputs(workspace.inputs(["aws"], "https://127.0.0.1:1", **extra))
                workspace.answer(overrides)
                with workspace.active():
                    review, _configs, _definition, _release = cloud.preflight("one-aws", inputs, **workspace.release)
                self.assertFalse(review["passed"])
                self.assertIn(message, " ".join(review["clouds"]["aws"]["problems"]))
        workspace.answer([{"cli": "aws", "match": ["eks describe-cluster"],
                           "stdout": json.dumps({"cluster": {"status": "ACTIVE"}})}])
        inputs = cloud.parse_inputs(workspace.inputs(["aws"], "https://127.0.0.1:1", cluster={
            "mode": "existing", "name": "lab-workers", "existing_id": "arn"}))
        with workspace.active():
            self.assertTrue(cloud.preflight("one-aws", inputs, **workspace.release)[0]["passed"])
            self.assertFalse(cloud.preflight("one-aws", {}, **workspace.release)[0]["passed"])
            self.assertFalse(cloud.preflight("one-aws", inputs)[0]["passed"])

    def test_cloud_batch_applies_runs_and_verifies_absence_with_real_terraform(self):
        workspace = Lab(self.root)
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            inputs = workspace.inputs(cloud.CLOUDS, endpoint)
            directory, result, acceptance, platform_down = self.run_batch(workspace, "workers-aws", inputs)
        self.assertIsInstance(result, dict, result)
        self.assertTrue(result["passed"])
        acceptance.assert_called_once()
        platform_down.assert_called_once_with(directory / "platform")
        journal = cloud.read_json(directory / "deployment.json")
        self.assertEqual(journal["kind"], "managed-cloud-workers")
        self.assertEqual(journal["definitionSHA256"], cloud.definition("workers-aws")["digest"])
        manifest = cloud.read_json(directory / cloud.MANIFEST)
        self.assertEqual(oct((directory / cloud.MANIFEST).stat().st_mode & 0o777), oct(0o600))
        self.assertEqual([entry["provider"] for entry in manifest["workers"]], list(cloud.CLOUDS))
        self.assertEqual(manifest["platform"]["keyFiles"], {"admin": str(directory / "onboarding" / "admin.json")})
        self.assertEqual(manifest["platform"]["caFile"], str(directory / "platform" / "pki" / "gitea-ca.pem"))
        self.assertFalse((directory / "platform" / cloud.MANIFEST).exists())
        # test/deps decodes this fixture; a manifest of another shape would
        # fail the acceptance suite's first scenario.
        self.assertEqual(shape(manifest), shape(cloud.read_json(DEPLOYMENT_FIXTURE)))
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertTrue(cleanup["passed"] and cleanup["privateInputsRemoved"])
        for name in cloud.CLOUDS:
            outcome = cleanup["clouds"][name]
            self.assertEqual(outcome["stages"]["deployment"]["state"], "destroyed")
            self.assertEqual({item["outcome"] for item in outcome["readback"]["inventory"]}, {"absent"})
            self.assertEqual({check["outcome"] for check in outcome["readback"]["checks"]}, {"absent"})
            for stage in cloud.STAGES:
                stage_directory = directory / "clouds" / name / stage
                self.assertEqual(stage_directory.stat().st_mode & 0o777, 0o700)
                for private in cloud.PRIVATE_FILES:
                    self.assertFalse((stage_directory / private).exists())
        self.assertEqual(set(states(directory, cloud.CLOUDS).values()), {0})
        self.assertEqual((directory / "deployment.json").stat().st_mode & 0o777, 0o600)
        self.assertTrue(cloud.read_json(directory / "evidence/result.json")["passed"])
        published = "".join(path.read_text() for path in (directory / "evidence").iterdir())
        # The cleanup inventory names each cluster by an ID that embeds its account.
        self.assertIn("arn:aws:eks:eu-west-1:[account_id]:cluster/lab-workers", published)
        for name, values in IDS.items():
            for key in cloud.REDACTED:
                if key in values:
                    self.assertNotIn(values[key], published)
        # One platform, on aws, hosts every cloud's pools and is onboarded and
        # offboarded once; its stage is destroyed after every deployment.
        self.assertEqual([call["platform"]["public_url"] for call in workspace.onboarded], ["https://aws.lab.example.test"])
        self.assertEqual(len(workspace.offboarded), 1)
        self.assertEqual(manifest["platform"]["provider"], "aws")
        self.assertEqual(manifest["platform"]["publicUrl"], "https://aws.lab.example.test")
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["platform"]["state"], "destroyed")
        self.assertEqual(cleanup["clouds"]["aws"]["offboarding"], {"organization": "absent"})
        self.assertNotIn("platform", cleanup["clouds"]["azure"]["stages"])
        self.assertEqual(len(cloud.read_json(directory / "clouds/aws/platform/terraform.tfstate")["resources"]), 0)
        for private in cloud.PRIVATE_FILES:
            self.assertFalse((directory / "clouds/aws/platform" / private).exists())
        self.assertEqual(list((directory / "onboarding").iterdir()), [])
        self.assertIn({"kind": "platform", "id": "platform/" + journal["owner"], "owned": True, "lifecycle": "deployment",
                       "outcome": "absent"}, cleanup["clouds"]["aws"]["readback"]["inventory"])
        # The generated credentials never reach the journal or the evidence.
        generated = workspace.onboarded[0]["secrets"]
        private = [generated["operator"]["secret"], generated["break_glass"]["password"], generated["idp"]["client_secret"],
                   generated["idp"]["user_password"]]
        self.assertTrue(all(len(value) >= 32 for value in private))
        self.assertRegex(generated["operator"]["id"], cloud.ULID.pattern)
        for value in private:
            self.assertNotIn(value, published)
            self.assertNotIn(value, (directory / "deployment.json").read_text())
            self.assertNotIn(value, workspace.calls.read_text())
        # A repeated teardown needs neither the removed variables nor the plans.
        with workspace.active():
            again = cloud.down(directory)
        self.assertTrue(again["passed"])
        self.assertEqual(again["clouds"]["aws"]["stages"]["cluster"]["state"], "empty")
        self.assertEqual(again["clouds"]["aws"]["stages"]["platform"]["state"], "empty")
        self.assertEqual(again["clouds"]["aws"]["offboarding"], {"state": "offboarded"})

    def test_deployments_register_with_the_platform_through_the_minted_key(self):
        workspace = Lab(self.root)
        with cluster_api(workspace.cert, workspace.key) as endpoint, \
                patch.object(cloud, "apply_stage", wraps=cloud.apply_stage) as staged:
            directory, result, _acceptance, _down = self.run_batch(workspace, "one-aws",
                                                                  self.setup_inputs(workspace, endpoint))
        self.assertIsInstance(result, dict, result)
        self.assertEqual([call.args[2] for call in staged.call_args_list], ["platform", "cluster", "deployment"])
        config = staged.call_args_list[2].args[4]
        self.assertEqual(config["deployment"]["server"], {"endpoint": "https://aws.lab.example.test",
                                                          "tls": {"system_roots": True}})
        # Each Managed pool serves the onboarded account's top space, and the
        # stages pin this checkout, its published worker artifacts and the
        # server image.
        self.assertEqual([(pool["account"], pool["space"]) for pool in config["deployment"]["pools"]],
                         [(ACCOUNT_ID, "lab")])
        self.assertEqual(config["deployment"]["module_revision"], REVISION)
        self.assertEqual(config["deployment"]["artifacts"], {key: ARTIFACTS[key] for key in cloud.ARTIFACT_KEYS})
        self.assertEqual(staged.call_args_list[0].kwargs["variables"]["image"], SERVER_IMAGE)
        review = cloud.read_json(directory / "evidence/review.json")
        self.assertEqual(review["release"], {"problems": [], "moduleRevision": REVISION, "artifactsRevision": REVISION,
                                             "serverImage": SERVER_IMAGE})
        self.assertEqual(config["setup"]["management_credentials"], str(directory / "onboarding/controller.json"))
        calls = workspace.calls.read_text()
        # The Go lab hashes both passwords from standard input alone.
        self.assertIn("infraweave-lab password hash --scheme pbkdf2", calls)
        self.assertIn("infraweave-lab password hash --scheme bcrypt", calls)
        self.assertNotIn(workspace.onboarded[0]["secrets"]["break_glass"]["password"], calls)

    def test_platform_variables_carry_hashes_and_the_pinned_identity_provider(self):
        secrets = {"operator": {"id": "01JABCDEFGHJKMNPQRSTVWXYZ0", "secret": "operator-secret"},
                   "idp": {"client_id": "infraweave-lab", "client_secret": "c" * 43, "user_email": cloud.LAB_USER,
                           "user_password": "user-password", "user_password_bcrypt": "$2a$12$hash"}}
        journal = {"owner": "iw-lab-owner", "suite": "workers-aws", "expiresAt": "2026-01-01T00:00:00Z"}
        variables = cloud.platform_variables({"platform": {"domain_name": "lab.example.test"}}, journal, secrets,
                                             SERVER_IMAGE)
        self.assertEqual(variables["image"], SERVER_IMAGE)
        self.assertEqual(variables["operator_keys"], [{"id": "01JABCDEFGHJKMNPQRSTVWXYZ0",
                                                        "secret_sha256": __import__("hashlib").sha256(b"operator-secret").hexdigest()}])
        self.assertNotIn("user_password", variables["idp"])
        self.assertEqual(variables["idp_image"], cloud.pinned_image("ImageDex"))
        self.assertEqual(variables["domain_name"], "lab.example.test")
        for output, message in (({"schema": 1, "kind": "platform", "provider": "azure", "owner": "iw-lab-owner",
                                  "batch": "workers-aws"}, "another"),
                                ({"schema": 1, "kind": "platform", "provider": "aws", "owner": "iw-lab-owner",
                                  "batch": "workers-aws", "public_url": "http://lab", "idp": {"issuer": "https://idp"}},
                                 "public_url")):
            with self.assertRaisesRegex(ValueError, message):
                cloud.validate_platform("aws", output, journal)

    def test_a_failed_hash_names_no_password(self):
        with patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 1, "", "boom")):
            with self.assertRaises(RuntimeError) as raised:
                cloud.hash_password("infraweave-lab", "bcrypt", "s3cret-password")
        self.assertNotIn("s3cret", str(raised.exception))
        with self.assertRaisesRegex(RuntimeError, "could not hash"):
            cloud.hash_password(str(self.root / "missing"), "bcrypt", "s3cret-password")

    def test_failed_onboarding_still_offboards_and_destroys_the_platform(self):
        workspace = Lab(self.root, onboarding=RuntimeError("account claim answered 409"))
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            directory, error, acceptance, _down = self.run_batch(workspace, "one-aws",
                                                                 workspace.inputs(["aws"], endpoint))
        self.assertIsInstance(error, RuntimeError)
        self.assertIn("account claim", str(error))
        acceptance.assert_not_called()
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertTrue(cleanup["passed"], cleanup)
        self.assertEqual(len(workspace.offboarded), 1)
        self.assertEqual(workspace.offboarded[0]["record"]["status"], "creating")
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["platform"]["state"], "destroyed")
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["cluster"]["state"], "never-applied")

    def test_failed_offboarding_destroys_the_platform_and_fails_the_batch(self):
        workspace = Lab(self.root)
        directory = self.root / "owned"
        with cluster_api(workspace.cert, workspace.key) as endpoint, workspace.active(), \
                patch.object(cloud, "services_up", side_effect=platform_up), patch.object(cloud, "services_down", return_value={"passed": True}):
            cloud.up(directory, "one-aws", TERRAFORM, "infraweave-lab", "iw-lab-owned",
                     cloud.parse_inputs(workspace.inputs(["aws"], endpoint)), **workspace.release)
            with patch.object(cloud.onboarding, "offboard", side_effect=RuntimeError("organization delete answered 503")):
                with self.assertRaisesRegex(RuntimeError, "could not verify absence"):
                    cloud.down(directory)
            failed = cloud.read_json(directory / "cleanup.json")["clouds"]["aws"]
            self.assertFalse(failed["passed"])
            self.assertIn("503", failed["offboarding"]["error"])
            self.assertEqual(failed["stages"]["platform"]["state"], "destroyed")
            # The secrets stay for a retry, which offboards.
            self.assertTrue((directory / "clouds/aws/platform/secrets.json").exists())
            self.assertTrue(cloud.down(directory)["passed"])
        self.assertEqual(len(workspace.offboarded), 1)

    def setup_inputs(self, workspace, endpoint, name="aws"):
        return workspace.inputs(
            [name], endpoint, setup={},
            namespace={"name": "iw-workers", "setup_owned": True},
            management_credentials_ref={"name": "management", "id_key": "id", "secret_key": "secret"},
            pools=[{"resource_name": "stable", "mode": "Managed", "capacity": 2, "credentials_ref": "stable-credentials"}])

    def test_setup_creates_and_removes_the_namespace_and_secrets_between_the_stages(self):
        workspace = Lab(self.root)
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            directory, result, acceptance, _down = self.run_batch(workspace, "one-aws",
                                                                  self.setup_inputs(workspace, endpoint))
        self.assertIsInstance(result, dict, result)
        self.assertTrue(result["passed"])
        acceptance.assert_called_once()
        calls = workspace.calls.read_text()
        documents = Path(str(workspace.calls) + ".stdin").read_text()
        applies = [line for line in calls.splitlines() if line.startswith("kubectl") and " apply " in line]
        self.assertEqual(len(applies), 3)
        self.assertTrue(all(line.endswith("-f -") for line in applies))
        # Values travel only on standard input, base64-encoded as a Secret's data.
        self.assertNotIn("m4nagement", calls)
        self.assertIn(base64.b64encode(b"iwk_m4nagement-s3cr3t").decode(), documents)
        self.assertIn('"kind": "Namespace"', documents)
        self.assertIn(base64.b64encode(b"-----BEGIN EC PRIVATE KEY-----").decode()[:20], documents)
        self.assertIn("kubectl --kubeconfig", calls)
        self.assertRegex(calls, r"kubectl .* delete namespace iw-workers")
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertEqual(cleanup["clouds"]["aws"]["setup"], {"state": "removed", "namespace": "iw-workers",
                                                             "namespaceOwned": True, "secrets": 2})
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["cluster"]["state"], "destroyed")
        setup = directory / "clouds/aws/setup"
        self.assertEqual(setup.stat().st_mode & 0o777, 0o700)
        self.assertEqual(list((setup / "keys").iterdir()), [])
        kubeconfig = (setup / "kubeconfig").read_text()
        self.assertIn("get-token", kubeconfig)
        self.assertNotIn("m4nagement", kubeconfig)
        self.assertEqual(cloud.read_json(directory / "deployment.json")["clouds"]["aws"]["setup"]["status"], "removed")
        published = "".join(path.read_text() for path in (directory / "evidence").iterdir())
        self.assertNotIn("m4nagement", published)

    def test_aks_setup_reaches_the_cluster_through_an_entra_id_token(self):
        workspace = Lab(self.root)
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            directory, result, acceptance, _down = self.run_batch(workspace, "one-azure",
                                                                  self.setup_inputs(workspace, endpoint, "azure"))
        self.assertIsInstance(result, dict, result)
        self.assertTrue(result["passed"])
        acceptance.assert_called_once()
        calls = workspace.calls.read_text()
        documents = Path(str(workspace.calls) + ".stdin").read_text()
        applies = [line for line in calls.splitlines() if line.startswith("kubectl") and " apply " in line]
        self.assertEqual(len(applies), 3)
        self.assertTrue(all(line.endswith("-f -") for line in applies))
        self.assertNotIn("m4nagement", calls)
        self.assertIn(base64.b64encode(b"iwk_m4nagement-s3cr3t").decode(), documents)
        # The cluster has no local account: kubectl authenticates with a
        # token for the AKS server application, minted per call from the
        # Azure CLI's sign-in, and trusts only the cluster stage's CA.
        kubeconfig = json.loads((directory / "clouds/azure/setup/kubeconfig").read_text())
        user = kubeconfig["users"][0]["user"]["exec"]
        self.assertEqual(user["command"], "kubelogin")
        self.assertEqual(user["args"], ["get-token", "--login", "azurecli", "--server-id", cloud.AKS_SERVER_ID])
        self.assertEqual(user["interactiveMode"], "Never")
        self.assertNotIn("token", kubeconfig["users"][0]["user"])
        self.assertEqual(base64.b64decode(kubeconfig["clusters"][0]["cluster"]["certificate-authority-data"]).decode(),
                         workspace.cert.read_text())
        self.assertNotIn(IDS["azure"]["subscription_id"], json.dumps(kubeconfig))
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertEqual(cleanup["clouds"]["azure"]["setup"], {"state": "removed", "namespace": "iw-workers",
                                                               "namespaceOwned": True, "secrets": 2})
        self.assertEqual(cleanup["clouds"]["azure"]["stages"]["cluster"]["state"], "destroyed")
        published = "".join(path.read_text() for path in (directory / "evidence").iterdir())
        self.assertNotIn("m4nagement", published)
        self.assertNotIn(IDS["azure"]["subscription_id"], published)

    def test_unverified_setup_removal_keeps_the_cluster_for_a_retry(self):
        workspace = Lab(self.root)
        workspace.answer([{"cli": "kubectl", "match": ["delete"], "exit": 1, "stderr": "Unable to connect"}])
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            directory, error, _acceptance, _down = self.run_batch(workspace, "one-aws",
                                                                 self.setup_inputs(workspace, endpoint))
        self.assertIsInstance(error, RuntimeError)
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertFalse(cleanup["passed"])
        self.assertIn("could not be deleted", cleanup["clouds"]["aws"]["error"])
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["deployment"]["state"], "destroyed")
        self.assertNotIn("cluster", cleanup["clouds"]["aws"]["stages"])
        self.assertGreater(states(directory, ["aws"])["aws/cluster"], 0)
        workspace.answer()
        with workspace.active():
            again = cloud.down(directory)
        self.assertTrue(again["passed"])
        self.assertEqual(again["clouds"]["aws"]["setup"]["state"], "removed")
        self.assertEqual(again["clouds"]["aws"]["stages"]["cluster"]["state"], "destroyed")

    def test_a_failed_apply_names_terraforms_error_and_prints_its_progress(self):
        workspace = Lab(self.root, failing=["google"])
        printed = io.StringIO()
        with cluster_api(workspace.cert, workspace.key) as endpoint, redirect_stderr(printed):
            directory, error, _acceptance, _down = self.run_batch(workspace, "one-google",
                                                                 workspace.inputs(["google"], endpoint))
        self.assertIsInstance(error, RuntimeError)
        result = cloud.read_json(directory / "result.json")
        self.assertIn("Terraform apply failed in google cluster: local-exec provisioner error", result["error"])
        output = printed.getvalue()
        for line in ("google   cluster: apply (bound ", "google   cluster apply failed after ",
                     "::group::google cluster apply: Terraform log excerpt", "google   failed: RuntimeError: Terraform apply",
                     "batch    cleanup: google", "google   cleanup passed"):
            self.assertIn(line, output)
        self.assertRegex(output, r"\[\+\d\d:\d\d:\d\d\] batch    one-google: preflight passed")
        for value in IDS["google"].values():
            self.assertNotIn(value, output)

    def test_a_long_terraform_run_reports_what_it_is_doing(self):
        log = self.root / "terraform.log"
        log.write_text("module.workers.helm_release.workers: Still creating... [10s elapsed]\n")
        printed = io.StringIO()
        process = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(0.6)"])
        with patch.object(cloud, "HEARTBEAT_SECONDS", 0.2), redirect_stderr(printed):
            cloud.heartbeat(process, 30, time.monotonic(), "azure", "deployment apply", log)
        self.assertIn("azure    deployment apply still running after ", printed.getvalue())
        self.assertIn("(module.workers.helm_release.workers: still creating)", printed.getvalue())
        process = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(5)"])
        with patch.object(cloud, "HEARTBEAT_SECONDS", 0.1), redirect_stderr(io.StringIO()), \
                self.assertRaises(subprocess.TimeoutExpired):
            cloud.heartbeat(process, 0.3, time.monotonic(), "azure", "deployment apply", log)
        process.kill()
        process.wait()

    def test_a_namespace_that_will_not_go_is_explained_and_the_cluster_is_read(self):
        workspace = Lab(self.root)
        account = IDS["aws"]["account_id"]
        workspace.answer([
            {"cli": "kubectl", "match": ["delete"], "exit": 1, "stderr": "timed out waiting for the condition"},
            {"cli": "kubectl", "match": ["get namespace iw-workers -o jsonpath={range .status.conditions"],
             "stdout": "Some content in the namespace has finalizers remaining: workers.infraweave.io/release in 1 "
                       "resource instances; "},
            {"cli": "kubectl", "match": ["get pods --namespace iw-workers -o name"], "stdout": "pod/controller-0\n"},
            {"cli": "kubectl", "match": ["logs pod/controller-0", "--previous"], "exit": 1, "stderr": "no previous"},
            {"cli": "kubectl", "match": ["logs pod/controller-0"],
             "stdout": "level=error msg=\"pool bind refused\" account=" + account + "\n"},
            {"cli": "kubectl", "match": ["get deployments,replicasets"],
             "stdout": "NAME READY STATUS\npod/controller-0 0/1 CrashLoopBackOff\n"},
            {"cli": "kubectl", "match": ["get events"], "stdout": "LAST SEEN TYPE REASON\n1m Warning BackOff\n"},
        ])
        printed = io.StringIO()
        with cluster_api(workspace.cert, workspace.key) as endpoint, redirect_stderr(printed):
            directory, error, _acceptance, _down = self.run_batch(workspace, "one-aws",
                                                                 self.setup_inputs(workspace, endpoint))
        self.assertIsInstance(error, RuntimeError)
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertIn("finalizers remaining: workers.infraweave.io/release", cleanup["clouds"]["aws"]["error"])
        evidence = (directory / "evidence/aws-kubernetes-cleanup.log").read_text()
        self.assertIn("==== nodes", evidence)
        self.assertIn("pool bind refused", evidence)
        self.assertNotIn(account, evidence)
        output = printed.getvalue()
        self.assertIn("::group::aws Kubernetes cleanup diagnostics: namespace iw-workers", output)
        self.assertIn("CrashLoopBackOff", output)
        # The job log itself carries each controller's last log lines and
        # every pool's conditions, so a run cancelled before its evidence
        # uploads still shows why a pool never became ready.
        self.assertIn("-- pod/controller-0 log, last 40 lines", output)
        self.assertIn("pool bind refused", output)
        self.assertIn("-- worker pool conditions", output)
        self.assertNotIn(account, output)
        # Secrets are listed by name and label, never read.
        calls = workspace.calls.read_text().splitlines()
        for call in calls:
            if call.startswith("kubectl") and " get secret" in call:
                self.assertRegex(call, r"-o (name|custom-columns=)")
        self.assertFalse([call for call in calls if " secrets," in call or ",secrets" in call])

    def test_a_terminating_namespace_reports_what_holds_it_until_it_goes(self):
        calls = iter([
            subprocess.CompletedProcess([], 0, "", ""),
            subprocess.CompletedProcess([], 0, "namespace/iw-workers\n", ""),
            subprocess.CompletedProcess([], 0, "namespace/iw-workers\n", ""),
            subprocess.CompletedProcess([], 0, "", ""),
        ])
        clock = (31 * n for n in range(100))
        printed = io.StringIO()
        with patch.object(cloud, "kubectl", side_effect=lambda *a, **k: next(calls)), \
                patch.object(cloud, "namespace_blockers", return_value="finalizers remaining: workers.infraweave.io/pool"), \
                patch.object(cloud.time, "monotonic", side_effect=lambda: next(clock)), \
                patch.object(cloud.time, "sleep"), redirect_stderr(printed):
            cloud.await_namespace_deletion(Path("kubeconfig"), "azure", "iw-workers", 600)
        output = printed.getvalue()
        self.assertIn("azure    setup: namespace iw-workers still terminating after 1m02s: finalizers remaining", output)
        self.assertIn("azure    setup: namespace iw-workers deleted in", output)

    def test_a_namespace_held_past_the_bound_names_its_blockers(self):
        held = subprocess.CompletedProcess([], 0, "namespace/iw-workers\n", "")
        calls = iter([subprocess.CompletedProcess([], 0, "", "")] + [held] * 5)
        clock = (400 * n for n in range(100))
        with patch.object(cloud, "kubectl", side_effect=lambda *a, **k: next(calls)), \
                patch.object(cloud, "namespace_blockers", return_value="finalizers remaining: workers.infraweave.io/pool"), \
                patch.object(cloud.time, "monotonic", side_effect=lambda: next(clock)), \
                patch.object(cloud.time, "sleep"), redirect_stderr(io.StringIO()), \
                self.assertRaisesRegex(RuntimeError, "could not be deleted within 10m00s: finalizers remaining"):
            cloud.await_namespace_deletion(Path("kubeconfig"), "azure", "iw-workers", 600)

    def test_gke_setup_authenticates_through_the_gke_plugin_without_a_stored_token(self):
        workspace = Lab(self.root)
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            directory, result, acceptance, _down = self.run_batch(workspace, "one-google",
                                                                  self.setup_inputs(workspace, endpoint, "google"))
        self.assertIsInstance(result, dict, result)
        self.assertTrue(result["passed"])
        acceptance.assert_called_once()
        kubeconfig = json.loads((directory / "clouds/google/setup/kubeconfig").read_text())
        self.assertEqual(kubeconfig["users"][0]["user"], {"exec": {
            "apiVersion": "client.authentication.k8s.io/v1beta1", "command": "gke-gcloud-auth-plugin", "args": [],
            "provideClusterInfo": True, "interactiveMode": "Never"}})
        self.assertEqual(base64.b64decode(kubeconfig["clusters"][0]["cluster"]["certificate-authority-data"]).decode(),
                         workspace.cert.read_text())
        calls = workspace.calls.read_text()
        self.assertNotIn("m4nagement", calls)
        self.assertRegex(calls, r"kubectl .* delete namespace iw-workers")
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertEqual(cleanup["clouds"]["google"]["setup"]["state"], "removed")
        self.assertEqual(cleanup["clouds"]["google"]["stages"]["cluster"]["state"], "destroyed")
        published = "".join(path.read_text() for path in (directory / "evidence").iterdir())
        self.assertNotIn("m4nagement", published)

    def test_unlabelled_google_resources_are_described_until_absent(self):
        workspace = Lab(self.root)
        ids = IDS["google"]
        project, region = "projects/" + ids["project_id"], ids["location"]
        cluster = project + "/locations/" + region + "/clusters/lab-workers"
        inventory = [
            {"kind": "container:node-pool", "id": cluster + "/nodePools/workers", "owned": True, "lifecycle": "cluster"},
            {"kind": "compute:network", "id": project + "/global/networks/lab-workers", "owned": True, "lifecycle": "cluster"},
            {"kind": "compute:subnetwork", "id": project + "/regions/" + region + "/subnetworks/lab-workers", "owned": True,
             "lifecycle": "cluster"},
            {"kind": "compute:router", "id": project + "/regions/" + region + "/routers/lab-workers", "owned": True,
             "lifecycle": "cluster"},
            {"kind": "compute:network", "id": project + "/global/networks/shared", "owned": False, "lifecycle": "external"},
        ]
        journal = {"owner": "iw-lab-owned", "clouds": {"google": {
            "identifiers": ids, "cluster": {"name": "lab-workers", "owned": True}, "inventory": inventory}}}
        missing = {"exit": 1, "stderr": "ERROR: (gcloud.compute.networks.describe) Could not fetch resource:\n"
                                        " - The resource 'x' was not found"}
        with workspace.active():
            workspace.answer([{"cli": "gcloud", "match": ["compute routers describe lab-workers", "--region " + region],
                               "stdout": "{}"},
                              dict(missing, cli="gcloud", match=["compute networks describe lab-workers"]),
                              dict(missing, cli="gcloud", match=["compute networks subnets describe lab-workers"]),
                              {"cli": "gcloud", "match": ["container node-pools describe workers", "--cluster lab-workers",
                                                          "--location " + region], "exit": 1,
                               "stderr": "ERROR: (gcloud.container.node-pools.describe) ResponseError: code=404, "
                                         "message=Not found: node pool"}])
            remaining = cloud.readback("google", journal, deadline=0)
            self.assertFalse(remaining["passed"])
            self.assertIn({"check": "unlabelled", "outcome": "present", "remaining": 1}, remaining["checks"])
            self.assertEqual([item["outcome"] for item in remaining["inventory"]],
                             ["absent", "absent", "absent", "present", "borrowed"])
            # The shared network is borrowed, so it is never described.
            self.assertNotIn("describe shared", workspace.calls.read_text())
            workspace.answer([{"cli": "gcloud", "match": ["compute routers describe"], "exit": 1,
                               "stderr": "ERROR: (gcloud.compute.routers.describe) PERMISSION_DENIED"}])
            unknown = cloud.readback("google", journal, deadline=0)
            self.assertFalse(unknown["passed"])
            self.assertEqual(unknown["checks"][-1]["outcome"], "unknown")
            workspace.answer([dict(missing, cli="gcloud", match=["compute", "describe lab-workers"]),
                              dict(missing, cli="gcloud", match=["node-pools describe workers"])])
            self.assertTrue(cloud.readback("google", journal, deadline=0)["passed"])
            foreign = dict(inventory[1], id="projects/another-project/global/networks/lab-workers")
            journal["clouds"]["google"]["inventory"] = [foreign]
            self.assertEqual(cloud.readback("google", journal, deadline=0)["checks"][-1]["outcome"], "unknown")

    def test_setup_inputs_name_only_private_files_for_the_secrets_they_create(self):
        workspace = Lab(self.root)
        bounds = cloud.definition("workers-aws")["bounds"]
        path = Path(self.setup_inputs(workspace, "https://127.0.0.1:1")[0].split("=", 1)[1])
        self.assertIn("setup", cloud.read_inputs("aws", path, bounds, platform=True))
        original = json.loads(path.read_text())
        public = {"resource_name": "public", "mode": "Public", "capacity": 1, "credentials_ref": "public-credentials"}
        for name, mutate, message in (
                ("supplied-controller", lambda d: d["setup"].update(management_credentials="/m.json"),
                 "only pool_credentials"),
                ("unknown", lambda d: d["setup"].update(kubeconfig="/k"), "only"),
                ("relative", lambda d: (d["deployment"]["pools"].append(public),
                                        d["setup"].update(pool_credentials={"public": "p.json"})), "absolute"),
                ("managed-file", lambda d: d["setup"].update(pool_credentials={"stable": "/p.json"}), "Existing and Public"),
                ("namespace", lambda d: d["deployment"].pop("namespace"), "setup_owned")):
            with self.subTest(case=name):
                candidate = json.loads(json.dumps(original))
                mutate(candidate)
                path.write_text(json.dumps(candidate))
                with self.assertRaisesRegex(ValueError, message):
                    cloud.read_inputs("aws", path, bounds, platform=True)
        candidate = json.loads(json.dumps(original))
        candidate["cloud"] = {"provider": "azure", "identifiers": IDS["azure"]}
        path.write_text(json.dumps(candidate))
        self.assertIn("setup", cloud.read_inputs("azure", path, bounds, platform=True))
        candidate["cloud"] = {"provider": "google", "identifiers": IDS["google"]}
        path.write_text(json.dumps(candidate))
        self.assertIn("setup", cloud.read_inputs("google", path, bounds, platform=True))
        with self.assertRaisesRegex(ValueError, "ships with its cloud delivery"):
            cloud.read_setup("other", candidate)
        loose = self.root / "loose.json"
        loose.write_text(json.dumps({"id": "x", "secret": "y"}))
        loose.chmod(0o644)
        with self.assertRaisesRegex(ValueError, "private"):
            cloud.read_private(loose, "management")

    def test_one_clouds_failed_apply_still_cleans_every_owned_cloud(self):
        workspace = Lab(self.root, failing=["google"])
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            inputs = workspace.inputs(cloud.CLOUDS, endpoint)
            directory, error, acceptance, _down = self.run_batch(workspace, "workers-aws", inputs)
        self.assertIsInstance(error, RuntimeError)
        self.assertIn("google", str(error))
        acceptance.assert_not_called()
        result = cloud.read_json(directory / "result.json")
        self.assertFalse(result["passed"])
        self.assertIn("google: RuntimeError: Terraform apply failed", result["error"])
        cleanup = cloud.read_json(directory / "cleanup.json")
        self.assertTrue(cleanup["passed"])
        self.assertEqual(cleanup["clouds"]["google"]["stages"]["deployment"]["state"], "never-applied")
        self.assertEqual(cleanup["clouds"]["google"]["stages"]["cluster"]["state"], "destroyed")
        self.assertEqual(cleanup["clouds"]["aws"]["stages"]["deployment"]["state"], "destroyed")
        self.assertEqual(set(states(directory, cloud.CLOUDS).values()), {0})
        self.assertIn("local-exec", (directory / "evidence/google-cluster-terraform.log").read_text())

    def test_hosting_manifest_mismatch_fails_before_any_scenario(self):
        workspace = Lab(self.root, reported_owner={"aws": "iw-lab-another-owner"})
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            inputs = workspace.inputs(["aws"], endpoint)
            directory, error, acceptance, _down = self.run_batch(workspace, "one-aws", inputs)
        self.assertIsInstance(error, RuntimeError)
        self.assertIn("ownership differs", str(error))
        acceptance.assert_not_called()
        self.assertFalse((directory / cloud.MANIFEST).exists())
        self.assertTrue(cloud.read_json(directory / "cleanup.json")["passed"])
        self.assertEqual(set(states(directory, ["aws"]).values()), {0})

    def test_untrusted_cluster_api_is_never_attached(self):
        workspace = Lab(self.root)
        other, _key = certificate(self.root, "other")
        with cluster_api(workspace.cert, workspace.key) as endpoint:
            cloud.reach("aws", endpoint, workspace.cert.read_text(), time.monotonic() + 5)
            with self.assertRaisesRegex(ValueError, "TLS identity"):
                cloud.reach("aws", endpoint, other.read_text(), time.monotonic() + 5)
            inputs = workspace.inputs(["aws"], endpoint)
            payload = json.loads(Path(inputs[0].split("=", 1)[1]).read_text())
            payload["cluster"]["ca_certificate"] = other.read_text()
            Path(inputs[0].split("=", 1)[1]).write_text(json.dumps(payload))
            directory, error, acceptance, _down = self.run_batch(workspace, "one-aws", inputs)
        self.assertIn("TLS identity", str(error))
        acceptance.assert_not_called()
        self.assertTrue(cloud.read_json(directory / "cleanup.json")["passed"])
        with socket.create_server(("127.0.0.1", 0)) as closed:
            port = closed.getsockname()[1]
        with self.assertRaisesRegex(RuntimeError, "unreachable"):
            cloud.reach("aws", "https://127.0.0.1:" + str(port), workspace.cert.read_text(), time.monotonic())

    def test_foreign_journal_cannot_destroy_and_owner_cleanup_still_succeeds(self):
        workspace = Lab(self.root)
        directory = self.root / "owned"
        with cluster_api(workspace.cert, workspace.key) as endpoint, workspace.active(), \
                patch.object(cloud, "services_up", side_effect=platform_up), patch.object(cloud, "services_down", return_value={"passed": True}):
            inputs = cloud.parse_inputs(workspace.inputs(["aws"], endpoint))
            cloud.up(directory, "one-aws", TERRAFORM, "infraweave-lab", "iw-lab-owned", inputs, **workspace.release)
            with self.assertRaises(FileExistsError):
                cloud.up(directory, "one-aws", TERRAFORM, "infraweave-lab", "iw-lab-adopter", inputs, **workspace.release)
            journal = cloud.read_json(directory / "deployment.json")
            cloud.write_json(directory / "deployment.json", dict(journal, owner="iw-lab-foreign"))
            with self.assertRaisesRegex(RuntimeError, "could not verify absence"):
                cloud.down(directory)
            refused = cloud.read_json(directory / "cleanup.json")
            self.assertIn("refusing destroy", refused["clouds"]["aws"]["error"])
            self.assertEqual(states(directory, ["aws"]), {"aws/deployment": 1, "aws/cluster": 1})
            self.assertTrue((directory / "clouds/aws/cluster/variables.tfvars.json").exists())
            cloud.write_json(directory / "deployment.json", journal)
            self.assertTrue(cloud.down(directory)["passed"])
        self.assertEqual(set(states(directory, ["aws"]).values()), {0})

    def test_unknown_or_remaining_cloud_resources_are_never_reported_absent(self):
        workspace = Lab(self.root)
        directory = self.root / "owned"
        with cluster_api(workspace.cert, workspace.key) as endpoint, workspace.active(), \
                patch.object(cloud, "services_up", side_effect=platform_up), patch.object(cloud, "services_down", return_value={"passed": True}):
            inputs = cloud.parse_inputs(workspace.inputs(["azure"], endpoint))
            cloud.up(directory, "one-azure", TERRAFORM, "infraweave-lab", "iw-lab-owned", inputs, **workspace.release)
            workspace.answer([{"cli": "az", "match": ["resource list"], "exit": 1, "stderr": "AuthorizationFailed"}])
            with self.assertRaisesRegex(RuntimeError, "could not verify absence"):
                cloud.down(directory)
            unknown = cloud.read_json(directory / "cleanup.json")["clouds"]["azure"]["readback"]
            self.assertEqual(unknown["checks"][-1]["outcome"], "unknown")
            # State is empty, but the private journal and inputs stay for a retry.
            self.assertTrue((directory / "clouds/azure/deployment/variables.tfvars.json").exists())
            cluster = cloud.cluster_id("azure", IDS["azure"], "lab-workers")
            workspace.answer([{"cli": "az", "match": ["resource list"], "stdout": json.dumps([{"id": cluster}])}])
            remaining = cloud.readback("azure", cloud.read_json(directory / "deployment.json"), deadline=0)
            self.assertFalse(remaining["passed"])
            self.assertEqual(remaining["checks"][0], {"check": "owner-search", "outcome": "present", "remaining": 1})
            self.assertEqual({item["kind"]: item["outcome"] for item in remaining["inventory"]},
                             {"cluster": "present", "namespace": "absent", "platform": "absent"})
            workspace.answer()
            self.assertTrue(cloud.down(directory)["passed"])
        self.assertFalse((directory / "clouds/azure/deployment/variables.tfvars.json").exists())

    def test_aws_owner_search_reads_back_what_the_tag_search_still_lists(self):
        arn = "arn:aws:{}:eu-west-1:123456789012:{}".format
        listed = [arn("ecs", "cluster/iwlab-gone"), arn("ecs", "cluster/iwlab-live"),
                  arn("ecs", "task-definition/iwlab-idp:1"), arn("ecs", "service/iwlab-gone/infraweave"),
                  arn("ecs", "service/iwlab-live/dex"), arn("kms", "key/pending"), arn("kms", "key/missing"),
                  arn("ec2", "natgateway/nat-deleted"), arn("ec2", "vpc-endpoint/vpce-missing"),
                  arn("ec2", "security-group-rule/sgr-missing"), arn("ec2", "vpc/vpc-live"),
                  arn("s3", "bucket-without-a-type")]
        workspace = Lab(self.root)
        workspace.answer([
            {"cli": "aws", "match": ["resourcegroupstaggingapi get-resources"],
             "stdout": json.dumps({"ResourceTagMappingList": [{"ResourceARN": a} for a in listed]})},
            {"cli": "aws", "match": ["describe-clusters", "iwlab-gone"],
             "stdout": json.dumps({"clusters": [{"status": "INACTIVE"}]})},
            {"cli": "aws", "match": ["describe-clusters", "iwlab-live"],
             "stdout": json.dumps({"clusters": [{"status": "ACTIVE"}]})},
            {"cli": "aws", "match": ["describe-services", "service/iwlab-gone/infraweave"],
             "stdout": json.dumps({"services": [{"status": "INACTIVE"}], "failures": []})},
            {"cli": "aws", "match": ["describe-services", "service/iwlab-live/dex"],
             "stdout": json.dumps({"services": [{"status": "ACTIVE"}], "failures": []})},
            {"cli": "aws", "match": ["describe-task-definition"],
             "stdout": json.dumps({"taskDefinition": {"status": "INACTIVE"}})},
            {"cli": "aws", "match": ["describe-key", "key/pending"],
             "stdout": json.dumps({"KeyMetadata": {"KeyState": "PendingDeletion"}})},
            {"cli": "aws", "match": ["describe-key", "key/missing"], "exit": 254,
             "stderr": "An error occurred (NotFoundException) when calling the DescribeKey operation"},
            {"cli": "aws", "match": ["describe-nat-gateways"],
             "stdout": json.dumps({"NatGateways": [{"State": "deleted"}]})},
            {"cli": "aws", "match": ["describe-vpc-endpoints"], "exit": 254,
             "stderr": "An error occurred (InvalidVpcEndpointId.NotFound)"},
            {"cli": "aws", "match": ["describe-security-group-rules"], "exit": 254,
             "stderr": "An error occurred (InvalidSecurityGroupRuleId.NotFound)"},
        ])
        with workspace.active():
            self.assertEqual(cloud.owner_search("aws", IDS["aws"], "iw-lab-owner"),
                             [arn("ecs", "cluster/iwlab-live"), arn("ecs", "service/iwlab-live/dex"),
                              arn("ec2", "vpc/vpc-live"),
                              arn("s3", "bucket-without-a-type")])
            workspace.answer([
                {"cli": "aws", "match": ["resourcegroupstaggingapi get-resources"],
                 "stdout": json.dumps({"ResourceTagMappingList": [{"ResourceARN": arn("kms", "key/refused")}]})},
                {"cli": "aws", "match": ["describe-key"], "exit": 254, "stderr": "AccessDeniedException"},
            ])
            with self.assertRaisesRegex(cloud.Unavailable, "aws kms key readback was refused"):
                cloud.owner_search("aws", IDS["aws"], "iw-lab-owner")

    def test_aks_readback_names_the_cluster_by_subscription_group_and_name(self):
        workspace = Lab(self.root)
        with workspace.active():
            self.assertEqual(cloud.cluster_state("azure", IDS["azure"], "lab-workers"), "absent")
            with self.assertRaisesRegex(cloud.Unavailable, "not an AKS resource ID"):
                cloud.cluster_state("azure", IDS["azure"], "lab-workers", "arn")

    def test_interruption_stops_owned_terraform_and_refuses_new_commands(self):
        processes = cloud.Processes()
        process = processes.start([sys.executable, "-c", "import time; time.sleep(60)"])
        try:
            processes.cancel()
            self.assertEqual(process.wait(timeout=5), -signal.SIGTERM)
            with self.assertRaisesRegex(RuntimeError, "interrupted"):
                processes.start([sys.executable, "-c", "pass"])
        finally:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=5)

    def test_existing_directory_is_never_adopted_or_cleaned(self):
        workspace = Lab(self.root)
        directory = self.root / "batch"
        directory.mkdir()
        journal = {"owner": "iw-lab-another-invocation", "kind": "managed-cloud-workers"}
        cloud.write_json(directory / "deployment.json", journal)
        inputs = workspace.inputs(["aws"], "https://127.0.0.1:1")
        directory, error, acceptance, platform_down = self.run_batch(workspace, "one-aws", inputs)
        self.assertIsInstance(error, FileExistsError)
        acceptance.assert_not_called()
        platform_down.assert_not_called()
        self.assertEqual(cloud.read_json(directory / "deployment.json"), journal)
        self.assertFalse((directory / "result.json").exists())


if __name__ == "__main__":
    unittest.main()
