// Package attention is the record behind the dashboard's banner: the conditions
// box posted to the notify webhook that still need a person. One source, two
// outlets, so the banner and the webhook always agree and the banner works with
// no webhook configured.
//
// The record is a value with no cluster in it: a caller writes it through a
// Writer, and internal/attention/configmap is box's.
package attention

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxNotices caps the open conditions so a loop cannot grow the record without
	// end; when the cap is reached the oldest go, because they are the ones a
	// person has had longest to see.
	MaxNotices = 50
	// MaxText caps one sentence in bytes, cut on a rune boundary: the ConfigMap
	// is read and copied whole.
	MaxText = 500
)

// Notice is one open condition, as contract/box-api-v1.schema.json's Notice.
type Notice struct {
	// ID is stable while the condition lasts: the event, and the app where it
	// names one (unhealthy:radarr).
	ID    string `json:"id"`
	Event string `json:"event"`
	// Text is the webhook's sentence without the box's name: the dashboard is
	// the box.
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
	// Command is the box command that deals with it, when there is one.
	Command string `json:"command,omitempty"`
}

// Record is one box's open notices, oldest first. The zero value is empty.
type Record struct {
	notices []Notice
	dirty   bool
}

// New is a record of what a read found, under the same caps a write keeps.
func New(notices ...Notice) *Record {
	r := &Record{notices: make([]Notice, 0, len(notices))}
	for _, n := range notices {
		r.notices = append(r.notices, trim(n))
	}
	r.dropOldest()
	r.dirty = false
	return r
}

// Notices is the open set, oldest first, as a copy the caller may keep.
func (r *Record) Notices() []Notice {
	out := make([]Notice, len(r.notices))
	copy(out, r.notices)
	return out
}

// Changed reports whether this record holds something to write: an operation
// that found its condition already as it wanted it is not a change.
func (r *Record) Changed() bool { return r.dirty }

// Open adds n, or refreshes an open notice's sentence and command and keeps its
// Since: a condition keeps the time it started, however often box reads it.
func (r *Record) Open(n Notice, since time.Time) {
	if n.ID == "" {
		return
	}
	n = trim(n)
	for i := range r.notices {
		if r.notices[i].ID != n.ID {
			continue
		}
		if r.notices[i].Text != n.Text || r.notices[i].Command != n.Command || r.notices[i].Event != n.Event {
			r.notices[i].Text = n.Text
			r.notices[i].Command = n.Command
			r.notices[i].Event = n.Event
			r.dirty = true
		}
		return
	}
	n.Since = since
	r.notices = append(r.notices, n)
	r.dropOldest()
	r.dirty = true
}

// Close removes one open notice; an id that is not open is not a change.
func (r *Record) Close(id string) {
	for i := range r.notices {
		if r.notices[i].ID != id {
			continue
		}
		r.notices = append(r.notices[:i], r.notices[i+1:]...)
		r.dirty = true
		return
	}
}

// CloseWhere removes every notice whose id starts with prefix.
func (r *Record) CloseWhere(prefix string) {
	kept := r.notices[:0]
	for _, n := range r.notices {
		if strings.HasPrefix(n.ID, prefix) {
			r.dirty = true
			continue
		}
		kept = append(kept, n)
	}
	r.notices = kept
}

// Has reports whether one id is open.
func (r *Record) Has(id string) bool {
	for _, n := range r.notices {
		if n.ID == id {
			return true
		}
	}
	return false
}

// dropOldest keeps the newest MaxNotices: a condition older than all of them is
// the one a person has had longest to see.
func (r *Record) dropOldest() {
	if len(r.notices) <= MaxNotices {
		return
	}
	r.notices = append(r.notices[:0], r.notices[len(r.notices)-MaxNotices:]...)
}

// trim is one notice as the record keeps it: a sentence no longer than the cap.
func trim(n Notice) Notice {
	n.Text = Truncate(n.Text)
	return n
}

// Truncate cuts a sentence to MaxText bytes without splitting a rune.
func Truncate(text string) string {
	if len(text) <= MaxText {
		return text
	}
	cut := MaxText
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// Parse reads a record's notices.json. An entry it cannot read is dropped and
// described, because one bad entry must not hide every other condition; the
// list is capped like a write.
func Parse(data []byte) ([]Notice, []string) {
	if len(data) == 0 {
		return nil, nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, []string{"notices.json is not a list: " + err.Error()}
	}
	notices := make([]Notice, 0, len(raws))
	var dropped []string
	for i, raw := range raws {
		var n Notice
		if err := json.Unmarshal(raw, &n); err != nil {
			dropped = append(dropped, fmt.Sprintf("notice %d: %v", i, err))
			continue
		}
		if n.ID == "" || n.Event == "" || n.Text == "" || n.Since.IsZero() {
			dropped = append(dropped, fmt.Sprintf("notice %d: it names no id, event, text or since", i))
			continue
		}
		notices = append(notices, trim(n))
	}
	if len(notices) > MaxNotices {
		dropped = append(dropped, fmt.Sprintf("%d notices past the newest %d were dropped", len(notices)-MaxNotices, MaxNotices))
		notices = notices[len(notices)-MaxNotices:]
	}
	return notices, dropped
}

// Encode is a record's notices.json: the open set, oldest first.
func Encode(notices []Notice) ([]byte, error) {
	if notices == nil {
		notices = []Notice{}
	}
	data, err := json.Marshal(notices)
	if err != nil {
		return nil, fmt.Errorf("writing the notices: %w", err)
	}
	return data, nil
}
