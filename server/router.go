package server

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/creators"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/notify"
	"github.com/rthaines211/gutter-server/ocr"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

type Server struct {
	ComicDirs  []string // at the start; ask comicDirs or chosenDirs
	Store      *store.Store
	Cache      *cache.LRU
	CoverDir   string
	plan       placePlan    // what an import would bring
	Covers     *CoverKeeper // nil in tests: a saved cover stays as it is
	BubblesDir string       // bubble-zoom sidecars written by hostjob/bubbles; "" disables
	Admin      *admin.Admin
	// RescanSeries starts a scan of one series; false when one is running.
	RescanSeries func(id string) bool
	// RescanFolder does so for one comics folder.
	RescanFolder func(folder string) bool
	Rescan       func()         // scan + pipeline; HandleRefreshLibrary uses it when set
	Reading      *ReadingCopies // nil: comics being read aren't copied
	Changes      *ChangeWatch   // nil: nobody tells of changes in the comics folders
	// Quiet says that the comics drives are left alone now, but for people who
	// read; nil for never.
	Quiet func() bool
	// UseFolders serves other comics folders from now on; nil when the Mac app
	// didn't start this. AppKey is what the app says to be let in.
	UseFolders   func(FolderChange) error
	AppKey       string
	Enrichment   *enrichment.Worker
	Details      *DetailsReader                 // nil in tests
	Creators     *creators.Index                // nil when localcv isn't configured
	lateCreators atomic.Pointer[creators.Index] // SetCreators
	ocrRunner    ocr.PageOCR
	guesses      *guessGuard // wrong passwords, by device
	deviceKeys   *deviceKeys // UseDeviceKeys
	connectCode  connectCode // the six digits that work now
	look         libraryLook
	detectOnce   sync.Once
	detectReg    *detectRegistry
	remoteOnce   sync.Once
	remoteHubV   *remoteHub

	// PushSecret gates /devices; "" means push is off and they 404.
	PushSecret string

	// Password (Basic) and APIKey (Bearer) gate every endpoint but /healthz;
	// AuthOff (GUTTER_AUTH=off) disables the gate.
	Password string
	APIKey   string
	AuthOff  bool
	// GuestPassword lets others read and change nothing (guest.go); "" for none.
	GuestPassword string
	// LookOnly makes everyone a guest (guest.go).
	LookOnly bool
	Notifier *notify.Notifier

	// lastPageServed is the unix-nano time the reader last served a comic page;
	// the tagger worker yields while this is recent.
	lastPageServed atomic.Int64
	// lastPageAway is the same for pages that went to another device than this computer.
	lastPageAway atomic.Int64
	previews     previewGrowth
	swaps        sync.Map // the comics that noticeSwap is busy with
	pageCheck    pageCheck
	twice        twiceCheck

	// servedComics maps comic ID -> unix-nano time last served (page or
	// download), for the enrichment app's active-file check.
	servedComics sync.Map
	forgetting   atomic.Bool // forgetServed will run

	// seenWrites throttles recordDevice; deviceGo runs the DB write (nil = go).
	healthTold sync.Map // the folders HandleHealthz has logged as unreadable
	seenWrites sync.Map
	deviceGo   func(func())
}

// jobs returns the detect-job registry, lazily initialized so test servers
// built as struct literals work without calling NewServer.
func (s *Server) jobs() *detectRegistry {
	s.detectOnce.Do(func() { s.detectReg = newDetectRegistry() })
	return s.detectReg
}

// hub returns the remote-control hub, lazily initialized so test servers
// built as struct literals work without calling NewServer.
func (s *Server) hub() *remoteHub {
	s.remoteOnce.Do(func() { s.remoteHubV = newRemoteHub() })
	return s.remoteHubV
}

// NewServer constructs a Server with production defaults.
func NewServer(comicDirs []string, store *store.Store, lru *cache.LRU) *Server {
	s := &Server{
		ComicDirs: comicDirs,
		Store:     store,
		Cache:     lru,
		guesses:   newGuessGuard(),
		ocrRunner: func(_ int, img io.Reader) (string, error) {
			return ocr.ReadPage(img)
		},
	}
	s.guesses.note = s.noteWrong
	return s
}

