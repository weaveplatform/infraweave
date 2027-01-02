package image

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitImagesRoundTrip(t *testing.T) {
	file := filepath.Join(t.TempDir(), "images.json")
	digest := "sha256:" + strings.Repeat("a", 64)
	im := Images{Schema: ImagesSchema, Images: map[string]string{
		TargetWorker: "ghcr.io/weaveplatform/infraweave-worker@" + digest, TargetServer: digest,
	}}
	if err := im.Write(file); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"schema\": 1,\n  \"images\": {\n    \"server\": \"" + digest + "\",\n" +
		"    \"worker\": \"ghcr.io/weaveplatform/infraweave-worker@" + digest + "\"\n  }\n}\n"
	if string(raw) != want {
		t.Errorf("images.json =\n%s\nwant\n%s", raw, want)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm()&0o044 != 0o044 {
		t.Errorf("images.json is not readable by everyone: %v %v", info.Mode(), err)
	}
	read, err := ReadImages(file)
	if err != nil {
		t.Fatal(err)
	}
	if read.Schema != ImagesSchema || !maps.Equal(read.Images, im.Images) {
		t.Errorf("read back %+v; want %+v", read, im)
	}
	if err := im.Write(filepath.Join(file, "below-a-file")); err == nil {
		t.Error("a write below a file passed")
	}
}

func TestUnitReadImagesRefusesAnUnknownKeyATagOrAnotherSchema(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for name, content := range map[string]string{
		"unknown key":       `{"schema":1,"images":{},"extra":true}`,
		"tag":               `{"schema":1,"images":{"worker":"ghcr.io/weaveplatform/infraweave-worker:1.0.0"}}`,
		"short digest":      `{"schema":1,"images":{"worker":"sha256:abc"}}`,
		"another schema":    `{"schema":2,"images":{"worker":"` + digest + `"}}`,
		"no schema":         `{"images":{"worker":"` + digest + `"}}`,
		"two values":        `{"schema":1,"images":{}} {}`,
		"not JSON":          `images`,
		"space in the name": `{"schema":1,"images":{"worker":"ghcr.io/a b@` + digest + `"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "images.json")
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if im, err := ReadImages(file); err == nil {
				t.Errorf("ReadImages accepted %s: %+v", content, im)
			}
		})
	}
	if _, err := ReadImages(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing images.json was read")
	}
}

func TestUnitPushedReturnsTheRegistryReference(t *testing.T) {
	reference := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("a", 64)
	im := Images{Schema: ImagesSchema, Images: map[string]string{TargetServer: reference}}
	got, err := im.Pushed(TargetServer)
	if err != nil || got != reference {
		t.Errorf("Pushed(%s) = %q, %v; want %q", TargetServer, got, err, reference)
	}
}

func TestUnitPushedRefusesAMissingTargetAndALocalImageID(t *testing.T) {
	im := Images{Schema: ImagesSchema, Images: map[string]string{TargetServerCover: "sha256:" + strings.Repeat("a", 64)}}
	for target, want := range map[string]string{
		TargetWorkerCover: "images.json holds no " + TargetWorkerCover,
		TargetServerCover: TargetServerCover + " is a local image ID, not a registry reference",
	} {
		got, err := im.Pushed(target)
		if !errors.Is(err, ErrNotPushed) || !strings.Contains(err.Error(), want) || got != "" {
			t.Errorf("Pushed(%s) = %q, %v; want ErrNotPushed naming %q", target, got, err, want)
		}
	}
}

func TestUnitMergeImagesJoinsFilesAndRefusesAConflict(t *testing.T) {
	a := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("a", 64)
	b := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("b", 64)
	w := "ghcr.io/weaveplatform/infraweave-worker@sha256:" + strings.Repeat("c", 64)
	server := Images{Schema: ImagesSchema, Images: map[string]string{TargetServer: a}}
	worker := Images{Schema: ImagesSchema, Images: map[string]string{TargetWorker: w}}
	got, err := MergeImages(server, worker, server)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{TargetServer: a, TargetWorker: w}
	if got.Schema != ImagesSchema || !maps.Equal(got.Images, want) {
		t.Errorf("MergeImages = %+v; want %v", got, want)
	}
	if empty, err := MergeImages(); err != nil || empty.Schema != ImagesSchema || empty.Images == nil || len(empty.Images) != 0 {
		t.Errorf("MergeImages() = %+v, %v; want an empty set", empty, err)
	}
	other := Images{Schema: ImagesSchema, Images: map[string]string{TargetServer: b}}
	if _, err := MergeImages(server, other); !errors.Is(err, ErrImage) ||
		!strings.Contains(err.Error(), TargetServer+" has two values: "+a+" and "+b) {
		t.Errorf("a conflict: %v", err)
	}
}
