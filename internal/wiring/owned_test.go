package wiring

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestOwnedRecordRoundTrip pins owned.json's shape: every field survives a marshal
// and parse unchanged.
func TestOwnedRecordRoundTrip(t *testing.T) {
	want := &OwnedRecord{
		Version: 1,
		Arr: map[string]ArrOwned{
			"sonarr": {
				DownloadClient: 1,
				Sabnzbd:        2,
				Nzbget:         3,
				Transmission:   4,
				Rtorrent:       5,
				Deluge:         6,
			},
		},
		Prowlarr: ProwlarrOwned{
			Applications:    map[string]int{"radarr": 7},
			Fingerprints:    map[string]string{"radarr": "fp-app"},
			DownloadClients: map[string]int{"qbit": 8},
		},
		Tautulli:    &TautulliOwned{PlexTokenFingerprint: "fp-tautulli"},
		Maintainerr: &MaintainerrOwned{PlexTokenFingerprint: "fp-maintainerr"},
		Qui: &QuiOwned{
			Instance:        9,
			ArrInstances:    map[string]int{"sonarr": 10},
			ArrFingerprints: map[string]string{"sonarr": "fp-qui"},
		},
		Autobrr: &AutobrrOwned{
			Clients:      map[string]int{"qbit": 11},
			Fingerprints: map[string]string{"qbit": "fp-autobrr"},
		},
		Pbh: &PbhOwned{Downloader: "qbittorrent-id", Transmission: "transmission-id"},
		Seerr: map[string]SeerrOwned{
			"seerr": {
				Initialized: true,
				Servers: map[string]SeerrServerOwned{
					"sonarr": {ID: 12, Fingerprint: "fp-seerr"},
				},
			},
		},
		Bazarr: map[string]BazarrOwned{
			"bazarr": {
				JellyfinKeyFingerprint: "fp-jf",
				PlexTokenFingerprint:   "fp-plex",
			},
		},
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got, err := ParseOwnedRecord(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip = %+v, want %+v", got, want)
	}
}

// TestParseOwnedRecordAllocatesDefaultMaps pins which maps a minimal owned.json
// leaves usable without allocating Qui, whose absence means "not recorded".
func TestParseOwnedRecordAllocatesDefaultMaps(t *testing.T) {
	got, err := ParseOwnedRecord([]byte(`{}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Version != 1 || got.Arr == nil {
		t.Fatalf("version = %d, Arr = %v; want 1 and an empty map", got.Version, got.Arr)
	}
	if got.Prowlarr.Applications == nil || got.Prowlarr.Fingerprints == nil || got.Prowlarr.DownloadClients == nil {
		t.Fatalf("Prowlarr maps = %+v, want all allocated", got.Prowlarr)
	}
	if got.Autobrr == nil || got.Autobrr.Clients == nil || got.Autobrr.Fingerprints == nil {
		t.Fatalf("Autobrr = %+v, want allocated maps", got.Autobrr)
	}
	if got.Qui != nil {
		t.Fatalf("Qui = %+v, want nil when absent", got.Qui)
	}
	if got.Pbh == nil {
		t.Fatal("Pbh = nil, want allocated")
	}
}
