package boxapi

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/swizzin/s5n/internal/attention"
)

// NoticeStore owns the attention record the kubelet projects into the pod: the last
// good read and the open notices it holds. It is read the way the config is, by a
// stamp and then by bytes.
type NoticeStore struct {
	path string
	log  Logger

	mu      sync.Mutex
	stamp   stamp
	have    bool
	notices []attention.Notice
	raw     []byte
}

// OpenNotices reads the record once. The file is optional -- box creates the
// ConfigMap with the box's first condition -- so a file that is not there is no
// notices, never an error.
func OpenNotices(path string, log Logger) (*NoticeStore, error) {
	s := &NoticeStore{path: path, log: log}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Notices is what the record holds now, oldest first.
func (s *NoticeStore) Notices() []attention.Notice {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]attention.Notice, len(s.notices))
	copy(out, s.notices)
	return out
}

// Reload re-reads the file when its stamp or its bytes changed, and reports whether
// the answer changed. A file that went away is an empty record: that is the state
// before box's first condition.
func (s *NoticeStore) Reload() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(s.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		s.stamp = stamp{}
		if s.have && len(s.notices) == 0 {
			return false, nil
		}
		s.have = true
		s.notices, s.raw = nil, nil
		return true, nil
	}
	next := stamp{size: info.Size(), mod: info.ModTime()}
	if s.have && next == s.stamp {
		return false, nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		// A kubelet swap caught mid-step: keep what is served and look next tick.
		return false, err
	}
	s.stamp, s.have = next, true
	if bytes.Equal(s.raw, data) {
		return false, nil
	}
	s.raw = data
	notices, dropped := attention.Parse(data)
	for _, line := range dropped {
		s.printf("%s: %s", s.path, line)
	}
	s.notices = notices
	return true, nil
}

// Watch re-reads the record every every while ctx lives, and calls onReload with the
// whole list after a read that changed it. That is the one write a change costs,
// whatever the number of viewers.
func (s *NoticeStore) Watch(ctx context.Context, every time.Duration, onReload func([]attention.Notice)) {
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
			notices := s.Notices()
			s.printf("reloaded %s: %d notices", s.path, len(notices))
			if onReload != nil {
				onReload(notices)
			}
		}
	}
}

func (s *NoticeStore) printf(format string, args ...any) {
	if s.log != nil {
		s.log.Printf(format, args...)
	}
}
