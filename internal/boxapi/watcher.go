package boxapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// graceDefault is how long an app must be continuously not ready before it reads as
	// down: a restart is not an outage and must not flash red.
	graceDefault = 10 * time.Second
	// watchSeconds is the API server's own limit on one watch, after which the stream ends
	// and a fresh one starts from the version it reached.
	watchSeconds = 300
	// backoffMin doubles to backoffMax while a watch keeps dropping, and a connection that
	// lasted goodEnough resets it: a healthy API server reconnects at once.
	backoffMin = time.Second
	backoffMax = 30 * time.Second
	goodEnough = time.Minute
)

// APIConfig is where this pod reaches the API server and as whom. Kubernetes gives it the
// environment and the mount a ServiceAccount makes.
type APIConfig struct {
	// Base is the API server's https address.
	Base string
	// CAFile is the certificate its serving certificate is signed by.
	CAFile string
	// TokenFile is the projected ServiceAccount token. Its bytes rotate, so it is read
	// again before every request, never once.
	TokenFile string
	// Namespace is the release's namespace. NamespaceFile names the file holding it, which
	// is how a pod learns its own.
	Namespace     string
	NamespaceFile string
}

// InCluster is the API server and ServiceAccount the kubelet gives this pod.
func InCluster() APIConfig {
	port := os.Getenv("KUBERNETES_SERVICE_PORT")
	if port == "" {
		port = "443"
	}
	return APIConfig{
		Base:          "https://" + net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), port),
		CAFile:        "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt",
		TokenFile:     "/var/run/secrets/kubernetes.io/serviceaccount/token",
		NamespaceFile: "/var/run/secrets/kubernetes.io/serviceaccount/namespace",
	}
}

// Watcher follows the EndpointSlices behind the config's Services and publishes each app's
// status: up while any endpoint of its Service is ready, as the kubelet probing that app
// says. It reaches no app and assumes nothing about how one answers.
type Watcher struct {
	store  *Store
	hub    *Hub
	api    APIConfig
	base   *url.URL
	grace  time.Duration
	log    Logger
	client *http.Client

	// reload wakes the loop when the config changed: other Services are a new watch.
	reload chan struct{}

	mu   sync.Mutex
	apps map[string]*appTrack
}

// appTrack is one app as the watcher saw it: the slices behind its Service, the state last
// published, and a not-ready spell that has not lasted the grace yet.
type appTrack struct {
	slices     map[string]bool
	seen       bool
	state      State
	since      time.Time
	pending    bool
	notReadyAt time.Time
}

// NewWatcher is a watcher for one store and hub. grace is how long not ready must last
// before it reads as down.
func NewWatcher(store *Store, hub *Hub, api APIConfig, grace time.Duration, log Logger) (*Watcher, error) {
	if grace <= 0 {
		grace = graceDefault
	}
	base, err := url.Parse(api.Base)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" {
		return nil, fmt.Errorf("the API server's address %q is not an https URL", api.Base)
	}
	if api.Namespace == "" && api.NamespaceFile != "" {
		raw, err := os.ReadFile(api.NamespaceFile)
		if err != nil {
			return nil, fmt.Errorf("this pod's namespace: %w", err)
		}
		api.Namespace = strings.TrimSpace(string(raw))
	}
	if api.Namespace == "" {
		return nil, errors.New("no namespace: a ServiceAccount's mount names it")
	}
	client, err := apiClient(api.CAFile)
	if err != nil {
		return nil, err
	}
	return &Watcher{
		store:  store,
		hub:    hub,
		api:    api,
		base:   base,
		grace:  grace,
		log:    log,
		client: client,
		reload: make(chan struct{}, 1),
		apps:   make(map[string]*appTrack),
	}, nil
}

// apiClient trusts the API server's own CA. The token is the credential, and each request
// carries the one on disk at that moment.
func apiClient(caFile string) (*http.Client, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("the API server's CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: holds no certificate", caFile)
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     90 * time.Second,
	}}, nil
}

// Reload tells the watcher the config changed: a different set of Services restarts the
// watch at once, so a newly added app is not waited for.
func (w *Watcher) Reload() {
	select {
	case w.reload <- struct{}{}:
	default:
	}
}

// Forget drops what the watcher knows about apps the config no longer lists.
func (w *Watcher) Forget(ids []string) {
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for id := range w.apps {
		if !keep[id] {
			delete(w.apps, id)
		}
	}
}

// errRestart is a watch that ended on purpose: the API server said the version it started
// from is gone, or the config now names other Services. Relisting is the next step and no
// wait is owed.
var errRestart = errors.New("relist")