// comicDirs is every folder that comics can be in: the chosen ones and those that
// Finder aliases lead to.
func (s *Server) comicDirs() []string {
	if s.Store == nil {
		return s.chosenDirs()
	}
	return s.Store.WithAliases(s.chosenDirs())
}

// chosenDirs is the comics folders as they are now: one can be added or removed
// while the server runs.
func (s *Server) chosenDirs() []string {
	if s.Admin != nil && s.Admin.Config != nil {
		return s.Admin.Config.Snapshot().ComicDirs
	}
	return s.ComicDirs
}

type route struct {
	pattern string
	handler http.HandlerFunc
}

// routes is the single source of truth for API registration; the registry
// guard test diffs it against RouteRegistry.
func (s *Server) routes() []route {
	return []route{
		{"GET /{$}", s.HandleStatusPage},
		{"GET /healthz", s.HandleHealthz},
		{"GET /sources", s.HandleSources},
		{"GET /browse", s.HandleBrowse},
		{"GET /search", s.HandleSearch},
		{"GET /comics/{id}/download", s.minding(s.comicOfRequest, s.HandleDownloadComic)},
		{"GET /comics/{id}/info", s.minding(s.comicOfRequest, s.HandleComicInfo)},
		{"GET /comics/{id}/manifest", s.minding(s.comicOfRequest, s.HandleComicManifest)},
		{"POST /comics/{id}/detect-chapters", s.HandleDetectChapters},
		{"GET /comics/{id}/detect-chapters/status", s.HandleDetectChaptersStatus},
		{"GET /comics/{id}/pages/{num}", s.minding(s.comicOfRequest, s.HandleComicPage)},
		{"GET /comics/{id}/pages/{num}/thumbnail", s.minding(s.comicOfRequest, s.HandlePageThumbnail)},
		{"GET /comics/{id}/pages/{num}/bubbles", s.minding(s.comicOfRequest, s.HandlePageBubbles)},
		{"PUT /comics/{id}/pages/{num}/bubbles/order", s.HandlePutBubbleOrder},
		{"PUT /comics/{id}/pages/{num}/flag", s.HandleFlagPage},
		{"GET /page-flags", s.HandleListPageFlags},
		{"GET /comics/{id}/bubbles", s.minding(s.comicOfRequest, s.HandleComicBubbles)},
		{"GET /comics/{id}/cover", s.minding(s.comicOfRequest, s.HandleComicCover)},
		{"PUT /comics/{id}/rename", s.HandleRenameComic},
		{"PUT /comics/{id}/read-after", s.HandlePutReadAfter},
		{"PATCH /comics/{id}/metadata", s.HandlePatchComicMetadata},
		{"PATCH /series/{id}/metadata", s.HandlePatchSeriesMetadata},
		{"GET /series/{id}/details", s.HandleSeriesDetails},
		{"POST /series/{id}/metadata/reset", s.HandleResetSeriesMetadata},
		{"POST /comics/{id}/metadata/reset", s.HandleResetComicMetadata},
		{"GET /reading", s.HandleGetReading},
		{"PUT /reading/batch", s.HandleBatchReading},
		{"DELETE /reading/batch", s.HandleBatchDeleteReading},
		{"PUT /reading/{id}", s.HandlePutReading},
		{"POST /bookmarks", s.HandleChangeBookmarks},
		{"GET /sync", s.HandleSync},
		{"GET /settings", s.HandleGetSettings},
		{"PUT /settings", s.HandlePutSettings},
		{"GET /settings/starting", s.HandleGetStartingSettings},
		{"PUT /settings/starting", s.HandlePutStartingSettings},
		{"GET /facets/{facet}", s.HandleListFacets},
		{"GET /library/{id}/cover", s.minding(s.firstOfSeries, s.HandleSeriesCover)},
		{"GET /library/{id}/recap", s.HandleLibraryRecap},
		{"GET /library/refresh/status", s.HandleScanStatus},
		{"PUT /library/{id}/annual-of", s.HandlePutAnnualOf},
		{"DELETE /library/{id}/annual-of", s.HandleDeleteAnnualOf},
		{"PUT /library/{id}/joined-to", s.HandlePutJoinedTo},
		{"DELETE /library/{id}/joined-to", s.HandleDeleteJoinedTo},
		{"PUT /library/{id}/cover", s.minding(s.firstOfSeries, s.HandlePutSeriesCover)},
		{"DELETE /library/{id}/cover", s.minding(s.firstOfSeries, s.HandleDeleteSeriesCover)},
		{"PUT /library/{id}/cover/picture", s.HandlePutSeriesPicture},
		{"DELETE /library/{id}/cover/picture", s.HandleDeleteSeriesPicture},
		{"PUT /comics/{id}/cover", s.HandlePutComicPicture},
		{"DELETE /comics/{id}/cover", s.HandleDeleteComicPicture},
		{"GET /library/why", s.HandleWhyNotListed},
		{"GET /library/arrived", s.HandleArrived},
		{"GET /library/events", s.HandleLibraryEvents},
		{"GET /library/hidden", s.HandleListHidden},
		{"GET /library/missing", s.HandleMissingDetails},
		{"GET /library/table", s.HandleLibraryTable},
		{"GET /stats/table", s.HandleHistoryTable},
		{"GET /imports/places", s.HandleImports},
		{"POST /imports/places", s.HandleImportPreview},
		{"POST /imports/places/{id}", s.HandleImport},
		{"DELETE /imports/places/{id}", s.HandleUndoImport},
		{"POST /lists/read", s.HandleReadingList},
		{"POST /series/metadata", s.HandlePatchManySeries},
		{"GET /comics/{id}/people", s.HandleComicPeople},
		{"PUT /library/hidden", s.HandleSetHidden},
		{"PUT /library/{id}/reading", s.HandlePutSeriesReading},
		{"PUT /ratings/{id}", s.HandlePutRating},
		{"GET /library/{id}", s.HandleGetSeries},
		{"GET /library", s.HandleListLibrary},
		{"POST /library/refresh", s.HandleRefreshLibrary},
		{"DELETE /library/refresh", s.HandleStopScan},
		{"POST /library/changed", s.HandleLibraryChanged},
		{"PUT /library/folders", s.HandleFolders},
		{"POST /library/{id}/refresh", s.HandleRescanSeries},
		{"GET /library/check", s.HandlePageCheck},
		{"POST /library/check", s.HandleStartPageCheck},
		{"DELETE /library/check", s.HandleStopPageCheck},
		{"GET /library/storage", s.HandleStorage},
		{"PUT /library/storage", s.HandleSetStorage},
		{"DELETE /library/storage", s.HandleClearStorage},
		{"GET /library/copies", s.HandleCopies},
		{"PUT /library/copies", s.HandleSetCopies},
		{"GET /library/duplicates", s.HandleTwice},
		{"POST /library/duplicates", s.HandleStartTwice},
		{"DELETE /library/duplicates", s.HandleStopTwice},
		{"GET /collections", s.HandleListCollections},
		{"POST /collections", s.HandleCreateCollection},
		{"POST /collections/restore", s.HandleRestoreCollection},
		{"PUT /collections/{id}", s.HandleUpdateCollection},
		{"DELETE /collections/{id}", s.HandleDeleteCollection},
		{"POST /collections/{id}/series", s.HandleAddSeriesToCollection},
		{"DELETE /collections/{id}/series/{seriesId}", s.HandleRemoveSeriesFromCollection},
		{"PUT /collections/{id}/series", s.HandleReorderCollectionSeries},
		{"GET /queues", s.HandleListQueues},
		{"PUT /queues/{id}", s.HandlePutQueue},
		{"DELETE /queues/{id}", s.HandleDeleteQueue},
		{"PUT /arcs/{id}", s.HandlePutUserArc},
		{"DELETE /arcs/{id}", s.HandleDeleteUserArc},
		// Smart filters
		{"GET /smart-filters", s.HandleListSmartFilters},
		{"POST /smart-filters", s.HandleCreateSmartFilter},
		{"POST /smart-filters/preview", s.HandlePreviewSmartFilter},
		{"POST /smart-filters/restore", s.HandleRestoreSmartFilter},
		{"GET /smart-filters/{id}/series", s.HandleSmartFilterSeries},
		{"PUT /smart-filters/{id}", s.HandleUpdateSmartFilter},
		{"DELETE /smart-filters/{id}", s.HandleDeleteSmartFilter},
		{"GET /presets", s.HandleListPresets},
		{"POST /presets", s.HandleCreatePreset},
		{"PUT /presets/{id}", s.HandleUpdatePreset},
		{"DELETE /presets/{id}", s.HandleDeletePreset},
		{"POST /presets/{id}/reset", s.HandleResetPreset},
		// Stats & reading sessions
		{"POST /reading/sessions", s.HandleCreateSession},
		{"GET /stats/summary", s.HandleStatsSummary},
		{"GET /stats/history", s.HandleStatsHistory},
		{"GET /stats/year", s.HandleStatsYear},
		// Rename templates
		{"GET /rename-templates", s.HandleGetRenameTemplates},
		{"PUT /rename-templates", s.HandlePutRenameTemplates},
		{"POST /series/{id}/apply-template", s.HandleApplyTemplate},
		{"PUT /series/{id}/rename-folder", s.HandleRenameFolder},
		{"GET /renames/last", s.HandleLastRenames},
		{"POST /renames/undo", s.HandleUndoRenames},
		// Enrichment
		{"GET /enrichment/status", s.HandleEnrichmentStatus},
		{"GET /enrichment/pending", s.HandleEnrichmentPending},
		{"POST /enrichment/{id}/match", s.HandleEnrichmentMatch},
		{"POST /enrichment/{id}/requeue", s.HandleEnrichmentRequeue},
		// Integration (external tools, e.g. the comic-enrichment app)
		{"POST /integration/file-move", s.HandleFileMove},
		{"GET /integration/file-state", s.HandleFileState},
		// Remote control (iPhone companion)
		{"GET /remote/events", s.HandleRemoteEvents},
		{"POST /remote/command", s.HandleRemoteCommand},
		{"POST /remote/state", s.HandleRemoteState},
		// Push notifications (iOS app device tokens)
		{"GET /devices/seen", s.HandleSeenDevices},
		{"POST /devices/keys", s.HandleMakeDeviceKey},
		{"DELETE /devices/keys/{id}", s.HandleRemoveDeviceKey},
		{"GET /lending", s.HandleLendings},
		{"POST /lending", s.HandleLend},
		{"DELETE /lending/{id}", s.HandleEndLending},
		{"POST /devices/scan-code", s.HandleScanCode},
		{"POST /devices/code", s.HandleMakeConnectCode},
		{"GET /devices/code", s.HandleConnectCodeState},
		{"DELETE /devices/code", s.HandleDropConnectCode},
		{"GET " + connectPath, s.HandleConnectPage},
		{"POST " + connectPath, s.HandleConnect},
		{"GET /now", s.HandleNow},
		{"POST /devices", s.HandleRegisterDevice},
		{"DELETE /devices/{token}", s.HandleDeleteDevice},
		// Creators (writer/artist/cover-artist pages)
		{"GET /creators/lookup", s.HandleCreatorLookup},
		{"GET /creators/volumes/{id}", s.HandleCreatorVolume},
		{"GET /creators/issues/{comicId}", s.HandleCreatorIssueCredits},
		{"GET /creators/{personId}", s.HandleCreatorDetail},
		{"GET /creators", s.HandleCreatorsList},
		// OPDS 1.2 catalog + OPDS-PSE (opds.go)
		{"GET /opds", s.HandleOPDSRoot},
		{"GET /opds/{$}", s.HandleOPDSRoot},
		{"GET /opds/opensearch.xml", s.HandleOPDSOpenSearch},
		{"GET /opds/search", s.HandleOPDSSearch},
		{"GET /opds/search/issues", s.HandleOPDSSearchIssues},
		{"GET /opds/series", s.HandleOPDSSeriesList},
		{"GET /opds/series/{id}", s.HandleOPDSSeries},
		{"GET /opds/recent", s.HandleOPDSRecent},
		{"GET /opds/reading", s.HandleOPDSReading},
		{"GET /opds/next-up", s.HandleOPDSNextUp},
		{"GET /opds/collections", s.HandleOPDSCollections},
		{"GET /opds/collections/{id}", s.HandleOPDSCollection},
		{"GET /opds/queues", s.HandleOPDSQueues},
		{"GET /opds/queues/{id}", s.HandleOPDSQueue},
		{"GET /opds/arcs", s.HandleOPDSArcs},
		{"GET /opds/arcs/{id}", s.HandleOPDSArc},
		{"GET /opds/publishers", s.HandleOPDSPublishers},
		{"GET /opds/writers", s.HandleOPDSWriters},
		{"GET /opds/years", s.HandleOPDSYears},
		{"GET /opds/download/{id}", s.minding(s.comicOfRequest, s.HandleOPDSDownload)},
		// KOReader sync server (kosync_server.go)
		{"GET /kosync/healthcheck", s.HandleKosyncHealthcheck},
		{"POST /kosync/users/create", s.HandleKosyncCreateUser},
		{"GET /kosync/users/auth", s.HandleKosyncAuth},
		{"PUT /kosync/syncs/progress", s.HandleKosyncPutProgress},
		{"GET /kosync/syncs/progress/{document}", s.HandleKosyncGetProgress},
	}
}

