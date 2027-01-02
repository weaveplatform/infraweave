package integration

import (
	"errors"
	"fmt"
	"testing"
)

func TestUnitNamed(t *testing.T) {
	broken := errors.New("broken")
	upstream := &Upstream{Identity: true, Err: broken}
	if err := named(fmt.Errorf("assume: %w", upstream), "Prod"); !errors.Is(err, upstream) || upstream.Integration != "Prod" {
		t.Fatalf("an STS failure = %v, %+v", err, upstream)
	}
	graph := &GraphFailure{SignIn: true, Err: broken}
	if err := named(graph, "Prod"); !errors.Is(err, graph) || graph.Integration != "Prod" {
		t.Fatalf("a Graph failure = %v, %+v", err, graph)
	}
	if err := named(broken, "Prod"); !errors.Is(err, broken) {
		t.Fatalf("another error = %v", err)
	}
}
