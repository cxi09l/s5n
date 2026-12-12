package boxapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// maxChecks is how many checks may be in flight at once: a slow app must not hold the
	// round, and a box's apps must not be a hundred sockets at the same moment.
	maxChecks = 8
	// failThreshold is how many failures in a row make an app down: one answer lost to a
	// restart or a dropped packet is not an app that is not answering.
	failThreshold = 2
)

// Prober is the one goroutine that owns the checks. Every interval it walks the config's
// probes, one slot each, and a viewer only ever reads what it concluded.
type Prober struct {
	store    *Store
	hub      *Hub
	interval time.Duration
	timeout  time.Duration
	log      Logger
	client   *http.Client

	mu      sync.Mutex
	results map[string]*track
}

// track is one app's history: the failures in a row and the state last published.
type track struct {
	fails int
	state State
}

// NewProber is a prober for one store and hub. interval is the round's period, over which
// the checks are spread, and timeout is what one check may take. A non-positive value is
// the default: an interval of none would spin, and no timeout would hold the round.
func NewProber(store *Store, hub *Hub, interval, timeout time.Duration, log Logger) *Prober {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Prober{
		store:    store,
		hub:      hub,
		interval: interval,
		timeout:  timeout,
		log:      log,
		client: &http.Client{
			Timeout: timeout,
			// A redirect is not followed: up is the answer, as a kubelet's httpGet probe
			// reads a 3xx, and following one would dial an address the chart did not name.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				// One client for every check, so the keep-alive connection to an app's
				// Service is reused round after round.
				DialContext:           (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConnsPerHost:   maxChecks,
				IdleConnTimeout:       5 * time.Minute,
				ResponseHeaderTimeout: timeout,
				DisableCompression:    true,
			},
		},
		results: make(map[string]*track),
	}
}

// Run checks every round until ctx ends: the first round starts at once, and each round
// follows the start of the last by the interval, never closer.
func (p *Prober) Run(ctx context.Context) {
	for {
		started := time.Now()
		p.Round(ctx)
		if ctx.Err() != nil {
			return
		}
		if !waitUntil(ctx, started.Add(p.interval)) {
			return
		}
	}
}

// Round checks every app once. Each check goes out in its own slot of the interval, so a
// box's apps are not one burst, and it returns when every check it started has finished.
func (p *Prober) Round(ctx context.Context) {
	probes := p.store.Probes()
	n := len(probes)
	if n == 0 {
		return
	}
	start := time.Now()
	sem := make(chan struct{}, maxChecks)
	var wg sync.WaitGroup
	defer wg.Wait()
	for i, probe := range probes {
		if !waitUntil(ctx, slot(start, i, n, p.interval)) {
			return
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Add(1)
		go func(probe Probe) {
			defer wg.Done()
			defer func() { <-sem }()
			p.check(ctx, probe)
		}(probe)
	}
}

// Forget drops the history of apps the config no longer lists: an app that comes back is
// measured from its first answer.
func (p *Prober) Forget(ids []string) {
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for id := range p.results {
		if !keep[id] {
			delete(p.results, id)
		}
	}
}

// slot is when check i of a round that started at start goes out: the interval cut into
// one slot per app. No interval puts every check out at once.
func slot(start time.Time, i, n int, interval time.Duration) time.Time {
	if n <= 0 || interval <= 0 {
		return start
	}
	return start.Add(time.Duration(i) * interval / time.Duration(n))
}

// waitUntil sleeps until at, and reports whether ctx was still alive.
func waitUntil(ctx context.Context, at time.Time) bool {
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// check is one probe: a GET whose answer is up for any status below 400, as a kubelet's
// httpGet probe reads it. The body is thrown away.
func (p *Prober) check(ctx context.Context, probe Probe) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe.URL, nil)
	if err != nil {
		p.record(probe.ID, false)
		return
	}
	resp, err := p.client.Do(req)
	up := err == nil && resp.StatusCode < 400
	if resp != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	p.record(probe.ID, up)
}

// record is one answer: a success is up at once, a failure is down only after
// failThreshold in a row. A transition carries the moment the check answered.
func (p *Prober) record(id string, up bool) {
	p.mu.Lock()
	t := p.results[id]
	if t == nil {
		t = &track{}
		p.results[id] = t
	}
	var to State
	if up {
		t.fails = 0
		if t.state != StateUp {
			to = StateUp
		}
	} else {
		t.fails++
		if t.fails >= failThreshold && t.state != StateDown {
			to = StateDown
		}
	}
	if to == "" {
		p.mu.Unlock()
		return
	}
	t.state = to
	p.mu.Unlock()
	p.hub.Publish(AppStatus{ID: id, State: to, Since: time.Now().UTC().Format(time.RFC3339)})
	if p.log != nil {
		p.log.Printf("%s: %s", id, to)
	}
}