func (s *Server) NewRouter() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routes() {
		mux.HandleFunc(rt.pattern, s.lentGate(rt.pattern, rt.handler))
	}
	if s.Admin != nil {
		s.Admin.Register(mux)
		s.Admin.RegisterAPI(mux)
	}
	var handler http.Handler = s.recordDevice(s.onlyReads(mux))
	if !s.AuthOff {
		handler = requireAuth(handler, s.Password, s.APIKey, s.GuestPassword, s.guesses, s.deviceKeys)
	} else {
		// With no password it's the only thing between a web page and the library.
		handler = refuseCrossSite(handler)
	}
	if s.LookOnly {
		handler = everyoneAGuest(handler)
	}
	handler = squeeze(protectPages(handler))
	if s.Admin != nil && s.Admin.RequestLog != nil {
		s.Admin.RequestLog.Named = func(r *http.Request) string { return withoutComic(r, mux) }
		handler = s.Admin.RequestLog.Middleware(handler)
	}
	return handler
}

// withoutComic is a request's path as the log keeps it. SpinRack has private
// reading, and LCS can't tell such a page from another, so the log never says
// which comic or series was looked at, only what was asked about it. A change
// keeps its whole path: it is in the library anyway.
func withoutComic(r *http.Request, mux *http.ServeMux) string {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return r.URL.Path
	}
	_, pattern := mux.Handler(r)
	return namedBy(pattern, r)
}

