"""Write a workflow run's per-job queue and run times as Markdown.

The input is the jobs API's response for one run attempt, or its pages
joined into one list. A job waits in the queue from created_at, when its
needs are met, to started_at, when a runner takes it, and runs from
started_at to completed_at. A skipped job never takes a runner, so it has
neither time. The job that writes the table is still running, so it shows
no run time.
"""

import argparse
from datetime import datetime
import json
import sys


def seconds(start, end):
    """The whole seconds from start to end, both ISO 8601, or None."""
    if not start or not end:
        return None
    parse = lambda s: datetime.fromisoformat(s.replace("Z", "+00:00"))
    return max(0, int((parse(end) - parse(start)).total_seconds()))


def duration(secs):
    """secs as 1h 2m 3s, 2m 3s or 3s; None as an en dash."""
    if secs is None:
        return "–"
    h, rest = divmod(secs, 3600)
    m, s = divmod(rest, 60)
    if h:
        return f"{h}h {m}m {s}s"
    if m:
        return f"{m}m {s}s"
    return f"{s}s"


def jobs_of(document):
    """The jobs of a response, a list of responses or a list of jobs."""
    if isinstance(document, dict):
        return document.get("jobs", [])
    out = []
    for item in document:
        out.extend(item.get("jobs", []) if "jobs" in item else [item])
    return out


def rows(jobs):
    """One row per job, in the order they were created."""
    out = []
    for job in sorted(jobs, key=lambda j: (j.get("created_at") or "", j.get("name") or "")):
        result = job.get("conclusion") or job.get("status") or "unknown"
        ran = result != "skipped" and job.get("started_at")
        out.append({
            "name": job.get("name", "?"),
            "result": result,
            "queued": seconds(job.get("created_at"), job.get("started_at")) if ran else None,
            "running": seconds(job.get("started_at"), job.get("completed_at")) if ran else None,
        })
    return out


def markdown(jobs):
    """The table and its totals: the longest wait, and the runner time."""
    table = rows(jobs)
    lines = ["### Queue and run times", "",
             "| Job | Result | Queued | Running |", "|---|---|---|---|"]
    for row in table:
        name = row["name"].replace("|", "\\|")
        lines.append(f"| {name} | {row['result']} | {duration(row['queued'])} | {duration(row['running'])} |")
    started = [r for r in table if r["queued"] is not None]
    longest = max((r["queued"] for r in started), default=None)
    runner = sum(r["running"] or 0 for r in started)
    lines += ["", f"{len(started)} of {len(table)} jobs took a runner; the longest wait was "
              f"{duration(longest)}, and the finished jobs ran for {duration(runner)} in all."]
    return "\n".join(lines) + "\n"


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("jobs", help="the jobs API's response, as JSON; - reads standard input")
    args = parser.parse_args(argv)
    if args.jobs == "-":
        document = json.load(sys.stdin)
    else:
        with open(args.jobs, encoding="utf-8") as f:
            document = json.load(f)
    sys.stdout.write(markdown(jobs_of(document)))


if __name__ == "__main__":
    main()
