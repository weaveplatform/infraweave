package reader

import (
	"os"
	"path/filepath"
	"testing"

	"example.test/fixture/helper"
	renamed "example.test/fixture/xt"
)

// Twice is also a constant of the external test package in this
// directory, so the name stands for no one value.
const Twice = "../charts"

var scripts = filepath.Join("..", "scripts")

var (
	guide, sample = "../docs/guide.md", ("../core/testdata/" + "*.json")
	unused        = map[string]string{"../README.md": "../charts/values.yaml"}
	first, second = pair()
)

const (
	c0 = c1
	c1 = c2
	c2 = c3
	c3 = c4
	c4 = c5
	c5 = c6
	c6 = c7
	c7 = c8
	c8 = c9
	c9 = "../leaf"
)

type tagged struct {
	Path string `json:"../charts"`
}

func pair() (string, string) { return "../leaf/leaf.go", "" }

func TestUnitReads(t *testing.T) {
	read(t, Chart)
	read(t, "../charts/"+t.Name())
	read(t, "../charts/values"+t.Name())
	read(t, filepath.Join(scripts, "run.sh"))
	read(t, guide, sample)
	docs := filepath.Join("..", "docs")
	read(t, filepath.Join(docs, t.Name(), "guide.md"))
	read(t, filepath.Join(helper.Root, "go.mod"))
	read(t, filepath.Join("testdata", "own.txt"))
	read(t, filepath.Clean("../assets/files/a.txt"))
	read(t, filepath.Join("../assets/*/"+t.Name()))
	read(t, tagged{Path: "../leaf"}.Path)
	read(t, "../missing/file.txt", "/abs", "../../outside", "", "name"+t.Name(), "../core/core.go/"+t.Name())
	read(t, filepath.Join(t.Name(), "../mid"), filepath.Base("../mid/mid.go"), renamed.Name, os.DevNull)
	read(t, "../core/[", `..\app\app.go`, "../ch*/values.yaml", c0, first, second)
	_ = 12 + 1
	_ = unused
}

func TestUnitShadows(t *testing.T) {
	scripts := t.Name()
	read(t, scripts, Twice)
	dir := "../xt"
	dir = "../helper"
	var once, again = "../cmd", t.Name()
	again += once
	kept := "../mid"
	ptr := &kept
	count := 0
	count++
	func(guide string) { read(t, guide, dir, again, *ptr) }(dir)
	for _, sample := range []string{} {
		read(t, sample)
	}
	var filepath paths
	read(t, filepath.Join("../app"), filepath.name, helper.Root+"/go.sum")
	_ = count
}

func TestAccReads(t *testing.T) {
	read(t, "../README.md")
}

type paths struct{ name string }

func (paths) Join(...string) string { return "" }

func (p paths) read(t *testing.T) {
	read(t, "../core", p.name)
}

func read(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(name); err != nil {
			t.Log(err)
		}
	}
}
