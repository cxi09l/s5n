package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/swizzin/s5n/internal/seeders"
)

// runSeed is every app's config init container: s5n seed <app> --settings=<json>.
func runSeed(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: s5n seed <app> --settings=<json> [--dir=/config]; apps: %s", strings.Join(seeders.Names(), ", "))
	}
	app, ok := seeders.Find(args[0])
	if !ok {
		return fmt.Errorf("seed: no app %q; apps: %s", args[0], strings.Join(seeders.Names(), ", "))
	}
	fs := flag.NewFlagSet("seed "+app.Name, flag.ExitOnError)
	settings := fs.String("settings", "", "the chart's settings for the app, as one JSON object; secrets are paths of mounted files")
	dir := fs.String("dir", "/config", "the app's config mount; every file is written under it")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *settings == "" {
		return fmt.Errorf("seed %s: --settings is required", app.Name)
	}
	return app.Run(*dir, []byte(*settings), os.Stdout)
}
