package image

import (
	"errors"
	"strings"
	"testing"
)

func TestUnitDockerOutputRunsDockerInTheRoot(t *testing.T) {
	f := newFixture(t)
	f.h.id = "sha256:" + strings.Repeat("e", 64)
	out, err := f.t.DockerOutput(t.Context(), "image", "inspect", "--format", "{{.Id}}", "x")
	if err != nil || strings.TrimSpace(string(out)) != f.h.id {
		t.Errorf("printed %q, %v", out, err)
	}
	f.h.fail = "docker image inspect"
	if _, err := f.t.DockerOutput(t.Context(), "image", "inspect", "x"); !errors.Is(err, ErrImage) ||
		!strings.Contains(err.Error(), "docker image inspect") {
		t.Errorf("a failed docker: %v", err)
	}
}
