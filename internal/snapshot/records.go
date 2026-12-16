package snapshot

import "sort"

// record is one entry in a small app-keyed box file: both holds and pins carry
// an app and are kept one per app in app order.
type record interface {
	app() string
}

// sortRecords orders records by app.
func sortRecords[T record](rs []T) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].app() < rs[j].app() })
}

// withoutRecord drops one app's record and keeps the rest in order.
func withoutRecord[T record](rs []T, app string) []T {
	out := make([]T, 0, len(rs))
	for _, r := range rs {
		if r.app() != app {
			out = append(out, r)
		}
	}
	return out
}

// withRecord puts r in place of its app's record, in app order.
func withRecord[T record](rs []T, r T) []T {
	out := withoutRecord(rs, r.app())
	out = append(out, r)
	sortRecords(out)
	return out
}

// checkRecords copies and sorts a list, refusing a record check refuses and a
// second record for one app.
func checkRecords[T record](rs []T, check func(T) error, duplicate func(T) error) ([]T, error) {
	out := make([]T, len(rs))
	copy(out, rs)
	sortRecords(out)
	for i, r := range out {
		if err := check(r); err != nil {
			return nil, err
		}
		if i > 0 && out[i-1].app() == r.app() {
			return nil, duplicate(r)
		}
	}
	return out, nil
}
