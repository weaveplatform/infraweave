package app

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// shape is what a JSON Schema and an OpenAPI schema say alike.
type shape struct {
	Ref        string           `json:"$ref"       yaml:"$ref"`
	Required   []string         `json:"required"   yaml:"required"`
	Properties map[string]shape `json:"properties" yaml:"properties"`
	Items      *shape           `json:"items"      yaml:"items"`
	Defs       map[string]shape `json:"$defs"      yaml:"-"`
}

// fields are the paths of s's properties, and whether each is required.
func (s shape) fields(schemas map[string]shape, at string) map[string]bool {
	if s.Ref != "" {
		s = schemas[s.Ref[strings.LastIndex(s.Ref, "/")+1:]]
	}
	if s.Items != nil {
		return s.Items.fields(schemas, at+"[]")
	}
	out := map[string]bool{}
	for name, property := range s.Properties {
		out[at+"."+name] = slices.Contains(s.Required, name)
		maps.Copy(out, property.fields(schemas, at+"."+name))
	}
	return out
}

// TestUnitStreamedEventsAreDescribed checks that the API describes each event
// a stream sends with the fields its kind has, since a stream sends the stored
// document as it is.
func TestUnitStreamedEventsAreDescribed(t *testing.T) {
	served, err := repofiles.Read(t, "api/api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]shape `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(served, &doc); err != nil {
		t.Fatal(err)
	}
	for name, schema := range map[string][]byte{
		"EventRunUpdated": runsapi.UpdatedSchema, "EventDriftDetected": runsapi.DriftDetectedSchema,
		"EventPolicyEvaluated": policyapi.EvaluatedSchema, "EventWorkerUpdated": workersapi.WorkerUpdatedSchema,
	} {
		var kind shape
		if err := json.Unmarshal(schema, &kind); err != nil {
			t.Fatal(err)
		}
		sent, described := kind.fields(kind.Defs, name), shape{Ref: name}.fields(doc.Components.Schemas, name)
		for field := range sent {
			if _, ok := described[field]; !ok {
				t.Errorf("%s is sent and not described", field)
			}
		}
		for field, required := range described {
			if always, ok := sent[field]; !ok || required && !always {
				t.Errorf("%s is described and not always sent", field)
			}
		}
	}
}
