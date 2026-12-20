package release

import (
	"reflect"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/catalog"
	"github.com/swizzin/s5n/internal/seedbox"
)

func realChartDefaults(t *testing.T) map[string]any {
	t.Helper()
	defaults, err := seedbox.Base(seedbox.Chart{Values: realChart(t).Values})
	if err != nil {
		t.Fatalf("chart defaults: %v", err)
	}
	return defaults
}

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
      enabled: true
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
      enabled: true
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

// A closed torrent block renders no peer Service, so its recorded port is not
// open on the node and is not printed.
func TestTheReleaseRowOmitsAClosedPeerPort(t *testing.T) {
	f, _ := peerFakes(t)
	appendFile(t, f.grantPath)
	f.writeValues(t, `apps:
  qbittorrent:
    enabled: true
    torrent:
      enabled: false
  sonarr:
    enabled: true
    torrent:
      enabled: true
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
	if strings.Contains(release, "30042") {
		t.Fatalf("the release row names a closed peer port: %q", release)
	}
	if !strings.Contains(release, "listing port 30047") {
		t.Fatalf("the release row does not name the open app's port: %q", release)
	}
}

// allPortApps enables every port-bearing app in the real chart plus a non-port
// app, with int and float64 ports as YAML and Helm produce them.
func allPortApps() map[string]any {
	nodePort := func(port any) map[string]any {
		return map[string]any{
			"enabled": true,
			"port":    port,
			"service": map[string]any{"type": "NodePort"},
		}
	}
	return map[string]any{
		"apps": map[string]any{
			"qbittorrent": map[string]any{
				"enabled": true,
				"torrent": nodePort(30081),
			},
			"transmission": map[string]any{
				"enabled": true,
				"torrent": nodePort(float64(30082)),
			},
			"rtorrent": map[string]any{
				"enabled": true,
				"torrent": nodePort(30083),
			},
			"deluge": map[string]any{
				"enabled":    true,
				"torrent":    nodePort(float64(30084)),
				"thinClient": nodePort(30085),
			},
			"syncthing": map[string]any{
				"enabled": true,
				"sync":    nodePort(float64(30086)),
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
	got := releaseFacts(allPortApps(), realChartDefaults(t), cat, true, false, "")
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
	got := releaseFacts(values, realChartDefaults(t), cat, false, true, "0.0.1")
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
						"torrent": map[string]any{
							"port":    tc.port,
							"service": map[string]any{"type": "NodePort"},
						},
					},
					"sonarr": map[string]any{"enabled": true},
				},
			}
			got := releaseFacts(values, nil, nil, true, false, "")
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
				apps["torrent"] = map[string]any{
					"enabled": true,
					"port":    0,
					"service": map[string]any{"type": "NodePort"},
				}
			},
		},
		{
			name: "zero float64",
			set: func(apps map[string]any) {
				apps["torrent"] = map[string]any{
					"enabled": true,
					"port":    float64(0),
					"service": map[string]any{"type": "NodePort"},
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := allPortApps()
			qbt := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)
			tc.set(qbt)
			got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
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

func TestReleaseFactsOmitAClosedPortBlock(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	for _, tc := range []struct {
		name    string
		close   func(map[string]any)
		omitted string
	}{
		{
			name: "deluge thinClient",
			close: func(apps map[string]any) {
				apps["deluge"].(map[string]any)["thinClient"].(map[string]any)["enabled"] = false
			},
			omitted: "deluge daemon port 30085",
		},
		{
			name: "syncthing sync",
			close: func(apps map[string]any) {
				apps["syncthing"].(map[string]any)["sync"].(map[string]any)["enabled"] = false
			},
			omitted: "sync port 30086",
		},
		{
			name: "qbittorrent torrent",
			close: func(apps map[string]any) {
				apps["qbittorrent"].(map[string]any)["torrent"].(map[string]any)["enabled"] = false
			},
			omitted: "qbittorrent torrent port 30081",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := allPortApps()
			tc.close(values["apps"].(map[string]any))
			got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
			want := []string{
				"6 apps",
				"qbittorrent torrent port 30081",
				"transmission torrent port 30082",
				"rtorrent torrent port 30083",
				"deluge torrent port 30084",
				"deluge daemon port 30085",
				"sync port 30086",
			}
			want = withoutFact(want, tc.omitted)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("releaseFacts = %v, want %v", got, want)
			}
		})
	}
}

func TestReleaseFactsOmitOnlyAClusterIPService(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	all := []string{
		"6 apps",
		"qbittorrent torrent port 30081",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"deluge daemon port 30085",
		"sync port 30086",
	}
	for _, tc := range []struct {
		name string
		set  func(map[string]any)
		want []string
	}{
		{
			name: "ClusterIP",
			set: func(service map[string]any) {
				service["type"] = "ClusterIP"
			},
			want: []string{
				"6 apps",
				"transmission torrent port 30082",
				"rtorrent torrent port 30083",
				"deluge torrent port 30084",
				"deluge daemon port 30085",
				"sync port 30086",
			},
		},
		{
			name: "LoadBalancer",
			set: func(service map[string]any) {
				service["type"] = "LoadBalancer"
			},
			want: all,
		},
		{
			name: "missing type",
			set: func(service map[string]any) {
				delete(service, "type")
			},
			want: all,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := allPortApps()
			qbt := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)
			tc.set(qbt["torrent"].(map[string]any)["service"].(map[string]any))
			got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("releaseFacts = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReleaseFactsOmitAChartDefaultClosedBlock(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := allPortApps()
	deluge := values["apps"].(map[string]any)["deluge"].(map[string]any)
	delete(deluge["thinClient"].(map[string]any), "enabled")
	got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
	want := []string{
		"6 apps",
		"qbittorrent torrent port 30081",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts = %v, want %v", got, want)
	}
}

func TestReleaseFactsResolveAnOpenBlockFromChartDefault(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := allPortApps()
	qbt := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)
	delete(qbt["torrent"].(map[string]any), "enabled")
	got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
	want := []string{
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

func TestReleaseFactsResolveServiceTypeFromChartDefault(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := allPortApps()
	service := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)["torrent"].(map[string]any)["service"].(map[string]any)
	delete(service, "type")
	// The real chart's default is NodePort, so the port stays; a chart default
	// of ClusterIP removes it, proving the default is consulted.
	got := releaseFacts(values, realChartDefaults(t), cat, false, false, "")
	want := []string{
		"6 apps",
		"qbittorrent torrent port 30081",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"deluge daemon port 30085",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts with NodePort chart default = %v, want %v", got, want)
	}
	defaults := realChartDefaults(t)
	qbtService := defaults["apps"].(map[string]any)["qbittorrent"].(map[string]any)["torrent"].(map[string]any)["service"].(map[string]any)
	qbtService["type"] = "ClusterIP"
	got = releaseFacts(values, defaults, cat, false, false, "")
	want = []string{
		"6 apps",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"deluge daemon port 30085",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts with ClusterIP chart default = %v, want %v", got, want)
	}
}

// The values map apply builds for a real grant with the real chart still names
// the node port the release renders; it is the exact map passed to Helm.
func TestReleaseFactsWithTheValuesApplyBuildsForARealGrant(t *testing.T) {
	f := newFakes(t)
	appendFile(t, f.grantPath)
	chart := realChart(t)
	f.chart = &chart
	f.rel.chartVersion = chart.Version
	if _, err := f.apply(t); err != nil {
		t.Fatalf("apply: %v\n%s", err, f.out)
	}
	if len(f.rel.upgraded) != 1 {
		t.Fatalf("upgrades = %d, want one first apply", len(f.rel.upgraded))
	}
	values := f.rel.upgraded[0]
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	defaults, err := seedbox.Base(seedbox.Chart{Values: chart.Values})
	if err != nil {
		t.Fatalf("chart defaults: %v", err)
	}
	got := releaseFacts(values, defaults, cat, true, false, "")
	want := []string{"first install", "2 apps", "qbittorrent torrent port 30042"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts = %v, want %v", got, want)
	}
	lines := strings.Split(strings.TrimRight(f.out.String(), "\n"), "\n")
	release := lineWith(lines, "✓ s5n ")
	if !strings.Contains(release, "qbittorrent torrent port 30042") {
		t.Fatalf("the release row does not name the applied node port: %q", release)
	}
}

func withoutFact(facts []string, fact string) []string {
	out := make([]string, 0, len(facts))
	for _, f := range facts {
		if f != fact {
			out = append(out, f)
		}
	}
	return out
}
