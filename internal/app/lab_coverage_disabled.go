//go:build !labcoverage

package app

import "github.com/go-chi/chi/v5"

func addLabCoverage(Operations) {}

func mountLabCoverage(*chi.Mux) {}
