package boxapi

import (
	"encoding/json"
	"sync"

	"github.com/swizzin/s5n/internal/attention"
)

// State is one app's answer in the contract's words. v1 never sends starting, so an app
// that has not answered yet is left out of the status instead.
type State string

// The two states v1 sends.
const (
	StateUp   State = "up"
	StateDown State = "down"
)

// AppStatus is one app's state and when it entered it, as the contract's AppStatus. Since
// is RFC 3339 in UTC.
type AppStatus struct {
	ID    string `json:"id"`
	State State  `json:"state"`
	Since string `json:"since"`
}

// statusDoc is the contract's StatusSnapshot: the first event's body. Notices are
// spliced in as the array serialised when they last changed, so a snapshot costs no
// serialisation of them.
type statusDoc struct {
	Apps    []AppStatus     `json:"apps"`
	Notices json.RawMessage `json:"notices,omitempty"`
}

// noticesDoc is the body of one `notices` event: the whole list, oldest first.
type noticesDoc struct {
	Notices json.RawMessage `json:"notices"`
}

// frame is one event ready for a viewer: its name and the body serialised once.
type frame struct {
	Name string
	Data []byte
}

// subBuffer is how many changes a viewer may have waiting. A viewer further behind is
// disconnected: it reconnects and gets a fresh snapshot, and the watcher never waits.
const subBuffer = 16

// Hub is the status every viewer shares: the watcher's last answer per app, and the
// viewers a change is written to. A viewer reads memory; it never starts a check.
type Hub struct {
	mu       sync.Mutex
	statuses map[string]AppStatus
	// notices is the open conditions, serialised once per change: nil is nothing
	// open, which a snapshot leaves out.
	notices []byte
	subs    map[chan frame]struct{}
}

// NewHub is an empty hub: no app has answered yet.
func NewHub() *Hub {
	return &Hub{statuses: make(map[string]AppStatus), subs: make(map[chan frame]struct{})}
}

// Publish records one transition and writes it, already serialised, to every viewer whose
// channel has room.
func (h *Hub) Publish(st AppStatus) {
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.statuses[st.ID] = st
	h.send(frame{Name: "change", Data: data})
}

// SetNotices replaces the open conditions and tells every viewer the whole list,
// oldest first. An empty list is an event too: that is a banner clearing.
func (h *Hub) SetNotices(notices []attention.Notice) {
	list, err := attention.Encode(notices)
	if err != nil {
		return
	}
	body, err := json.Marshal(noticesDoc{Notices: list})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// The event carries an empty list; the snapshot omits it, as the contract
	// writes "absent or empty: nothing needs a person".
	h.notices = nil
	if len(notices) > 0 {
		h.notices = list
	}
	h.send(frame{Name: "notices", Data: body})
}

// send writes one frame to every viewer with room, and drops the ones that have
// none: a viewer further behind reconnects and gets a fresh snapshot.
func (h *Hub) send(f frame) {
	for ch := range h.subs {
		select {
		case ch <- f:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Subscribe adds one viewer. The channel carries one frame per event, already
// serialised, and is closed when the viewer is too slow to keep up.
func (h *Hub) Subscribe() (<-chan frame, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan frame, subBuffer)
	h.subs[ch] = struct{}{}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// SnapshotJSON is the first event's body: every id that has answered, in the config's
// order. An app that has not answered yet is left out, so a viewer shows nothing for it.
func (h *Hub) SnapshotJSON(ids []string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	doc := statusDoc{Apps: make([]AppStatus, 0, len(ids)), Notices: h.notices}
	for _, id := range ids {
		if st, ok := h.statuses[id]; ok {
			doc.Apps = append(doc.Apps, st)
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return []byte(`{"apps":[]}`)
	}
	return data
}

// Prune drops the status of apps the config no longer lists, so a removed app is in no
// viewer's next snapshot.
func (h *Hub) Prune(ids []string) {
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id := range h.statuses {
		if !keep[id] {
			delete(h.statuses, id)
		}
	}
}
