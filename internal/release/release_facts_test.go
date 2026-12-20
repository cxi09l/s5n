package release

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/catalog"
	"github.com/swizzin/s5n/internal/seedbox"
)

// pendingPortAppsYAML enables every port-bearing app and gives each its port,
// leaving block switches and service types to the chart's defaults.
const pendingPortAppsYAML = `apps:
  qbittorrent:
    enabled: true
    torrent:
      port: 30081
  transmission:
    enabled: true
    torrent:
      port: 30082
  rtorrent:
    enabled: true
    torrent:
      port: 30083
  deluge:
    enabled: true
    torrent:
      port: 30084
    thinClient:
      port: 30085
  syncthing:
    enabled: true
    sync:
      port: 30086
  sonarr:
    enabled: true
`

func pendingValues(t *testing.T, body string) map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	values, err := seedbox.Pending(seedbox.Chart{Values: realChart(t).Values}, path)
	if err != nil {
		t.Fatalf("pending values: %v", err)
	}
	return values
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

// A chart without a catalog declares no node ports, so no port fact is printed.
func TestReleaseFactsOmitPortsForAChartWithoutACatalog(t *testing.T) {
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
			got := releaseFacts(values, nil, true, false, "")
			want := []string{"first install", "2 apps"}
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
			got := releaseFacts(values, cat, false, false, "")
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
			got := releaseFacts(values, cat, false, false, "")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("releaseFacts = %v, want %v", got, tc.want)
			}
		})
	}
}

// The effective values carry the chart's default closed thinClient switch, so
// Deluge's daemon port is not printed unless the user opens the block.
func TestReleaseFactsOmitAChartDefaultClosedBlock(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := pendingValues(t, pendingPortAppsYAML)
	if on, present := valueAt(values, "apps.deluge.thinClient.enabled"); !present || on != false {
		t.Fatalf("effective deluge.thinClient.enabled = %v (present %v), want chart default false", on, present)
	}
	got := releaseFacts(values, cat, false, false, "")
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

// The effective values carry the chart's default open torrent switch, so the
// peer port prints without a user enabled key; opening thinClient adds its port.
func TestReleaseFactsResolveAnOpenBlockFromChartDefault(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := pendingValues(t, pendingPortAppsYAML)
	if on, present := valueAt(values, "apps.qbittorrent.torrent.enabled"); !present || on != true {
		t.Fatalf("effective qbittorrent.torrent.enabled = %v (present %v), want chart default true", on, present)
	}
	values["apps"].(map[string]any)["deluge"].(map[string]any)["thinClient"].(map[string]any)["enabled"] = true
	got := releaseFacts(values, cat, false, false, "")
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

// The effective values carry the chart's NodePort default; only ClusterIP omits
// the port, while LoadBalancer stays open.
func TestReleaseFactsResolveServiceTypeFromChartDefault(t *testing.T) {
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	values := pendingValues(t, pendingPortAppsYAML)
	values["apps"].(map[string]any)["deluge"].(map[string]any)["thinClient"].(map[string]any)["enabled"] = true
	if kind, present := valueAt(values, "apps.qbittorrent.torrent.service.type"); !present || kind != "NodePort" {
		t.Fatalf("effective service.type = %v (present %v), want chart default NodePort", kind, present)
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
	got := releaseFacts(values, cat, false, false, "")
	if !reflect.DeepEqual(got, all) {
		t.Fatalf("releaseFacts with NodePort chart default = %v, want %v", got, all)
	}
	service := values["apps"].(map[string]any)["qbittorrent"].(map[string]any)["torrent"].(map[string]any)["service"].(map[string]any)
	service["type"] = "ClusterIP"
	got = releaseFacts(values, cat, false, false, "")
	want := []string{
		"6 apps",
		"transmission torrent port 30082",
		"rtorrent torrent port 30083",
		"deluge torrent port 30084",
		"deluge daemon port 30085",
		"sync port 30086",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("releaseFacts with ClusterIP service = %v, want %v", got, want)
	}
	service["type"] = "LoadBalancer"
	got = releaseFacts(values, cat, false, false, "")
	if !reflect.DeepEqual(got, all) {
		t.Fatalf("releaseFacts with LoadBalancer service = %v, want %v", got, all)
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
	if kind, present := valueAt(values, "apps.qbittorrent.torrent.service.type"); !present || kind != "NodePort" {
		t.Fatalf("the values apply passed carry service.type = %v (present %v), want the chart default NodePort", kind, present)
	}
	cat, err := catalog.Load("../../charts/s5n")
	if err != nil {
		t.Fatalf("load the chart's catalog: %v", err)
	}
	got := releaseFacts(values, cat, true, false, "")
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
