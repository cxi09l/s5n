package release

import (
	"reflect"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/catalog"
)

// The release row names every node port an enabled app holds, in catalog order.
// chart-peer declares qBittorrent's torrent port and sonarr's listing port;
// qBittorrent's port is the grant's, sonarr's is in the fixture's values because
// the grant rules name only the real chart's port keys.
func TestTheReleaseRowNamesEveryEnabledAppsNodePorts(t *testing.T) {
	f, _ := peerFakes(t)
	appendFile(t, f.grantPath)
	f.writeValues(t, `apps:
  qbittorrent:
    enabled: true
  sonarr:
    enabled: true
    torrent:
      port: 30047
      service:
        type: NodePort
  radarr:
    enabled: false
`)

	if _, err := f.apply(t); err != nil {
		t.Fatalf("apply: %v\n%s", err, f.out)
	}
	lines := strings.Split(strings.TrimRight(f.out.String(), "\n"), "\n")
	release := lineWith(lines, "✓ s5n ")
	if release == "" {
		t.Fatalf("the release has no row:\n%s", f.out)
	}
	qbt := strings.Index(release, "torrent port 30042")
	sonarr := strings.Index(release, "listing port 30047")
	if qbt < 0 || sonarr < 0 {
		t.Fatalf("the release row does not name both enabled apps' ports: %q", release)
	}
	if qbt > sonarr {
		t.Fatalf("the release row's port facts are not in catalog order: %q", release)
	}
}

// A port whose app is off in the effective values is not printed, even when the
// port is still recorded.
func TestTheReleaseRowOmitsADisabledAppsPort(t *testing.T) {
	f, _ := peerFakes(t)
	appendFile(t, f.grantPath)
	f.writeValues(t, `apps:
  qbittorrent:
    enabled: false
  sonarr:
    enabled: true
    torrent:
      port: 30047
      service:
        type: NodePort
`)

	if _, err := f.apply(t); err != nil {
		t.Fatalf("apply: %v\n%s", err, f.out)
	}
	lines := strings.Split(strings.TrimRight(f.out.String(), "\n"), "\n")
	release := lineWith(lines, "✓ s5n ")
	if release == "" {
		t.Fatalf("the release has no row:\n%s", f.out)
	}
	if strings.Contains(release, "30042") || strings.Contains(release, "qbittorrent torrent port") {
		t.Fatalf("the release row names a disabled app's port: %q", release)
	}
	if !strings.Contains(release, "listing port 30047") {
		t.Fatalf("the release row does not name the enabled app's port: %q", release)
	}
}

// allPortApps enables every port-bearing app in the real chart plus a non-port
// app, with int and float64 ports as YAML and Helm produce them.
func allPortApps() map[string]any {
	return map[string]any{
		"apps": map[string]any{
			"qbittorrent": map[string]any{
				"enabled": true,
				"torrent": map[string]any{"port": 30081},
			},
			"transmission": map[string]any{
				"enabled": true,
				"torrent": map[string]any{"port": float64(30082)},
			},
			"rtorrent": map[string]any{
				"enabled": true,
				"torrent": map[string]any{"port": 30083},
			},
			"deluge": map[string]any{
				"enabled":    true,
				"torrent":    map[string]any{"port": float64(30084)},
				"thinClient": map[string]any{"port": 30085},
			},
			"syncthing": map[string]any{
				"enabled": true,
				"sync":    map[string]any{"port": float64(30086)},
			},
			"sonarr": map[string]any{"enabled": true},
		},
	}
}

func TestReleaseFactsNameEveryEnabledAppsPortInCatalogOrder(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	got := releaseFacts(allPortApps(), cat, true, false, "")
	want := []string{
		"first install",
		"6 apps",
		"qbittorrent torrent port 30081",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"deluge daemon port 30085",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts = %v, want %v", got, want)
	}
}

func TestReleaseFactsOmitADisabledAppsPorts(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := allPortApps()
	deluge := values["apps"].(map[string]any)["deluge"].(map[string]any)
	deluge["enabled"] = false
	got := releaseFacts(values, cat, false, true, "0.0.1")
	want := []string{
		"from 0.0.1",
		"5 apps",
		"qbittorrent torrent port 30081",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts = %v, want %v", got, want)
	}
}

func TestReleaseFactsFallBackToTheLegacyTorrentPort(t *testing.T) {
	for _, tc := range []struct {
		name string
		port any
	}{
		{name: "int", port: 30042},
		{name: "float64", port: float64(30042)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]any{
				"apps": map[string]any{
					"qbittorrent": map[string]any{
						"enabled": true,
						"torrent": map[string]any{"port": tc.port},
					},
					"sonarr": map[string]any{"enabled": true},
				},
			}
			got := releaseFacts(values, nil, true, false, "")
			want := []string{"first install", "2 apps", "torrent port 30042"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("releaseFacts = %v, want %v", got, want)
			}
		})
	}
}

func TestReleaseFactsOmitAMissingOrZeroPort(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	for _, tc := range []struct {
		name string
		set  func(map[string]any)
	}{
		{
			name: "missing",
			set: func(apps map[string]any) {
				delete(apps, "torrent")
			},
		},
		{
			name: "zero int",
			set: func(apps map[string]any) {
				apps["torrent"] = map[string]any{"port": 0}
			},
		},
		{
			name: "zero float64",
			set: func(apps map[string]any) {
				apps["torrent"] = map[string]any{"port": float64(0)}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := allPortApps()
			qbt := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)
			tc.set(qbt)
			got := releaseFacts(values, cat, false, false, "")
			want := []string{
				"6 apps",
				"transmission torrent port 30082",
				"rtorrent torrent port 30083",
				"deluge torrent port 30084",
				"deluge daemon port 30085",
				"sync port 30086",
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("releaseFacts = %v, want %v", got, want)
			}
		})
	}
}
