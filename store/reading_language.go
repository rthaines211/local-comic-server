package store

// SetReads says which language someone reads in, as a code of metadata.Languages; ""
// is for the originals. It's a setting, so it isn't in the library itself.
func (s *Store) SetReads(language string) { s.reads.Store(&language) }

// Reads is what SetReads said.
func (s *Store) Reads() string {
	if p := s.reads.Load(); p != nil {
		return *p
	}
	return ""
}
