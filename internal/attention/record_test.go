package attention

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func at(minute int) time.Time {
	return time.Date(2026, 12, 12, 3, minute, 0, 0, time.UTC)
}

func TestOpenKeepsWhenAConditionStarted(t *testing.T) {
	r := New()
	r.Open(Notice{ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr is not ready", Command: "box logs radarr"}, at(0))
	if !r.Changed() {
		t.Fatal("opening the first notice is not a change")
	}
	// The next wake reads the same app not ready with a new reason: the sentence
	// follows, the time it started does not.
	r = New(r.Notices()...)
	r.Open(Notice{ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr is not ready (restarting)", Command: "box rollback radarr"}, at(30))
	got := r.Notices()
	if len(got) != 1 {
		t.Fatalf("the record holds %d notices, want one", len(got))
	}
	if !got[0].Since.Equal(at(0)) {
		t.Errorf("since = %s, want the first reading's %s", got[0].Since, at(0))
	}
	if got[0].Text != "radarr is not ready (restarting)" || got[0].Command != "box rollback radarr" {
		t.Errorf("the sentence did not follow the reading: %+v", got[0])
	}
}

func TestAnUnchangedOpenIsNotAWrite(t *testing.T) {
	n := Notice{ID: "stopped", Event: "stopped", Text: "s5n 0.5.1 → 0.5.2 stopped", Since: at(0)}
	r := New(n)
	r.Open(Notice{ID: n.ID, Event: n.Event, Text: n.Text}, at(5))
	if r.Changed() {
		t.Error("re-opening the same condition is a write")
	}
	r.Close("unhealthy:radarr")
	if r.Changed() {
		t.Error("closing a notice that is not open is a write")
	}
}

func TestCloseAndCloseWhere(t *testing.T) {
	r := New(
		Notice{ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr", Since: at(0)},
		Notice{ID: "unhealthy:sonarr", Event: "unhealthy", Text: "sonarr", Since: at(1)},
		Notice{ID: "stopped", Event: "stopped", Text: "s5n stopped", Since: at(2)},
	)
	r.Close("unhealthy:radarr")
	if r.Has("unhealthy:radarr") || !r.Has("unhealthy:sonarr") || !r.Has("stopped") {
		t.Fatalf("Close removed the wrong notices: %+v", r.Notices())
	}
	r.CloseWhere("unhealthy:")
	if r.Has("unhealthy:sonarr") || !r.Has("stopped") {
		t.Fatalf("CloseWhere removed the wrong notices: %+v", r.Notices())
	}
	// The whole prefix is the match: an id that merely starts with its letters
	// stays.
	r.Open(Notice{ID: "stopped:radarr", Event: "stopped", Text: "radarr", Since: at(3)}, at(3))
	r.CloseWhere("stopped:")
	if !r.Has("stopped") || r.Has("stopped:radarr") {
		t.Fatalf("CloseWhere matched by letters, not by the whole prefix: %+v", r.Notices())
	}
}

func TestTheOldestNoticeGoesPastTheCap(t *testing.T) {
	r := New()
	for i := 0; i < MaxNotices+1; i++ {
		r.Open(Notice{ID: string(rune('a'+i%26)) + strings.Repeat("x", i/26), Event: "unhealthy", Text: "app", Since: at(i)}, at(i))
	}
	if got := len(r.Notices()); got != MaxNotices {
		t.Fatalf("the record holds %d notices, want %d", got, MaxNotices)
	}
	last := r.Notices()[MaxNotices-1]
	if last.Since != at(MaxNotices) {
		t.Errorf("the newest notice is %s, want %s", last.Since, at(MaxNotices))
	}
}

func TestASentenceIsCutOnARuneBoundary(t *testing.T) {
	// 499 ASCII bytes and a two-byte rune: the rune does not fit, and half of it
	// is not text.
	text := strings.Repeat("a", MaxText-1) + "é"
	r := New(Notice{ID: "stopped", Event: "stopped", Text: text, Since: at(0)})
	got := r.Notices()[0].Text
	if len(got) > MaxText {
		t.Fatalf("kept %d bytes, want at most %d", len(got), MaxText)
	}
	if !utf8.ValidString(got) {
		t.Errorf("the cut split the rune: %q", got)
	}
	if got != strings.Repeat("a", MaxText-1) {
		t.Errorf("text = %q, want the ASCII prefix", got)
	}
}

func TestEncodeAndParseRoundTrip(t *testing.T) {
	notices := []Notice{
		{ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr is not ready", Since: at(0), Command: "box logs radarr"},
		{ID: "host-guard", Event: "host-guard", Text: "host guard not on", Since: at(1)},
	}
	data, err := Encode(notices)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "[") {
		t.Errorf("the file is not a list of notices: %s", data)
	}
	got, dropped := Parse(data)
	if len(dropped) != 0 {
		t.Fatalf("a record box wrote was dropped: %v", dropped)
	}
	if len(got) != len(notices) {
		t.Fatalf("read %d notices, want %d", len(got), len(notices))
	}
	for i := range notices {
		if got[i] != notices[i] {
			t.Errorf("notice %d = %+v, want %+v", i, got[i], notices[i])
		}
	}
	// The contract's field names, and no box name in the sentence.
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw[0]["id"] != "unhealthy:radarr" || raw[0]["text"] != "radarr is not ready" || raw[0]["command"] != "box logs radarr" {
		t.Errorf("the file's fields are %v", raw[0])
	}
}

func TestParseDropsWhatItCannotReadAndNamesIt(t *testing.T) {
	for _, c := range []struct {
		name    string
		data    string
		want    int
		dropped int
	}{
		{name: "no file", data: "", want: 0, dropped: 0},
		{name: "an empty list", data: "[]", want: 0, dropped: 0},
		{
			name:    "one good, one without a since",
			data:    `[{"id":"stopped","event":"stopped","text":"s5n stopped","since":"2026-12-12T03:00:00Z"},{"id":"unhealthy:radarr","event":"unhealthy","text":"radarr"}]`,
			want:    1,
			dropped: 1,
		},
		{
			name:    "a list of something else",
			data:    `[42]`,
			want:    0,
			dropped: 1,
		},
		{name: "not a list", data: `{"notices":[]}`, want: 0, dropped: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, dropped := Parse([]byte(c.data))
			if len(got) != c.want || len(dropped) != c.dropped {
				t.Fatalf("Parse read %d and dropped %d, want %d and %d (dropped %v)", len(got), len(dropped), c.want, c.dropped, dropped)
			}
		})
	}
}

func TestParseCapsAndShortensLikeAWrite(t *testing.T) {
	raw := make([]Notice, MaxNotices+2)
	for i := range raw {
		raw[i] = Notice{ID: "unhealthy:" + strings.Repeat("a", i), Event: "unhealthy", Text: strings.Repeat("b", MaxText+10), Since: at(0)}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, dropped := Parse(data)
	if len(got) != MaxNotices || len(dropped) != 1 {
		t.Fatalf("Parse read %d and dropped %d, want %d and one line", len(got), len(dropped), MaxNotices)
	}
	if len(got[0].Text) != MaxText {
		t.Errorf("a sentence kept %d bytes, want %d", len(got[0].Text), MaxText)
	}
}