// Run follows the endpoints until ctx ends: list, watch from the version the list reached,
// and list again when the watch ends.
func (w *Watcher) Run(ctx context.Context) {
	backoff := backoffMin
	for ctx.Err() == nil {
		services := w.store.Services()
		if len(services) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-w.reload:
			}
			continue
		}
		started := time.Now()
		err := w.follow(ctx, services)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errRestart) {
			backoff = backoffMin
			continue
		}
		w.printf("watch: %v", err)
		if time.Since(started) >= goodEnough {
			backoff = backoffMin
		}
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		backoff = min(2*backoff, backoffMax)
	}
}

// follow lists the Services' slices, then watches them from the version the list reached.
func (w *Watcher) follow(ctx context.Context, services []Service) error {
	names := make([]string, 0, len(services))
	for _, s := range services {
		names = append(names, s.Name)
	}
	rv, err := w.list(ctx, services, names)
	if err != nil {
		return err
	}
	w.printf("watching %d Services from %s", len(names), rv)
	return w.watch(ctx, names, rv)
}

// list reads every slice behind the Services in one request and applies it as the whole
// truth: a slice it does not name has no endpoints, which is an app that is down.
func (w *Watcher) list(ctx context.Context, services []Service, names []string) (string, error) {
	q := url.Values{"labelSelector": {selector(names)}}
	resp, err := w.get(ctx, w.slicesURL(), q)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		return "", errRestart
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("listing EndpointSlices answered %s", resp.Status)
	}
	var doc endpointSliceList
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", fmt.Errorf("reading the EndpointSlice list: %w", err)
	}
	byID := make(map[string]map[string]bool, len(services))
	serviceID := make(map[string]string, len(services))
	for _, s := range services {
		serviceID[s.Name] = s.ID
	}
	for _, slice := range doc.Items {
		id := serviceID[slice.serviceName()]
		if id == "" {
			continue
		}
		if byID[id] == nil {
			byID[id] = make(map[string]bool)
		}
		byID[id][slice.Metadata.Name] = slice.ready()
	}
	w.mu.Lock()
	for _, t := range w.apps {
		t.slices = make(map[string]bool)
	}
	w.mu.Unlock()
	for id, slices := range byID {
		w.setSlices(id, slices)
	}
	for _, name := range names {
		id := serviceID[name]
		if id == "" || byID[id] != nil {
			continue
		}
		// A Service with no slice at all has no endpoints. An app this run has not seen
		// is left out of the status until one exists; one that has is down.
		if w.known(id) {
			w.observe(id, false)
		}
	}
	return doc.Metadata.ResourceVersion, nil
}

// setSlices replaces one app's slices and publishes what they say.
func (w *Watcher) setSlices(id string, slices map[string]bool) {
	w.mu.Lock()
	t := w.track(id)
	t.slices = slices
	ready := false
	for _, r := range slices {
		if r {
			ready = true
			break
		}
	}
	w.mu.Unlock()
	w.observe(id, ready)
}

// watch reads the event stream until it ends or ctx does. A reload that names other
// Services ends it early, and so does the API server retiring the version it started from.
func (w *Watcher) watch(ctx context.Context, names []string, rv string) error {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-reqCtx.Done():
		case <-w.reload:
			cancel()
		}
	}()
	q := url.Values{
		"labelSelector":       {selector(names)},
		"watch":               {"1"},
		"allowWatchBookmarks": {"true"},
		"timeoutSeconds":      {strconv.Itoa(watchSeconds)},
		"resourceVersion":     {rv},
	}
	resp, err := w.get(reqCtx, w.slicesURL(), q)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reqCtx.Err() != nil {
			return errRestart
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		return errRestart
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("watching EndpointSlices answered %s", resp.Status)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var ev watchEvent
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if reqCtx.Err() != nil {
				return errRestart
			}
			return fmt.Errorf("the watch stream ended: %w", err)
		}
		switch ev.Type {
		case "ADDED", "MODIFIED", "DELETED":
			var slice endpointSlice
			if err := json.Unmarshal(ev.Object, &slice); err != nil {
				return fmt.Errorf("reading a %s event: %w", ev.Type, err)
			}
			w.applySlice(ev.Type, slice)
		case "BOOKMARK":
			// The version it names is where the next watch would start, and a relist
			// follows this one anyway.
		case "ERROR":
			var status apiStatus
			_ = json.Unmarshal(ev.Object, &status)
			if status.Code == http.StatusGone {
				return errRestart
			}
			return fmt.Errorf("the API server answered the watch: %s", status.Message)
		}
	}
}

// applySlice records one slice's endpoints and publishes what the app they belong to says
// now. A slice the selector does not cover belongs to no listed app.
func (w *Watcher) applySlice(kind string, slice endpointSlice) {
	id := w.serviceID(slice.serviceName())
	if id == "" {
		return
	}
	w.mu.Lock()
	t := w.track(id)
	if kind == "DELETED" {
		delete(t.slices, slice.Metadata.Name)
	} else {
		t.slices[slice.Metadata.Name] = slice.ready()
	}
	ready := false
	for _, r := range t.slices {
		if r {
			ready = true
			break
		}
	}
	w.mu.Unlock()
	w.observe(id, ready)
}

