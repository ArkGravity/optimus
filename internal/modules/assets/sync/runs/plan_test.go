package runs

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCanonicalPlan(t *testing.T) {
	input := []string{"b", "a"}
	got, err := CanonicalPlan(input)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, got)
	require.Equal(t, []string{"b", "a"}, input, "input must not be modified")

	for name, units := range map[string][]string{
		"empty list":    {},
		"nil list":      nil,
		"empty element": {""},
		"duplicate":     {"a", "a"},
		"late dup":      {"b", "a", "b"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CanonicalPlan(units)
			require.Error(t, err)
		})
	}
}

func TestPlanHash(t *testing.T) {
	require.NotEqual(t, PlanHash([]string{"ab", "c"}), PlanHash([]string{"a", "bc"}))
	require.NotEqual(t, PlanHash([]string{"1:a"}), PlanHash([]string{"a"}))

	// Independent vectors: the encoding is written out by hand.
	want := sha256.Sum256([]byte("1:a2:bc"))
	require.Equal(t, want[:], PlanHash([]string{"a", "bc"}))
	multi := sha256.Sum256([]byte("2:\xc3\xa9"))
	require.Equal(t, multi[:], PlanHash([]string{"é"}))
	digits := sha256.Sum256([]byte("3:1:a1:a"))
	require.Equal(t, digits[:], PlanHash([]string{"1:a", "a"}))
	require.Len(t, PlanHash([]string{"a"}), sha256.Size)
}
