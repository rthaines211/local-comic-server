//go:build linux

package wholeserver

import (
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// slowDrive is a folder seen through a drive that takes a while over
// everything, as a network drive does, and that counts what it is asked.
type slowDrive struct {
	fuse.RawFileSystem
	wait time.Duration

	looks, opens, reads, lists, readBytes atomic.Int64
}

// asked is what the drive was asked since a moment.
type asked struct{ looks, opens, reads, lists, readBytes int64 }

func (d *slowDrive) asked() asked {
	return asked{d.looks.Load(), d.opens.Load(), d.reads.Load(), d.lists.Load(), d.readBytes.Load()}
}

func (a asked) since(b asked) asked {
	return asked{a.looks - b.looks, a.opens - b.opens, a.reads - b.reads, a.lists - b.lists, a.readBytes - b.readBytes}
}

func (a asked) all() int64 { return a.looks + a.opens + a.reads + a.lists }

func (d *slowDrive) count(n *atomic.Int64) { n.Add(1); time.Sleep(d.wait) }

func (d *slowDrive) Lookup(cancel <-chan struct{}, in *fuse.InHeader, name string, out *fuse.EntryOut) fuse.Status {
	d.count(&d.looks)
	return d.RawFileSystem.Lookup(cancel, in, name, out)
}

func (d *slowDrive) GetAttr(cancel <-chan struct{}, in *fuse.GetAttrIn, out *fuse.AttrOut) fuse.Status {
	d.count(&d.looks)
	return d.RawFileSystem.GetAttr(cancel, in, out)
}

func (d *slowDrive) Open(cancel <-chan struct{}, in *fuse.OpenIn, out *fuse.OpenOut) fuse.Status {
	d.count(&d.opens)
	status := d.RawFileSystem.Open(cancel, in, out)
	// Or the system reads the file past this drive.
	out.OpenFlags &^= fuse.FOPEN_PASSTHROUGH
	out.BackingID = 0
	return status
}

func (d *slowDrive) Read(cancel <-chan struct{}, in *fuse.ReadIn, buf []byte) (fuse.ReadResult, fuse.Status) {
	d.count(&d.reads)
	d.readBytes.Add(int64(in.Size))
	return d.RawFileSystem.Read(cancel, in, buf)
}

func (d *slowDrive) OpenDir(cancel <-chan struct{}, in *fuse.OpenIn, out *fuse.OpenOut) fuse.Status {
	d.count(&d.lists)
	return d.RawFileSystem.OpenDir(cancel, in, out)
}

func (d *slowDrive) ReadDir(cancel <-chan struct{}, in *fuse.ReadIn, out *fuse.DirEntryList) fuse.Status {
	d.count(&d.lists)
	return d.RawFileSystem.ReadDir(cancel, in, out)
}

func (d *slowDrive) ReadDirPlus(cancel <-chan struct{}, in *fuse.ReadIn, out *fuse.DirEntryList) fuse.Status {
	d.count(&d.lists)
	return d.RawFileSystem.ReadDirPlus(cancel, in, out)
}

// slowly shows dir at another path, through a drive that waits this long before
// each answer.
func slowly(t *testing.T, dir string, wait time.Duration) (*slowDrive, string) {
	t.Helper()
	root, err := fs.NewLoopbackRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	second := time.Second // a network drive's answers are good for a moment too
	d := &slowDrive{RawFileSystem: fs.NewNodeFS(root, &fs.Options{EntryTimeout: &second, AttrTimeout: &second}), wait: wait}
	at := t.TempDir()
	srv, err := fuse.NewServer(d, at, &fuse.MountOptions{DirectMount: true, FsName: "slowdrive", Name: "slowdrive"})
	if err != nil {
		t.Fatalf("mounting the slow drive: %v", err)
	}
	go srv.Serve()
	if err := srv.WaitMount(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := srv.Unmount(); err != nil {
			t.Logf("unmounting the slow drive: %v", err)
			exec.Command("umount", "-l", at).Run()
		}
	})
	return d, at
}
