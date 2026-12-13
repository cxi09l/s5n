package boxapi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/attention"
)

// logLines is a Logger that keeps what the API said.
type logLines struct{ lines []string }

func (l *logLines) Printf(format string, args ...any) {
	l.lines = append(l.lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

func noticesFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notices.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const oneNotice = `[{"id":"unhealthy:radarr","event":"unhealthy","text":"radarr is not ready","since":"2026-12-12T03:00:00Z","command":"box logs radarr"}]`

func TestTheNoticeFileIsReadOnStartAndPolled(t *testing.T) {
	path := noticesFile(t, oneNotice)
	s, err := OpenNotices(path, nil)
	if err != nil {
		t.Fatalf("OpenNotices: %v", err)
	}
	got := s.Notices()
	if len(got) != 1 || got[0].ID != "unhealthy:radarr" || got[0].Text != "radarr is not ready" {
		t.Fatalf("notices = %+v, want the file's one", got)
	}
	// The file did not change: one stat, nothing served.
	if changed, err := s.Reload(); err != nil || changed {
		t.Fatalf("Reload of an unchanged file = %v, %v", changed, err)
	}
	// A cleared record is a change, and so is the file going away.
	if err := os.WriteFile(path, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Reload(); err != nil || !changed {
		t.Fatalf("Reload after the record cleared = %v, %v, want a change", changed, err)
	}
	if got := s.Notices(); len(got) != 0 {
		t.Fatalf("notices after a cleared record = %+v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if changed, _ := s.Reload(); changed {
		t.Fatal("a file that was already empty changed the answer")
	}
}

// The mount is optional and box creates the ConfigMap with the first condition: no
// file is no notices, never an error.
func TestNoNoticeFileIsNoNotices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notices.json")
	s, err := OpenNotices(path, nil)
	if err != nil {
		t.Fatalf("OpenNotices with no file: %v", err)
	}
	if got := s.Notices(); len(got) != 0 {
		t.Fatalf("notices = %+v, want none", got)
	}
	if err := os.WriteFile(path, []byte(oneNotice), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Reload(); err != nil || !changed {
		t.Fatalf("Reload after the file appeared = %v, %v, want a change", changed, err)
	}
	if len(s.Notices()) != 1 {
		t.Fatalf("notices = %+v, want the notice the file gained", s.Notices())
	}
}

// One malformed entry is one log line and the rest is served: a hand-edited record
// must not empty the banner.
func TestAMalformedNoticeIsOneLogLine(t *testing.T) {
	log := &logLines{}
	path := noticesFile(t, `[
		{"id":"unhealthy:radarr","event":"unhealthy","text":"radarr is not ready","since":"2026-12-12T03:00:00Z"},
		{"id":"x"}
	]`)
	s, err := OpenNotices(path, log)
	if err != nil {
		t.Fatalf("OpenNotices: %v", err)
	}
	if got := s.Notices(); len(got) != 1 {
		t.Fatalf("notices = %+v, want the one it could read", got)
	}
	if len(log.lines) != 1 {
		t.Fatalf("logged %q, want one line", log.lines)
	}
}

// The snapshot carries the open notices, oldest first; a change reaches every viewer
// as the whole list, so a cleared condition clears the banner.
func TestNoticesTravelInTheSnapshotAndAsOneEvent(t *testing.T) {
	hub := NewHub()
	one, cancelOne := hub.Subscribe()
	defer cancelOne()
	two, cancelTwo := hub.Subscribe()
	defer cancelTwo()
	list := []attention.Notice{{ID: "stopped", Event: "stopped", Text: "s5n 0.5.1 → 0.5.2 stopped", Since: time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)}}
	hub.SetNotices(list)
	for _, ch := range []<-chan frame{one, two} {
		select {
		case f := <-ch:
			if f.Name != "notices" {
				t.Fatalf("event = %q, want notices", f.Name)
			}
			var doc struct {
				Notices []attention.Notice `json:"notices"`
			}
			if err := json.Unmarshal(f.Data, &doc); err != nil {
				t.Fatalf("the event is not JSON: %v (%s)", err, f.Data)
			}
			if len(doc.Notices) != 1 || doc.Notices[0].ID != "stopped" {
				t.Fatalf("event = %s, want the whole list", f.Data)
			}
		case <-time.After(time.Second):
			t.Fatal("a viewer saw no notice event")
		}
	}
	var snap struct {
		Apps    []AppStatus        `json:"apps"`
		Notices []attention.Notice `json:"notices"`
	}
	if err := json.Unmarshal(hub.SnapshotJSON(nil), &snap); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(snap.Notices) != 1 || snap.Notices[0].ID != "stopped" {
		t.Fatalf("snapshot notices = %+v, want the open condition", snap.Notices)
	}
	// Empty is not a key: the contract omits what is not there, and the event says
	// the list is now empty.
	hub.SetNotices(nil)
	select {
	case f := <-one:
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(f.Data, &doc); err != nil {
			t.Fatalf("the clear is not JSON: %v", err)
		}
		if got := string(doc["notices"]); got != "[]" {
			t.Fatalf("the clear carries %s, want an empty list", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no clear reached the viewer")
	}
	if strings.Contains(string(hub.SnapshotJSON(nil)), "notices") {
		t.Errorf("a snapshot with nothing open carries notices: %s", hub.SnapshotJSON(nil))
	}
}

// benchNotices is a full record: the cap's fifty conditions, each a sentence of the
// size box writes.
func benchNotices() []attention.Notice {
	out := make([]attention.Notice, attention.MaxNotices)
	for i := range out {
		out[i] = attention.Notice{
			ID:    "unhealthy:app-" + strconv.Itoa(i),
			Event: "unhealthy",
			Text:  "app-" + strconv.Itoa(i) + " is not ready (restarting, 3 restarts); box logs app-" + strconv.Itoa(i),
			Since: time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC),
		}
	}
	return out
}

// A viewer's first paint with the record full is one marshal of the apps and no
// serialisation of the notices, which were serialised when they changed.
func BenchmarkStatusSnapshotWithAFullRecord(b *testing.B) {
	hub := NewHub()
	hub.SetNotices(benchNotices())
	ids := []string{"sonarr", "radarr", "plex", "sabnzbd", "qbittorrent"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(hub.SnapshotJSON(ids)) == 0 {
			b.Fatal("empty snapshot")
		}
	}
}

// One change costs one serialisation and one send per viewer, whatever the number of
// viewers: a hundred of them are not a hundred serialisations.
func BenchmarkSetNoticesToAHundredViewers(b *testing.B) {
	hub := NewHub()
	for i := 0; i < 100; i++ {
		ch, cancel := hub.Subscribe()
		defer cancel()
		go func() {
			for range ch {
			}
		}()
	}
	list := benchNotices()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hub.SetNotices(list)
	}
}
