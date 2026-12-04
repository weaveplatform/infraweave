import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

from job_timings import duration, jobs_of, main, markdown, seconds


def job(name, conclusion, created, started=None, completed=None, status="completed"):
    return {"name": name, "status": status, "conclusion": conclusion,
            "created_at": created, "started_at": started, "completed_at": completed}


class JobTimingsTest(unittest.TestCase):
    def setUp(self):
        self.jobs = [
            job("unit (ubuntu-latest)", "success", "2026-12-03T10:00:10Z", "2026-12-03T10:00:40Z", "2026-12-03T10:12:40Z"),
            job("plan", "success", "2026-12-03T10:00:00Z", "2026-12-03T10:00:05Z", "2026-12-03T10:00:09Z"),
            job("lab-suite", "skipped", "2026-12-03T10:00:10Z", "2026-12-03T10:00:10Z", "2026-12-03T10:00:10Z"),
            job("timings", None, "2026-12-03T11:00:00Z", "2026-12-03T12:00:03Z", None, status="in_progress"),
        ]

    def test_each_job_has_its_wait_and_run_time(self):
        out = markdown(self.jobs)
        self.assertIn("| plan | success | 5s | 4s |", out)
        self.assertIn("| unit (ubuntu-latest) | success | 30s | 12m 0s |", out)
        self.assertIn("| lab-suite | skipped | – | – |", out)
        self.assertIn("| timings | in_progress | 1h 0m 3s | – |", out)
        self.assertLess(out.index("| plan "), out.index("| unit "))
        self.assertIn("3 of 4 jobs took a runner; the longest wait was 1h 0m 3s, and the finished jobs ran for 12m 4s in all.", out)

    def test_a_run_with_no_jobs_has_an_empty_table(self):
        self.assertIn("0 of 0 jobs took a runner; the longest wait was –", markdown([]))

    def test_inputs_are_a_response_its_pages_or_jobs(self):
        self.assertEqual(len(jobs_of({"jobs": self.jobs})), 4)
        self.assertEqual(len(jobs_of([{"jobs": self.jobs[:2]}, {"jobs": self.jobs[2:]}])), 4)
        self.assertEqual(len(jobs_of(self.jobs)), 4)

    def test_times(self):
        self.assertIsNone(seconds(None, "2026-12-03T10:00:00Z"))
        self.assertEqual(seconds("2026-12-03T10:00:05Z", "2026-12-03T10:00:00Z"), 0)
        self.assertEqual(duration(7), "7s")
        self.assertEqual(duration(None), "–")

    def test_main_reads_a_file_or_standard_input(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "jobs.json"
            path.write_text(json.dumps({"jobs": self.jobs}), encoding="utf-8")
            with patch.object(sys, "stdout", io.StringIO()) as out:
                main([str(path)])
            self.assertIn("| plan |", out.getvalue())
        with patch.object(sys, "stdin", io.StringIO(json.dumps(self.jobs))), patch.object(sys, "stdout", io.StringIO()) as out:
            main(["-"])
        self.assertIn("| lab-suite |", out.getvalue())


if __name__ == "__main__":
    unittest.main()
