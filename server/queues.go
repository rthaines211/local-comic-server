package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

type QueueResponse struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Icon      string   `json:"icon"`
	Color     string   `json:"color"`
	Position  int      `json:"position"`
	SeriesIDs []string `json:"series_ids"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

type queuePutRequest struct {
	Name      string   `json:"name"`
	Icon      string   `json:"icon"`
	Color     string   `json:"color"`
	Position  int      `json:"position"`
	SeriesIDs []string `json:"series_ids"`
	// The queue as the device had it before this change. SpinRack sends it from
	// 1.4 on; for older ones LCS goes by what it last sent them.
	Base *listBase `json:"base"`
}

// listBase is a queue or a reading order before a change to it.
type listBase struct {
	Name      string   `json:"name"`
	Icon      string   `json:"icon"`
	Color     string   `json:"color"`
	Position  int      `json:"position"`
	SeriesIDs []string `json:"series_ids"`
	IssueIDs  []string `json:"issue_ids"`
}

func (b *listBase) state(items []string) *store.ListState {
	return &store.ListState{Name: b.Name, Icon: b.Icon, Color: b.Color, Position: b.Position, Items: items}
}

// buildQueueResponses attaches ordered series IDs to each queue.
func (s *Server) buildQueueResponses(queues []store.Queue) ([]QueueResponse, error) {
	out := make([]QueueResponse, 0, len(queues))
	for _, q := range queues {
		ids, err := s.Store.ListQueueSeriesIDs(q.ID)
		if err != nil {
			return nil, err
		}
		if ids == nil {
			ids = []string{}
		}
		out = append(out, QueueResponse{
			ID:        q.ID,
			Name:      q.Name,
			Icon:      q.Icon,
			Color:     q.Color,
			Position:  q.Position,
			SeriesIDs: s.shownIn(ids),
			CreatedAt: q.CreatedAt.UTC().Format(time.RFC3339),
			UpdatedAt: q.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *Server) HandleListQueues(w http.ResponseWriter, r *http.Request) {
	queues, err := s.Store.ListQueues()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	resp, err := s.buildQueueResponses(queues)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (s *Server) HandlePutQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing queue id")
		return
	}
	var body queuePutRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if body.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	q := store.Queue{ID: id, Name: body.Name, Icon: body.Icon, Color: body.Color, Position: body.Position}
	from := store.ListFrom{Device: appDevice(r)}
	if body.Base != nil {
		from.Base = body.Base.state(body.Base.SeriesIDs)
	}
	if err := s.Store.SaveQueue(q, body.SeriesIDs, from); errors.Is(err, store.ErrListDeleted) {
		writeJSONError(w, http.StatusGone, "this queue was deleted")
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) HandleDeleteQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing queue id")
		return
	}
	if err := s.Store.DeleteQueue(id); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
