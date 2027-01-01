package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// A device can have a key of its own in place of the password, so that one
// that is lost can be shut out and the others notice nothing. LCS puts a new key in each
// scan code, where the password used to be: every SpinRack that can scan a code
// keeps it and sends it as its password, and knows nothing of keys.
//
// The first device that uses a key owns it. It lets that device do what the password
// does, but for making and removing keys: a lost iPad could otherwise make itself
// another one before it is shut out.
//
// The keys are in a file of their own beside the library, not in it. Going back to
// an older copy of the library must not shut devices out, nor let a lost one
// back in. The file holds hashes only.

// keyWaits is how long a new key waits for its device.
const keyWaits = 15 * time.Minute

const (
	mostKeys    = 500 // devices and codes, far more than a home has
	mostRemoved = 500
)

type deviceKeyEntry struct {
	ID   string     `json:"id"`
	Hash string     `json:"hash"`
	Made time.Time  `json:"made"`
	Used *time.Time `json:"used,omitempty"` // by its device for the first time
	// Device is its X-Device-ID, or what seenID makes up for one that sends none.
	Device string `json:"device,omitempty"`
	// Lent is set on a guest code: it opens one collection for a while (lending.go).
	Lent *lentKey `json:"lent,omitempty"`

	gone   context.Context // ends when the key is removed
	remove context.CancelFunc
}

type deviceKeys struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	keys    []*deviceKeyEntry
	removed []string // hashes of those taken away, so that they aren't counted as guesses
	unsaved bool
	tried   time.Time
}

type deviceKeyFile struct {
	Keys []*deviceKeyEntry `json:"keys"`
	// Guest codes are apart, and have to stay so: an LCS from before them would
	// take one that is among the keys for a key to everything.
	Lent    []*deviceKeyEntry `json:"lent,omitempty"`
	Removed []string          `json:"removed,omitempty"`
}

// openDeviceKeys reads the file, which needn't be there. One that can't be
// understood is set aside: the devices in it need a new code, but LCS starts.
func openDeviceKeys(path string) (*deviceKeys, error) {
	k := &deviceKeys{path: path, now: time.Now}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return k, nil
	}
	if err != nil {
		return nil, err
	}
	var f deviceKeyFile
	if err := json.Unmarshal(b, &f); err != nil {
		if merr := os.Rename(path, path+".damaged"); merr != nil {
			return nil, merr
		}
		log.Printf("devices: %s is damaged and was set aside. Devices with a key of their own have to scan a new code", filepath.Base(path))
		return k, nil
	}
	for _, e := range f.Keys {
		if e != nil {
			e.Lent = nil
		}
	}
	f.Lent = slices.DeleteFunc(f.Lent, func(e *deviceKeyEntry) bool { return e == nil || e.Lent == nil })
	for _, e := range slices.Concat(f.Keys, f.Lent) {
		if e == nil || e.ID == "" || e.Hash == "" {
			continue
		}
		e.gone, e.remove = context.WithCancel(context.Background())
		k.keys = append(k.keys, e)
	}
	k.removed = f.Removed
	return k, nil
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (e *deviceKeyEntry) expired(now time.Time) bool {
	return e.Used == nil && now.Sub(e.Made) > keyWaits || e.Lent != nil && (e.Lent.Ended || !now.Before(e.Lent.Until))
}

var errTooManyKeys = errors.New("too many keys")

// add makes a key. It is told once and not kept.
func (k *deviceKeys) add() (key string, e deviceKeyEntry, err error) { return k.make(nil) }

// addLent makes a guest code for a collection.
func (k *deviceKeys) addLent(c *store.Collection) (key string, e deviceKeyEntry, err error) {
	return k.make(&lentKey{Collection: c.ID, CollectionMade: c.CreatedAt.Unix()})
}

