package attention

import (
	"context"
	"errors"
	"testing"
	"time"
)

// memory is one box's record kept in the test.
type memory struct {
	open  []Notice
	saves int
	err   error
}

func (m *memory) Load(context.Context) ([]Notice, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.open, nil
}

func (m *memory) Save(_ context.Context, notices []Notice) error {
	m.saves++
	m.open = notices
	return nil
}

func TestAChangeIsWrittenOnceAndNothingElseIs(t *testing.T) {
	m := &memory{}
	r := Recorder{Writer: m}
	ctx := context.Background()
	if err := r.Apply(ctx, func(rec *Record) {
		rec.Open(Notice{ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr is not ready"}, at(0))
		rec.Close("stopped")
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if m.saves != 1 || len(m.open) != 1 {
		t.Fatalf("wrote %d times, holding %+v, want one write of one notice", m.saves, m.open)
	}
	if err := r.Apply(ctx, func(rec *Record) { rec.Close("stopped") }); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if m.saves != 1 {
		t.Errorf("closing a notice that is not open wrote again (%d saves)", m.saves)
	}
}

func TestARecordThatCannotBeReadIsOneError(t *testing.T) {
	m := &memory{err: errors.New("the cluster did not answer")}
	err := Recorder{Writer: m}.Apply(context.Background(), func(*Record) {})
	if err == nil {
		t.Fatal("Apply hid a failed read")
	}
	if m.saves != 0 {
		t.Errorf("a failed read wrote %d times", m.saves)
	}
}

func TestNoWriterRecordsNothing(t *testing.T) {
	now := time.Now()
	if err := (Recorder{}).Apply(context.Background(), func(rec *Record) {
		rec.Open(Notice{ID: "stopped", Event: "stopped", Text: "x", Since: now}, now)
	}); err != nil {
		t.Fatalf("a recorder with nowhere to write failed: %v", err)
	}
}
