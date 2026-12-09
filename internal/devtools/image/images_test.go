package image

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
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
