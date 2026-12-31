package server

import (
	"path/filepath"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// PagesOf opens a comic to count its pages. 0 when it can't be opened now.
func PagesOf(s *store.Series, i store.Issue) int {
	if store.FolderOffline(s.FolderPath) || i.Root != "" && store.RootOffline(i.Root) {
		return 0
	}
	r, err := archive.Open(filepath.Join(store.IssueDir(s.FolderPath, i.ID, i.Filename, i.Root), i.Filename))
	if err != nil {
		return 0
	}
	defer r.Close()
	return r.PageCount()
}
