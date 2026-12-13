package wiring

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// Prowlarr's search page grabs into a client of its own: the release's qBittorrent is
// registered with Prowlarr's category, and the id is recorded for the next run.
func TestWiringGivesProwlarrTheReleasesDownloadClient(t *testing.T) {
	h := newHarness(t)
	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, Summary(res))
	}
	step := stepByName(t, res, "prowlarr/downloadclient")
	if step.Result != "ok" || step.Detail != "created" {
		t.Fatalf("prowlarr/downloadclient = %+v, want ok created", step)
	}
	if len(h.stack.pClients) != 1 {
		t.Fatalf("Prowlarr holds %d download clients, want 1", len(h.stack.pClients))
	}
	client := h.stack.pClients[0]
	if got := client.Str("implementation"); got != "QBittorrent" {
		t.Fatalf("implementation = %q, want QBittorrent", got)
	}
	if v, _ := client.FieldValue("category"); v != prowlarrCategory {
		t.Fatalf("category = %v, want %q", v, prowlarrCategory)
	}
	if _, ok := client.FieldValue("tvCategory"); ok {
		t.Fatalf("Prowlarr's client carries an Arr's category field: %+v", client.Fields())
	}
	rec, err := ParseOwnedRecord([]byte(h.cmData["owned.json"]))
	if err != nil {
		t.Fatalf("owned.json: %v", err)
	}
	if got := rec.ProwlarrDownloadClientID(prowlarrClientQBittorrent); got != client.Int("id") {
		t.Fatalf("owned.json records Prowlarr's client as %d, want %d", got, client.Int("id"))
	}

	writes := h.stack.count()
	second, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, Summary(second))
	}
	if second.Writes.Created != 0 || second.Writes.Updated != 0 {
		t.Fatalf("second run changed something: %+v", second.Writes)
	}
	if got := h.stack.count(); got != writes {
		t.Fatalf("second run made %d API writes", got-writes)
	}
	if step := stepByName(t, second, "prowlarr/downloadclient"); step.Detail != "unchanged" {
		t.Fatalf("second run prowlarr/downloadclient = %+v", step)
	}
}

// A client deleted in Prowlarr's UI is created again under the new id, and the receipt
// names the id that is gone.
func TestWiringRecreatesProwlarrDownloadClient(t *testing.T) {
	h := newHarness(t)
	if _, err := h.runner.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	oldID := h.stack.pClients[0].Int("id")
	h.stack.pClients = nil

	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, Summary(res))
	}
	step := stepByName(t, res, "prowlarr/downloadclient")
	if step.Result != "ok" || !strings.Contains(step.Detail, "recreated") || !strings.Contains(step.Detail, strconv.Itoa(oldID)) {
		t.Fatalf("prowlarr/downloadclient = %+v, want recreated mentioning id %d", step, oldID)
	}
	if len(h.stack.pClients) != 1 || h.stack.pClients[0].Int("id") == oldID {
		t.Fatalf("recreate left %+v", h.stack.pClients)
	}
	rec, err := ParseOwnedRecord([]byte(h.cmData["owned.json"]))
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.ProwlarrDownloadClientID(prowlarrClientQBittorrent); got != h.stack.pClients[0].Int("id") {
		t.Fatalf("owned.json kept %d, want the recreated %d", got, h.stack.pClients[0].Int("id"))
	}
}

// An owned.json from before Prowlarr had download clients still loads: the absent map
// reads as nothing recorded, so the first run adopts or creates by the usual rules.
func TestOwnedRecordFromBeforeProwlarrDownloadClients(t *testing.T) {
	rec, err := ParseOwnedRecord([]byte(`{"version":1,"prowlarr":{"applications":{"sonarr":7},"fingerprints":{"sonarr":"abc"}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := rec.ProwlarrApplicationID("sonarr"); got != 7 {
		t.Fatalf("application id = %d, want 7", got)
	}
	if got := rec.ProwlarrDownloadClientID(prowlarrClientQBittorrent); got != 0 {
		t.Fatalf("download client id = %d, want nothing recorded", got)
	}
	rec.SetProwlarrDownloadClientID(prowlarrClientQBittorrent, 3)
	if got := rec.ProwlarrDownloadClientID(prowlarrClientQBittorrent); got != 3 {
		t.Fatalf("download client id = %d, want 3 after recording", got)
	}
	if got := rec.ProwlarrApplicationID("sonarr"); got != 7 {
		t.Fatalf("recording a client forgot the application: %d", got)
	}
}
