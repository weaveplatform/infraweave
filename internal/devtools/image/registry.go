package image

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// pullBound bounds a command that may pull an image: a pull of both
// platforms of a large image on a slow registry, with room to spare.
const pullBound = 10 * time.Minute

// Index is what docker buildx imagetools inspect --raw prints: an image
// index, whose manifests are each platform's image and the attestation
// manifests buildx pushes beside them.
type Index struct {
	MediaType string     `json:"mediaType"`
	Manifests []Manifest `json:"manifests"`
}

// Manifest is one entry of an Index.
type Manifest struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Platform  struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"platform"`
}

// Inspect returns the index reference names in its registry.
func Inspect(ctx context.Context, t Tools, reference string) (Index, error) {
	out, err := t.output(ctx, queryBound, t.Docker, nil, "buildx", "imagetools", "inspect", reference, "--raw")
	if err != nil {
		return Index{}, err
	}
	var index Index
	if err := json.Unmarshal(out, &index); err != nil {
		return Index{}, fmt.Errorf("%w: %s's index: %w", ErrImage, reference, err)
	}
	return index, nil
}

// attestationOS is the platform os of the attestation manifests buildx
// pushes into an index beside each platform's image.
const attestationOS = "unknown"

// PlatformDigests are the index's manifests by os/architecture, without
// the attestation manifests; it refuses an index that does not hold
// exactly Platforms.
func PlatformDigests(ctx context.Context, t Tools, reference string) (map[string]string, error) {
	index, err := Inspect(ctx, t, reference)
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, m := range index.Manifests {
		if m.Platform.OS != attestationOS {
			found[m.Platform.OS+"/"+m.Platform.Architecture] = m.Digest
		}
	}
	names := slices.Sorted(maps.Keys(found))
	if !slices.Equal(names, slices.Sorted(slices.Values(Platforms))) {
		return nil, fmt.Errorf("%w: %s: platforms %v", ErrImage, reference, names)
	}
	return found, nil
}

// Expected is what a pushed image's provenance must record: its recipe
// and the revision it was built from, as the io.infraweave.recipe and
// org.opencontainers.image.revision labels.
type Expected struct{ Recipe, Source string }

// The build arguments buildx records in the provenance for the two
// labels Expected compares.
const (
	recipeLabel   = "label:io.infraweave.recipe"
	revisionLabel = "label:org.opencontainers.image.revision"
)

// Attestations refuses an image without an SPDX SBOM and SLSA provenance
// for each of Platforms, and, given expected, one whose provenance records
// another recipe or revision, which would mean the pushed image is not
// the one this revision builds.
func Attestations(ctx context.Context, t Tools, reference string, expected *Expected) error {
	for _, field := range []string{"SBOM", "Provenance"} {
		out, err := t.output(ctx, queryBound, t.Docker, nil,
			"buildx", "imagetools", "inspect", reference, "--format", "{{json ."+field+"}}")
		if err != nil {
			return err
		}
		// Each platform's document is decoded only into the fields checked,
		// so a field buildx adds is no error.
		var byPlatform map[string]map[string]json.RawMessage
		if err := json.Unmarshal(out, &byPlatform); err != nil {
			return fmt.Errorf("%w: %s: %s: %w", ErrImage, reference, field, err)
		}
		for _, p := range Platforms {
			if _, ok := byPlatform[p]; !ok {
				return fmt.Errorf("%w: %s: missing %s for both platforms", ErrImage, reference, field)
			}
		}
		for _, p := range Platforms {
			var err error
			if field == "SBOM" {
				err = checkSBOM(byPlatform[p]["SPDX"])
			} else {
				err = checkProvenance(byPlatform[p]["SLSA"], expected)
			}
			if err != nil {
				return fmt.Errorf("%w: %s: %s on %s", ErrImage, reference, err.Error(), p)
			}
		}
	}
	return nil
}

// refusal is an attestation's shortcoming, which Attestations names with
// the reference and the platform.
type refusal string

func (r refusal) Error() string { return string(r) }

func checkSBOM(raw json.RawMessage) error {
	var spdx struct {
		Version string `json:"spdxVersion"`
		ID      string `json:"SPDXID"` //nolint:tagliatelle // SPDX's spelling
	}
	if json.Unmarshal(raw, &spdx) != nil || !strings.HasPrefix(spdx.Version, "SPDX-") || spdx.ID == "" {
		return refusal("not an SPDX SBOM")
	}
	return nil
}

// checkProvenance checks buildx's SLSA predicate, which it unwraps from
// the in-toto envelope.
func checkProvenance(raw json.RawMessage, expected *Expected) error {
	var slsa struct {
		BuildDefinition json.RawMessage `json:"buildDefinition"`
		RunDetails      struct {
			Builder json.RawMessage `json:"builder"`
		} `json:"runDetails"`
	}
	if json.Unmarshal(raw, &slsa) != nil || !present(slsa.BuildDefinition) || !present(slsa.RunDetails.Builder) {
		return refusal("no SLSA build definition/builder")
	}
	if expected == nil {
		return nil
	}
	var definition struct {
		ExternalParameters struct {
			Request struct {
				Args map[string]string `json:"args"`
			} `json:"request"`
		} `json:"externalParameters"`
	}
	_ = json.Unmarshal(slsa.BuildDefinition, &definition)
	args := definition.ExternalParameters.Request.Args
	if args[recipeLabel] != expected.Recipe || args[revisionLabel] != expected.Source {
		return refusal("provenance does not match approved recipe/source")
	}
	return nil
}

// present reports whether raw holds a value other than null, false, 0 or
// an empty string, object or array.
func present(raw json.RawMessage) bool {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch v := v.(type) {
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	case string:
		return v != ""
	case float64:
		return v != 0
	case bool:
		return v
	}
	return false
}

// AnonymousPull pulls reference's platform with an empty Docker
// configuration, so neither a credential store nor a helper of the
// machine can make a private image look public.
func AnonymousPull(ctx context.Context, t Tools, reference, platform string) error {
	config, err := os.MkdirTemp("", "infraweave-anonymous-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	defer func() { _ = os.RemoveAll(config) }()
	_, err = t.output(ctx, pullBound, t.Docker, nil, "--config", config, "pull", "--platform", platform, reference)
	return err
}
