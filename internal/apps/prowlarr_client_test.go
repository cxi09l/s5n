package apps

import (
	"context"
	"net/http/httptest"
	"testing"
)

func newFakeProwlarr(t *testing.T) (*fakeProwlarr, *Prowlarr) {
	t.Helper()
	f := &fakeProwlarr{urlBase: "/prowlarr"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, NewProwlarr(srv.URL, "/prowlarr", "http://prowlarr:9696/prowlarr", "key")
}

// Prowlarr's own client carries `category`, where an Arr names it per app: a qBittorrent
// grab from Prowlarr's search page lands in its own directory.
func TestProwlarrEnsureDownloadClientIsIdempotent(t *testing.T) {
	f, p := newFakeProwlarr(t)
	ctx := context.Background()
	spec := DownloadClientSpec{
		Name: qbitClientNameForTest, Category: "prowlarr", Host: "qbittorrent", Port: 8080,
	}

	result, err := p.EnsureDownloadClient(ctx, spec, 0)
	if err != nil || result.Change != Created {
		t.Fatalf("first = %+v, %v", result, err)
	}
	if result.ID == 0 {
		t.Fatal("created client has no id to record")
	}
	if v, _ := f.clients[0].FieldValue("category"); v != "prowlarr" {
		t.Fatalf("category = %v, want prowlarr", v)
	}
	if v, _ := f.clients[0].FieldValue("host"); v != "qbittorrent" {
		t.Fatalf("host = %v", v)
	}

	// Prowlarr masks the password on read; the second run must still be a no-op.
	f.clients[0].SetField("password", "********")
	result, err = p.EnsureDownloadClient(ctx, spec, result.ID)
	if err != nil || result.Change != Unchanged {
		t.Fatalf("second = %+v, %v", result, err)
	}
	if f.dlWrites != 1 {
		t.Fatalf("second run wrote: %d", f.dlWrites)
	}
	if f.dlTests != 2 {
		t.Fatalf("connection test ran %d times, want 2", f.dlTests)
	}
}

// Transmission takes a directory and no category: Prowlarr refuses both together
// (TransmissionSettings.cs:23-26 at v3.2.0.5840).
func TestProwlarrEnsureDownloadClientSendsADirectoryOnly(t *testing.T) {
	f, p := newFakeProwlarr(t)
	result, err := p.EnsureDownloadClient(context.Background(), DownloadClientSpec{
		Implementation: "Transmission", Name: "Transmission",
		Directory: "/data/downloads/prowlarr", Host: "transmission", Port: 9091,
		URLBase: "/transmission/", Priority: 50,
	}, 0)
	if err != nil || result.Change != Created {
		t.Fatalf("create = %+v, %v", result, err)
	}
	fields := f.clients[0]
	if v, _ := fields.FieldValue("directory"); v != "/data/downloads/prowlarr" {
		t.Fatalf("directory = %v", v)
	}
	if v, _ := fields.FieldValue("category"); v != "" {
		t.Fatalf("category = %v, want none beside a directory", v)
	}
}

// A deleted owned client is created again, and the new id is the one to record.
func TestProwlarrEnsureDownloadClientRecreatesWhenDeleted(t *testing.T) {
	f, p := newFakeProwlarr(t)
	ctx := context.Background()
	spec := DownloadClientSpec{Name: "qBittorrent", Category: "prowlarr", Host: "qbittorrent", Port: 8080}

	first, err := p.EnsureDownloadClient(ctx, spec, 0)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	f.clients = nil
	result, err := p.EnsureDownloadClient(ctx, spec, first.ID)
	if err != nil || result.Change != Created || !result.Recreated || result.PreviousID != first.ID {
		t.Fatalf("recreate = %+v, %v", result, err)
	}
	if result.ID == first.ID {
		t.Fatalf("the recreated client kept id %d", result.ID)
	}
}

// A migrated box's client has the operator's name; the host is what makes it box's.
func TestProwlarrEnsureDownloadClientAdoptsByHost(t *testing.T) {
	f, p := newFakeProwlarr(t)
	spec := DownloadClientSpec{Name: "qBittorrent", Category: "prowlarr", Host: "qbittorrent", Port: 8080}

	first, err := p.EnsureDownloadClient(context.Background(), spec, 0)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	f.clients[0]["name"] = "qBT"
	second, err := p.EnsureDownloadClient(context.Background(), spec, 0)
	if err != nil || second.Change != Unchanged || second.ID != first.ID {
		t.Fatalf("adopt = %+v, %v (want id %d unchanged)", second, err, first.ID)
	}
	if got := f.clients[0].Str("name"); got != "qBT" {
		t.Fatalf("adopted client was renamed to %q", got)
	}
}

// qbitClientNameForTest is the Job's own name for qBittorrent, as a spec fixture.
const qbitClientNameForTest = "qBittorrent"
