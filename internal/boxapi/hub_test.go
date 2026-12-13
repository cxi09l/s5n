package boxapi

import (
	"encoding/json"
	"testing"
	"time"
)

// status reads one app's published status.
func status(hub *Hub, id string) (AppStatus, bool) {
	var doc struct {
		Apps []AppStatus `json:"apps"`
	}
	if err := json.Unmarshal(hub.SnapshotJSON([]string{id}), &doc); err != nil {
		return AppStatus{}, false
	}
	if len(doc.Apps) != 1 {
		return AppStatus{}, false
	}
	return doc.Apps[0], true
}

// waitState is the status reaching a wanted state before the test gives up.
func waitState(t *testing.T, hub *Hub, id string, want State) AppStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, ok := status(hub, id)
		if ok && st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %+v (present %v), want %s", id, st, ok, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A viewer too slow to keep up is disconnected rather than allowed to hold the watcher:
// it reconnects and gets a fresh snapshot.
func TestASlowViewerIsDisconnected(t *testing.T) {
	hub := NewHub()
	changes, cancel := hub.Subscribe()
	defer cancel()
	// Nothing reads the channel, so the publish past its buffer is the one that drops it.
	for i := 0; i < subBuffer+5; i++ {
		hub.Publish(AppStatus{ID: "app", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	}
	var open bool
	for range subBuffer + 1 {
		if _, open = <-changes; !open {
			break
		}
	}
	if open {
		t.Fatal("the viewer that fell behind is still subscribed")
	}
}

// The snapshot is every app the watcher reported, in the config's order; an app it has not
// seen yet is left out, and so is one the config no longer lists.
func TestSnapshotIsTheWatchedAppsInConfigOrder(t *testing.T) {
	hub := NewHub()
	if got := string(hub.SnapshotJSON([]string{"sonarr"})); got != `{"apps":[]}` {
		t.Fatalf("snapshot before any report = %s, want no apps", got)
	}
	hub.Publish(AppStatus{ID: "plex", State: StateDown, Since: "2026-12-12T10:42:00Z"})
	hub.Publish(AppStatus{ID: "sonarr", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	var doc struct {
		Apps []AppStatus `json:"apps"`
	}
	if err := json.Unmarshal(hub.SnapshotJSON([]string{"sonarr", "plex", "radarr"}), &doc); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(doc.Apps) != 2 || doc.Apps[0].ID != "sonarr" || doc.Apps[1].ID != "plex" {
		t.Fatalf("snapshot = %+v, want sonarr then plex and nothing unseen", doc.Apps)
	}
	hub.Prune([]string{"sonarr"})
	if err := json.Unmarshal(hub.SnapshotJSON([]string{"sonarr", "plex"}), &doc); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(doc.Apps) != 1 || doc.Apps[0].ID != "sonarr" {
		t.Fatalf("after a prune the snapshot = %+v, want sonarr alone", doc.Apps)
	}
}

// A change reaches every viewer as the contract's AppStatus.
func TestAChangeReachesEveryViewer(t *testing.T) {
	hub := NewHub()
	one, cancelOne := hub.Subscribe()
	defer cancelOne()
	two, cancelTwo := hub.Subscribe()
	defer cancelTwo()
	hub.Publish(AppStatus{ID: "sonarr", State: StateDown, Since: "2026-12-12T10:42:00Z"})
	for _, ch := range []<-chan frame{one, two} {
		select {
		case f := <-ch:
			if f.Name != "change" {
				t.Fatalf("event = %q, want change", f.Name)
			}
			var st AppStatus
			if err := json.Unmarshal(f.Data, &st); err != nil {
				t.Fatalf("change is not JSON: %v", err)
			}
			if st.ID != "sonarr" || st.State != StateDown || st.Since != "2026-12-12T10:42:00Z" {
				t.Fatalf("change = %+v, want the transition", st)
			}
		case <-time.After(time.Second):
			t.Fatal("a viewer saw no change")
		}
	}
}
