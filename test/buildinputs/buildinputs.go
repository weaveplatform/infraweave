package buildinputs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// ErrInputs is returned when go list's output does not parse or a file it
// names cannot be stat'd.
var ErrInputs = errors.New("build inputs")

// fields are the go list fields Stat reads.
const fields = "Dir,Module,GoFiles,CgoFiles,SFiles,EmbedFiles"

// Args are go list's arguments for the packages of patterns and every
// package they import, in the form Stat reads.
func Args(patterns ...string) []string {
	return append([]string{"list", "-deps", "-json=" + fields}, patterns...)
}

// listed is one package of go list's output, whose field names are Go's.
//
//nolint:tagliatelle // go list's field names
type listed struct {
	Dir    string `json:"Dir"`
	Module *struct {
		Main  bool   `json:"Main"`
		GoMod string `json:"GoMod"`
	} `json:"Module"`
	GoFiles    []string `json:"GoFiles"`
	CgoFiles   []string `json:"CgoFiles"`
	SFiles     []string `json:"SFiles"`
	EmbedFiles []string `json:"EmbedFiles"`
}

// Stat stats every file of a main-module package that the go list output
// of Args names, and the main module's go.mod and go.sum, and returns how
// many it stat'd. A go.sum that does not exist is stat'd as missing.
func Stat(listing io.Reader) (int, error) {
	var files []string
	modules := map[string]bool{}
	dec := json.NewDecoder(listing)
	for {
		var p listed
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("%w: go list output: %w", ErrInputs, err)
		}
		if p.Module == nil || !p.Module.Main {
			continue
		}
		if !modules[p.Module.GoMod] {
			modules[p.Module.GoMod] = true
			files = append(files, p.Module.GoMod)
			if _, err := os.Stat(filepath.Join(filepath.Dir(p.Module.GoMod), "go.sum")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return 0, fmt.Errorf("%w: %w", ErrInputs, err)
			}
		}
		for _, f := range slices.Concat(p.GoFiles, p.CgoFiles, p.SFiles, p.EmbedFiles) {
			files = append(files, filepath.Join(p.Dir, f))
		}
	}
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			return 0, fmt.Errorf("%w: %w", ErrInputs, err)
		}
	}
	return len(files) + len(modules), nil
}
