"""labctl.py, cloudlab.py and Go's internal/devtools/lab/journal read each
other's journals.

The fixtures in internal/devtools/lab/journal/testdata hold one journal of
each kind as each implementation writes it: labctl-local.json by labctl's
write_json and labctl-cloud.json by cloudlab.Journal here, journal-*.json by
the Go package, whose tests compare its output with them and read these.
Neither side can change the format alone.
"""

import json
from pathlib import Path
import shutil
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import cloudlab as cloud  # noqa: E402
import labctl as lab  # noqa: E402

FIXTURES = lab.REPO / "internal/devtools/lab/journal/testdata"
OWNER = "iw-lab-0123456789abcdef0123456789abcdef"
IDS = {
    "aws": {"account_id": "123456789012", "region": "eu-west-1"},
    "azure": {"tenant_id": "11111111-1111-1111-1111-111111111111", "subscription_id": "22222222-2222-2222-2222-222222222222",
              "location": "westeurope", "resource_group_name": "iw-lab-workers"},
    "google": {"project_id": "iw-lab-project", "project_number": "987654321", "location": "europe-west1"},
}
CLUSTER_ID = "arn:aws:eks:eu-west-1:123456789012:cluster/lab-workers"


def local_journal():
    """The journal labctl.up writes."""
    return {"schema": 1, "owner": OWNER, "suite": "policies", "terraform": "terraform"}


def cloud_journal(directory):
    """The journal cloudlab.up starts, after the platform and aws's cluster stage."""
    journal = cloud.Journal(directory, {
        "schema": 1, "kind": "managed-cloud-workers", "owner": OWNER, "suite": "workers-multicloud", "terraform": "terraform",
        "definitionSHA256": "ab" * 32, "parallelism": 3, "cleanupSeconds": 3600, "expiresAt": "2026-12-02T12:00:00Z",
        "platform": "aws",
        "clouds": {name: {"root": "/lab/test/terraform/cloud/workers/" + name,
                          "stages": {stage: "pending" for stage in (("platform",) if name == "aws" else ()) + cloud.STAGES},
                          "identifiers": IDS[name], "cluster": {"name": "lab-workers", "owned": True},
                          "inventory": []} for name in cloud.CLOUDS}})
    journal.stage("aws", "platform", "applied")
    journal.record("aws", onboarding={"organization": "lab", "account": "lab-account"})
    journal.stage("aws", "cluster", "applied", cluster={"id": CLUSTER_ID, "name": "lab-workers", "owned": True},
                  inventory=[{"kind": "cluster", "id": CLUSTER_ID, "scope": "eu-west-1", "owned": True, "owner": OWNER,
                              "lifecycle": "cluster"}])
    return journal.value


class JournalTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)

    def test_python_writes_the_fixtures_go_reads(self):
        lab.write_json(self.root / "deployment.json", local_journal())
        self.assertEqual((self.root / "deployment.json").read_text(), (FIXTURES / "labctl-local.json").read_text())
        cloud_journal(self.root)
        self.assertEqual((self.root / "deployment.json").read_text(), (FIXTURES / "labctl-cloud.json").read_text())

    def test_labctl_down_cleans_a_local_run_from_a_go_journal(self):
        shutil.copy(FIXTURES / "journal-local.json", self.root / "deployment.json")
        self.assertEqual(lab.read_json(self.root / "deployment.json"), local_journal())
        empty = {"containers": [], "volumes": [], "networks": []}
        with patch.object(lab, "owned_resources", return_value=empty) as owned, patch("sys.argv", [
                "labctl.py", "down", "--directory", str(self.root)]), patch("builtins.print"):
            lab.main()
        owned.assert_called_with(OWNER)
        self.assertEqual(lab.read_json(self.root / "cleanup.json")["owner"], OWNER)

    def test_cloudlab_down_cleans_a_cloud_run_from_a_go_journal(self):
        (self.root / "python").mkdir()
        expected = cloud_journal(self.root / "python")
        shutil.copy(FIXTURES / "journal-cloud.json", self.root / "deployment.json")
        self.assertEqual(cloud.read_json(self.root / "deployment.json"), expected)
        cleaned = []

        def cleanup_cloud(_directory, name, journal, read_back=True):
            cleaned.append((name, read_back, journal))
            return {"passed": True, "inventory": [entry["id"] for entry in journal["clouds"][name]["inventory"]]}

        with patch.object(cloud, "cleanup_cloud", side_effect=cleanup_cloud), \
                patch.object(cloud, "teardown_platform", side_effect=lambda _d, _c, _j, outcome: outcome), \
                patch("sys.argv", ["cloudlab.py", "down", "--directory", str(self.root)]), patch("builtins.print"), \
                patch("sys.stderr"):
            cloud.main()
        self.assertEqual(sorted((name, read_back) for name, read_back, _ in cleaned),
                         [("aws", False), ("azure", True), ("google", True)])
        self.assertTrue(all(journal == expected for _, _, journal in cleaned))
        published = (self.root / "evidence/cleanup.json").read_text()
        self.assertIn("arn:aws:eks:eu-west-1:[account_id]:cluster/lab-workers", published)
        self.assertNotIn(IDS["aws"]["account_id"], published)
        self.assertTrue(json.loads(published)["passed"])


if __name__ == "__main__":
    unittest.main()