func namedBy(pattern string, r *http.Request) string {
	_, path, _ := strings.Cut(pattern, " ")
	if path == "" || path == "/" {
		if strings.Count(r.URL.Path, "/") < 2 {
			return r.URL.Path
		}
		first, _, _ := strings.Cut(r.URL.Path[1:], "/") // no such address: it can still hold a comic's id
		return "/" + first + "/…"
	}
	if !strings.Contains(path, "{") || strings.HasSuffix(path, "...}") {
		return r.URL.Path
	}
	// A page's number without its comic says nothing, and helps when one is slow.
	asked, parts := strings.Split(r.URL.Path, "/"), strings.Split(path, "/")
	for i, p := range parts {
		if i < len(asked) && (p == "{num}" || p == "{$}" || p == "{facet}") {
			parts[i] = asked[i]
		}
	}
	return strings.Join(parts, "/")
}

// protectPages keeps other websites from showing LCS inside a page of theirs,
// where a hidden button could change the library, and browsers from taking a
// file for another kind than it is or telling other sites of an address here.
func protectPages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		h.Set("X-Frame-Options", "DENY") // the same for old browsers
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) quiet() bool { return s.Quiet != nil && s.Quiet() }

func pathToID(path string) string { return store.PathToID(path) }

func idToPath(id string) (string, error) {
	data, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
