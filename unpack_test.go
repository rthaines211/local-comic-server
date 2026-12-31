package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnpack(t *testing.T) {
	for _, name := range []string{"server/testdata/test.cbz", "archive/testdata/rar5.cbr", "archive/testdata/solid.cb7",
		"archive/testdata/ustar.cbt", "archive/testdata/epub/calibre.epub"} {
		dir := filepath.Join(t.TempDir(), "pages")
		var out bytes.Buffer
		if err := unpackComic(name, dir, &out); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		var said unpacked
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &said); err != nil {
			t.Errorf("%s: %q: %v", name, lines, err)
		}
		pages, _ := os.ReadDir(dir)
		first, _ := filepath.Glob(filepath.Join(dir, "1.*"))
		if said.Pages == 0 || len(pages) != said.Pages || len(lines) != said.Pages+1 || len(first) != 1 {
			t.Errorf("%s: said %+v in %d lines, wrote %d", name, said, len(lines), len(pages))
		}
	}
}

func TestUnpackSaysWhyNot(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.cbz")
	os.WriteFile(empty, nil, 0o644)
	for name, want := range map[string]string{
		"archive/testdata/rar5-locked.cbr": "password",
		empty:                              "no pages",
		"nowhere.cbz":                      "isn't there",
	} {
		err := unpackComic(name, t.TempDir(), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReopenApp(t *testing.T) {
	dir := t.TempDir()
	was := openCommand
	t.Cleanup(func() { openCommand = was; appCrashed.Store(false) })
	openCommand = filepath.Join(dir, "open")
	os.WriteFile(openCommand, []byte("#!/bin/sh\necho \"$@\" >> "+filepath.Join(dir, "said")+"\n"), 0o755)
	said := func() string { b, _ := os.ReadFile(filepath.Join(dir, "said")); return strings.TrimSpace(string(b)) }

	t.Setenv("LCS_REOPEN", "/Applications/LCS.app")
	t.Setenv("CFFIXED_USER_HOME", "")
	reopenApp()
	if said() != "" {
		t.Errorf("opened after a quit: %s", said())
	}
	appCrashed.Store(true)
	reopenApp()
	reopenApp()
	if want := "-g /Applications/LCS.app --args --reopened"; said() != want {
		t.Errorf("said %q, want %q", said(), want)
	}
	t.Setenv("HOME", "/tmp/h")
	t.Setenv("CFFIXED_USER_HOME", "/tmp/h")
	if got := strings.Join(reopenArgs("/T/LCS.app"), " "); got != "-g --env HOME=/tmp/h --env CFFIXED_USER_HOME=/tmp/h /T/LCS.app --args --reopened" {
		t.Error(got)
	}
}
