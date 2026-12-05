package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureLab(t *testing.T) *Deployment {
	t.Helper()
	m := Deployment{Schema: DeploymentSchema, Owner: "iw-lab-test", Suite: "policies", Services: &Services{}}
	m.Services.Postgres.Container = strings.Repeat("a", 64)
	m.Services.Postgres.DSN = "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"
	m.Services.ObjectStore.Container = strings.Repeat("b", 64)
	m.Services.ObjectStore.Endpoint = "http://127.0.0.1:9000"
	m.Services.Gitea.Container = strings.Repeat("c", 64)
	m.Services.Gitea.URL = "https://127.0.0.1:3000"
	m.Services.Gitea.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	return &m
}

func labInspect(m *Deployment) DockerCommand {
	return func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) != 2 || args[0] != "inspect" {
			return nil, fmt.Errorf("unexpected mutation: %v", args)
		}
		service := map[string]string{m.Services.Postgres.Container: "postgres", m.Services.ObjectStore.Container: "objectstore", m.Services.Gitea.Container: "gitea"}[args[1]]
		if service == "" {
			return nil, errors.New("unknown container")
		}
		port := map[string]string{"postgres": "5432", "objectstore": "9000", "gitea": "3000"}[service]
		return json.Marshal([]any{map[string]any{
			"State": map[string]bool{"Running": true},
			"Config": map[string]any{"Labels": map[string]string{
				"io.infraweave.lab.owner": m.Owner, "io.infraweave.lab.batch": m.Suite, "io.infraweave.lab.managed-by": "terraform", "io.infraweave.lab.service": service,
			}},
			"NetworkSettings": map[string]any{"Ports": map[string]any{port + "/tcp": []any{map[string]string{"HostIp": "127.0.0.1", "HostPort": port}}}},
		}})
	}
}

func TestUnitLabServicesBoundary(t *testing.T) {
	valid := fixtureLab(t)
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeDeployment(raw); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Services){
		"container":             func(s *Services) { s.Postgres.Container = "--privileged" },
		"remote database":       func(s *Services) { s.Postgres.DSN = "postgres://secret@example.com:5432/prod" },
		"overlapping endpoints": func(s *Services) { s.Postgres.DSN = s.ObjectStore.Endpoint },
		"remote store":          func(s *Services) { s.ObjectStore.Endpoint = "http://example.com:9000" },
		"malformed URL":         func(s *Services) { s.Gitea.URL = "https://127.0.0.1:%/" },
		"missing port":          func(s *Services) { s.Gitea.URL = "https://127.0.0.1" },
		"insecure Gitea":        func(s *Services) { s.Gitea.URL = "http://127.0.0.1:3000" },
		"relative CA":           func(s *Services) { s.Gitea.CAFile = "ca.pem" },
	} {
		t.Run(name, func(t *testing.T) {
			m := *valid
			services := *valid.Services
			m.Services = &services
			mutate(m.Services)
			b, _ := json.Marshal(m)
			_, err := DecodeDeployment(b)
			if !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "manifest services:") || strings.Contains(err.Error(), "secret") {
				t.Fatalf("invalid services passed or echoed: %v", err)
			}
		})
	}
}

func TestUnitLabBorrowingRequiresTerraformOwnership(t *testing.T) {
	m := fixtureLab(t)
	if err := verifyLab(t.Context(), m, labInspect(m)); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"io.infraweave.lab.owner", "io.infraweave.lab.batch", "io.infraweave.lab.managed-by", "io.infraweave.lab.service", "stopped", "malformed", "wrong count", "Docker failure", "foreign endpoint", "missing state", "missing config", "missing network"} {
		t.Run(label, func(t *testing.T) {
			run := func(ctx context.Context, args ...string) ([]byte, error) {
				if label == "Docker failure" {
					return nil, ErrLab
				}
				if label == "malformed" {
					return []byte("not JSON"), nil
				}
				if label == "wrong count" {
					return []byte("[]"), nil
				}
				raw, err := labInspect(m)(ctx, args...)
				if err != nil {
					return nil, err
				}
				var inspected []map[string]any
				if err := json.Unmarshal(raw, &inspected); err != nil {
					return nil, err
				}
				switch label {
				case "missing state":
					inspected[0]["State"] = nil
				case "missing config":
					inspected[0]["Config"] = nil
				case "missing network":
					inspected[0]["NetworkSettings"] = nil
				case "foreign endpoint":
					inspected[0]["NetworkSettings"] = map[string]any{"Ports": map[string]any{}}
				case "stopped":
					inspected[0]["State"].(map[string]any)["Running"] = false
				default:
					inspected[0]["Config"].(map[string]any)["Labels"].(map[string]any)[label] = "different-owner"
				}
				return json.Marshal(inspected)
			}
			if err := verifyLab(t.Context(), m, run); !errors.Is(err, ErrLab) {
				t.Fatalf("foreign or unavailable dependency was accepted: %v", err)
			}
		})
	}
}
