package main

import (
	"debug/buildinfo"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every module that is in the built server has its license in the file.
func TestEveryModuleHasItsLicense(t *testing.T) {
	root := filepath.Join("..", "..")
	text, err := collect(root, "abc")
	if err != nil {
		t.Fatal(err)
	}
	got := string(text)
	for _, want := range []string{"=== LCS server\n", "/tree/abc\n", "GNU AFFERO GENERAL PUBLIC LICENSE", "=== LCS server (pdfium)\n", "=== LCS server (avif)\n", "=== LCS server (jpegxl)\n", "=== Go\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing", want)
		}
	}
	program := filepath.Join(t.TempDir(), "server")
	build := exec.Command("go", "build", "-o", program, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Deps) < 10 {
		t.Fatalf("only %d modules in the server", len(info.Deps))
	}
	for _, dep := range info.Deps {
		if !strings.Contains(got, "=== "+dep.Path+"\n") && !strings.Contains(got, "=== "+dep.Path+" (") {
			t.Errorf("no license of %s", dep.Path)
		}
	}
}
