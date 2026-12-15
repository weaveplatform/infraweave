package image

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// digestOf is a sha256 digest of c repeated.
func digestOf(c string) string { return "sha256:" + strings.Repeat(c, 64) }

// pushedIndex is an index of both platforms and buildx's attestation
// manifests.
func pushedIndex(platforms ...string) string {
	type manifest struct {
		Digest   string            `json:"digest"`
		Platform map[string]string `json:"platform"`
	}
	ms := make([]manifest, 0, 2*len(platforms))
	for i, p := range platforms {
		goos, arch, _ := strings.Cut(p, "/")
		ms = append(ms,
			manifest{Digest: digestOf(string(rune('a' + i))), Platform: map[string]string{"os": goos, "architecture": arch}},
			manifest{Digest: digestOf("e"), Platform: map[string]string{"os": "unknown", "architecture": "unknown"}})
	}
	raw, _ := json.Marshal(map[string]any{"mediaType": "application/vnd.oci.image.index.v1+json", "manifests": ms})
	return string(raw)
}

// attestation is what imagetools inspect --format prints: doc for each
// platform.
func attestation(doc string, platforms ...string) string {
	parts := make([]string, 0, len(platforms))
	for _, p := range platforms {
		parts = append(parts, `"`+p+`":`+doc)
	}
	return "{" + strings.Join(parts, ",") + "}\n"
}

const spdx = `{"SPDX":{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","packages":[]}}`

// provenance is buildx's SLSA predicate recording recipe and source as the
// labels' build arguments.
func provenance(recipe, source string) string {
	return `{"SLSA":{"buildDefinition":{"buildType":"https://mobyproject.org/buildkit@v1","externalParameters":{"request":{"args":{` +
		`"label:io.infraweave.recipe":"` + recipe + `","label:org.opencontainers.image.revision":"` + source + `"}}}},` +
		`"runDetails":{"builder":{"id":"x"}}}}`
}

func TestUnitPlatformDigestsIgnoreAttestationManifests(t *testing.T) {
	d := newDockerFake(t)
	d.index = pushedIndex(Platforms...)
	ref := "ghcr.io/weaveplatform/infraweave@" + digestOf("f")
	got, err := PlatformDigests(t.Context(), d.tools(t.TempDir(), nil, nil), ref)
	want := map[string]string{"linux/amd64": digestOf("a"), "linux/arm64": digestOf("b")}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("PlatformDigests = %v, %v; want %v", got, err, want)
	}
	if lines := d.lines(); !slices.Equal(lines, []string{"docker buildx imagetools inspect " + ref + " --raw"}) {
		t.Errorf("ran %v", lines)
	}
}

func TestUnitPlatformDigestsRefuseAMissingPlatform(t *testing.T) {
	for index, want := range map[string]string{
		pushedIndex("linux/amd64"):                       "r: platforms [linux/amd64]",
		pushedIndex("linux/arm64", "linux/amd64", "a/b"): "r: platforms [a/b linux/amd64 linux/arm64]",
		"not JSON": "r's index",
	} {
		d := newDockerFake(t)
		d.index = index
		if _, err := PlatformDigests(t.Context(), d.tools(t.TempDir(), nil, nil), "r"); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), want) {
			t.Errorf("PlatformDigests = %v; want %q", err, want)
		}
	}
	d := newDockerFake(t)
	d.fail = "docker buildx"
	if _, err := PlatformDigests(t.Context(), d.tools(t.TempDir(), nil, nil), "r"); !errors.Is(err, ErrImage) {
		t.Errorf("a failed inspect: %v", err)
	}
}

