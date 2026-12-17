// Command s5n-prep is the binary app pods run beside their app: the init containers that
// seed an app's own settings before it starts, wait for the login, close a wizard or dial
// the rehearsal gate, and the rtorrent pod's rpc-filter. It is tagged by its content, so a
// release changes no app pod template.
package main

import (
	"fmt"
	"os"

	"github.com/swizzin/s5n/internal/prep"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "jfa-account":
		err = prep.JfaAccount(os.Args[2:])
	case "seed":
		err = prep.Seed(os.Args[2:])
	case "wait-login":
		err = prep.WaitLogin(os.Args[2:])
	case "rpc-filter":
		err = prep.RPCFilter(os.Args[2:])
	case "probe":
		err = prep.Probe(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "s5n-prep: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage: s5n-prep <command> [flags]

commands:
  seed             write the config files an app reads at start: s5n seed <app> --settings=<json>
  jfa-account      make the Jellyfin account jfa-go signs in as
  rpc-filter       forward rTorrent's XML-RPC requests, allowing only the methods a profile's clients send
  wait-login       wait until the box's login answers its discovery document before an app starts
  probe            dial an address and report whether it opened, or listen on a port, for box's network proofs
`)
	os.Exit(2)
}
