package visiodraw

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGuestResultRejectsIncompleteOrInvalidPublication(t *testing.T) {
	for _, prefix := range []string{"", "PDF1 99999999", "PDF1 00000003", "PDF1 00000100", "PDF1 00000005"} {
		out := t.TempDir()
		data := make([]byte, header+5)
		copy(data, prefix)
		if prefix == "PDF1 00000100" {
			copy(data[header:], "%PDF-")
		}
		if err := readResult(bytes.NewReader(data), out); err == nil {
			t.Fatal("accepted invalid guest result")
		}
	}
}

func TestGuestResultDoesNotOverwriteExistingPreview(t *testing.T) {
	out := t.TempDir()
	file := filepath.Join(out, "drawing.pdf")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, header+5)
	copy(data, "PDF1 00000005")
	copy(data[header:], "%PDF-")
	if err := readResult(bytes.NewReader(data), out); err == nil {
		t.Fatal("overwrote existing preview")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "original" {
		t.Fatal("changed existing preview")
	}
}
