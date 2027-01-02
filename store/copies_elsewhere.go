package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The nightly copies are beside the library, and go with it when its disk breaks.
// So each can be copied on to a folder on another disk, or one that a cloud
// keeps. That disk can be away: then LCS says so and tries again each hour, and
// everything else goes on.
//
// A disk that is away must not get a folder of its own name on this one, which
// would take the copies and look fine. So the chosen folder is never made, and
// the folder LCS makes inside it has to be there again the next time: with Docker,
// where a disk goes that isn't connected there is an empty folder.

// CopiesElsewhere is how that goes.
type CopiesElsewhere struct {
	Dir     string    `json:"dir"`               // "" when it is off
	Folder  string    `json:"folder"`            // in Dir, where the copies are
	Last    time.Time `json:"last,omitzero"`     // when the last copy got there
	Copying bool      `json:"copying,omitempty"` // now
	Problem string    `json:"problem,omitempty"` // why tonight's isn't there
}

const (
	NoticeElsewhere = "copy_not_elsewhere"
	elsewhereNotice = -1 << 41 // its id, see outsideNotice

	elsewhereQuiet = 7 * 24 * time.Hour // after an OK
)

// elsewherePatience is how long a copy may take before its disk is said not to
// answer; a var for tests. It isn't stopped: nothing can stop it.
var elsewherePatience = 5 * time.Minute

type elsewhere struct {
	mu      sync.Mutex
	kept    elsewhereKept
	copying bool
	problem string
	since   time.Time // of the problem
	ask     chan chan struct{}
}

// elsewhereKept is what outlives a restart, in a file beside the library.
type elsewhereKept struct {
	Dir    string    `json:"dir"`
	Begun  bool      `json:"begun"` // the folder in Dir was made
	Name   string    `json:"name"`  // the last copy that got there
	Last   time.Time `json:"last,omitzero"`
	Hidden time.Time `json:"hidden,omitzero"` // no notice until then
}

func (s *Store) elsewherePath() string {
	return filepath.Join(filepath.Dir(s.path), "copies_elsewhere.json")
}

// KeepCopiesIn has the nightly copies go to dir too, or nowhere else with "". It
// is for the start; ChangeCopiesDir is for someone's choice.
func (s *Store) KeepCopiesIn(dir string) {
	e := &s.elsewhere
	e.mu.Lock()
	defer e.mu.Unlock()
	if b, err := os.ReadFile(s.elsewherePath()); err == nil {
		json.Unmarshal(b, &e.kept)
	}
	if e.kept.Dir != dir {
		e.kept = elsewhereKept{Dir: dir}
	}
}

// ChangeCopiesDir is KeepCopiesIn for a folder someone chose just now: it begins
// anew, also when it is the same. A copy is made at once, so that they see that it
// works; done is closed when that is over.
func (s *Store) ChangeCopiesDir(dir string) (done chan struct{}) {
	e := &s.elsewhere
	e.mu.Lock()
	e.kept, e.problem, e.copying = elsewhereKept{Dir: dir}, "", false
	s.saveElsewhereLocked()
	e.mu.Unlock()
	done = make(chan struct{})
	if dir == "" {
		close(done)
		return done
	}
	go func() {
		select {
		case s.askElsewhere() <- done:
		case <-time.After(time.Minute): // it is busy, and comes to it by itself
			close(done)
		}
	}()
	return done
}

func (s *Store) askElsewhere() chan chan struct{} {
	e := &s.elsewhere
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ask == nil {
		e.ask = make(chan chan struct{})
	}
	return e.ask
}

func (s *Store) saveElsewhereLocked() {
	b, err := json.Marshal(s.elsewhere.kept)
	if err == nil {
		err = os.WriteFile(s.elsewherePath(), b, 0o600)
	}
	if err != nil {
		log.Printf("copies elsewhere: %v", err)
	}
}

// CopiesElsewhere says how it goes, without asking the disk.
func (s *Store) CopiesElsewhere() CopiesElsewhere {
	e := &s.elsewhere
	e.mu.Lock()
	defer e.mu.Unlock()
	c := CopiesElsewhere{Dir: e.kept.Dir, Last: e.kept.Last, Copying: e.copying, Problem: e.problem}
	if c.Dir != "" {
		c.Folder = s.elsewhereFolder()
	}
	return c
}

// elsewhereFolder has the library's own id, for two that are copied to one disk.
func (s *Store) elsewhereFolder() string {
	id, err := s.ServerID()
	if err != nil || len(id) < 8 {
		return "LCS copies"
	}
	return "LCS copies " + id[:8]
}

