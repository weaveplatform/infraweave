package kube

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// The intervals of a namespace deletion's wait.
const (
	NamespacePoll   = 5 * time.Second
	NamespaceReport = time.Minute
)

// ErrNamespaceRemains is what a *NamespaceError is.
var ErrNamespaceRemains = errors.New("the namespace could not be deleted")

// NamespaceError is a namespace that could not be deleted, naming what
// holds it.
type NamespaceError struct{ message string }

func (e *NamespaceError) Error() string { return e.message }

// Is makes a NamespaceError ErrNamespaceRemains.
func (e *NamespaceError) Is(target error) bool { return target == ErrNamespaceRemains }

// NamespaceDeletion is the namespace a suite's setup created and the bound
// on its deletion.
type NamespaceDeletion struct {
	// Where names the cluster in the lines and the error, such as a cloud.
	Where     string
	Namespace string
	Bound     time.Duration
	// Progress prints the wait's lines; nil prints none.
	Progress *evidence.Progress
	// Redactor removes private values from provider conditions.
	Redactor *evidence.Redactor
}

func (n NamespaceDeletion) line(message string) {
	if n.Progress != nil {
		n.Progress.Line(n.Where, n.Redactor.Scrub("setup: namespace "+n.Namespace+" "+message))
	}
}

// DeleteOwnedNamespace deletes the namespace using its owner, UID and
// observed resource version. Its wait reports the conditions holding deletion.
func (k *Kubectl) DeleteOwnedNamespace(ctx context.Context, n NamespaceDeletion, owner, uid string) error {
	bounded, cancel := context.WithTimeout(ctx, n.Bound)
	defer cancel()
	started := time.Now()
	reported := started
	waiting := func(ctx context.Context) {
		now := time.Now()
		if n.Progress != nil && now.Sub(reported) >= NamespaceReport {
			reported = now
			n.line("still terminating after " + evidence.Duration(now.Sub(started)) + k.blockers(ctx, n.Namespace))
		}
	}
	err := k.deleteOwned(bounded, Object{Name: n.Namespace}, owner, uid, waiting)
	if err == nil {
		n.line("deleted in " + evidence.Duration(time.Since(started)))
		return nil
	}
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return err
	}
	report, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	current, readErr := k.Metadata(report, Object{Name: n.Namespace})
	if readErr != nil || current.CheckOwner(owner, uid) != nil {
		return err
	}
	blockers := n.Redactor.Scrub(k.blockers(report, n.Namespace))
	n.line("could not be deleted" + blockers)
	return fmt.Errorf("%w: %s setup namespace %s still terminating after %s%s: %w",
		ErrNamespaceRemains, n.Where, n.Namespace, evidence.Duration(n.Bound), blockers, err)
}

// DeleteNamespace deletes a namespace and waits up to its bound for it to
// be gone, printing what still holds it once a minute. A namespace stays
// Terminating while any resource in it keeps a finalizer, such as a
// WorkerPool whose controller is already gone, so a silent wait would hide
// the one fact cleanup needs. A namespace whose absence cannot be read is
// never taken as gone: the wait goes on to the bound, and an unavailable
// kubectl returns its *UnavailableError.
func (k *Kubectl) DeleteNamespace(ctx context.Context, n NamespaceDeletion) error {
	deleted, err := k.Run(ctx, "delete", "namespace", n.Namespace, "--ignore-not-found", "--wait=false")
	if err != nil {
		return err
	}
	if deleted.Failed() {
		return &NamespaceError{n.Where + " setup namespace " + n.Namespace + " could not be deleted" +
			k.blockers(ctx, n.Namespace)}
	}
	started := time.Now()
	reported := started
	for {
		found, err := k.Run(ctx, "get", "namespace", n.Namespace, "--ignore-not-found", "-o", "name")
		if err != nil {
			return err
		}
		if !found.Failed() && strings.TrimSpace(found.Stdout) == "" {
			n.line("deleted in " + evidence.Duration(time.Since(started)))
			return nil
		}
		now := time.Now()
		if now.Sub(started) >= n.Bound {
			blockers := k.blockers(ctx, n.Namespace)
			n.line("could not be deleted" + blockers)
			return &NamespaceError{n.Where + " setup namespace " + n.Namespace + " could not be deleted within " +
				evidence.Duration(n.Bound) + blockers}
		}
		if now.Sub(reported) >= NamespaceReport {
			reported = now
			n.line("still terminating after " + evidence.Duration(now.Sub(started)) + k.blockers(ctx, n.Namespace))
		}
		if err := sleep(ctx, NamespacePoll); err != nil {
			return fmt.Errorf("wait for namespace %s: %w", n.Namespace, err)
		}
	}
}

// blockers is ": " and what keeps namespace from being deleted.
func (k *Kubectl) blockers(ctx context.Context, namespace string) string {
	return ": " + k.NamespaceBlockers(ctx, namespace)
}

// NamespaceBlockers reads what keeps a namespace from being deleted from
// the messages of its true status conditions, such as the finalizers
// remaining on its content. A namespace whose status cannot be read says
// so; it never reads as unblocked.
func (k *Kubectl) NamespaceBlockers(ctx context.Context, namespace string) string {
	out, err := k.Run(ctx, "get", "namespace", namespace, "-o",
		`jsonpath={range .status.conditions[?(@.status=="True")]}{.message}{'; '}{end}`)
	if err != nil {
		return err.Error()
	}
	if out.Failed() {
		return "its status could not be read"
	}
	if text := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(out.Stdout), ";")); text != "" {
		return text
	}
	return "no blocking condition is reported"
}

// sleep waits d, or returns the context's cause once it is done.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx) //nolint:wrapcheck // the caller names the wait
	}
}
