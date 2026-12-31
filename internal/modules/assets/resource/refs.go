package resource

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxRefLength is the longest stored reference element, in characters.
// CanonicalRefs is its only enforcement: the 00029 CHECK constraints bound
// the array shape only.
const MaxRefLength = 128

// CanonicalRefs returns the sorted (byte order), de-duplicated, non-nil set;
// ok is false when any element is empty after TrimSpace or longer than 128.
// The input slice is not modified.
func CanonicalRefs(values []string) (refs []string, ok bool) {
	for _, v := range values {
		if strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > MaxRefLength {
			return nil, false
		}
	}
	refs = slices.Clone(values)
	if refs == nil {
		refs = []string{}
	}
	slices.Sort(refs)
	return slices.Compact(refs), true
}