// copyElsewhere brings the newest nightly copy to the other disk when it isn't
// there yet. It returns when that is done or takes too long.
func (s *Store) copyElsewhere(dbPath string) {
	e := &s.elsewhere
	from := newestNightly(dbPath)
	folder := s.elsewhereFolder()
	e.mu.Lock()
	kept := e.kept
	if kept.Dir == "" || from == "" || filepath.Base(from) == kept.Name || e.copying {
		e.mu.Unlock()
		return
	}
	e.copying = true
	e.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		err := copyInto(from, kept.Dir, folder, kept.Begun, nightlyCopy.prefix(dbPath))
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.kept.Dir != kept.Dir || e.kept.Name != kept.Name {
			return // another folder was chosen meanwhile
		}
		e.copying = false
		if err != nil {
			s.troubleElsewhereLocked(elsewhereProblem(kept.Dir, err), err)
			return
		}
		log.Printf("store: copied %s to %s", filepath.Base(from), filepath.Join(kept.Dir, folder))
		e.problem = ""
		e.kept = elsewhereKept{Dir: kept.Dir, Begun: true, Name: filepath.Base(from), Last: time.Now()}
		s.saveElsewhereLocked()
	}()
	select {
	case <-done:
	case <-time.After(elsewherePatience):
		e.mu.Lock()
		if e.copying && e.kept.Dir == kept.Dir {
			s.troubleElsewhereLocked(fmt.Sprintf("The disk with %s isn't answering. Connect it again.", kept.Dir), errors.New("no answer"))
		}
		e.mu.Unlock()
	}
}

func (s *Store) troubleElsewhereLocked(problem string, err error) {
	e := &s.elsewhere
	if e.problem != problem { // not each hour
		log.Printf("store: tonight's copy isn't in %s: %v", e.kept.Dir, err)
		e.since = time.Now()
	}
	e.problem = problem
}

var (
	errDiskAway  = errors.New("the folder isn't there")
	errDiskEmpty = errors.New("LCS's own folder in it is gone")
)

func elsewhereProblem(dir string, err error) string {
	switch {
	case errors.Is(err, errDiskAway):
		return fmt.Sprintf("%s isn't there. Connect its disk.", dir)
	case errors.Is(err, errDiskEmpty):
		return fmt.Sprintf("%s is there, but not LCS's folder in it. Is the right disk connected? If you removed that folder yourself, choose %[1]s again.", dir)
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return fmt.Sprintf("LCS may not write in %s. Allow it, or choose another folder.", dir)
	case IsDiskFull(err), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fmt.Sprintf("The disk with %s is full. Make some room on it.", dir)
	}
	return fmt.Sprintf("LCS couldn't write in %s.", dir)
}

func newestNightly(dbPath string) string {
	dir, prefix := filepath.Join(filepath.Dir(dbPath), updateBackupDir), nightlyCopy.prefix(dbPath)
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if stamp, ours := strings.CutPrefix(e.Name(), prefix); ours && e.Type().IsRegular() {
			if _, err := time.Parse(nightlyCopy.layout+".db", stamp); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return filepath.Join(dir, slices.Max(names))
}

// copyInto copies the library copy from into dir/folder, checks it, and drops the
// oldest there. begun says that dir/folder was there before.
func copyInto(from, dir, folder string, begun bool, prefix string) error {
	if fi, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return errDiskAway
	} else if err != nil {
		return err
	}
	to := filepath.Join(dir, folder)
	if _, err := os.Stat(to); errors.Is(err, fs.ErrNotExist) {
		if begun {
			return errDiskEmpty
		}
		if err := os.Mkdir(to, 0o755); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := filepath.Join(to, prefix+"unfinished") // one name, so that stops don't leave a pile
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // no-op after the rename
	_, err = io.Copy(out, in)
	if err == nil {
		// Not every network drive knows this one.
		if err = out.Sync(); errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
			err = nil
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := checkCopy(tmp); err != nil {
		return err
	}
	final := filepath.Base(from)
	if err := os.Rename(tmp, filepath.Join(to, final)); err != nil {
		return err
	}
	if err := pruneCopies(to, nightlyCopy, prefix, final); err != nil {
		log.Printf("store: removing old library copies: %v", err)
	}
	return nil
}

func (s *Store) elsewhereNotices(now time.Time) []Notice {
	e := &s.elsewhere
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.problem == "" || now.Before(e.kept.Hidden) {
		return nil
	}
	text := e.problem + " LCS tries again each hour. The copies on this disk go on."
	if !e.kept.Last.IsZero() {
		text += " The last one that got there is from " + e.kept.Last.Format("January 2") + "."
	}
	return []Notice{{ID: elsewhereNotice, Kind: NoticeElsewhere, At: e.since, Title: "Tonight's copy of your library isn't on the other disk", Text: text}}
}

func (s *Store) forgetElsewhere(now time.Time) {
	e := &s.elsewhere
	e.mu.Lock()
	defer e.mu.Unlock()
	e.kept.Hidden = now.Add(elsewhereQuiet)
	s.saveElsewhereLocked()
}
