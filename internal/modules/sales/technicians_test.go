package sales

import (
	"reflect"
	"sort"
	"testing"
)

// TestTechnicianDiff pins the set arithmetic behind "Simpan Tim": the save must add
// whoever was ticked, release whoever was unticked, and leave the rest alone. Getting
// this wrong silently drops people from a job.
func TestTechnicianDiff(t *testing.T) {
	cases := []struct {
		name     string
		current  []int64
		wanted   []int64
		wantAdd  []int64
		wantDrop []int64
	}{
		{"first assignment", nil, []int64{4, 6}, []int64{4, 6}, nil},
		{"add one, keep two", []int64{4, 6}, []int64{4, 5, 6}, []int64{5}, nil},
		{"release one", []int64{4, 5, 6}, []int64{4, 6}, nil, []int64{5}},
		{"replace everyone", []int64{4, 5}, []int64{6, 7}, []int64{6, 7}, []int64{4, 5}},
		{"no change", []int64{4, 5}, []int64{4, 5}, nil, nil},
		{"clear the crew", []int64{4, 5}, nil, nil, []int64{4, 5}},
		{"duplicates are ignored", []int64{4}, []int64{4, 4}, nil, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Normalise empty results: nil and [] are the same answer here, and
			// reflect.DeepEqual would otherwise treat them as different.
			add := normalise(technicianDiffAdd(tc.current, tc.wanted))
			remove := normalise(technicianDiffRemove(tc.current, tc.wanted))
			wantAdd := normalise(tc.wantAdd)
			wantDrop := normalise(tc.wantDrop)

			if !reflect.DeepEqual(add, wantAdd) {
				t.Fatalf("add = %v, want %v", add, wantAdd)
			}
			if !reflect.DeepEqual(remove, wantDrop) {
				t.Fatalf("remove = %v, want %v", remove, wantDrop)
			}
		})
	}
}

func normalise(ids []int64) []int64 {
	out := append([]int64{}, ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func technicianDiffAdd(current, wanted []int64) []int64 {
	add, _ := technicianDiff(current, wanted)
	return add
}

func technicianDiffRemove(current, wanted []int64) []int64 {
	_, remove := technicianDiff(current, wanted)
	return remove
}
