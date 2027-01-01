//go:build darwin && cgo

package macbridge

import (
	"os/exec"
	"strings"
	"testing"
)

func TestTimeMachineSkips(t *testing.T) {
	dir := t.TempDir()
	if err := LeaveOutOfBackups(dir); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("xattr", dir).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "com_apple_backup_excludeItem") {
		t.Errorf("%s, %v", out, err)
	}
	if err := LeaveOutOfBackups(dir + "/nowhere"); err == nil {
		t.Error("no error for a folder that isn't there")
	}
}

func TestOwnDisk(t *testing.T) {
	if !OwnDisk(t.TempDir()) || OwnDisk("/nowhere/at/all") {
		t.Error("wrong about this Mac's disk")
	}
	t.Logf("on battery: %v", OnBattery()) // whatever it is, asking must not crash
}
