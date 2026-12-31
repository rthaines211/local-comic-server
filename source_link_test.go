package main

import (
	"archive/tar"
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"
)

// The status page links to the code of the version that runs. LCS for the Mac is
// built from git archive, which has to write the commit down.
func TestGitArchiveNamesItsCommit(t *testing.T) {
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Skip("not in a git checkout")
	}
	out, err := exec.Command("git", "archive", "--worktree-attributes", "HEAD", "server/admin/commit.txt").Output()
	if err != nil {
		t.Fatalf("git archive: %v", err)
	}
	tr := tar.NewReader(bytes.NewReader(out))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			t.Fatal("no commit.txt in the archive")
		} else if err != nil {
			t.Fatal(err)
		}
		if h.Name != "server/admin/commit.txt" {
			continue
		}
		b, _ := io.ReadAll(tr)
		if got, want := strings.TrimSpace(string(b)), strings.TrimSpace(string(head)); got != want {
			t.Errorf("commit.txt says %q, want %q", got, want)
		}
		return
	}
}