func (k *deviceKeys) make(lent *lentKey) (key string, e deviceKeyEntry, err error) {
	var b [20]byte
	rand.Read(b[:]) // never fails
	enc := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
	key = "lcs-" + enc[:26]
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	k.clear(now)
	if len(k.keys) >= mostKeys {
		return "", e, errTooManyKeys
	}
	if lent != nil {
		lent.Until = now.Add(lentFor)
	}
	entry := &deviceKeyEntry{ID: enc[26:], Hash: hashKey(key), Made: now, Lent: lent}
	entry.gone, entry.remove = context.WithCancel(context.Background())
	k.keys = append(k.keys, entry)
	if err := k.save(); err != nil {
		k.keys = k.keys[:len(k.keys)-1]
		return "", e, err
	}
	return key, *entry, nil
}

// clear forgets the keys that no device used in time, and guest codes that ended
// long ago. Caller holds k.mu, and saves.
func (k *deviceKeys) clear(now time.Time) {
	k.keys = slices.DeleteFunc(k.keys, func(e *deviceKeyEntry) bool {
		if e.Used != nil && (e.Lent == nil || now.Before(e.Lent.Until.Add(endedStays))) || !e.expired(now) {
			return false
		}
		e.remove()
		return true
	})
}

// lent is the guest codes that work, in the order they were made.
func (k *deviceKeys) lent() []deviceKeyEntry {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	var out []deviceKeyEntry
	for _, e := range k.keys {
		if e.Lent != nil && !e.expired(now) {
			out = append(out, *e)
		}
	}
	return out
}

type keyAnswer int

const (
	noKey      keyAnswer = iota // isn't one: a wrong password
	keyRight                    // lets the device in
	keyRefused                  // was one, or is another device's
)

// check looks up what a request sent as its password. lent is what the key opens,
// nil for everything. gone ends when the key is removed.
func (k *deviceKeys) check(r *http.Request, secret string) (a keyAnswer, lent *lentKey, gone context.Context) {
	if k == nil || !strings.HasPrefix(secret, "lcs-") {
		return noKey, nil, nil
	}
	h := hashKey(secret)
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	i := slices.IndexFunc(k.keys, func(e *deviceKeyEntry) bool { return e.Hash == h })
	if i < 0 {
		if slices.Contains(k.removed, h) {
			return keyRefused, nil, nil
		}
		return noKey, nil, nil
	}
	e := k.keys[i]
	if e.expired(now) {
		if e.Lent != nil && !e.Lent.Ended {
			e.Lent.Ended = true
			e.remove()
			log.Print("devices: a guest code ended, its time was up")
			if err := k.save(); err != nil {
				log.Printf("devices: that couldn't be saved: %v", err)
			}
		}
		return keyRefused, e.Lent, nil
	}
	id := seenID(r)
	switch known := e.Device != "" && !strings.HasPrefix(e.Device, "ua:"); {
	case e.Used == nil, !known && !strings.HasPrefix(id, "ua:"):
		// Not every request says which device it is from, so the one that says it
		// first may not be the first.
		if e.Used == nil {
			e.Used = &now
			log.Print("devices: a device connected with a key of its own")
		}
		e.Device, k.unsaved, k.tried = id, true, time.Time{}
	case known && !strings.HasPrefix(id, "ua:") && id != e.Device:
		return keyRefused, nil, nil
	}
	if k.unsaved && now.Sub(k.tried) > time.Minute {
		k.tried = now
		if err := k.save(); err != nil {
			log.Printf("devices: a device's key couldn't be saved, trying again: %v", err)
		}
	}
	return keyRight, e.Lent, e.gone
}