func TestUnitAttestationsRefuseEachGap(t *testing.T) {
	expected := &Expected{Recipe: digestOf("1"), Source: revision}
	good := provenance(expected.Recipe, expected.Source)
	for name, tc := range map[string]struct {
		sbom, provenance string
		expected         *Expected
		want             string
	}{
		"accepted":               {attestation(spdx, Platforms...), attestation(good, Platforms...), expected, ""},
		"accepted unchecked":     {attestation(spdx, Platforms...), attestation(provenance("x", "y"), Platforms...), nil, ""},
		"no SBOM":                {"null\n", attestation(good, Platforms...), expected, "r: missing SBOM for both platforms"},
		"one SBOM":               {attestation(spdx, "linux/amd64"), attestation(good, Platforms...), expected, "r: missing SBOM for both platforms"},
		"no provenance":          {attestation(spdx, Platforms...), "{}\n", expected, "r: missing Provenance for both platforms"},
		"another SBOM":           {attestation(`{"SPDX":{"spdxVersion":"CycloneDX","SPDXID":"x"}}`, Platforms...), attestation(good, Platforms...), expected, "r: not an SPDX SBOM on linux/amd64"},
		"an SBOM without its ID": {attestation(`{"SPDX":{"spdxVersion":"SPDX-2.3"}}`, Platforms...), attestation(good, Platforms...), expected, "r: not an SPDX SBOM on linux/amd64"},
		"no build definition":    {attestation(spdx, Platforms...), attestation(`{"SLSA":{"buildDefinition":{},"runDetails":{"builder":{"id":"x"}}}}`, Platforms...), expected, "r: no SLSA build definition/builder on linux/amd64"},
		"no builder":             {attestation(spdx, Platforms...), attestation(`{"SLSA":{"buildDefinition":{"a":1},"runDetails":{}}}`, Platforms...), expected, "r: no SLSA build definition/builder on linux/amd64"},
		"another recipe":         {attestation(spdx, Platforms...), attestation(provenance(digestOf("2"), revision), Platforms...), expected, "r: provenance does not match approved recipe/source on linux/amd64"},
		"another source":         {attestation(spdx, Platforms...), attestation(provenance(expected.Recipe, "other"), Platforms...), expected, "r: provenance does not match approved recipe/source on linux/amd64"},
		"not JSON":               {"{", attestation(good, Platforms...), expected, "r: SBOM"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDockerFake(t)
			d.sbom, d.provenance = tc.sbom, tc.provenance
			err := Attestations(t.Context(), d.tools(t.TempDir(), nil, nil), "r", tc.expected)
			if tc.want == "" {
				if err != nil {
					t.Errorf("Attestations = %v", err)
				}
				return
			}
			if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Attestations = %v; want %q", err, tc.want)
			}
		})
	}
	d := newDockerFake(t)
	d.fail = "docker buildx"
	if err := Attestations(t.Context(), d.tools(t.TempDir(), nil, nil), "r", nil); !errors.Is(err, ErrImage) {
		t.Errorf("a failed inspect: %v", err)
	}
	for raw, want := range map[string]bool{`"x"`: true, `""`: false, `[1]`: true, `[]`: false, `1`: true, `0`: false, `true`: true, `null`: false, ``: false} {
		if got := present([]byte(raw)); got != want {
			t.Errorf("present(%s) = %t; want %t", raw, got, want)
		}
	}
}

func TestUnitAnonymousPullUsesAnEmptyDockerConfig(t *testing.T) {
	d := newDockerFake(t)
	if err := AnonymousPull(t.Context(), d.tools(t.TempDir(), nil, nil), "r", "linux/arm64"); err != nil {
		t.Fatal(err)
	}
	lines := d.lines()
	if len(d.pullConfigs) != 1 || !slices.Equal(lines, []string{"docker --config " + d.pullConfigs[0] + " pull --platform linux/arm64 r"}) {
		t.Fatalf("ran %v", lines)
	}
	if _, err := os.Stat(d.pullConfigs[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the Docker configuration %s is left: %v", d.pullConfigs[0], err)
	}
	d.fail = "docker --config"
	if err := AnonymousPull(t.Context(), d.tools(t.TempDir(), nil, nil), "r", "linux/arm64"); !errors.Is(err, ErrImage) {
		t.Errorf("a refused pull: %v", err)
	}
}

func TestUnitVerifyChecksPlatformsAttestationsAndBothAnonymousPulls(t *testing.T) {
	f := newFixture(t)
	recipe, err := TargetRecipe(f.root, TargetServer, "dist")
	if err != nil {
		t.Fatal(err)
	}
	d := newDockerFake(t)
	d.index = pushedIndex(Platforms...)
	d.sbom = attestation(spdx, Platforms...)
	d.provenance = attestation(provenance(recipe, revision), Platforms...)
	tools := d.tools(f.root, &bytes.Buffer{}, &bytes.Buffer{})
	ref := "ghcr.io/weaveplatform/infraweave@" + digestOf("f")
	if err := Verify(t.Context(), tools, VerifySettings{Target: TargetServer, Reference: ref, Binaries: "dist"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker buildx imagetools inspect " + ref + " --raw",
		"git rev-parse HEAD",
		"docker buildx imagetools inspect " + ref + " --format {{json .SBOM}}",
		"docker buildx imagetools inspect " + ref + " --format {{json .Provenance}}",
		"docker --config " + d.pullConfigs[0] + " pull --platform linux/amd64 " + ref,
		"docker --config " + d.pullConfigs[1] + " pull --platform linux/arm64 " + ref,
	}
	if got := d.lines(); !slices.Equal(got, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The worker's recipe is another Dockerfile's, so the server's
	// provenance does not verify as the worker's.
	err = Verify(t.Context(), tools, VerifySettings{Target: TargetWorker, Reference: ref, Binaries: "dist", Revision: revision})
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "provenance does not match approved recipe/source") {
		t.Errorf("the server's provenance as the worker's: %v", err)
	}
	for name, s := range map[string]VerifySettings{
		"no binaries":    {Target: TargetServer, Reference: ref},
		"unknown target": {Target: "runner-terraform", Reference: ref, Binaries: "dist"},
		"no sums":        {Target: TargetServer, Reference: ref, Binaries: "missing"},
	} {
		if err := Verify(t.Context(), tools, s); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, fail := range []string{"docker buildx imagetools inspect " + ref + " --raw", "git", "docker buildx imagetools inspect " + ref + " --format", "docker --config"} {
		d.fail = fail
		if err := Verify(t.Context(), tools, VerifySettings{Target: TargetServer, Reference: ref, Binaries: "dist"}); !errors.Is(err, ErrImage) {
			t.Errorf("%s failing: %v", fail, err)
		}
	}
}
