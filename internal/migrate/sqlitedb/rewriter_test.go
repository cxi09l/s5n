package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/swizzin/s5n/internal/migrate/plan"
	"github.com/swizzin/s5n/internal/migrate/rewrite"
)

type stubAnalysis struct {
	report  rewrite.Report
	applied *int
}

func (a stubAnalysis) Report() rewrite.Report { return a.report }
func (a stubAnalysis) Apply(context.Context, *sql.DB) error {
	*a.applied = *a.applied + 1
	return nil
}

func TestRewriterRunsBothPassesAndRefusesGaps(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := mustCreate(t, filepath.Join(dir, "app.db"))
	seed, err := open(ctx, path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(`CREATE TABLE Row (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	seed.Close()

	uncovered := plan.Uncovered{App: "app", File: "app.db", Key: "Row.Path", Path: "/elsewhere"}
	tests := []struct {
		name      string
		write     bool
		report    rewrite.Report
		wantErr   bool
		wantApply int
	}{
		{"check applies nothing", false, rewrite.Report{App: "app"}, false, 0},
		{"write with a gap refuses", true, rewrite.Report{App: "app", Uncovered: []plan.Uncovered{uncovered}}, true, 0},
		{"write applies", true, rewrite.Report{App: "app"}, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applied := 0
			r := Rewriter(func(rewrite.Input) string { return "app.db" }, func(context.Context, rewrite.Input, *sql.DB) (Analysis, error) {
				return stubAnalysis{report: tt.report, applied: &applied}, nil
			})
			in := rewrite.Input{App: "app", Dir: dir}
			var rep rewrite.Report
			var err error
			if tt.write {
				rep, err = r.Write(ctx, in)
			} else {
				rep, err = r.Check(ctx, in)
			}
			if tt.wantErr {
				var gaps *plan.UncoveredError
				if !errors.As(err, &gaps) {
					t.Fatalf("err = %v, want an UncoveredError", err)
				}
				if len(rep.Uncovered) != 1 {
					t.Errorf("report uncovered = %v, want one gap", rep.Uncovered)
				}
			} else if err != nil {
				t.Fatalf("err = %v", err)
			}
			if applied != tt.wantApply {
				t.Errorf("applied = %d, want %d", applied, tt.wantApply)
			}
		})
	}
}