// of is the id of the newest key of each device. A key to everything comes before
// a guest code that was tried on the same device.
func (k *deviceKeys) of() map[string]string {
	out := map[string]string{}
	if k == nil {
		return out
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	full, now := map[string]bool{}, k.now()
	for _, e := range k.keys {
		if e.Device != "" && !e.expired(now) && (e.Lent == nil || !full[e.Device]) {
			out[e.Device] = e.ID
			full[e.Device] = e.Lent == nil
		}
	}
	return out
}

// drop removes a key and all others of its device, or a guest code alone, and ends what that device
// has open. It returns the device, "" when none used it; ok is false when there
// is no such key.
func (k *deviceKeys) drop(id string) (device string, ok bool, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	i := slices.IndexFunc(k.keys, func(e *deviceKeyEntry) bool { return e.ID == id })
	if i < 0 {
		return "", false, nil
	}
	device = k.keys[i].Device
	if e := k.keys[i]; e.Lent != nil {
		if e.expired(k.now()) {
			return "", false, nil
		}
		e.Lent.Ended = true
		if err := k.save(); err != nil {
			e.Lent.Ended = false
			return "", true, err
		}
		e.remove()
		return device, true, nil
	}
	keys, removed := k.keys, k.removed
	var out []*deviceKeyEntry
	k.keys, k.removed = nil, slices.Clone(removed)
	for _, e := range keys {
		if e.ID == id || device != "" && e.Device == device {
			out = append(out, e)
			k.removed = append(k.removed, e.Hash)
		} else {
			k.keys = append(k.keys, e)
		}
	}
	k.removed = k.removed[max(0, len(k.removed)-mostRemoved):]
	if err := k.save(); err != nil {
		// It would be back after a restart: say that it isn't done.
		k.keys, k.removed = keys, removed
		return "", true, err
	}
	for _, e := range out {
		e.remove()
	}
	return device, true, nil
}

// save replaces the file in one step. Caller holds k.mu.
func (k *deviceKeys) save() error {
	f := deviceKeyFile{Keys: []*deviceKeyEntry{}, Removed: k.removed}
	for _, e := range k.keys {
		if e.Lent != nil {
			f.Lent = append(f.Lent, e)
		} else {
			f.Keys = append(f.Keys, e)
		}
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(k.path), ".device_keys-*") // only its owner can read it
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // nothing is there once it is renamed
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), k.path)
	}
	if err == nil {
		k.unsaved = false
	}
	return err
}

// UseDeviceKeys has the server keep the keys of devices in this file. Without it
// there is only the password.
func (s *Server) UseDeviceKeys(path string) error {
	k, err := openDeviceKeys(path)
	if err != nil {
		return err
	}
	s.deviceKeys = k
	return nil
}

type byKey struct{}

// mayManageKeys answers a request that may not, or can't.
func (s *Server) mayManageKeys(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case s.AuthOff:
		writeJSONError(w, http.StatusConflict, "This server has no password, so devices need no key.")
	case s.deviceKeys == nil:
		writeJSONError(w, http.StatusServiceUnavailable, "The devices' keys can't be read. See the log.")
	case r.Context().Value(byKey{}) != nil:
		writeJSONError(w, http.StatusForbidden, "Only someone with the password can do this.")
	default:
		return true
	}
	return false
}

// HandleMakeDeviceKey makes the key for one device, which has to use it within
// keyWaits.
func (s *Server) HandleMakeDeviceKey(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	key, e, err := s.deviceKeys.add()
	if errors.Is(err, errTooManyKeys) {
		writeJSONError(w, http.StatusConflict, "There are too many devices. Remove one first.")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"id": e.ID, "key": key, "expires_at": e.Made.Add(keyWaits).UTC().Format(time.RFC3339)})
}

// HandleRemoveDeviceKey shuts a device out, and forgets that it was here.
func (s *Server) HandleRemoveDeviceKey(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	device, ok, err := s.deviceKeys.drop(r.PathValue("id"))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "That device was removed already.")
		return
	}
	log.Print("devices: a device's key was removed")
	if device != "" {
		if err := s.Store.ForgetDevice(device); err != nil {
			log.Printf("devices: %v", err) // it is out all the same
		}
		s.seenWrites.Delete(device)
	}
	w.WriteHeader(http.StatusNoContent)
}
