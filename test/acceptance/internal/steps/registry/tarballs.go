package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"

	"github.com/cucumber/godog"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// tarballSteps serve gzipped tarballs over TLS, as a pipeline's artifact
// store serves a module it packaged, under a certificate the scenario's
// servers trust through registry.modules.ca_file.
type tarballSteps struct {
	w   *harness.World
	srv *httptest.Server
	mux *chi.Mux
}

func (s *tarballSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^a tarball "(\w+)" is served over TLS with the files:$`, s.serve)
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if s.srv != nil {
			s.srv.Close()
			s.srv = nil
		}
		return ctx, err
	})
}

// tarballCA is the file in the scenario's directory that names the
// tarball server's certificate.
const tarballCA = "registry-ca.pem"

// serve packs table's paths and contents under one top-level directory,
// name, as a forge's archive download holds them, serves it at
// {name.url} with its Content-Length, and names the server's certificate
// in registry.modules.ca_file of the servers the scenario starts from
// now on.
func (s *tarballSteps) serve(name string, table *godog.Table) error {
	body, err := wrappedTarball(name, table)
	if err != nil {
		return err
	}
	if s.srv == nil {
		s.mux = chi.NewRouter()
		s.srv = httptest.NewTLSServer(s.mux)
		file := filepath.Join(s.w.Dir, tarballCA)
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.srv.Certificate().Raw})
		if err := os.WriteFile(file, cert, 0o600); err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		section := map[string]any{}
		maps.Copy(section, s.w.Settings["registry"])
		modules, _ := section["modules"].(map[string]any)
		modules = maps.Clone(modules)
		if modules == nil {
			modules = map[string]any{}
		}
		modules["ca_file"] = file
		section["modules"] = modules
		s.w.Settings["registry"] = section
	}
	s.mux.Get("/"+name+".tar.gz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	})
	s.w.IDs[name+".url"] = s.srv.URL + "/" + name + ".tar.gz"
	return nil
}

// wrappedTarball is a gzipped tarball of table's paths and contents below
// the directory top.
func wrappedTarball(top string, table *godog.Table) ([]byte, error) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for i, row := range table.Rows {
		if len(row.Cells) != 2 {
			return nil, fmt.Errorf("%w: row %d: want path and content", harness.ErrStep, i+1)
		}
		content := row.Cells[1].Value
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg, Name: top + "/" + row.Cells[0].Value, Mode: 0o644, Size: int64(len(content)),
		}); err != nil {
			return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return b.Bytes(), nil
}
