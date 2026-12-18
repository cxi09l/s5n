// Package prep holds the commands app pods run with the s5n-prep image: seed, probe,
// wait-login, jfa-account and rpc-filter. cmd/s5n and cmd/s5n-prep both call them, so the
// s5n image keeps them for releases whose pods still invoke `s5n <command>`.
package prep
