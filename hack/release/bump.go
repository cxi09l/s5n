package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// bumpCmd rewrites variants.yaml in the working tree as Renovate's next patch would: every
// tag one patch up and every digest moved. The chart job runs the chart checks again on the
// result, so a check that restates a shipped pin fails on the pull request that adds it, not
// on the first image bump into main.
func bumpCmd(args []string) error {
	if len(args) != 0 {
		usage()
	}
	b, err := os.ReadFile(variantsFile)
	if err != nil {
		return err
	}
	out, err := bumpVariants(b)
	if err != nil {
		return err
	}
	return os.WriteFile(variantsFile, out, 0o644)
}

var (
	tagLine    = regexp.MustCompile(`(?m)^(\s+tag: ")([^"]+)(".*)$`)
	digestLine = regexp.MustCompile(`(?m)^(\s+digest: )(sha256:[0-9a-f]{64})(.*)$`)
	// versionHead is a tag's leading version, its last number the one a patch raises:
	// 4.1.4, v0.17.0, 12.4, 1.43.6.11212, 5.3.1 of 5.3.1-lt1.2-10g.
	versionHead = regexp.MustCompile(`^(v?(?:\d+\.)*)(\d+)`)
)

// bumpVariants raises every tag's patch and moves every digest, line by line, so the file's
// comments and order stay as they are. A tag with no version (alpine-slim) keeps its name and
// moves by digest alone, as Renovate moves it. The empty tag and digest of the s5n image's
// own entry are stamped at packaging and stay empty.
func bumpVariants(b []byte) ([]byte, error) {
	var err error
	out := tagLine.ReplaceAllFunc(b, func(line []byte) []byte {
		m := tagLine.FindSubmatch(line)
		tag := string(m[2])
		h := versionHead.FindStringSubmatchIndex(tag)
		if h == nil {
			return line
		}
		n, e := strconv.Atoi(tag[h[4]:h[5]])
		if e != nil {
			err = fmt.Errorf("tag %q: %w", tag, e)
			return line
		}
		next := tag[:h[4]] + strconv.Itoa(n+1) + tag[h[5]:]
		return []byte(string(m[1]) + next + string(m[3]))
	})
	if err != nil {
		return nil, err
	}
	out = digestLine.ReplaceAllFunc(out, func(line []byte) []byte {
		m := digestLine.FindSubmatch(line)
		sum := sha256.Sum256(m[2])
		return []byte(string(m[1]) + "sha256:" + hex.EncodeToString(sum[:]) + string(m[3]))
	})
	return out, nil
}
