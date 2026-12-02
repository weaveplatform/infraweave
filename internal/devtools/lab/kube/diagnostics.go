package kube

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// The bounds of what diagnostics read and print.
const (
	// LogTail is how many lines of each Pod's log the evidence keeps.
	LogTail = 300
	// PodLimit is how many Pods' logs the evidence keeps.
	PodLimit = 10
	// SummaryLogLines and SummaryPodLimit bound the controller logs the
	// summary group prints. The job log carries them, so a run cancelled
	// before its evidence uploads still shows why a pool never became
	// ready.
	SummaryLogLines = 40
	SummaryPodLimit = 4
	// diagnosticTimeout bounds the read of everything a namespace holds,
	// which lists every namespaced kind.
	diagnosticTimeout = 120 * time.Second
)

// unread are the kinds listed by name only, never read, so no value
// reaches the evidence.
var unread = []string{"secrets", "events", "events.events.k8s.io"}

// The kinds the worker controller reconciles.
const (
	workerPools = "workerpools.workers.infraweave.io"
	workers     = "workers.workers.infraweave.io"
)

// Diagnosis is where a cluster's diagnostics go and what they read.
type Diagnosis struct {
	// Directory is the suite run's directory; the full file goes to its
	// evidence directory.
	Directory string
	// Where names the cluster in the file name and the lines, such as a
	// cloud.
	Where string
	// Phase is when the diagnostics are read, such as cleanup.
	Phase     string
	Namespace string
	// Redactor scrubs and redacts everything kubectl prints; Progress
	// prints the progress line and the summary group. A nil Progress
	// prints nothing.
	Redactor *evidence.Redactor
	Progress *evidence.Progress
}

// section is one read of the evidence file: its title, how kubectl ended
// and what it printed.
type section struct {
	title, exit, text string
}

