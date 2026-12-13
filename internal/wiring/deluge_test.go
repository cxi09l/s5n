package wiring

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/apps"
)

// delugeHandler is the web UI's JSON API: auth.login takes the Secret's password and
// hands back a session cookie, and daemon.get_version answers through it.
func (f *fakeStack) delugeHandler(password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/deluge/" {
			_, _ = w.Write([]byte("<!doctype html>"))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/deluge/json" {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		var call struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
			ID     int               `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if call.Method == "auth.login" {
			var given string
			_ = json.Unmarshal(call.Params[0], &given)
			if given != password {
				_, _ = w.Write([]byte(`{"result":false,"error":null,"id":1}`))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "_session_id", Value: "wiring-session", Path: "/deluge"})
			_, _ = w.Write([]byte(`{"result":true,"error":null,"id":1}`))
			return
		}
		if cookie, err := r.Cookie("_session_id"); err != nil || cookie.Value != "wiring-session" {
			_, _ = w.Write([]byte(`{"result":null,"error":{"code":1,"message":"Not authenticated"},"id":1}`))
			return
		}
		switch call.Method {
		case "web.connected":
			_, _ = w.Write([]byte(`{"result":true,"error":null,"id":1}`))
		case "core.get_libtorrent_version":
			_, _ = w.Write([]byte(`{"result":"2.1.3","error":null,"id":1}`))
		case "label.get_labels":
			out, _ := json.Marshal(map[string]any{"result": append([]string{}, f.delugeLabels...), "error": nil, "id": 1})
			_, _ = w.Write(out)
		case "label.add":
			var label string
			_ = json.Unmarshal(call.Params[0], &label)
			f.delugeLabels = append(f.delugeLabels, label)
			_, _ = w.Write([]byte(`{"result":null,"error":null,"id":1}`))
		case "core.get_torrents_status":
			torrents := map[string]any{}
			for hash, t := range f.delugeTorrents {
				torrents[hash] = map[string]any{"download_location": t.dir, "label": t.label}
			}
			out, _ := json.Marshal(map[string]any{"result": torrents, "error": nil, "id": 1})
			_, _ = w.Write(out)
		case "label.set_torrent":
			var hash, label string
			_ = json.Unmarshal(call.Params[0], &hash)
			_ = json.Unmarshal(call.Params[1], &label)
			if t, ok := f.delugeTorrents[hash]; ok && t.label == "" {
				t.label = label
				f.delugeTorrents[hash] = t
				f.writes++
			}
			_, _ = w.Write([]byte(`{"result":null,"error":null,"id":1}`))
		default:
			_, _ = w.Write([]byte(`{"result":null,"error":{"code":2,"message":"Unknown method"},"id":1}`))
		}
	}
}

// TestWiringWiresDeluge: every Arr gets Deluge with its own download directory and the
// last priority, so a grab keeps going to qBittorrent until the person changes it, and
// the login is the release Secret's password (which is what the Arr's client sends).
func TestWiringWiresDeluge(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(h.stack.delugeHandler("deluge-password"))
	t.Cleanup(srv.Close)
	passwordFile := filepath.Join(h.dir, "deluge-web-password")
	if err := os.WriteFile(passwordFile, []byte("deluge-password\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.config.Deluge = &DelugeConfig{URL: srv.URL, URLBase: "/deluge/", PasswordFile: passwordFile}
	h.runner.Config = h.config

	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, Summary(res))
	}
	if step := stepByName(t, res, "deluge/ready"); step.Result != "ok" {
		t.Errorf("deluge/ready = %+v, want ok", step)
	}
	for _, name := range []string{"sonarr/deluge", "radarr/deluge"} {
		if step := stepByName(t, res, name); step.Result != "ok" || step.Detail != "created" {
			t.Errorf("%s = %+v, want ok created", name, step)
		}
	}
	if step := stepByName(t, res, "deluge/ready"); step.Detail != "libtorrent 2.1.3" {
		t.Errorf("deluge/ready detail = %q, want the libtorrent line", step.Detail)
	}
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	assertDelugeClient(t, h.stack, "sonarr", port, h.config.Instances[0].SavePath, "tv")
	assertDelugeClient(t, h.stack, "radarr", port, h.config.Instances[1].SavePath, "movies")
	if got := h.stack.clients["sonarr"][1].Int("priority"); got != 50 {
		t.Errorf("sonarr's Deluge priority = %d, want 50", got)
	}

	// Prowlarr's Deluge client sets its category as a label on every grab, and
	// Deluge refuses one its Label plugin does not list. Every Arr's label exists too,
	// before its client is written.
	if step := stepByName(t, res, "deluge/label/prowlarr"); step.Result != "ok" || step.Detail != "created" {
		t.Errorf("deluge/label/prowlarr = %+v, want ok created", step)
	}
	if got, want := strings.Join(h.stack.delugeLabels, ","), "tv,movies,prowlarr"; got != want {
		t.Errorf("Deluge labels = %s, want %s", got, want)
	}
	for _, name := range []string{"sonarr/deluge/labels", "radarr/deluge/labels"} {
		if step := stepByName(t, res, name); step.Result != "ok" || step.Detail != "0 unlabeled" {
			t.Errorf("%s = %+v, want ok 0 unlabeled", name, step)
		}
	}

	// A second run adopts the recorded clients and writes nothing.
	again, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, Summary(again))
	}
	for _, name := range []string{"sonarr/deluge", "radarr/deluge", "deluge/label/prowlarr"} {
		if step := stepByName(t, again, name); step.Result != "ok" || step.Detail != "unchanged" {
			t.Errorf("second %s = %+v, want ok unchanged", name, step)
		}
	}
	if again.Writes.Created != 0 || again.Writes.Updated != 0 {
		t.Errorf("second run wrote: %+v", again.Writes)
	}
}

// A wrong password stops the run before an Arr is given a credential that cannot work:
// the daemon reads its own password hash, so the Job's login is the proof.
func TestWiringRefusesAWrongDelugePassword(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(h.stack.delugeHandler("deluge-password"))
	t.Cleanup(srv.Close)
	passwordFile := filepath.Join(h.dir, "deluge-web-password")
	if err := os.WriteFile(passwordFile, []byte("guess"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.config.Deluge = &DelugeConfig{URL: srv.URL, URLBase: "/deluge/", PasswordFile: passwordFile}
	h.runner.Config = h.config

	res, err := h.runner.Run(context.Background())
	if err == nil {
		t.Fatalf("a wrong password was accepted\n%s", Summary(res))
	}
	if step := stepByName(t, res, "deluge/ready"); step.Result != "failed" {
		t.Fatalf("deluge/ready = %+v, want failed", step)
	}
	for _, c := range h.stack.clients["sonarr"] {
		if c.Str("implementation") == "Deluge" {
			t.Fatal("an Arr was given a password that does not work")
		}
	}
}

// autobrr's Deluge downloader is the daemon's own protocol: a bare host and its port,
// signed in with the account the init container wrote, and its own test endpoint proves
// the pair before the row is written.
func TestWiringGivesAutobrrDelugeOverTheDaemon(t *testing.T) {
	h := newHarness(t)
	f := h.withApps(t)
	srv := httptest.NewServer(h.stack.delugeHandler("deluge-password"))
	t.Cleanup(srv.Close)
	h.config.Deluge = &DelugeConfig{
		URL: srv.URL, URLBase: "/deluge/",
		PasswordFile: h.write(t, "deluge-web-password", "deluge-password\n"),
		DaemonHost:   "deluge", DaemonPort: 58846,
		AutobrrPasswordFile: h.write(t, "deluge-autobrr-password", "autobrr-password\n"),
	}
	h.runner.Config = h.config

	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, Summary(res))
	}
	if step := stepByName(t, res, "autobrr/downloader/deluge"); step.Result != "ok" || step.Detail != "created" {
		t.Fatalf("autobrr/downloader/deluge = %+v, want ok created", step)
	}
	var found apps.Item
	for _, row := range f.autoRows {
		if row.Str("type") == "DELUGE_V2" {
			found = row
		}
	}
	if found == nil {
		t.Fatalf("autobrr holds no Deluge client: %v", f.autoRows)
	}
	for field, want := range map[string]any{
		"name": "Deluge", "host": "deluge", "port": float64(58846), "username": "autobrr",
	} {
		if got := found[field]; got != want {
			t.Errorf("autobrr's Deluge %s = %#v, want %#v", field, got, want)
		}
	}
	if found.Str("password") != "autobrr-password" {
		t.Errorf("autobrr's Deluge password = %q, want the daemon account's", found.Str("password"))
	}
	rec := ownedOf(t, h)
	if rec.AutobrrClientID("Deluge") == 0 || rec.AutobrrClientFingerprint("Deluge") == "" {
		t.Fatalf("autobrr's Deluge client not recorded: %+v", rec.Autobrr)
	}

	// The port and host are what the next run finds it by: a second run writes nothing.
	writes := f.autoWrites
	again, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, Summary(again))
	}
	if step := stepByName(t, again, "autobrr/downloader/deluge"); step.Result != "ok" || step.Detail != "unchanged" {
		t.Errorf("second autobrr/downloader/deluge = %+v, want ok unchanged", step)
	}
	if f.autoWrites != writes {
		t.Errorf("the second run wrote to autobrr: %d writes, want %d", f.autoWrites, writes)
	}
}

// assertDelugeClient is one client an Arr holds for Deluge: the release's Service under
// the route's prefix, the Secret's password, the instance's label as its category, and
// its own download directory.
func assertDelugeClient(t *testing.T, stack *fakeStack, instance string, port int, directory, label string) {
	t.Helper()
	var found apps.Item
	for _, c := range stack.clients[instance] {
		if c.Str("implementation") == "Deluge" {
			found = c
		}
	}
	if found == nil {
		t.Fatalf("%s has no Deluge client: %v", instance, stack.clients[instance])
	}
	fields := map[string]any{}
	for _, f := range found.Fields() {
		fields[f.Str("name")] = f["value"]
	}
	if fields["host"] != "127.0.0.1" {
		t.Errorf("%s: host = %v, want the app's address", instance, fields["host"])
	}
	if got, _ := fields["port"].(float64); int(got) != port {
		t.Errorf("%s: port = %v, want %d", instance, fields["port"], port)
	}
	if fields["urlBase"] != "/deluge/" {
		t.Errorf("%s: urlBase = %v, want the route's prefix", instance, fields["urlBase"])
	}
	if fields["password"] != "deluge-password" {
		t.Errorf("%s: password = %v, want the Secret's", instance, fields["password"])
	}
	if fields["downloadDirectory"] != directory {
		t.Errorf("%s: downloadDirectory = %v, want %s", instance, fields["downloadDirectory"], directory)
	}
	if v, ok := fields["tvCategory"]; ok {
		if v != label {
			t.Errorf("%s: tvCategory = %v, want %s", instance, v, label)
		}
	} else if v, ok := fields["movieCategory"]; ok {
		if v != label {
			t.Errorf("%s: movieCategory = %v, want %s", instance, v, label)
		}
	} else {
		t.Errorf("%s: no category field in %v", instance, fields)
	}
}

// TestWiringLabelsADelugesExistingTorrents: on a box whose Torrent Deluge client had no
// category, the instance's unlabeled torrents get the label before the client is
// switched, so they do not drop out of the Arr's queue. A torrent with a label, or one
// in another instance's directory, is left alone.
func TestWiringLabelsADelugesExistingTorrents(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(h.stack.delugeHandler("deluge-password"))
	t.Cleanup(srv.Close)
	h.config.Deluge = &DelugeConfig{
		URL: srv.URL, URLBase: "/deluge/",
		PasswordFile: h.write(t, "deluge-web-password", "deluge-password\n"),
	}
	h.runner.Config = h.config
	save := h.config.Instances[0].SavePath
	h.stack.delugeTorrents = map[string]fakeDelugeTorrent{
		"unlabeled": {dir: save},
		"kept":      {dir: save, label: "someone-else"},
		"elsewhere": {dir: filepath.Join(h.dir, "data", "downloads", "unrelated")},
	}

	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, Summary(res))
	}
	if step := stepByName(t, res, "sonarr/deluge/labels"); step.Result != "ok" || step.Detail != "1 labeled" {
		t.Errorf("sonarr/deluge/labels = %+v, want ok 1 labeled", step)
	}
	for hash, want := range map[string]string{"unlabeled": "tv", "kept": "someone-else", "elsewhere": ""} {
		if got := h.stack.delugeTorrents[hash].label; got != want {
			t.Errorf("%s label = %q, want %q", hash, got, want)
		}
	}

	again, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, Summary(again))
	}
	if step := stepByName(t, again, "sonarr/deluge/labels"); step.Result != "ok" || step.Detail != "0 unlabeled" {
		t.Errorf("second sonarr/deluge/labels = %+v, want ok 0 unlabeled", step)
	}
}

// TestWiringFoldsAMigratedCategoryForTorrentClients: a category with a subdirectory and
// capitals becomes the Deluge label 4k-movies; Transmission, beside it, keeps the
// directory alone and no category.
func TestWiringFoldsAMigratedCategoryForTorrentClients(t *testing.T) {
	h := newHarness(t)
	dsrv := httptest.NewServer(h.stack.delugeHandler("deluge-password"))
	t.Cleanup(dsrv.Close)
	tsrv := httptest.NewServer(h.stack.transmissionHandler(false))
	t.Cleanup(tsrv.Close)
	h.config.Instances[1].DownloadCategory = "4K/Movies"
	h.config.Instances[1].SavePath = filepath.Join(h.dir, "data", "downloads", "4K", "Movies")
	h.config.Deluge = &DelugeConfig{
		URL: dsrv.URL, URLBase: "/deluge/",
		PasswordFile: h.write(t, "deluge-web-password", "deluge-password\n"),
	}
	h.config.Transmission = &TransmissionConfig{URL: tsrv.URL, URLBase: "/transmission/"}
	h.runner.Config = h.config

	res, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, Summary(res))
	}
	if step := stepByName(t, res, "deluge/label/4k-movies"); step.Result != "ok" || step.Detail != "created" {
		t.Errorf("deluge/label/4k-movies = %+v, want ok created", step)
	}
	u, err := url.Parse(dsrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	dlPort, _ := strconv.Atoi(u.Port())
	assertDelugeClient(t, h.stack, "radarr", dlPort, h.config.Instances[1].SavePath, "4k-movies")
	u, err = url.Parse(tsrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	trPort, _ := strconv.Atoi(u.Port())
	assertTransmissionClient(t, h.stack, "radarr", trPort, h.config.Instances[1].SavePath, "movieDirectory")
}
