package rename

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// SameEntry must require actual same-file identity (os.SameFile), not
// just EqualFold: on a case-sensitive filesystem "a" and "A" can be two
// distinct real entries, and bypassing the conflict skip there would let
// os.Rename silently replace the target.
func TestSameEntryRequiresIdentity(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "book.cbz")
	write(t, a)

	variant := filepath.Join(dir, "Book.cbz")
	if _, err := os.Stat(variant); err == nil {
		// Case-insensitive FS (APFS): variant resolves to a — same file, so
		// the bypass is allowed.
		if !SameEntry(a, variant) {
			t.Error("case-variant path to the same file should satisfy SameEntry")
		}
	} else {
		// Case-sensitive FS: create a REAL distinct file at the variant path.
		// EqualFold holds but SameFile must not — bypass refused.
		write(t, variant)
		if SameEntry(a, variant) {
			t.Error("two distinct files differing only by case must NOT satisfy SameEntry")
		}
	}

	// Different names never qualify, regardless of FS.
	b := filepath.Join(dir, "other.cbz")
	write(t, b)
	if SameEntry(a, b) {
		t.Error("distinct files with different names must not satisfy SameEntry")
	}
	// Missing target never qualifies.
	if SameEntry(a, filepath.Join(dir, "Missing.cbz")) {
		t.Error("nonexistent path must not satisfy SameEntry")
	}
}

func TestFree(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	write(t, at("batman.cbz"))
	write(t, at("Saga.cbz"))
	for name, want := range map[string]bool{"Batman 001.cbz": true, "Saga.cbz": false, "Batman.cbz": true} {
		if got := Free(at("batman.cbz"), at(name)); got != want {
			t.Errorf("batman.cbz to %s: %v, want %v", name, got, want)
		}
	}
	// One file under both spellings, as a Mac's disk has it.
	for _, two := range [][2]string{{"robin.cbz", "Robin.cbz"}, {"Ast\u00e9rix.cbz", "Aste\u0301rix.cbz"}, {"ast\u00e9rix 2.cbz", "ASTE\u0301RIX 2.cbz"}} {
		write(t, at(two[0]))
		if _, err := os.Stat(at(two[1])); err != nil {
			if err := os.Link(at(two[0]), at(two[1])); err != nil {
				t.Fatal(err)
			}
		}
		if !Free(at(two[0]), at(two[1])) {
			t.Errorf("%s can't become %s", two[0], two[1])
		}
	}
}
