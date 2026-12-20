package main

import (
	"bytes"
	"os"
	"testing"
)

func TestGeneratedContract(t *testing.T) {
	raw, e := os.ReadFile("../../idl/openapi.yaml")
	if e != nil {
		t.Fatal(e)
	}
	for name, expected := range generate(raw) {
		actual, e := os.ReadFile("../../docs/" + name)
		if e != nil || !bytes.Equal(expected, actual) {
			t.Fatalf("%s stale, run make gen", name)
		}
	}
}
