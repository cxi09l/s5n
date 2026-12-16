package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/swizzin/s5n/internal/seed"
	"github.com/swizzin/s5n/internal/seeders"
)

// runSeed is every app's config init container: s5n seed <app> --settings=<json>.
func runSeed(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: s5n seed <app> --settings=<json> [--root=name=path] [--check]; apps: %s", strings.Join(seeders.Names(), ", "))
	}
	app, ok := seeders.Find(args[0])
	if !ok {
		return fmt.Errorf("seed: no app %q; apps: %s", args[0], strings.Join(seeders.Names(), ", "))
	}
	fs := flag.NewFlagSet("seed "+app.Name, flag.ExitOnError)
	settings := fs.String("settings", "", "the chart's settings for the app, as one JSON object; secrets are paths of mounted files")
	roots := seed.Roots{seed.Config: "/config"}
	fs.Func("root", "a mount the app's files live under, as name=path (repeatable; default config=/config)", func(v string) error {
		name, dir, ok := strings.Cut(v, "=")
		if !ok || name == "" || dir == "" {
			return fmt.Errorf("want name=path, got %q", v)
		}
		roots[name] = dir
		return nil
	})
	check := fs.Bool("check", false, "decode and validate the settings, and write nothing")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *settings == "" {
		return fmt.Errorf("seed %s: --settings is required", app.Name)
	}
	if *check {
		if _, err := app.Files([]byte(*settings)); err != nil {
			return fmt.Errorf("%s: %w", app.Name, err)
		}
		return nil
	}
	return app.Run(roots, []byte(*settings), os.Stdout)
}
