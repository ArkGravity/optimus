package account

import (
	"slices"
	gosync "sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"

	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

func TestCascadeAllowlistMatchesUnitspec(t *testing.T) {
	cache := &gosync.Map{}
	var tables, global []string
	for _, target := range cascadeTargets {
		s, err := schema.Parse(target.newModel(), cache, schema.NamingStrategy{})
		require.NoError(t, err)
		tables = append(tables, s.Table)
		if target.global {
			global = append(global, s.Table)
		}
	}
	want := slices.Clone(unitspec.Tables())
	slices.Sort(want)
	slices.Sort(tables)
	require.Equal(t, want, tables)
	slices.Sort(global)
	require.Equal(t, []string{"gcp_firewalls", "gcp_networks"}, global)
}

func TestCascadeTargetsReturnFreshModels(t *testing.T) {
	for _, target := range cascadeTargets {
		a, b := target.newModel(), target.newModel()
		require.NotSame(t, a, b)
		require.Equal(t, a, b)
	}
}
