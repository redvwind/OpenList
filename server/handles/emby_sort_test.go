package handles

import (
	"slices"
	"testing"
)

func TestEmbyStableNameSort(t *testing.T) {
	a := &embyItem{SortName: "Åland", SeriesName: "B"}
	b := &embyItem{SortName: "Beta", SeriesName: "a"}
	c := &embyItem{SortName: "åLAND", SeriesName: "A"}
	for _, tc := range []struct {
		key, order string
		want       []*embyItem
	}{
		{"SortName", "Ascending", []*embyItem{b, a, c}},
		{"nAmE", "descending", []*embyItem{a, c, b}},
		{"SeriesSortName", "", []*embyItem{b, c, a}},
		{"SeriesSortName", "Descending", []*embyItem{a, b, c}},
		{"SeriesSortName,SortName", "Descending", []*embyItem{a, c, b}},
	} {
		items := []*embyItem{a, b, c}
		sortEmbyItems(items, tc.key, tc.order)
		if !slices.Equal(items, tc.want) {
			t.Errorf("unexpected order for %s %s", tc.key, tc.order)
		}
	}
	if a.SortName != "Åland" || c.SeriesName != "A" {
		t.Error("sort modified shared items")
	}
}
