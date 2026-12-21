package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const manifestAccept = "application/vnd.oci.image.index.v1+json, " +
	"application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, " +
	"application/vnd.docker.distribution.manifest.v2+json"

var httpClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
		DisableCompression:    true,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type statusError struct {
	url        string
	code       int
	body       string
	retryAfter time.Duration
}

func (e *statusError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code)
	}
	return fmt.Sprintf("GET %s: HTTP %d: %s", e.url, e.code, e.body)
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func newStatusError(resp *http.Response, url string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	var retryAfter time.Duration
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			retryAfter = time.Duration(secs) * time.Second
			if retryAfter > time.Minute {
				retryAfter = time.Minute
			}
		}
	}
	err := &statusError{url: url, code: resp.StatusCode, body: msg, retryAfter: retryAfter}
	switch resp.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return &retryableError{err: err}
	}
	if resp.StatusCode >= 500 {
		return &retryableError{err: err}
	}
	return &permanentError{err: err}
}

func isRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var perm *permanentError
	return !errors.As(err, &perm)
}

func retryAfter(err error) time.Duration {
	var status *statusError
	if errors.As(err, &status) {
		return status.retryAfter
	}
	return 0
}

type hostGate struct {
	sem      chan struct{}
	pauseMu  sync.Mutex
	pausedAt time.Time
}

func newHostGate(host string) *hostGate {
	width := 6
	if host == hostDocker {
		// mirror.gcr.io has a per-minute read quota; two workers spread the
		// pulls instead of exhausting it in one burst.
		width = 2
	}
	return &hostGate{sem: make(chan struct{}, width)}
}

func (g *hostGate) pause(d time.Duration) {
	g.pauseMu.Lock()
	until := time.Now().Add(d)
	if until.After(g.pausedAt) {
		g.pausedAt = until
	}
	g.pauseMu.Unlock()
}

