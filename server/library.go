package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

type LibrarySeriesResponse struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	FolderPath       string          `json:"folder_path"`
	IssueCount       int             `json:"issue_count"`
	ReadCount        int             `json:"read_count"`
	CoverURL         string          `json:"cover_url"`
	Writer           string          `json:"writer"`
	Penciller        string          `json:"penciller"`
	Publisher        string          `json:"publisher"`
	Genres           []string        `json:"genres"`
	Year             int             `json:"year"`
	UpdatedAt        string          `json:"updated_at"`
	Description      string          `json:"description,omitempty"`
	StartYear        int             `json:"start_year,omitempty"`
	Creators         []store.Creator `json:"creators,omitempty"`
	EnrichmentStatus string          `json:"enrichment_status,omitempty"`
	// CreatedAt and Started come with smart lists only: the app shows their
	// answer as it is, and otherwise knows both from /sync.
	CreatedAt  string `json:"created_at,omitempty"`
	Started    bool   `json:"started,omitempty"` // a comic is partly read
	lastReadAt string
}

// libraryEntry is one series as the Library lists it: series with what its
// match says already merged in, and extra itself for the rest.
func libraryEntry(series store.Series, extra seriesExtras, genres []string, readCount int) LibrarySeriesResponse {
	coverURL := ""
	if series.CoverPath != "" {
		coverURL = "/library/" + series.ID + "/cover"
	}
	entry := LibrarySeriesResponse{
		ID:         series.ID,
		Name:       series.Name,
		FolderPath: store.DiskFolder(series.FolderPath),
		IssueCount: series.IssueCount,
		ReadCount:  readCount,
		CoverURL:   coverURL,
		Writer:     series.Writer,
		Penciller:  series.Penciller,
		Publisher:  series.Publisher,
		Genres:     genres,
		Year:       series.Year,
		UpdatedAt:  series.UpdatedAt.Format("2006-01-02T15:04:05Z"),

		Description: comicvine.StripHTML(series.Description),
	}
	if extra.Status != "" {
		entry.StartYear = extra.StartYear
		entry.Creators = extra.Creators
		entry.EnrichmentStatus = extra.Status
	}
	return entry
}

