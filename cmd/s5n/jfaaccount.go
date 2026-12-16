package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/swizzin/s5n/internal/apps"
	"github.com/swizzin/s5n/internal/jfaconf"
	"github.com/swizzin/s5n/internal/wiring"
)

// runJfaAccount is jfa-go's account init container: it makes the Jellyfin
// administrator jfa-go creates users with. jfa-go exits when its Jellyfin sign-in
// is refused, and the account is the wiring Job's, which runs only after this pod
// is ready (internal/jfaconf).
func runJfaAccount(args []string) error {
	fs := flag.NewFlagSet("jfa-account", flag.ExitOnError)
	jellyfinURL := fs.String("jellyfin-url", "", "Jellyfin's in-cluster address")
	user := fs.String("jellyfin-user", "s5n", "the Jellyfin administrator jfa-go signs in as")
	passwordFile := fs.String("jellyfin-password-file", "", "file holding that administrator's password")
	person := fs.String("person-user", "", "Jellyfin's first account, an administrator the box's wizard made")
	personFile := fs.String("person-password-file", "", "file holding that account's password")
	timeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for Jellyfin and its administrator")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *jellyfinURL == "" || *passwordFile == "" || *personFile == "" || *person == "" {
		return fmt.Errorf("--jellyfin-url, --jellyfin-password-file, --person-user and --person-password-file are required")
	}
	password, err := wiring.ReadSecret(*passwordFile)
	if err != nil {
		return err
	}
	personPassword, err := wiring.ReadSecret(*personFile)
	if err != nil {
		return err
	}
	jf := apps.NewJellyfin(*jellyfinURL)
	account := jfaconf.Account{User: *user, Password: password, PersonUser: *person, PersonPassword: personPassword}
	deadline := time.Now().Add(*timeout)
	for {
		change, err := jfaconf.EnsureAccount(context.Background(), jf, account)
		if err == nil {
			fmt.Printf("jfa-account: Jellyfin account %q %s\n", *user, change)
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		fmt.Printf("jfa-account: waiting for Jellyfin: %v\n", err)
		time.Sleep(5 * time.Second)
	}
}
