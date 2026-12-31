package store

import "testing"

func TestServerIDIsKept(t *testing.T) {
	path := t.TempDir() + "/a.db"
	var first string
	for i := range 2 {
		s, err := NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.ServerID()
		s.Close()
		if err != nil || len(id) != 32 {
			t.Fatalf("id %q, %v", id, err)
		}
		if i == 0 {
			first = id
		} else if id != first {
			t.Errorf("was %s, now %s", first, id)
		}
	}
	other, err := newTestStore(t).ServerID()
	if err != nil || other == first {
		t.Errorf("another library has the id %s too (%v)", other, err)
	}
}
