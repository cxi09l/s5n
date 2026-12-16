package sqlitedb

import (
	"context"
	"database/sql"
	"path/filepath"

	"github.com/swizzin/s5n/internal/migrate/plan"
	"github.com/swizzin/s5n/internal/migrate/rewrite"
)

// Analysis is one pass's findings and the edits that make them true.
type Analysis interface {
	Report() rewrite.Report
	Apply(ctx context.Context, db *sql.DB) error
}

// Rewriter builds the Check/Write pair database rewriters share: Check opens the
// database read-only and Write read-write, both analyse with the same code, and
// Write refuses uncovered paths before Apply.
func Rewriter(file func(rewrite.Input) string, analyse func(context.Context, rewrite.Input, *sql.DB) (Analysis, error)) rewrite.Rewriter {
	return dbRewriter{file: file, analyse: analyse}
}

type dbRewriter struct {
	file    func(rewrite.Input) string
	analyse func(context.Context, rewrite.Input, *sql.DB) (Analysis, error)
}

func (r dbRewriter) Check(ctx context.Context, in rewrite.Input) (rewrite.Report, error) {
	db, err := OpenReadOnly(ctx, filepath.Join(in.Dir, r.file(in)))
	if err != nil {
		return rewrite.Report{}, err
	}
	defer db.Close()
	a, err := r.analyse(ctx, in, db)
	if err != nil {
		return rewrite.Report{}, err
	}
	return a.Report(), nil
}

func (r dbRewriter) Write(ctx context.Context, in rewrite.Input) (rewrite.Report, error) {
	db, err := OpenReadWrite(ctx, filepath.Join(in.Dir, r.file(in)))
	if err != nil {
		return rewrite.Report{}, err
	}
	defer db.Close()
	a, err := r.analyse(ctx, in, db)
	if err != nil {
		return rewrite.Report{}, err
	}
	rep := a.Report()
	if len(rep.Uncovered) > 0 {
		return rep, &plan.UncoveredError{Paths: rep.Uncovered}
	}
	if err := a.Apply(ctx, db); err != nil {
		return rewrite.Report{}, err
	}
	return a.Report(), nil
}
