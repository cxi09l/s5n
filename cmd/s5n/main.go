// Command s5n is the one binary the chart ships: the wiring Job, the init
// containers that seed an app's own settings before it starts, and the API the
// dashboard reads.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/swizzin/s5n/internal/wiring"
)

// version is stamped at build time.
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "jfa-account":
		err = runJfaAccount(os.Args[2:])
	case "seed":
		err = runSeed(os.Args[2:])
	case "wiring":
		err = runWiring(os.Args[2:])
	case "wait-login":
		err = runWaitLogin(os.Args[2:])
	case "rpc-filter":
		err = runRPCFilter(os.Args[2:])
	case "probe":
		err = runProbe(os.Args[2:])
	case "api":
		err = runAPI(os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "s5n: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage: s5n <command> [flags]

commands:
  seed             write the config files an app reads at start: s5n seed <app> --settings=<json>
  jfa-account      make the Jellyfin account jfa-go signs in as
  wiring           connect qBittorrent, the Arrs, Prowlarr, Plex and Tautulli, and prove /data
  rpc-filter       forward rTorrent's XML-RPC requests, allowing only the methods a profile's clients send
  wait-login       wait until the box's login answers its discovery document before an app starts
  probe            dial an address and report whether it opened, or listen on a port, for box's network proofs
  api              serve the dashboard's read-only API: the app list, who signed in, and each app's status
  version          print the build version
`)
	os.Exit(2)
}

// runWiring is the Helm post-install/post-upgrade hook.
func runWiring(args []string) error {
	fs := flag.NewFlagSet("wiring", flag.ExitOnError)
	configPath := fs.String("config", "/etc/s5n/wiring/wiring.json", "rendered wiring config")
	noPublish := fs.Bool("no-publish", false, "do not write the result ConfigMap")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := wiring.Load(*configPath)
	if err != nil {
		return err
	}
	runner := &wiring.Runner{Config: *cfg, Log: os.Stdout}
	if !*noPublish {
		if cfg.ConfigMap == "" {
			return fmt.Errorf("configMap is empty: the release name is missing from %s", *configPath)
		}
		pub, err := wiring.InCluster()
		if err != nil {
			return err
		}
		runner.Publish = func(ctx context.Context, data map[string]string) error {
			return pub.Upsert(ctx, cfg.ConfigMap, data)
		}
		runner.LoadOwned = func(ctx context.Context) ([]byte, error) {
			v, ok, err := pub.Get(ctx, cfg.ConfigMap, "owned.json")
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, nil
			}
			return []byte(v), nil
		}
	}
	ctx, cancel := cfg.Context(context.Background())
	defer cancel()
	res, err := runner.Run(ctx)
	fmt.Print(wiring.Summary(res))
	return err
}

// stringList is a flag that may be given more than once, in order.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("an empty value")
	}
	*s = append(*s, v)
	return nil
}