type IssueResponse struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Number          string   `json:"number"`
	CoverURL        string   `json:"cover_url"`
	Status          string   `json:"status"`
	CurrentPage     *int     `json:"current_page"`
	TotalPages      *int     `json:"total_pages"`
	Title           string   `json:"title,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	CoverDate       string   `json:"cover_date,omitempty"`
	Format          string   `json:"format,omitempty"`
	Writer          string   `json:"writer,omitempty"`
	Penciller       string   `json:"penciller,omitempty"`
	WritebackStatus string   `json:"writeback_status,omitempty"`
	WritebackError  string   `json:"writeback_error,omitempty"`
	PageCount       float64  `json:"page_count,omitempty"`
	Characters      []string `json:"characters,omitempty"`

	// An annual shown in a series with regular issues, after them. Its number
	// is in AnnualNumber and Number is empty: SpinRack before 1.3 knows nothing
	// of annuals and would list a second "#1", where without a number it shows
	// the file's name.
	Annual       bool   `json:"annual,omitempty"`
	AnnualNumber string `json:"annual_number,omitempty"`
	// The annual's own series, when it is in a folder of its own.
	AnnualSeriesID string `json:"annual_series_id,omitempty"`
	// Where the user reads it: a comic id, or store.ReadAtEnd. Empty = when
	// it came out.
	ReadAfter string `json:"read_after,omitempty"`

	// How many pages the file has, opened or not; absent when that isn't known.
	// PageCount is what ComicVine says of the printed comic.
	FilePages int `json:"file_pages,omitempty"`
	// A folder the file is in, when that isn't the series' own: another library
	// folder, or the annuals' folder.
	LibraryFolder string `json:"library_folder,omitempty"`

	// When LCS first saw the comic; empty when it was there before LCS kept
	// track, or came with a library's first scan.
	AddedAt string `json:"added_at,omitempty"`

	isAnnual bool
}

// IssueNumber is the issue's number, an annual's included.
func (i IssueResponse) IssueNumber() string {
	if i.Annual && i.Number == "" {
		return i.AnnualNumber
	}
	return i.Number
}

type SeriesDetailResponse struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	FolderPath       string          `json:"folder_path"`
	IssueCount       int             `json:"issue_count"`
	ReadCount        int             `json:"read_count"`
	CoverURL         string          `json:"cover_url"`
	Writer           string          `json:"writer"`
	Penciller        string          `json:"penciller"`
	Publisher        string          `json:"publisher"`
	Genres           []string        `json:"genres"`
	Year             int             `json:"year"`
	Description      string          `json:"description,omitempty"`
	StartYear        int             `json:"start_year,omitempty"`
	Creators         []store.Creator `json:"creators,omitempty"`
	EnrichmentStatus string          `json:"enrichment_status,omitempty"`
	Issues           []IssueResponse `json:"issues"`
	annualFields
}

func (s *Server) HandleListLibrary(w http.ResponseWriter, r *http.Request) {
	allSeries, err := s.Store.ListShownSeries()
	if err != nil {
		writeInternalError(w, err)
		return
	}

	q := parse.Fold(r.URL.Query().Get("q"))
	statusFilter := r.URL.Query().Get("status")
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "name"
	}
	order := r.URL.Query().Get("order")
	if order == "" {
		order = "asc"
	}

	publisherFilter := metadata.OnePublisher(r.URL.Query().Get("publisher"))
	genreFilter := r.URL.Query().Get("genre")
	writerFilter := r.URL.Query().Get("writer")
	pencillerFilter := r.URL.Query().Get("penciller")
	var yearMin, yearMax int
	if v := r.URL.Query().Get("year_min"); v != "" {
		fmt.Sscanf(v, "%d", &yearMin)
	}
	if v := r.URL.Query().Get("year_max"); v != "" {
		fmt.Sscanf(v, "%d", &yearMax)
	}

	extras := s.enrichmentExtras()
	var result []LibrarySeriesResponse
	for _, series := range allSeries {
		// Apply enrichment overrides before any filter/sort logic reads these fields.
		var seriesExtra seriesExtras
		if e, ok := extras[series.ID]; ok {
			seriesExtra = e
			series = mergeSeries(series, e)
		}

		if q != "" && !strings.Contains(parse.Fold(series.Name), q) {
			continue
		}

		readCount := s.readBy(r, series)

		if statusFilter != "" && statusFilter != "all" {
			match := false
			switch statusFilter {
			case "unread":
				match = readCount == 0
			case "in_progress":
				match = readCount > 0 && readCount < series.IssueCount
			case "completed":
				match = readCount >= series.IssueCount && series.IssueCount > 0
			}
			if !match {
				continue
			}
		}

		if publisherFilter != "" && metadata.OnePublisher(series.Publisher) != publisherFilter {
			continue
		}
		if writerFilter != "" && !creatorMatches(series.Writer, writerFilter) {
			continue
		}
		if pencillerFilter != "" && !creatorMatches(series.Penciller, pencillerFilter) {
			continue
		}
		if yearMin > 0 && series.Year < yearMin {
			continue
		}
		if yearMax > 0 && series.Year > yearMax {
			continue
		}

		genres, err := s.Store.ListSeriesGenres(series.ID)
		if err != nil || genres == nil {
			genres = []string{}
		}

		if genreFilter != "" {
			found := false
			for _, g := range genres {
				if g == genreFilter {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		entry := libraryEntry(series, seriesExtra, genres, readCount)
		if !isGuest(r) {
			entry.lastReadAt = s.lastReadTime(series)
		}
		result = append(result, entry)
	}

	sort.Slice(result, func(i, j int) bool {
		var less bool
		switch sortBy {
		case "unread":
			unreadI := result[i].IssueCount - result[i].ReadCount
			unreadJ := result[j].IssueCount - result[j].ReadCount
			less = unreadI > unreadJ
		case "recent":
			less = result[i].UpdatedAt > result[j].UpdatedAt
		case "recently_read":
			less = result[i].lastReadAt > result[j].lastReadAt
		case "publisher":
			less = strings.ToLower(result[i].Publisher) < strings.ToLower(result[j].Publisher)
		case "year":
			less = result[i].Year < result[j].Year
		case "issue_count":
			less = result[i].IssueCount < result[j].IssueCount
		case "unread_count":
			unreadI := result[i].IssueCount - result[i].ReadCount
			unreadJ := result[j].IssueCount - result[j].ReadCount
			less = unreadI < unreadJ
		case "progress":
			progI := float64(0)
			if result[i].IssueCount > 0 {
				progI = float64(result[i].ReadCount) / float64(result[i].IssueCount)
			}
			progJ := float64(0)
			if result[j].IssueCount > 0 {
				progJ = float64(result[j].ReadCount) / float64(result[j].IssueCount)
			}
			less = progI < progJ
		default:
			less = strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
		}
		if order == "desc" {
			return !less
		}
		return less
	})

	if result == nil {
		result = []LibrarySeriesResponse{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) HandleGetSeries(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	series, err := s.Store.GetShownSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	issues := s.issuesFor(r, series)
	readCount := 0
	for _, iss := range issues {
		if iss.Status == "completed" {
			readCount++
		}
	}

	coverURL := ""
	if series.CoverPath != "" {
		coverURL = "/library/" + series.ID + "/cover"
	}

	genres, err := s.Store.ListSeriesGenres(series.ID)
	if err != nil || genres == nil {
		genres = []string{}
	}

	detail := SeriesDetailResponse{
		ID:         series.ID,
		Name:       series.Name,
		FolderPath: store.DiskFolder(series.FolderPath),
		IssueCount: series.IssueCount,
		ReadCount:  readCount,
		CoverURL:   coverURL,
		Writer:     series.Writer,
		Penciller:  series.Penciller,
		Publisher:  series.Publisher,
		Genres:     genres,
		Year:       series.Year,
		Issues:     issues,

		Description: comicvine.StripHTML(series.Description),
	}
	if links, err := s.Store.ListAnnualLinks(); err == nil {
		detail.annualFields = s.annualFieldsFor(series, links)
	}

	// Overlay enrichment if available; ErrNotFound is silently ignored.
	if enrichment, err := s.Store.GetSeriesEnrichment(id); err == nil {
		var creators []store.Creator
		if err2 := json.Unmarshal([]byte(enrichment.Creators), &creators); err2 != nil {
			creators = nil
		}
		detail.StartYear = enrichment.StartYear
		detail.Creators = creators
		detail.EnrichmentStatus = enrichment.Status
		if p := metadata.CanonicalPublisher(enrichment.Publisher); p != "" {
			detail.Publisher = p
		}
		if w2 := creatorsByJob(creators, store.WriterJob); w2 != "" {
			detail.Writer = w2
		}
		if p := creatorsByJob(creators, store.PencillerJob); p != "" {
			detail.Penciller = p
		}
		if enrichment.StartYear > 0 {
			detail.Year = enrichment.StartYear
		}
		if typed, err := s.Store.GenresTyped(id); enrichment.Genre != "" && err == nil && !typed {
			has := false
			for _, g := range detail.Genres {
				if strings.EqualFold(g, enrichment.Genre) {
					has = true
					break
				}
			}
			if !has {
				detail.Genres = append(detail.Genres, enrichment.Genre)
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(detail)
}

func (s *Server) HandleSeriesCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	name := store.CoverFile("series", id)
	if s.serveSavedCover(w, r, name, "", func() {}) { // CoverKeeper sees to old ones
		return
	}
	series, err := s.Store.GetSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	if series.CoverPath == "" {
		writeJSONError(w, http.StatusNotFound, "no cover")
		return
	}

	coverComicID := pathToID(series.CoverPath)
	absPath, err := s.resolveComicPath(coverComicID)
	if errors.Is(err, errDriveStuck) {
		writeStuck(w)
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "cover comic not found")
		return
	}

	paths := []string{absPath}
	if issues, err := s.Store.ListIssues(id); err == nil {
		var files []store.IssueFile
		for _, iss := range issues {
			if iss.ID != coverComicID {
				files = append(files, store.IssueFile{ID: iss.ID, Filename: iss.Filename, Root: iss.Root})
			}
		}
		paths = append(paths, comicPaths(series, files)...)
	}
	s.serveNewCover(w, r, name, absPath, "", func() (coverPicture, error) { return coverOf(series, paths) })
}

func (s *Server) HandleRefreshLibrary(w http.ResponseWriter, r *http.Request) {
	var ss *admin.ScanState
	if s.Admin != nil {
		ss = s.Admin.ScanState
	}

	// Reject if scan already running
	if ss != nil {
		snap := ss.Snapshot()
		if snap.IsScanning || snap.PipelineRunning {
			writeJSONError(w, http.StatusConflict, "scan already in progress")
			return
		}
	}

	// Launch scan in background
	if s.Rescan != nil {
		go s.Rescan()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	go func() {
		if err := ScanLibrary(s.comicDirs(), s.Store, s.CoverDir, ss); err != nil {
			log.Printf("background scan failed: %v", err)
		}
	}()

	w.WriteHeader(http.StatusAccepted)
}

// seriesProgress is the stored progress of every issue in a series. It
// lists the series' issue rows, not its folder, so a twin-folder issue
// (ScanLibrary) counts too, and so do the annuals shown in the series.
func (s *Server) seriesProgress(series store.Series) map[string]store.Progress {
	ids, err := s.Store.ShownIssueIDs(series.ID)
	if err != nil {
		return nil
	}
	progress, _ := s.Store.GetProgressForComics(ids)
	return progress
}

func (s *Server) lastReadTime(series store.Series) string {
	var latest string
	for _, progress := range s.seriesProgress(series) {
		ts := progress.UpdatedAt.Format("2006-01-02T15:04:05Z")
		if ts > latest {
			latest = ts
		}
	}
	return latest
}

func (s *Server) countReadIssues(series store.Series) int {
	read, _ := s.readingState(series)
	return read
}

// readingState is how many of a series' comics are read, and whether one is
// partly read. A comic opened and left on its first page isn't, as in the app.
func (s *Server) readingState(series store.Series) (read int, started bool) {
	for _, progress := range s.seriesProgress(series) {
		if progress.CurrentPage >= progress.TotalPages {
			read++
		} else if progress.CurrentPage > 0 {
			started = true
		}
	}
	return read, started
}

// issueRows is one series row's own issues; buildIssueList adds its annuals.
func (s *Server) issueRows(series *store.Series) []IssueResponse {
	// Load titles, summaries and dates once; ignore error — they are optional.
	issueExtras, err := s.Store.ListIssueDetails(series.ID)
	if err != nil {
		issueExtras = map[string]store.IssueEnrichment{}
	}

	// Load writeback status once for all issues in this series.
	// Only "error" status is surfaced to clients; pending/done stay internal.
	writebackStatus, _ := s.Store.WritebackStatusForSeries(series.ID)

	// Try DB first (no filesystem access needed)
	dbIssues, err := s.Store.ListIssues(series.ID)
	if err == nil && len(dbIssues) > 0 {
		issueIDs := make([]string, len(dbIssues))
		for i, iss := range dbIssues {
			issueIDs[i] = iss.ID
		}
		// One batched query for every issue's progress instead of one query
		// per issue. Ignore error like the enrichment/writeback lookups
		// above — progress is best-effort here, a failure just means every
		// issue reports "unread" instead of failing the whole series.
		progressByIssue, err := s.Store.GetProgressForComics(issueIDs)
		if err != nil {
			progressByIssue = map[string]store.Progress{}
		}

		issues := make([]IssueResponse, 0, len(dbIssues))
		for _, iss := range dbIssues {
			status := "unread"
			var currentPage, totalPages *int
			if progress, ok := progressByIssue[iss.ID]; ok {
				cp := progress.CurrentPage
				tp := progress.TotalPages
				currentPage = &cp
				totalPages = &tp
				if progress.CurrentPage >= progress.TotalPages {
					status = "completed"
				} else {
					status = "in_progress"
				}
			}
			addedAt := ""
			if !iss.AddedAt.IsZero() {
				addedAt = iss.AddedAt.UTC().Format(time.RFC3339)
			}
			ir := IssueResponse{
				ID:          iss.ID,
				Name:        iss.Filename,
				Number:      iss.Number,
				CoverURL:    "/comics/" + iss.ID + "/cover",
				AddedAt:     addedAt,
				Status:      status,
				CurrentPage: currentPage,
				TotalPages:  totalPages,
				Format:      iss.Format,
				Writer:      iss.Writer,
				Penciller:   iss.Penciller,
				isAnnual:    isAnnualIssue(iss, store.SeriesFolderName(series)),
			}
			if iss.Root != "" {
				ir.LibraryFolder = store.DiskFolder(iss.Root)
			}
			if ie, ok := issueExtras[iss.ID]; ok {
				ir.Title = ie.Title
				ir.Summary = comicvine.StripHTML(ie.Summary)
				ir.CoverDate = ie.CoverDate
				ir.PageCount = ie.PageCount
				ir.FilePages = ie.FilePages
				if ie.Characters != "" && ie.Characters != "[]" {
					var chars []struct {
						Name string `json:"name"`
					}
					if json.Unmarshal([]byte(ie.Characters), &chars) == nil {
						for _, c := range chars {
							ir.Characters = append(ir.Characters, c.Name)
						}
					}
				}
			}
			if wb, ok := writebackStatus[iss.ID]; ok && wb[0] == "error" {
				ir.WritebackStatus = wb[0]
				ir.WritebackError = wb[1]
			}
			issues = append(issues, ir)
		}
		return issues
	}

	// Fallback to filesystem
	comics, _ := listComics(series.FolderPath) // display fallback: unreadable shows empty
	sort.Strings(comics)

	// Ids are relative to the series' library root (its parent for a top-level series).
	seriesRoot, ok := store.RootOf(series.FolderPath)
	if !ok {
		seriesRoot = filepath.Dir(series.FolderPath)
	}
	comicIDs := make([]string, 0, len(comics))
	for _, comic := range comics {
		relPath, err := filepath.Rel(seriesRoot, filepath.Join(series.FolderPath, comic))
		if err != nil {
			continue
		}
		comicIDs = append(comicIDs, pathToID(relPath))
	}
	// Same batching as the DB-issues path above: one query for every
	// comic's progress instead of one per comic.
	progressByComic, err := s.Store.GetProgressForComics(comicIDs)
	if err != nil {
		progressByComic = map[string]store.Progress{}
	}

	issues := make([]IssueResponse, 0, len(comics))
	for _, comic := range comics {
		relPath, err := filepath.Rel(seriesRoot, filepath.Join(series.FolderPath, comic))
		if err != nil {
			continue
		}
		comicID := pathToID(relPath)

		status := "unread"
		var currentPage, totalPages *int
		if progress, ok := progressByComic[comicID]; ok {
			cp := progress.CurrentPage
			tp := progress.TotalPages
			currentPage = &cp
			totalPages = &tp
			if progress.CurrentPage >= progress.TotalPages {
				status = "completed"
			} else {
				status = "in_progress"
			}
		}

		number := extractIssueNumber(filepath.Join(series.FolderPath, comic))

		issues = append(issues, IssueResponse{
			ID:          comicID,
			Name:        comic,
			Number:      number,
			CoverURL:    "/comics/" + comicID + "/cover",
			Status:      status,
			CurrentPage: currentPage,
			TotalPages:  totalPages,
		})
	}
	return issues
}

// extractIssueNumber is a comic's number by its own details, "" when they don't say.
func extractIssueNumber(comicPath string) string {
	n, _ := askIssueNumber(comicPath)
	return n
}

// askIssueNumber is extractIssueNumber; ok is false when the comic couldn't be read.
func askIssueNumber(comicPath string) (number string, ok bool) {
	ext := strings.ToLower(filepath.Ext(comicPath))
	if ext != ".cbz" && ext != ".cbr" && ext != ".cb7" && ext != ".cbt" && ext != ".epub" && !packedExts[ext] {
		return "", true
	}
	type result struct {
		number string
		ok     bool
	}
	ch := make(chan result, 1)
	go func() {
		defer caught("scanner: reading "+comicPath, func() { ch <- result{} })
		data, err := archive.ReadDetails(comicPath)
		if err != nil {
			ch <- result{}
			return
		}
		info, err := metadata.ParseComicInfo(data)
		if err != nil {
			info = &metadata.ComicInfo{}
		}
		ch <- result{parse.TagNumber(info.Number), true}
	}()
	select {
	case r := <-ch:
		return r.number, r.ok
	case <-time.After(scanFileTimeout):
		log.Printf("scanner: timeout reading issue number from %s (>%s), skipping", comicPath, scanFileTimeout)
		return "", false
	}
}

func (s *Server) HandleScanStatus(w http.ResponseWriter, r *http.Request) {
	if s.Admin == nil || s.Admin.ScanState == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "scan state not available")
		return
	}
	snap := s.Admin.ScanState.Snapshot()
	if s.Store != nil {
		if in, err := s.Store.AnnualParents(); err != nil {
			log.Printf("scan status: counting annuals: %v", err)
		} else {
			snap.TuckedAnnuals = len(in)
		}
	}
	if s.Store != nil && !isGuest(r) { // they are for who looks after the library
		if ns, err := s.Store.Notices(); err != nil {
			log.Printf("scan status: reading notices: %v", err)
		} else {
			snap.Notices = ns
		}
	}
	locked := lockedEPUBs(s.comicDirs())
	snap.LockedEPUBs = []string{}
	for _, path := range locked {
		snap.LockedEPUBs = append(snap.LockedEPUBs, filepath.Base(path))
	}
	sort.Strings(snap.LockedEPUBs)
	snap.UnreadableComics, snap.UnreadableComicCount = s.unreadableComics(locked)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snap)
}
