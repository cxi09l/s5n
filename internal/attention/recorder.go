package attention

import "context"

// Writer is one box's record where it lives: the cluster's ConfigMap, or a
// test's memory. Load is what is open now; Save replaces the whole list.
type Writer interface {
	Load(ctx context.Context) ([]Notice, error)
	Save(ctx context.Context, notices []Notice) error
}

// Recorder applies edits to a box's record. It is a value with nowhere to write
// until a Writer is set, so a run that keeps no record is one zero value.
type Recorder struct {
	Writer Writer
}

// Apply reads the record, applies edit, and writes it only when the open set
// changed. A failed read writes nothing: the caller warns, and the box's next
// wake reads again.
func (r Recorder) Apply(ctx context.Context, edit func(*Record)) error {
	if r.Writer == nil {
		return nil
	}
	open, err := r.Writer.Load(ctx)
	if err != nil {
		return err
	}
	rec := New(open...)
	edit(rec)
	if !rec.Changed() {
		return nil
	}
	return r.Writer.Save(ctx, rec.Notices())
}
