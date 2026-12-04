package localcontainer

import (
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/vcsplatformtest"
)

func TestUnitContainerDownOnlyRemovesTheExactOwnedID(t *testing.T) {
	owner := journal.NewOwner()
	id := strings.Repeat("a", 64)
	var running bool
	var inventory string
	runner := vcsplatformtest.Runner(func(spec command.Spec) error {
		switch spec.Args[0] {
		case "run":
			if !slices.Contains(spec.Args, owner+"-fixture") || !slices.Contains(spec.Args, journal.OwnerLabel+"="+owner) {
				t.Error("container started without its run name or owner label")
			}
			running = true
		case "inspect":
			_, _ = io.WriteString(spec.Stdout, "172.18.0.1\n")
		case "ps":
			if !slices.Contains(spec.Args, "label="+journal.OwnerLabel+"="+owner) || !slices.Contains(spec.Args, "name=^/"+owner+"-fixture$") {
				t.Error("owner inventory missed its filters")
			}
			if running {
				_, _ = io.WriteString(spec.Stdout, inventory)
			}
		case "rm":
			if spec.Args[len(spec.Args)-1] != id || !slices.Contains(spec.Args, "--volumes") {
				t.Errorf("cleanup removed %v", spec.Args[1:])
			}
			running = false
		}
		return nil
	})
	if _, err := New("foreign", "fixture", "", runner); !errors.Is(err, journal.ErrOwner) {
		t.Fatalf("a name without a lab owner was accepted: %v", err)
	}
	c, err := New(owner, "fixture", "", runner)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != owner+"-fixture" {
		t.Errorf("container name = %s", c.Name())
	}
	if err := c.Up(t.Context(), nil, "fixture-image"); err != nil {
		t.Fatal(err)
	}
	wantURL := "http://172.18.0.1:8765"
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		wantURL = "http://host.docker.internal:8765"
	}
	if url, address, err := c.Delivery(t.Context()); err != nil || url != wantURL || address != "0.0.0.0:8765" {
		t.Errorf("webhook delivery = %s, %s, %v", url, address, err)
	}
	if url, address, err := c.bridgeDelivery(t.Context()); err != nil || url != "http://172.18.0.1:8765" || address != "0.0.0.0:8765" {
		t.Errorf("bridge delivery = %s, %s, %v", url, address, err)
	}
	inventory = id + "\n" + id + "\n"
	if err := c.Down(t.Context()); !errors.Is(err, errContainer) || !running {
		t.Fatalf("unsafe inventory cleanup = %v, running = %t", err, running)
	}
	inventory = id + "\n"
	for range 2 {
		if err := c.Down(t.Context()); err != nil || running {
			t.Fatalf("owned cleanup = %v, running = %t", err, running)
		}
	}
}

func TestUnitContainerCleanupFailsWhileTheOwnedContainerStillExists(t *testing.T) {
	owner := journal.NewOwner()
	const dockerError = "Docker removal failed"
	for _, removeErr := range []error{nil, errors.New(dockerError)} {
		runner := vcsplatformtest.Runner(func(spec command.Spec) error {
			if spec.Args[0] == "ps" {
				_, _ = io.WriteString(spec.Stdout, strings.Repeat("e", 64)+"\n")
				return nil
			}
			return removeErr
		})
		c, err := New(owner, "fixture", "docker", runner)
		if err != nil {
			t.Fatal(err)
		}
		err = c.Down(t.Context())
		if removeErr == nil && !errors.Is(err, errContainer) || removeErr != nil && !errors.Is(err, removeErr) {
			t.Errorf("cleanup returned %v with Docker remove error %v", err, removeErr)
		}
	}
}
