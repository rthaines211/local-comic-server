package server

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// innerShare is a library folder with a series of its own and a share mounted
// inside it, on a folder called NAS. It has been scanned.
func innerShare(t *testing.T) (srv *Server, root, nas string, devs map[string]uint64) {
	t.Helper()
	srv, root = newTestServer(t), t.TempDir()
	nas = filepath.Join(root, "NAS")
	addComics(t, root, "Alpha/Alpha 001.cbz", "NAS/Beta/Beta 001.cbz", "NAS/Beta/Beta 002.cbz", "NAS/More/Delta/Delta 001.cbz", "NAS/Echo 001.cbz")
	devs = fakeDevices(t)
	devs[nas] = 7
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	return srv, root, nas, devs
}

func wantInnerKept(t *testing.T, srv *Server) {
	t.Helper()
	got := library(t, srv.Store)
	for _, want := range []string{"nas--beta: Beta 001.cbz, Beta 002.cbz", "nas--more--delta: Delta 001.cbz", "nas: Echo 001.cbz"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	wantRows(t, srv.Store, "nas--beta", 2)
}

func TestInnerShareGone(t *testing.T) {
	for what, lose := range map[string]func(nas string, devs map[string]uint64){
		"empty folder left": func(nas string, devs map[string]uint64) { emptyDir(t, nas); delete(devs, nas) },
		"folder gone too":   func(nas string, devs map[string]uint64) { os.RemoveAll(nas); delete(devs, nas) },
		"stray files": func(nas string, devs map[string]uint64) {
			emptyDir(t, nas)
			delete(devs, nas)
			addComics(t, nas, "Beta/Beta 003.cbz")
		},
	} {
		t.Run(what, func(t *testing.T) {
			srv, root, nas, devs := innerShare(t)
			lose(nas, devs)
			addComics(t, root, "New/New 001.cbz")
			os.RemoveAll(filepath.Join(root, "Alpha"))
			for range 2 {
				snap := mustScan(t, srv, root)
				wantInnerKept(t, srv)
				if !slices.Equal(snap.UnreadableFolders, []string{nas}) {
					t.Errorf("unreadable folders %q", snap.UnreadableFolders)
				}
			}
			wantGone(t, srv.Store, "alpha") // the rest is scanned as always
			if _, err := srv.Store.GetSeries("new"); err != nil {
				t.Error("new series:", err)
			}

			// Back, with one series less.
			emptyDir(t, nas)
			devs[nas] = 9
			addComics(t, nas, "Beta/Beta 001.cbz", "Beta/Beta 002.cbz", "Echo 001.cbz")
			if snap := mustScan(t, srv, root); len(snap.UnreadableFolders) != 0 {
				t.Errorf("back, and unreadable: %q", snap.UnreadableFolders)
			}
			wantRows(t, srv.Store, "nas--beta", 2)
			wantGone(t, srv.Store, "nas--more--delta")
		})
	}
}

// It goes away after its folders were listed.
func TestInnerShareGoneDuringScan(t *testing.T) {
	srv, root, nas, devs := innerShare(t)
	os.RemoveAll(filepath.Join(nas, "More"))
	addComics(t, root, "Zed/Zed 001.cbz")
	readComicDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "Zed" {
			emptyDir(t, nas)
			delete(devs, nas)
		}
		return os.ReadDir(dir)
	}
	t.Cleanup(func() { readComicDir = os.ReadDir })
	mustScan(t, srv, root)
	wantInnerKept(t, srv)
}

// Its comics stop opening: the library folder around it is scanned to the end.
func TestInnerShareFailsDuringScan(t *testing.T) {
	srv, root, nas, _ := innerShare(t)
	for _, s := range []string{"A", "B", "C", "D", "E", "F"} {
		addComics(t, nas, s+"/"+s+" 001.cbz")
	}
	breakDrive(t, nas)
	addComics(t, root, "Zed/Zed 001.cbz")
	snap := mustScan(t, srv, root)
	wantInnerKept(t, srv)
	if !slices.Equal(snap.UnreadableFolders, []string{nas}) {
		t.Errorf("unreadable folders %q", snap.UnreadableFolders)
	}
	if _, err := srv.Store.GetSeries("zed"); err != nil {
		t.Error("the rest wasn't scanned:", err)
	}
}

// Someone copied the comics over and doesn't use the share any more: an
// ordinary folder from then on.
func TestInnerShareReplacedByAFolder(t *testing.T) {
	srv, root, nas, devs := innerShare(t)
	delete(devs, nas)
	if snap := mustScan(t, srv, root); len(snap.UnreadableFolders) != 0 {
		t.Errorf("unreadable folders %q", snap.UnreadableFolders)
	}
	os.RemoveAll(nas)
	mustScan(t, srv, root)
	wantGone(t, srv.Store, "nas--beta")
}

// Taking the library folder out forgets the share too.
func TestInnerShareForgottenWithItsFolder(t *testing.T) {
	srv, _, _, _ := innerShare(t)
	mustScan(t, srv, t.TempDir())
	if left, err := srv.Store.InnerMounts(); err != nil || len(left) != 0 {
		t.Errorf("%q, %v", left, err)
	}
	wantGone(t, srv.Store, "nas--beta")
}

// An unreadable folder doesn't make its folders look like other drives.
func TestFoldersInAnUnreadableFolderAreNoMounts(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Bad/Beta/Beta 001.cbz")
	readComicDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "Bad" {
			return nil, os.ErrPermission
		}
		return os.ReadDir(dir)
	}
	t.Cleanup(func() { readComicDir = os.ReadDir })
	mustScan(t, srv, root)
	if m, err := srv.Store.InnerMounts(); err != nil || len(m) != 0 {
		t.Errorf("%q, %v", m, err)
	}
}

// The same with a real mount, where the test may make one.
func TestInnerShareRealMount(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	nas := filepath.Join(root, "NAS")
	addComics(t, root, "Alpha/Alpha 001.cbz", "NAS/.keep/x.cbz")
	if out, err := osexec.Command("mount", "-t", "tmpfs", "none", nas).CombinedOutput(); err != nil {
		t.Skipf("can't mount here: %v %s", err, out)
	}
	t.Cleanup(func() { osexec.Command("umount", nas).Run() })
	addComics(t, nas, "Beta/Beta 001.cbz", "Beta/Beta 002.cbz")
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	if out, err := osexec.Command("umount", nas).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	snap := mustScan(t, srv, root)
	wantRows(t, srv.Store, "nas--beta", 2)
	if !slices.Equal(snap.UnreadableFolders, []string{nas}) {
		t.Errorf("unreadable folders %q", snap.UnreadableFolders)
	}
}
