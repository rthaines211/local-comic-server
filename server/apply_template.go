package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/rename"
	"github.com/rthaines211/gutter-server/store"
)

// applyTemplateResult is the per-issue result returned by HandleApplyTemplate.
type applyTemplateResult struct {
	IssueID  string `json:"issue_id"`
	OldName  string `json:"old_name"`
	NewName  string `json:"new_name"`
	Applied  bool   `json:"applied"`
	Conflict bool   `json:"conflict"`
}

// HandleApplyTemplate handles POST /series/{id}/apply-template.
// Query param dry_run=1 previews renames without touching disk or DB.
func (s *Server) HandleApplyTemplate(w http.ResponseWriter, r *http.Request) {
	seriesID := r.PathValue("id")
	dryRun := r.URL.Query().Get("dry_run") == "1"
	if !dryRun {
		done, ok := s.holdFiles(w)
		if !ok {
			return
		}
		defer done()
	}

	series, err := s.Store.GetSeries(seriesID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	if !s.renamable(w, series) {
		return
	}

	// Load template map.
	templates, err := s.Store.ListRenameTemplates()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load templates")
		return
	}

	// Load issues with their metadata.
	issues, err := s.Store.IssuesForTemplateRename(seriesID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store error")
		return
	}
	if len(issues) == 0 {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}

	// The folder the library lists, not another of its name.
	seriesFolder := s.seriesFolder(series)
	if seriesFolder == "" {
		writeJSONError(w, http.StatusNotFound, "series folder not found under any configured library root")
		return
	}

	// --- Pass 1: resolve all new names and build results slice ---
	// planned counts how many issues map to each target name (intra-batch duplicates).
	planned := make(map[string]int)
	results := make([]applyTemplateResult, 0, len(issues))

	for _, iss := range issues {
		res := applyTemplateResult{
			IssueID: iss.ID,
			OldName: iss.Filename,
		}

		// Pick template: format-specific or default.
		tpl, ok := templates[iss.Format]
		if !ok || tpl == "" {
			tpl = templates["default"]
		}

		// Build fields map for Resolve.
		yearStr := ""
		if iss.Year != 0 {
			yearStr = fmt.Sprintf("%d", iss.Year)
		}
		fields := map[string]string{
			"series": iss.SeriesName,
			"number": iss.Number,
			"year":   yearStr,
			"title":  iss.Title,
			"format": iss.Format,
			// {volume} is the matched upstream volume's name, which this
			// path has no access to — it renames from local metadata only.
			// Empty collapses the placeholder and its lead (rename.Resolve)
			// rather than emitting the issue number, which is {number}.
			"volume": "",
		}

		// Resolve new base name (without extension).
		resolved := rename.Resolve(tpl, fields)
		sanitized, err := rename.SanitizeFilename(resolved)
		if err != nil || sanitized == "" {
			// Leave NewName empty; the second pass will see no planned entry.
			results = append(results, res)
			continue
		}

		ext := filepath.Ext(iss.Filename)
		newName := sanitized + ext
		res.NewName = newName

		results = append(results, res)

		// Only count non-trivial renames toward planned duplicates.
		if newName != iss.Filename {
			planned[newName]++
		}
	}

	// --- Pass 2: apply or flag conflicts ---
	var batch *moves.Batch
	if !dryRun { // a dry run doesn't hold the files
		batch = s.renames(fmt.Sprintf("Names from the pattern: %s", series.Name))
	}

	for i, iss := range issues {
		res := &results[i]

		// No new name means sanitize failed — skip silently.
		if res.NewName == "" {
			continue
		}

		// Skip if name is unchanged.
		if res.NewName == iss.Filename {
			continue
		}

		// Intra-batch duplicate: BOTH colliders are conflicts.
		if planned[res.NewName] > 1 {
			res.Conflict = true
			continue
		}

		// Disk conflict (existing file with that name that is not one we are renaming).
		oldAbsPath := filepath.Join(seriesFolder, iss.Filename)
		newAbsPath := filepath.Join(seriesFolder, res.NewName)
		if !rename.Free(oldAbsPath, newAbsPath) {
			res.Conflict = true
			continue
		}

		if dryRun {
			continue
		}

		if _, err := batch.Comic(iss.ID, res.NewName); err != nil {
			log.Printf("apply-template: %s -> %s: %v", oldAbsPath, newAbsPath, err)
			res.Conflict = true
			continue
		}
		res.Applied = true
	}

	// TouchSeries on every real (non-dry) run so delta sync picks up the series
	// even if only metadata changed (e.g. all names were already correct).
	if !dryRun {
		if err := s.Store.TouchSeries(seriesID); err != nil {
			log.Printf("apply-template TouchSeries %s: %v", seriesID, err)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"results": results})
}
