package authelia

import (
	"sort"
	"strings"

	"github.com/swizzin/s5n/internal/seedbox"
)

// ReservedEscapesRegexp is the RE2 expression for the path shapes the Gateway
// refuses: a reserved percent-escape directly after a client path, where Envoy's
// segment-prefix match would otherwise miss the client route while Authelia
// decodes the escape and exempts the path. Escapes later in a path are ordinary
// application content and pass. Catalog validation refuses clientPaths on a
// host-exposed app, so every client path sits under "/" + the instance name.
func ReservedEscapesRegexp(instances []seedbox.Instance, clientPaths map[string][]string) string {
	var prefixes []string
	for _, inst := range instances {
		if inst.NoRoute {
			continue
		}
		for _, p := range clientPaths[inst.App] {
			prefixes = append(prefixes, regexpQuote("/"+inst.Name+p))
		}
	}
	if len(prefixes) == 0 {
		return `^/__no_client_path__(%3[fF]|%23|%3[bB])`
	}
	sort.Strings(prefixes)
	return `^(` + strings.Join(prefixes, "|") + `)(%3[fF]|%23|%3[bB])`
}
