package wiring

import "testing"

// TestLabelValue is the one fold every client label comes from: the category as it is
// when it is already valid, and otherwise lowercase with each run outside [a-z0-9-]
// turned into one hyphen.
func TestLabelValue(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"tv", "tv"},
		{"movies", "movies"},
		{"music", "music"},
		{"4K/Movies", "4k-movies"},
		{"4K//Movies", "4k-movies"},
		{"TV", "tv"},
		{"a__b", "a-b"},
		{"A.B_C", "a-b-c"},
		{"-4k-", "4k"},
	} {
		if got := labelValue(tc.in); got != tc.want {
			t.Errorf("labelValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