// Diagnose reads the cluster's state after a failed provision or cleanup,
// publishes it as evidence/<where>-kubernetes-<phase>.log and prints a
// summary group: the workloads, the WorkerPools and their conditions, the
// latest events and each controller Pod's last log lines. It returns the
// evidence file's name, or "" when the kubeconfig is absent.
//
// Every command only reads. Secrets and Helm release records are listed
// by name and label, never read. What kubectl prints is scrubbed of
// private key blocks and redacted before it reaches either output. A read that fails is recorded as such
// and the rest go on; only publishing the file returns an error.
func (k *Kubectl) Diagnose(ctx context.Context, d Diagnosis) (string, error) {
	if _, err := os.Stat(k.Kubeconfig); err != nil {
		return "", nil //nolint:nilerr // a cluster never reached has nothing to read
	}
	var sections []section
	read := func(title string, bound time.Duration, args ...string) *Output {
		out, err := k.RunWithin(ctx, bound, args...)
		if err == nil {
			// Scrubbed whole, so a key block the summary's tail would cut
			// short is gone from every output.
			out.Stdout, out.Stderr = d.Redactor.Scrub(out.Stdout), d.Redactor.Scrub(out.Stderr)
		}
		if err != nil {
			sections = append(sections, section{title, "unavailable", err.Error()})
			return nil
		}
		text := out.Stdout
		if out.Failed() {
			text += out.Stderr
			sections = append(sections, section{title, strconv.Itoa(out.Code), text})
			return nil
		}
		sections = append(sections, section{title, "0", text})
		return out
	}
	ns := d.Namespace
	// at is verb what in the namespace, then tail.
	at := func(verb, what string, tail ...string) []string {
		return append([]string{verb, what, "--namespace", ns}, tail...)
	}
	if d.Progress != nil {
		d.Progress.Line(d.Where, "kubernetes: collecting "+d.Phase+" diagnostics from namespace "+ns)
	}
	read("nodes", Timeout, "get", "nodes", "-o", "wide")
	read("namespace "+ns, Timeout, "get", "namespace", ns, "-o",
		`jsonpath=phase: {.status.phase}{'\n'}finalizers: {.spec.finalizers} {.metadata.finalizers}{'\n'}`+
			`{range .status.conditions[*]}{.type}={.status}: {.message}{'\n'}{end}`)
	workloads := read("workloads", Timeout, at("get", "deployments,replicasets,statefulsets,jobs,pods,services", "-o", "wide")...)
	pools := read("worker pools and workers", Timeout, at("get", workerPools+","+workers, "-o", "wide")...)
	read("worker pool and worker resources", Timeout, at("get", workerPools+","+workers, "-o", "yaml")...)
	conditions := read("worker pool conditions", Timeout, at("get", workerPools, "-o",
		`jsonpath={range .items[*]}{.metadata.name}{'\n'}{range .status.conditions[*]}`+
			`  {.type}={.status} {.reason}: {.message}{'\n'}{end}{end}`)...)
	read("Helm release records", Timeout, at("get", "secrets", "-l", "owner=helm", "-o",
		"custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status,VERSION:.metadata.labels.version")...)
	read("Secret names", Timeout, at("get", "secrets", "-o", "name")...)
	events := read("events", Timeout, at("get", "events", "--sort-by=.lastTimestamp")...)
	read("pod descriptions", Timeout, at("describe", "pods")...)
	pods := read("pods", Timeout, at("get", "pods", "-o", "name")...)
	type podLog struct {
		pod string
		out *Output
	}
	var logs []podLog
	if pods != nil {
		names := strings.Fields(pods.Stdout)
		tail := "--tail=" + strconv.Itoa(LogTail)
		for _, pod := range names[:min(len(names), PodLimit)] {
			logs = append(logs, podLog{pod, read(pod+" logs", Timeout,
				at("logs", pod, "--all-containers", "--timestamps", tail)...)})
			read(pod+" previous logs", Timeout, at("logs", pod, "--all-containers", "--timestamps", "--previous", tail)...)
		}
	}
	if kinds := read("namespaced kinds", Timeout, "api-resources", "--verbs=list", "--namespaced", "-o", "name"); kinds != nil {
		listable := slices.DeleteFunc(strings.Fields(kinds.Stdout), func(kind string) bool { return slices.Contains(unread, kind) })
		read("everything the namespace still holds", diagnosticTimeout,
			at("get", strings.Join(listable, ","), "-o", "name", "--ignore-not-found")...)
	}
	name := d.Where + "-kubernetes-" + d.Phase + ".log"
	var file strings.Builder
	for _, s := range sections {
		_, _ = fmt.Fprintf(&file, "==== %s (exit %s)\n%s\n", s.title, s.exit, s.text)
	}
	if err := evidence.Publish(d.Directory, name, file.String(), d.Redactor); err != nil {
		return "", fmt.Errorf("kubernetes diagnostics: %w", err)
	}
	if d.Progress == nil {
		return name, nil
	}
	var summary []string
	for _, part := range []struct {
		title string
		out   *Output
		limit int
	}{{"workloads", workloads, 40}, {"worker pools and workers", pools, 20}, {"latest events", events, 25}} {
		lines := readLines(part.out)
		if part.title == "latest events" && len(lines) > 0 {
			rest := lines[1:]
			lines = append(lines[:1:1], rest[max(0, len(rest)-part.limit):]...)
		}
		summary = append(summary, "-- "+part.title)
		summary = append(summary, lines[:min(len(lines), part.limit+1)]...)
	}
	summary = append(summary, "-- worker pool conditions")
	summary = append(summary, readLines(conditions)...)
	for _, l := range logs[:min(len(logs), SummaryPodLimit)] {
		lines := readLines(l.out)
		summary = append(summary, "-- "+l.pod+" log, last "+strconv.Itoa(SummaryLogLines)+" lines")
		summary = append(summary, lines[max(0, len(lines)-SummaryLogLines):]...)
	}
	d.Progress.Group(d.Where+" Kubernetes "+d.Phase+" diagnostics: namespace "+ns+
		" (full detail in evidence/"+name+")", summary)
	return name, nil
}

// readLines is what a read printed, line by line, or a marker for a read
// that failed.
func readLines(out *Output) []string {
	if out == nil {
		return []string{"(could not be read)"}
	}
	return splitLines(out.Stdout)
}

// splitLines splits text into lines at \n, \r\n, \r and the other
// Unicode line boundaries, which it drops.
func splitLines(text string) []string {
	var lines []string
	start := 0
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', ' ', ' ':
		case '\r':
			lines = append(lines, string(runes[start:i]))
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			start = i + 1
			continue
		default:
			continue
		}
		lines = append(lines, string(runes[start:i]))
		start = i + 1
	}
	if start < len(runes) {
		lines = append(lines, string(runes[start:]))
	}
	return lines
}