func (g *hostGate) wait(ctx context.Context) error {
	for {
		g.pauseMu.Lock()
		wait := time.Until(g.pausedAt)
		g.pauseMu.Unlock()
		if wait <= 0 {
			return nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (g *hostGate) slot(ctx context.Context) (func(), error) {
	select {
	case g.sem <- struct{}{}:
		return func() { <-g.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func isTooManyRequests(err error) bool {
	var status *statusError
	return errors.As(err, &status) && status.code == http.StatusTooManyRequests
}

func withRetry(ctx context.Context, what string, gate *hostGate, fn func(context.Context) error) error {
	const attempts = 8
	for attempt := 0; attempt < attempts; attempt++ {
		err := retryAttempt(ctx, gate, fn)
		if err == nil {
			return nil
		}
		if !isRetryable(err) || attempt == attempts-1 {
			return fmt.Errorf("%s: %w", what, err)
		}
		delay := retryDelay(err, attempt, gate)
		fmt.Fprintf(os.Stderr, "e2eimages: %s: %v; retrying in %s\n", what, err, delay.Round(time.Second))
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s: retry loop ended", what)
}

func retryAttempt(ctx context.Context, gate *hostGate, fn func(context.Context) error) error {
	if gate == nil {
		return fn(ctx)
	}
	if err := gate.wait(ctx); err != nil {
		return err
	}
	release, err := gate.slot(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn(ctx)
}

func retryDelay(err error, attempt int, gate *hostGate) time.Duration {
	delay := time.Duration(1<<uint(attempt)) * 2 * time.Second
	if delay > time.Minute {
		delay = time.Minute
	}
	if isTooManyRequests(err) {
		// mirror.gcr.io's read quota is per minute; pausing every worker for
		// one window lets it refill instead of burning the retries.
		delay = time.Minute
		if gate != nil {
			gate.pause(delay)
		}
	}
	if ra := retryAfter(err); ra > delay {
		delay = ra
	}
	return delay
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func fetchManifest(ctx context.Context, base, repo, ref, expected string, gate *hostGate) ([]byte, http.Header, error) {
	url := base + "/v2/" + repo + "/manifests/" + ref
	var raw []byte
	var hdr http.Header
	err := withRetry(ctx, "manifest "+repo+"@"+ref, gate, func(ctx context.Context) error {
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			return &permanentError{err: err}
		}
		req.Header.Set("Accept", manifestAccept)
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return newStatusError(resp, url)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
		if err != nil {
			return err
		}
		if len(body) > 32<<20 {
			return &permanentError{err: fmt.Errorf("manifest %s exceeds 32 MB", url)}
		}
		sum := sha256.Sum256(body)
		got := "sha256:" + hex.EncodeToString(sum[:])
		if expected != "" && got != expected {
			return &retryableError{err: fmt.Errorf("manifest %s has digest %s, want %s", url, got, expected)}
		}
		if declared := resp.Header.Get("Docker-Content-Digest"); declared != "" && declared != got {
			return &retryableError{err: fmt.Errorf("manifest %s reported digest %s but its bytes hash to %s", url, declared, got)}
		}
		raw = body
		hdr = resp.Header.Clone()
		return nil
	})
	return raw, hdr, err
}

func fetchBlob(ctx context.Context, base, repo, digest string, wantSize int64, gate *hostGate) error {
	url := base + "/v2/" + repo + "/blobs/" + digest
	return withRetry(ctx, "blob "+digest, gate, func(ctx context.Context) error {
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			return &permanentError{err: err}
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return newStatusError(resp, url)
		}
		h := sha256.New()
		n, err := io.Copy(h, resp.Body)
		if err != nil {
			return err
		}
		got := "sha256:" + hex.EncodeToString(h.Sum(nil))
		if got != digest {
			return &retryableError{err: fmt.Errorf("blob %s from %s hashes to %s", digest, url, got)}
		}
		if wantSize > 0 && n != wantSize {
			return &retryableError{err: fmt.Errorf("blob %s from %s is %d bytes, want %d", digest, url, n, wantSize)}
		}
		return nil
	})
}

type descriptor struct {
	MediaType string   `json:"mediaType"`
	Digest    string   `json:"digest"`
	Size      int64    `json:"size"`
	Platform  *plat    `json:"platform"`
	Layers    []layerD `json:"layers"`
}

type layerD struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

type plat struct {
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
	Variant      string `json:"variant"`
}

type manifestDoc struct {
	MediaType string       `json:"mediaType"`
	Config    layerD       `json:"config"`
	Layers    []layerD     `json:"layers"`
	Manifests []descriptor `json:"manifests"`
}

func chooseManifest(manifests []descriptor, arch string) (descriptor, error) {
	var candidates []descriptor
	for _, d := range manifests {
		if d.Platform == nil {
			continue
		}
		if d.Platform.OS == "linux" && d.Platform.Architecture == arch {
			candidates = append(candidates, d)
		}
	}
	if len(candidates) == 0 {
		var platforms []string
		for _, d := range manifests {
			if d.Platform != nil {
				platforms = append(platforms, d.Platform.OS+"/"+d.Platform.Architecture+"/"+d.Platform.Variant)
			}
		}
		return descriptor{}, fmt.Errorf("no linux/%s manifest (have %s)", arch, strings.Join(platforms, ", "))
	}
	if arch == "arm64" {
		for _, want := range []string{"", "v8", "v8.0"} {
			for _, d := range candidates {
				if d.Platform.Variant == want {
					return d, nil
				}
			}
		}
	}
	return candidates[0], nil
}

type warmResult struct {
	ref          string
	fetchedBlobs int
	cachedBlobs  int
	fetchedBytes int64
	duration     time.Duration
}

type warmState struct {
	state  cacheState
	arch   string
	locks  *tagLocks
	blobMu sync.Map // host|digest -> *sync.Mutex
	gates  map[string]*hostGate
}

func (w *warmState) blobLock(host, digest string) *sync.Mutex {
	key := host + "|" + digest
	actual, _ := w.blobMu.LoadOrStore(key, &sync.Mutex{})
	return actual.(*sync.Mutex)
}

func warmOne(ctx context.Context, root string, w *warmState, img Image) (warmResult, error) {
	started := time.Now()
	res := warmResult{ref: img.Ref}
	base := fmt.Sprintf("http://127.0.0.1:%d", w.state.Hosts[img.Host].Port)
	gate := w.gates[img.Host]
	raw, _, digest, err := fetchRootManifest(ctx, base, img, w.locks, gate)
	if err != nil {
		return res, err
	}
	if err := waitForBlob(ctx, blobPath(root, img.Host, digest), 15*time.Second); err != nil {
		return res, fmt.Errorf("%s: pull-through registry did not store manifest %s: %w", img.Ref, digest, err)
	}
	blobs, err := resolveImageBlobs(ctx, base, root, img, raw, w, gate)
	if err != nil {
		return res, err
	}
	for _, d := range blobs {
		path := blobPath(root, img.Host, d.Digest)
		mu := w.blobLock(img.Host, d.Digest)
		mu.Lock()
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			res.cachedBlobs++
			mu.Unlock()
			continue
		}
		if err := fetchBlob(ctx, base, img.Repo, d.Digest, d.Size, gate); err != nil {
			mu.Unlock()
			return res, fmt.Errorf("%s: %w", img.Ref, err)
		}
		if err := waitForBlob(ctx, path, 15*time.Second); err != nil {
			mu.Unlock()
			return res, fmt.Errorf("%s: pull-through registry did not store %s at %s: %w", img.Ref, d.Digest, path, err)
		}
		res.fetchedBlobs++
		res.fetchedBytes += d.Size
		mu.Unlock()
	}
	res.duration = time.Since(started)
	return res, nil
}

func resolveImageBlobs(ctx context.Context, base, root string, img Image, raw []byte, w *warmState, gate *hostGate) ([]layerD, error) {
	doc, err := decodeManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", img.Ref, err)
	}
	for depth := 0; len(doc.Manifests) > 0; depth++ {
		if depth >= 4 {
			return nil, fmt.Errorf("%s: manifest index nested too deeply", img.Ref)
		}
		child, err := chooseManifest(doc.Manifests, w.arch)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", img.Ref, err)
		}
		if child.Digest == "" {
			return nil, fmt.Errorf("%s: selected manifest has no digest", img.Ref)
		}
		raw, _, err = fetchManifest(ctx, base, img.Repo, child.Digest, child.Digest, gate)
		if err != nil {
			return nil, err
		}
		if err := waitForBlob(ctx, blobPath(root, img.Host, child.Digest), 15*time.Second); err != nil {
			return nil, fmt.Errorf("%s: pull-through registry did not store manifest %s: %w", img.Ref, child.Digest, err)
		}
		if doc, err = decodeManifest(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", img.Ref, err)
		}
	}
	var blobs []layerD
	if doc.Config.Digest != "" {
		blobs = append(blobs, doc.Config)
	}
	blobs = append(blobs, doc.Layers...)
	var unique []layerD
	seen := map[string]bool{}
	for _, d := range blobs {
		if d.Digest == "" || seen[d.Digest] {
			continue
		}
		if !strings.HasPrefix(d.Digest, "sha256:") || len(d.Digest) != len("sha256:")+64 {
			return nil, fmt.Errorf("%s: descriptor has unsupported digest %q", img.Ref, d.Digest)
		}
		seen[d.Digest] = true
		unique = append(unique, d)
	}
	return unique, nil
}

func waitForBlob(ctx context.Context, path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not appear within %s", path, timeout)
		}
		if err := sleepContext(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
}

func fetchRootManifest(ctx context.Context, base string, img Image, locks *tagLocks, gate *hostGate) ([]byte, http.Header, string, error) {
	if img.Digest != "" {
		raw, hdr, err := fetchManifest(ctx, base, img.Repo, img.Digest, img.Digest, gate)
		return raw, hdr, img.Digest, err
	}
	key := img.Host + "/" + img.Repo + ":" + img.Tag
	if digest := locks.get(key); digest != "" {
		raw, hdr, err := fetchManifest(ctx, base, img.Repo, digest, digest, gate)
		return raw, hdr, digest, err
	}
	raw, _, err := fetchManifest(ctx, base, img.Repo, img.Tag, "", gate)
	if err != nil {
		return nil, nil, "", err
	}
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if err := locks.set(key, digest); err != nil {
		return nil, nil, "", fmt.Errorf("%s: record tag digest: %w", img.Ref, err)
	}
	return raw, nil, digest, nil
}

func decodeManifest(raw []byte) (manifestDoc, error) {
	var doc manifestDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return manifestDoc{}, fmt.Errorf("decode manifest: %w", err)
	}
	if len(doc.Manifests) == 0 && doc.Config.Digest == "" && len(doc.Layers) == 0 {
		return manifestDoc{}, errors.New("manifest names neither an index, config nor layers")
	}
	return doc, nil
}

func warmAll(ctx context.Context, root string, state cacheState, imgs []Image, arch string, locks *tagLocks) ([]warmResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := &warmState{state: state, arch: arch, locks: locks, gates: map[string]*hostGate{}}
	for host := range state.Hosts {
		w.gates[host] = newHostGate(host)
	}
	results := make([]warmResult, len(imgs))
	type job struct {
		idx int
		img Image
	}
	jobs := make(chan job)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	workers := 8
	if len(imgs) < workers {
		workers = len(imgs)
	}
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					continue
				}
				res, err := warmOne(ctx, root, w, j.img)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					continue
				}
				results[j.idx] = res
			}
		}()
	}
	for idx, img := range imgs {
		if ctx.Err() != nil {
			break
		}
		select {
		case jobs <- job{idx: idx, img: img}:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}
