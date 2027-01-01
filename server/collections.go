package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/rthaines211/gutter-server/store"
)

type CreateCollectionRequest struct {
	Name  string `json:"name"`
	Icon  string `json:"icon"`
	Color string `json:"color"`
}

type UpdateCollectionRequest struct {
	Name  string `json:"name"`
	Icon  string `json:"icon"`
	Color string `json:"color"`
}

type AddSeriesRequest struct {
	SeriesID string `json:"series_id"`
}

type ReorderSeriesRequest struct {
	SeriesIDs []string `json:"series_ids"`
}

type CollectionResponse struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	Icon      string   `json:"icon"`
	Color     string   `json:"color"`
	Position  int      `json:"position"`
	SeriesIDs []string `json:"series_ids"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

func (s *Server) HandleListCollections(w http.ResponseWriter, r *http.Request) {
	result, err := s.collectionResponses(lentTo(r))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) collectionResponses(l *lentSet) ([]CollectionResponse, error) {
	collections, err := s.Store.ListCollections()
	if err != nil {
		return nil, err
	}
	result := make([]CollectionResponse, 0, len(collections))
	for _, c := range collections {
		if !l.showsCollection(c.ID) {
			continue
		}
		ids, err := s.Store.ListCollectionSeriesIDs(c.ID)
		if err != nil {
			return nil, err
		}
		if ids == nil {
			ids = []string{}
		}
		result = append(result, CollectionResponse{
			ID:        c.ID,
			Name:      c.Name,
			Icon:      c.Icon,
			Color:     c.Color,
			Position:  c.Position,
			SeriesIDs: s.shownIn(ids),
			CreatedAt: c.CreatedAt.Format("2006-01-02T15:04:05Z"),
			UpdatedAt: c.UpdatedAt.Format("2006-01-02T15:04:05Z"),
		})
	}
	return result, nil
}

func (s *Server) HandleCreateCollection(w http.ResponseWriter, r *http.Request) {
	var req CreateCollectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.Icon == "" {
		req.Icon = "bookmark"
	}
	if req.Color == "" {
		req.Color = "#FFB74D"
	}
	id, err := s.Store.CreateCollection(req.Name, req.Icon, req.Color)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]int64{"id": id})
}

func (s *Server) HandleUpdateCollection(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var req UpdateCollectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.UpdateCollection(id, req.Name, req.Icon, req.Color); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) HandleDeleteCollection(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	// The answer holds what is gone, for Undo.
	answer := map[string]any{"status": "ok"}
	if c, err := s.Store.GetCollection(id); err == nil {
		ids, err := s.Store.ListCollectionSeriesIDs(id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		answer["deleted"] = deletedCollection{Collection: *c, SeriesIDs: ids}
	}
	if err := s.Store.DeleteCollection(id); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(answer)
}

// deletedCollection is all there was of a collection. Its series are the stored
// ones, annuals by their own id, unlike in CollectionResponse.
type deletedCollection struct {
	store.Collection
	SeriesIDs []string `json:"series_ids"`
}

// HandleRestoreCollection takes back a delete: the body is what it answered.
func (s *Server) HandleRestoreCollection(w http.ResponseWriter, r *http.Request) {
	var c deletedCollection
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil || c.ID <= 0 || c.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid collection")
		return
	}
	writeRestored(w, s.Store.RestoreCollection(c.Collection, c.SeriesIDs))
}

func writeRestored(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrExists):
		writeJSONError(w, http.StatusConflict, "it is there already")
	case err != nil:
		writeInternalError(w, err)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}
}

func (s *Server) HandleAddSeriesToCollection(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var req AddSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.AddSeriesToCollection(id, req.SeriesID); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) HandleRemoveSeriesFromCollection(w http.ResponseWriter, r *http.Request) {
	colID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid collection id")
		return
	}
	seriesID := r.PathValue("seriesId")
	for _, id := range s.withAnnuals([]string{seriesID}) {
		if err := s.Store.RemoveSeriesFromCollection(colID, id); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) HandleReorderCollectionSeries(w http.ResponseWriter, r *http.Request) {
	colID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var req ReorderSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.ReorderCollectionSeries(colID, s.withAnnuals(req.SeriesIDs)); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
