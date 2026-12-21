package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// The intervals of a wait for a node pool's first Ready node.
const (
	NodePoll   = 5 * time.Second
	NodeReport = time.Minute
)

// ErrNoReadyNode is a node pool that had no Ready node within its bound.
var ErrNoReadyNode = errors.New("no Ready node")

// NodeWait is the node pool whose first Ready node a wait is for and the
// bound on it.
type NodeWait struct {
	// Where names the cluster in the lines and the error, such as a cloud.
	Where string
	// Selector is the label selector of the pool's nodes, such as
	// cloud.google.com/gke-nodepool=workers.
	Selector string
	Bound    time.Duration
	// Interval spaces the listings; zero is NodePoll.
	Interval time.Duration
	// Progress prints the wait's lines; nil prints none.
	Progress *evidence.Progress
}

// WaitForReadyNode lists the nodes Selector matches every Interval until
// one is Ready, printing what it last saw once a minute, and fails at the
// bound with an error wrapping ErrNoReadyNode that names it. A listing
// kubectl refuses or answers with anything but JSON is asked again; a
// kubectl that cannot answer at all ends the wait with its
// *UnavailableError.
func (k *Kubectl) WaitForReadyNode(ctx context.Context, w NodeWait) error {
	line := func(message string) {
		if w.Progress != nil {
			w.Progress.Line(w.Where, "node pool: "+message)
		}
	}
	interval := w.Interval
	if interval <= 0 {
		interval = NodePoll
	}
	started := time.Now()
	reported := started
	for {
		name, seen, err := k.readyNode(ctx, w.Selector)
		if err != nil {
			return err
		}
		now := time.Now()
		if name != "" {
			line("node " + name + " Ready after " + evidence.Duration(now.Sub(started)))
			return nil
		}
		if now.Sub(started) >= w.Bound {
			return fmt.Errorf("%s has %w labelled %s within %s: %s", w.Where, ErrNoReadyNode, w.Selector, evidence.Duration(w.Bound), seen)
		}
		if now.Sub(reported) >= NodeReport {
			reported = now
			line("no Ready node labelled " + w.Selector + " after " + evidence.Duration(now.Sub(started)) + ": " + seen)
		}
		if err := sleep(ctx, interval); err != nil {
			return fmt.Errorf("wait for a node labelled %s: %w", w.Selector, err)
		}
	}
}

// readyNode is the name of a Ready node selector matches, empty with what
// the listing showed when none is.
func (k *Kubectl) readyNode(ctx context.Context, selector string) (name, seen string, err error) {
	out, err := k.Run(ctx, "get", "nodes", "-l", selector, "-o", "json")
	if err != nil {
		return "", "", err
	}
	if out.Failed() {
		return "", "kubectl get nodes exited " + strconv.Itoa(out.Code), nil
	}
	var nodes struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out.Stdout), &nodes); err != nil {
		return "", "the node listing is not JSON", nil
	}
	for _, n := range nodes.Items {
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				return n.Metadata.Name, "", nil
			}
		}
	}
	if len(nodes.Items) == 0 {
		return "", "no node carries the label", nil
	}
	return "", "none of the " + strconv.Itoa(len(nodes.Items)) + " labelled nodes is Ready", nil
}
