# Monitoring infraweave

infraweave serves its metrics on the admin listener, and can send logs, metrics
and traces over OTLP. [`deploy/monitoring`](../../deploy/monitoring) has files to
start from:

| File | For |
|---|---|
| [`dashboards/platform-health.json`](../../deploy/monitoring/dashboards/platform-health.json) | Grafana: requests, queues, dependencies, workers, database, object storage and processes |
| [`alerts/infraweave.rules.yaml`](../../deploy/monitoring/alerts/infraweave.rules.yaml) | Prometheus: the [alerts](#alerts) below |
| [`collector/otel-collector.yaml`](../../deploy/monitoring/collector/otel-collector.yaml) | The OpenTelemetry Collector: takes all three signals and sends them on |
| [`instruments/`](../../deploy/monitoring/instruments) | Every metric of a [server](../../deploy/monitoring/instruments/server.txt), and of a [launcher or worker controller](../../deploy/monitoring/instruments/agent.txt), with its type and labels |

## Collect the metrics

| Process | Address | Path |
|---|---|---|
| Server | `server.admin_listen`, `:9090` | `/metrics`, and `/metrics/accounts` for each account's figures |
| Launcher, worker controller | Its own admin listener, `:9091` | `/metrics` |

Scrape every replica by its own address. `/metrics/accounts` is the same from
each replica that serves the API, so scrape it from one. The admin listener has
no login: let only the scraper reach it.

To use the Collector, replace the addresses under `example.internal` in its file,
set `telemetry.otlp.endpoint` to its address, and set `telemetry.traces.exporter`
and `telemetry.logs.exporter` to `otlp`. The
[configuration reference](configuration.md) has each setting.

## Import the dashboard and the alerts

1. In Grafana, choose **Dashboards**, **New**, **Import**, upload
   `platform-health.json`, and pick the Prometheus data source at the top of the
   dashboard.
2. Add `infraweave.rules.yaml` to `rule_files` in Prometheus' configuration, and
   reload it.
3. Alert on `up == 0` for infraweave's jobs as well. A process that is down
   serves no metrics, so none of the alerts below can report it.

The launcher panels stay empty unless the launchers are scraped.

## Alerts

`critical` means users are affected now; `warning`, that they will be, or that
something needs work. The thresholds suit an installation of ordinary size;
change them in your copy of the file.

### InfraweaveHealthCheckFailing

`critical`. A check of one process has failed for 5 minutes. While `postgres`
or `queue_claims` fails, the process takes no requests. While `objectstore`
fails it still does, but logs, plans and state can't be read or written.

**First action.** Read the check's error on the process's /readyz?verbose, or
in installationStatus on the operator API.

### InfraweaveRequestErrors

`critical`. More than 5% of requests, and more than 10 of them, ended in a
server error over 10 minutes. Answers of 501 don't count: they stand for
operations that infraweave doesn't have yet.

**First action.** Find the failing routes in the dashboard's Requests row, then
the server's log lines at level ERROR for them.

### InfraweaveDependencyFailing

`warning`. More than half of the calls to one system, such as `vcs.github`,
`cloud.aws` or `objectstore`, have failed for 10 minutes. Webhooks and audit
receivers are left out: they belong to the accounts, and infraweave tells an
account in its inbox.

**First action.** See the outcome in the dashboard's Dependencies row:
unauthorized is a credential to renew, unreachable a network or DNS fault,
server_error the provider's own.

### InfraweaveJobsWaiting

`warning`. A job that was due has waited more than 5 minutes, for 10 minutes.
Runs, notifications and webhooks start late.

**First action.** Check that a process with the scheduler role runs and passes
its queue_claims check, then whether one kind of job fills the queue.

### InfraweaveJobsDead

`warning`. At least one job failed its last attempt in the past hour.
infraweave doesn't try it again.

**First action.** Read the scheduler process's log lines that start with "job
dead", which have each job's kind and error.

### InfraweaveDatabaseConnections

`warning`. A process has used more than 90% of `database.max_conns` for 10
minutes. Requests and jobs wait for a connection once all are in use.

**First action.** Look for slow queries in PostgreSQL's pg_stat_activity. If
there are none, raise database.max_conns within the database's own limit.

### InfraweaveRunsWithoutWorker

`warning`. Runs have waited for 15 minutes for a pool in which no worker is
idle. The pool `public` is the public workers'.

**First action.** If the pool's workers are all busy, add workers. If they are
offline, read a launcher's log.

### InfraweaveWorkersOutdated

`warning`. Workers have run another version than the server for a day, so an
update didn't reach them.

**First action.** Update the pool's launcher image or binary to the server's
version, then recycle its workers.

### InfraweaveTelemetryExportFailing

`warning`. Traces, metrics or logs haven't reached the collector for 15
minutes, and are lost. Requests and runs aren't affected.

**First action.** Check telemetry.otlp.endpoint and the collector. The
process's log has the exporter's error.

### InfraweaveAuditShippingBehind

`warning`. One in ten audit entries that arrived took more than 15 minutes.
Entries wait, in order, while a receiver is slow or fails. A receiver that
takes none at all doesn't raise this alert: it shows as failed calls to
`audit_webhook` or `audit_destination`. After its attempts infraweave skips the
entry for a webhook and pauses a destination, and the account's inbox says so.

**First action.** See whether calls to audit_webhook or audit_destination fail
or are slow in the dashboard's Dependencies row, and whether the queue default
has old jobs.
