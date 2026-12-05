//go:build labcoverage

package app

import (
	"bytes"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

func addLabCoverage(ops Operations) {
	if os.Getenv("GOCOVERDIR") != "" {
		ops[http.MethodGet+" "+labcoverage.ServerPath] = Operation{}
	}
}

func mountLabCoverage(r *chi.Mux) {
	if scratch := os.Getenv("GOCOVERDIR"); scratch != "" {
		r.Get(labcoverage.ServerPath, func(w http.ResponseWriter, _ *http.Request) {
			var archive bytes.Buffer
			if err := labcoverage.Write(&archive, scratch); err != nil {
				http.Error(w, "coverage snapshot failed", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", labcoverage.ContentType)
			_, _ = archive.WriteTo(w)
		})
	}
}
