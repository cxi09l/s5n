package sqlitedb

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadOnlyCannotWriteAndReadWriteCan(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	if _, err := OpenReadWrite(ctx, path); err == nil {
		t.Fatal("OpenReadWrite created a database that did not exist")
	}

	// Make one the way an app would, outside this package's openers.
	seed, err := open(ctx, mustCreate(t, path), "rwc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(`CREATE TABLE RootFolders (Id INTEGER PRIMARY KEY, Path TEXT); INSERT INTO RootFolders (Path) VALUES ('/library/media/tv')`); err != nil {
		t.Fatal(err)
	}
	seed.Close()

	ro, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Exec(`UPDATE RootFolders SET Path = '/data/media/tv'`); err == nil {
		t.Error("a read-only handle wrote")
	}
	if bad, err := IntegrityCheck(ctx, ro); err != nil || len(bad) != 0 {
		t.Errorf("IntegrityCheck = %v, %v; want sound", bad, err)
	}

	rw, err := OpenReadWrite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Exec(`UPDATE RootFolders SET Path = '/data/media/tv'`); err != nil {
		t.Errorf("a read-write handle could not write: %v", err)
	}
}

// mustCreate leaves an empty file, which SQLite treats as an empty database, so
// open's existence check passes.
func mustCreate(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSchemaProbes(t *testing.T) {
	ctx := context.Background()
	path := mustCreate(t, filepath.Join(t.TempDir(), "app.db"))
	db, err := open(ctx, path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE Fruit (id INTEGER PRIMARY KEY, name TEXT, color TEXT)`); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		table     string
		column    string
		hasTable  bool
		hasColumn bool
	}{
		{"table and column", "Fruit", "color", true, true},
		{"table without column", "Fruit", "size", true, false},
		{"missing table", "Missing", "color", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotTable, err := HasTable(ctx, db, tt.table)
			if err != nil {
				t.Fatal(err)
			}
			if gotTable != tt.hasTable {
				t.Errorf("HasTable(%q) = %v, want %v", tt.table, gotTable, tt.hasTable)
			}
			gotColumn, err := HasColumn(ctx, db, tt.table, tt.column)
			if err != nil {
				t.Fatal(err)
			}
			if gotColumn != tt.hasColumn {
				t.Errorf("HasColumn(%q, %q) = %v, want %v", tt.table, tt.column, gotColumn, tt.hasColumn)
			}
		})
	}

	columns, err := Columns(ctx, db, "Fruit")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"id": true, "name": true, "color": true}; !reflect.DeepEqual(columns, want) {
		t.Errorf("Columns(Fruit) = %v, want %v", columns, want)
	}
	missing, err := Columns(ctx, db, "Missing")
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 0 {
		t.Errorf("Columns(Missing) = %v, want empty", missing)
	}
	tables, err := Tables(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"Fruit": true}; !reflect.DeepEqual(tables, want) {
		t.Errorf("Tables = %v, want %v", tables, want)
	}
}
