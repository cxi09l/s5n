// api.go is `s5n api`: the read-only HTTP API the box's dashboard reads, and the page it
// serves. It answers the app list and the person the edge signed in from memory, each
// app's status as Server-Sent Events from the endpoints Kubernetes reports, and every
// other path from the built page in the image (internal/boxapi).
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/swizzin/s5n/internal/boxapi"
)

const (
	// reloadEvery is how often the config file is stat'ed: a ConfigMap update swaps a
	// symlink atomically, and a file that has not changed costs one stat.
	reloadEvery = 5 * time.Second
	// shutdownGrace is how long a SIGTERM waits for requests in flight before the status
	// streams -- which never finish on their own -- are closed under them.
	shutdownGrace = 5 * time.Second
)

func runAPI(args []string) error {
	fs := flag.NewFlagSet("api", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "address to serve on")
	path := fs.String("config", "/etc/s5n/dashboard/apps.json", "the dashboard config the chart renders")
	notices := fs.String("notices", "/etc/s5n/dashboard/attention/notices.json", "the record box writes of what needs a person")
	pageDir := fs.String("page", "/usr/share/bento", "the built dashboard page the image carries, served outside /api/box/")
	grace := fs.Duration("grace", 10*time.Second, "how long an app must be not ready before it reads as down")
	if err := fs.Parse(args); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "s5n api: ", log.LstdFlags)
	// A first read that fails is fatal: an API that started without its apps would answer
	// every viewer with nothing.
	store, err := boxapi.Open(*path, logger)
	if err != nil {
		return err
	}
	var opts []boxapi.Option
	// The release's image carries the page, so a directory that is not there is a binary
	// run outside it: the API still answers, and every page path is a miss.
	page, err := boxapi.OpenPage(*pageDir)
	if err != nil {
		logger.Printf("serving no page: %v", err)
	} else {
		defer page.Close()
		opts = append(opts, boxapi.WithPage(page))
	}
	hub := boxapi.NewHub()
	record, err := noticesFor(*notices, hub, logger)
	if err != nil {
		return err
	}
	watcher, err := boxapi.NewWatcher(store, hub, boxapi.InCluster(), *grace, logger)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go store.Watch(ctx, reloadEvery, func(snap *boxapi.Snapshot) {
		// An app the new config no longer lists is in no viewer's next snapshot.
		ids := snap.IDs()
		hub.Prune(ids)
		watcher.Forget(ids)
		watcher.Reload()
	})
	go watcher.Run(ctx)
	go record.Watch(ctx, reloadEvery, hub.SetNotices)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	logger.Printf("serving %d apps on %s", len(store.Snapshot().Config.Apps), ln.Addr())
	return serveAPI(ctx, ln, boxapi.NewServer(store, hub, opts...).Handler(), shutdownGrace)
}

// noticesFor opens the attention record box writes and gives the hub what it holds
// now, so a viewer's first snapshot carries the open conditions. The file is
// optional: box creates the ConfigMap with the box's first condition.
func noticesFor(path string, hub *boxapi.Hub, logger *log.Logger) (*boxapi.NoticeStore, error) {
	record, err := boxapi.OpenNotices(path, logger)
	if err != nil {
		return nil, err
	}
	hub.SetNotices(record.Notices())
	return record, nil
}

// serveAPI serves one handler until ctx ends. A status stream never ends on its own, so
// after the grace the remaining connections are closed: their handlers see the request end
// and return.
func serveAPI(ctx context.Context, ln net.Listener, handler http.Handler, grace time.Duration) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		return srv.Close()
	}
	return nil
}
