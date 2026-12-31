package admin

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/rthaines211/gutter-server/store"
	"github.com/rthaines211/gutter-server/writeback"
)

// WritebackRunner is the background worker the console starts and stops live.
type WritebackRunner interface {
	Start()
	Stop()
}

var (
	// ErrWritebackLocked: GUTTER_WRITEBACK pins the setting for this process.
	ErrWritebackLocked = errors.New("writeback is set by the GUTTER_WRITEBACK environment variable")
	// ErrReadOnly: the library mount can't be written, so the worker can't run.
	ErrReadOnly = errors.New("the library is read-only")
)

// SetWritebackEnabled starts or stops the worker. persist also saves the
// choice to the config file; main passes false so env and the read-only probe
// never reach the file, and so the env lock does not stop it starting the
// worker. Idempotent.
func (a *Admin) SetWritebackEnabled(on, persist bool) error {
	return a.setWriteback(on, false, nil, persist)
}

func (a *Admin) setWriteback(on, onlyNew bool, originals *bool, persist bool) error {
	a.wbMu.Lock()
	defer a.wbMu.Unlock()
	if persist && a.Config != nil && a.Config.WritebackEnvLocked() {
		return ErrWritebackLocked
	}
	// No folders means no roots for the worker, so treat it like read-only.
	if dirs := a.libraryDirs(); on && (len(dirs) == 0 || !writeback.Writable(dirs)) {
		return ErrReadOnly
	}
	if on && onlyNew && a.wbWorker == nil {
		// First, so that a failure here leaves writing off.
		if _, err := a.Store.LeaveOutWaiting(); err != nil {
			return err
		}
	}
	if persist && a.Config != nil {
		if err := a.Config.SetWriteback(on, originals); err != nil {
			return err
		}
	}
	switch {
	case on && a.wbWorker == nil:
		a.wbWorker = a.NewWritebackWorker()
		if wk, ok := a.wbWorker.(*writeback.Worker); ok {
			wk.OnResult = a.writebackResult
			wk.KeepOriginals = a.keepsOriginals
		}
		a.wbWorker.Start()
	case !on && a.wbWorker != nil:
		a.wbWorker.Stop()
		a.wbWorker = nil
	}
	return nil
}

// keepsOriginals is whether a comic is kept as it was before it is written into.
func (a *Admin) keepsOriginals() bool {
	return a.Config != nil && a.Config.Snapshot().WritebackOriginals
}

// libraryDirs is the library folders as they are now. The folder handlers change
// the config's; a.ComicDirs is what the server started with.
func (a *Admin) libraryDirs() []string {
	if a.Config != nil {
		return a.Config.Snapshot().ComicDirs
	}
	return a.ComicDirs
}

// writebackResult publishes one finished writeback job.
func (a *Admin) writebackResult(comicID string, err error) {
	if err != nil {
		a.Events.Publish("writeback.error", map[string]string{"comic_id": comicID, "error": err.Error()})
		return
	}
	a.Events.Publish("writeback.done", map[string]string{"comic_id": comicID})
}

func (a *Admin) writebackState() (map[string]any, error) {
	counts, err := a.Store.CountWritebackByStatus()
	if err != nil {
		return nil, err
	}
	a.wbMu.Lock()
	on := a.wbWorker != nil
	a.wbMu.Unlock()
	comics, series, err := a.Store.WritebackWaiting()
	if err != nil {
		return nil, err
	}
	dirs := a.libraryDirs()
	return map[string]any{
		"enabled":    on,
		"writable":   len(dirs) > 0 && writeback.Writable(dirs),
		"env_locked": a.Config != nil && a.Config.WritebackEnvLocked(),
		"counts": map[string]int{
			"pending": counts["pending"], "done": counts["done"], "error": counts["error"], "left_out": counts["left_out"],
		},
		"keep_originals": a.keepsOriginals(),
		// What is written into files once it is on: how many comics, of how many series.
		"waiting": map[string]int{"comics": comics, "series": series},
	}, nil
}

func (a *Admin) apiWritebackStatus(w http.ResponseWriter, r *http.Request) {
	st, err := a.writebackState()
	if err != nil {
		apiFail(w, err)
		return
	}
	apiJSON(w, st)
}

func (a *Admin) apiWritebackSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
		// OnlyNew leaves out the comics that wait now.
		OnlyNew bool `json:"only_new"`
		// KeepOriginals keeps each comic as it was. Left out, it stays as it is set.
		KeepOriginals *bool `json:"keep_originals"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
		apiError(w, http.StatusBadRequest, "enabled required")
		return
	}
	if err := a.setWriteback(*body.Enabled, body.OnlyNew, body.KeepOriginals, true); errors.Is(err, ErrWritebackLocked) || errors.Is(err, ErrReadOnly) {
		apiError(w, http.StatusConflict, err.Error())
		return
	} else if err != nil {
		apiFail(w, err)
		return
	}
	a.apiWritebackStatus(w, r)
}

// apiWritebackWaiting lists the comics whose details are still to be written.
func (a *Admin) apiWritebackWaiting(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.ListWritebackWaiting(limitParam(r, 100, 1000))
	if err != nil {
		apiFail(w, err)
		return
	}
	apiJSON(w, map[string]any{"items": list})
}

// apiWritebackOriginals says how many comics were kept as they were, and where.
func (a *Admin) apiWritebackOriginals(w http.ResponseWriter, r *http.Request) {
	comics, bytes, folders := writeback.Originals(a.libraryDirs())
	apiJSON(w, map[string]any{"comics": comics, "bytes": bytes, "folders": folders})
}

// apiWritebackPreview says what would change inside one comic. It changes nothing.
func (a *Admin) apiWritebackPreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, _, err := a.Store.ComicDir(id)
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, http.StatusNotFound, "comic not found")
		return
	}
	if err != nil {
		apiFail(w, err)
		return
	}
	if store.FolderOffline(dir) {
		apiError(w, http.StatusConflict, "The comic's folder is offline.")
		return
	}
	p, err := writeback.PlanFor(a.Store, id)
	if err != nil {
		log.Printf("writeback preview %s: %v", id, err)
		apiError(w, http.StatusConflict, writeback.Reason(err))
		return
	}
	apiJSON(w, p)
}

func (a *Admin) apiWritebackEnqueue(w http.ResponseWriter, r *http.Request) {
	n, err := a.enqueueWriteback()
	if err != nil {
		apiFail(w, err)
		return
	}
	apiJSON(w, map[string]int{"enqueued": n})
}
