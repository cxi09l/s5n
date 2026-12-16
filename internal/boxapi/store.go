package boxapi

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Logger is where the API writes its few lines: one at start, one per config reload, one
// per app transition. Nothing per request.
type Logger interface {
	Printf(format string, args ...any)
}

// Service is one app as the watcher reads it: the id a status names, and the Kubernetes
// Service whose endpoints decide it.
type Service struct {
	ID   string
	Name string
}

// Snapshot is one config read and everything served from it. It is immutable once
// published, so every reader shares it.
type Snapshot struct {
	Config   Config
	Body     Body
	Services []Service
	raw      []byte
}

// IDs is the app ids this config lists, in its order: the order a status snapshot uses.
func (s *Snapshot) IDs() []string {
	out := make([]string, len(s.Config.Apps))
	for i, a := range s.Config.Apps {
		out[i] = a.ID
	}
	return out
}

// Store owns the config file: the last good read, the bytes the apps endpoint writes and
// the Service list the watcher follows. A reader takes the snapshot; the watcher is the
// only thing that touches the file.
type Store struct {
	path string
	log  Logger

	snap atomic.Pointer[Snapshot]

	// mu serialises reads of the file and the stamp beside them, so a rotation a kubelet
	// is halfway through is read once, not twice.
	mu    sync.Mutex
	stamp stamp
}

// stamp is a file's identity for change detection: a ConfigMap update swaps a symlink
// atomically, and the file behind it changes its size or its modification time.
type stamp struct {
	size int64
	mod  time.Time
}

// Open reads the config once. A first read that fails is fatal: an API that started
// without its apps would answer every viewer with nothing.
func Open(path string, log Logger) (*Store, error) {
	s := &Store{path: path, log: log}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	if s.snap.Load() == nil {
		return nil, fmt.Errorf("%s: no configuration", path)
	}
	return s, nil
}

// Reload re-reads the file when its stamp or its bytes changed, and reports whether what
// is served did. A refused file leaves the last good config in place, and its stamp is
// recorded anyway: one line per change, not one per tick.
func (s *Store) Reload() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	next := stamp{size: info.Size(), mod: info.ModTime()}
	if next == s.stamp && s.snap.Load() != nil {
		return false, nil
	}
	s.stamp = next
	data, err := os.ReadFile(s.path)
	if err != nil {
		return false, err
	}
	if cur := s.snap.Load(); cur != nil && bytes.Equal(cur.raw, data) {
		return false, nil
	}
	cfg, err := Parse(data, s.path)
	if err != nil {
		return false, err
	}
	body, err := newBody(cfg)
	if err != nil {
		return false, err
	}
	services := make([]Service, 0, len(cfg.Apps))
	for _, a := range cfg.Apps {
		services = append(services, Service{ID: a.ID, Name: a.Service})
	}
	s.snap.Store(&Snapshot{Config: *cfg, Body: body, Services: services, raw: data})
	return true, nil
}

// Snapshot is what the store serves now, or nil before the first read.
func (s *Store) Snapshot() *Snapshot {
	return s.snap.Load()
}

// Services is the list the watcher follows, or nil before the first read.
func (s *Store) Services() []Service {
	if snap := s.snap.Load(); snap != nil {
		return snap.Services
	}
	return nil
}

// Watch re-reads the file every every while ctx lives, and calls onReload after a good
// read whose bytes changed. A refused file keeps the last good config and names itself in
// one line.
func (s *Store) Watch(ctx context.Context, every time.Duration, onReload func(*Snapshot)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			changed, err := s.Reload()
			if err != nil {
				s.printf("keeping the last good %s: %v", s.path, err)
				continue
			}
			if !changed {
				continue
			}
			snap := s.snap.Load()
			s.printf("reloaded %s: %d apps", s.path, len(snap.Config.Apps))
			if onReload != nil {
				onReload(snap)
			}
		}
	}
}

func (s *Store) printf(format string, args ...any) {
	if s.log != nil {
		s.log.Printf(format, args...)
	}
}
