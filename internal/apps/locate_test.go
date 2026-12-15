package apps

import "testing"

func TestFindByIDAndLowestID(t *testing.T) {
	list := []Item{{"id": 9}, {"id": 3}, {"id": 5}}
	if got, ok := findByID(list, 5); !ok || got.Int("id") != 5 {
		t.Errorf("findByID(5) = %v, %v", got, ok)
	}
	if _, ok := findByID(list, 7); ok {
		t.Error("findByID found an id the list does not hold")
	}
	if got := lowestID(list); got.Int("id") != 3 {
		t.Errorf("lowestID = %v, want id 3", got)
	}
}
