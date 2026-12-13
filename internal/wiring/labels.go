package wiring

import "strings"

// labelValue folds a download category into a client label: lowercase, each run
// outside [a-z0-9-] one hyphen, trimmed. Deluge accepts it (DelugeSettings.cs:14 at
// v5.0.0.3119), and a migrated box's old labels were lowercase for the same reason.
func labelValue(category string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(category) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
