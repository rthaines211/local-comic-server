//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestParentEnd starts a program that starts this test again and is killed.
func TestParentEnd(t *testing.T) {
	if file := os.Getenv("LCS_TEST_PARENT"); file != "" {
		os.WriteFile(file+".up", nil, 0o644)
		parentEnd()
		os.WriteFile(file, nil, 0o644)
		return
	}
	file := filepath.Join(t.TempDir(), "over")
	there := func(path string, wait time.Duration) bool {
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(path); err == nil {
				return true
			}
		}
		return false
	}
	app := exec.Command("/bin/sh", "-c", `"$0" -test.run '^TestParentEnd$' & sleep 60`, os.Args[0])
	app.Env = append(os.Environ(), "LCS_TEST_PARENT="+file)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	if !there(file+".up", 10*time.Second) {
		t.Fatal("it didn't start")
	}
	if there(file, 500*time.Millisecond) {
		t.Fatal("it said so while its parent was there")
	}
	app.Process.Kill()
	app.Wait()
	if !there(file, 5*time.Second) {
		t.Error("it didn't notice")
	}
}
