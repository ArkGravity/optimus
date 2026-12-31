package resource

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCanonicalRefs is the guard for byte order, uniqueness and the
// 128-character bound of stored references: the 00029 CHECKs enforce only
// the array shape (TestMigration00029RelationRefs).
func TestCanonicalRefs(t *testing.T) {
	refs, ok := CanonicalRefs([]string{"sg-b", "sg-a", "sg-b"})
	require.True(t, ok)
	require.Equal(t, []string{"sg-a", "sg-b"}, refs)

	refs, ok = CanonicalRefs(nil)
	require.True(t, ok)
	require.NotNil(t, refs)
	require.Empty(t, refs)

	refs, ok = CanonicalRefs([]string{"a", "B"})
	require.True(t, ok)
	require.Equal(t, []string{"B", "a"}, refs, "byte order")

	refs, ok = CanonicalRefs([]string{strings.Repeat("x", 128)})
	require.True(t, ok)
	require.Len(t, refs, 1)

	for _, bad := range [][]string{{" "}, {""}, {"sg-a", "\t"}, {strings.Repeat("x", 129)}} {
		refs, ok = CanonicalRefs(bad)
		require.False(t, ok, "%q", bad)
		require.Nil(t, refs)
	}

	in := []string{"b", "a"}
	_, _ = CanonicalRefs(in)
	require.Equal(t, []string{"b", "a"}, in, "input is not mutated")
}
