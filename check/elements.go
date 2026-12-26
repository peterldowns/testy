package check

import (
	"fmt"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy/common"
)

// ElementsMatch passes if want and got have the same elements in any order,
// including duplicates. Nil and empty slices match. Options apply to elements.
func ElementsMatch[Type any](t common.T, want, got []Type, opts ...cmp.Option) bool {
	t.Helper()
	// Each slot holds the matching want index plus one, or zero if unused.
	matched := make([]int, len(got))
	visited := make([]int, len(got))
	var match func(i, search int) bool
	match = func(i, search int) bool {
		for j, v := range got {
			if matched[j] == 0 && cmp.Equal(want[i], v, opts...) {
				matched[j] = i + 1
				return true
			}
		}
		// Approximate comparers can admit overlapping matches. Move an earlier
		// match if that lets us pair both elements, regardless of input order.
		for j, v := range got {
			if matched[j] == 0 || visited[j] == search || !cmp.Equal(want[i], v, opts...) {
				continue
			}
			visited[j] = search
			if match(matched[j]-1, search) {
				matched[j] = i + 1
				return true
			}
		}
		return false
	}

	var missing, extra []Type
	for i := range want {
		if !match(i, i+1) {
			missing = append(missing, want[i])
		}
	}
	for j, index := range matched {
		if index == 0 {
			extra = append(extra, got[j])
		}
	}
	if len(missing) == 0 && len(extra) == 0 {
		return true
	}
	t.Error(fmt.Sprintf("expected matching elements\nmissing: %#v\n  extra: %#v", missing, extra))
	return false
}
