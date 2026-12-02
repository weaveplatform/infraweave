package xt_test

import (
	"os"
	"path/filepath"
	"testing"

	"example.test/fixture/helper"
	"example.test/fixture/xt"
)

func TestUnitName(t *testing.T) {
	if xt.Name == "" {
		t.Fatal("no name")
	}
	if _, err := os.ReadDir(filepath.Join(helper.Root)); err != nil {
		t.Fatal(err)
	}
}