// observe is one app's readiness as Kubernetes states it. Ready is up at once; not ready
// is down only after the grace, so a restart does not flash red. The transition carries
// the moment the state began: the answer that changed it, or the first not-ready one.
func (w *Watcher) observe(id string, ready bool) {
	w.observeAt(id, ready, time.Now())
}

func (w *Watcher) observeAt(id string, ready bool, at time.Time) {
	w.mu.Lock()
	t := w.track(id)
	t.seen = true
	var changed bool
	var state State
	if ready {
		t.pending = false
		if t.state != StateUp {
			t.state = StateUp
			t.since = at
			changed, state = true, StateUp
		}
	} else if t.state != StateDown && !t.pending {
		t.pending = true
		t.notReadyAt = at
		// Nothing else would publish it: the app may stay not ready for good.
		time.AfterFunc(w.grace, func() { w.settle(id, time.Now()) })
	}
	w.mu.Unlock()
	if changed {
		w.publish(id, state, at)
	}
}

// settle closes a not-ready spell that lasted the grace: down, from the moment it began.
func (w *Watcher) settle(id string, now time.Time) {
	w.mu.Lock()
	t := w.apps[id]
	if t == nil || !t.pending || t.state == StateDown || now.Before(t.notReadyAt.Add(w.grace)) {
		w.mu.Unlock()
		return
	}
	t.pending = false
	t.state = StateDown
	t.since = t.notReadyAt
	at := t.notReadyAt
	w.mu.Unlock()
	w.publish(id, StateDown, at)
}

// publish hands one transition to every viewer and writes it in the log.
func (w *Watcher) publish(id string, state State, at time.Time) {
	w.hub.Publish(AppStatus{ID: id, State: state, Since: at.UTC().Format(time.RFC3339)})
	w.printf("%s: %s", id, state)
}

// track is one app's history, made on first use.
func (w *Watcher) track(id string) *appTrack {
	t := w.apps[id]
	if t == nil {
		t = &appTrack{slices: make(map[string]bool)}
		w.apps[id] = t
	}
	return t
}

// known reports whether the watcher has seen this app at all: one that has not is left out
// of the status rather than read as down.
func (w *Watcher) known(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.apps[id]
	return t != nil && t.seen
}

// serviceID is the app one Service belongs to, from the config being served.
func (w *Watcher) serviceID(name string) string {
	snap := w.store.Snapshot()
	if snap == nil {
		return ""
	}
	for _, s := range snap.Services {
		if s.Name == name {
			return s.ID
		}
	}
	return ""
}

// slicesURL is the collection this release's EndpointSlices are read from.
func (w *Watcher) slicesURL() string {
	u := *w.base
	u.Path = "/apis/discovery.k8s.io/v1/namespaces/" + url.PathEscape(w.api.Namespace) + "/endpointslices"
	return u.String()
}

// get sends one request with the token as it is now: a projected token rotates, and a
// request with the old one is refused.
func (w *Watcher) get(ctx context.Context, target string, q url.Values) (*http.Response, error) {
	token, err := os.ReadFile(w.api.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("this pod's ServiceAccount token: %w", err)
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (w *Watcher) printf(format string, args ...any) {
	if w.log != nil {
		w.log.Printf(format, args...)
	}
}

// selector names exactly the config's Services, sorted so the request is one string.
func selector(names []string) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	return "kubernetes.io/service-name in (" + strings.Join(sorted, ",") + ")"
}

// endpointSliceList is the list response, and endpointSlice one of its items: the keys
// discovery.k8s.io/v1 defines that a status is read from.
type endpointSliceList struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Items []endpointSlice `json:"items"`
}

type endpointSlice struct {
	Metadata struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
	Endpoints []endpoint `json:"endpoints"`
}

type endpoint struct {
	Conditions struct {
		Ready *bool `json:"ready"`
	} `json:"conditions"`
}

// serviceName is the Service a slice belongs to: the label the slices controller writes.
func (s endpointSlice) serviceName() string {
	return s.Metadata.Labels["kubernetes.io/service-name"]
}

// ready reports whether any endpoint in the slice is ready. A condition that is absent is
// not a ready endpoint.
func (s endpointSlice) ready() bool {
	for _, e := range s.Endpoints {
		if e.Conditions.Ready != nil && *e.Conditions.Ready {
			return true
		}
	}
	return false
}

// watchEvent is one line of the stream: the kind of change and the object it carries.
type watchEvent struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

// apiStatus is the object an ERROR event carries.
type apiStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
