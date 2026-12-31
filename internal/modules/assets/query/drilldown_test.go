package query

import (
	"slices"
	"testing"

	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
)

func strp(s string) *string { return &s }

func TestDrillDownParams(t *testing.T) {
	// Both absent: no drill-down.
	got, err := ParseRelationParams(nil, nil, "instance")
	if got != nil || err != nil {
		t.Fatalf("both absent = %+v, %v; want nil, nil", got, err)
	}

	// Presence rules: exactly one present, or either explicitly empty.
	for name, c := range map[string][2]*string{
		"only related_to":   {strp("aws:vpc:9"), nil},
		"only relation":     {nil, strp("R1.rev")},
		"empty related_to":  {strp(""), strp("R1.rev")},
		"empty relation":    {strp("aws:vpc:9"), strp("")},
		"both empty":        {strp(""), strp("")},
		"empty, absent":     {strp(""), nil},
		"absent, empty":     {nil, strp("")},
		"padded relation":   {strp("aws:vpc:9"), strp(" R1.rev")},
		"padded related_to": {strp(" aws:vpc:9"), strp("R1.rev")},
	} {
		got, err := ParseRelationParams(c[0], c[1], "instance")
		if got != nil {
			t.Errorf("%s: filter = %+v, want nil", name, got)
		}
		requireValidation(t, err, name)
	}

	// The tuple matrix: every (target, group, source family, provider)
	// combination is accepted exactly when it is a matrix tuple.
	families := []string{"instance", "vpc", "subnet", "firewall", "database", "eip", ""}
	providers := []string{"aws", "aliyun", "gcp", "azure", ""}
	allowed := map[[4]string]bool{}
	ids := []string{"unknown", "R3", "R1", "R9", "R8", "R5", "R6", "R7", "R2"}
	for _, row := range drillDownMatrix {
		for _, p := range row.providers {
			allowed[[4]string{row.target, row.group, row.source, p}] = true
		}
		if !slices.Contains(ids, row.group) {
			ids = append(ids, row.group)
		}
	}
	for _, target := range families {
		for _, id := range ids {
			for _, source := range families {
				for _, provider := range providers {
					tuple := [4]string{target, id, source, provider}
					key := provider + ":" + source + ":7"
					got, err := ParseRelationParams(&key, strp(id), target)
					if allowed[tuple] {
						want := resource.AssetKey{Provider: provider, Family: source, ID: 7}
						if err != nil || got == nil || got.SourceKey != want || got.Group.ID != id || got.Group.Target != target || got.Group.Source != source {
							t.Errorf("ParseRelationParams%v = %+v, %v; want accepted", tuple, got, err)
						}
						continue
					}
					if got != nil {
						t.Errorf("ParseRelationParams%v = %+v, want nil", tuple, got)
					}
					requireValidation(t, err, tuple[:]...)
				}
			}
		}
	}

	// A legacy numeric AWS key is accepted for the group's source family.
	got, err = ParseRelationParams(strp("9"), strp("R1.rev"), "instance")
	if err != nil || got == nil || got.SourceKey != (resource.AssetKey{Provider: "aws", Family: "vpc", ID: 9}) || got.Group.ID != "R1.rev" {
		t.Fatalf("related_to=9 R1.rev = %+v, %v; want aws:vpc:9", got, err)
	}
	// Out-of-range, signed, zero, leading-zero and wrong-family keys.
	for _, key := range []string{
		"aws:vpc:9223372036854775808", "aws:vpc:0", "aws:vpc:09", "aws:vpc:-9", "aws:vpc:+9",
		"aws:vpc: 9", "aws:subnet:9", "gcp:vpc", "aws:vpc:9:1", "0", "aliyun:vpc:x",
	} {
		got, err := ParseRelationParams(strp(key), strp("R1.rev"), "instance")
		if got != nil {
			t.Errorf("related_to=%q = %+v, want nil", key, got)
		}
		requireValidation(t, err, key)
	}
	// The largest database ID is accepted.
	if got, err := ParseRelationParams(strp("aws:vpc:9223372036854775807"), strp("R1.rev"), "instance"); err != nil || got.SourceKey.ID != 9223372036854775807 {
		t.Errorf("max id = %+v, %v", got, err)
	}
	// Forward groups and the VPC list are never drill-downs.
	for _, c := range [][3]string{
		{"aws:instance:1", "R1", "vpc"},
		{"aws:subnet:1", "R9", "vpc"},
		{"aws:vpc:1", "R9.rev", "vpc"},
		{"aws:instance:1", "R3", "firewall"},
	} {
		got, err := ParseRelationParams(strp(c[0]), strp(c[1]), c[2])
		if got != nil {
			t.Errorf("%v = %+v, want nil", c, got)
		}
		requireValidation(t, err, c[:]...)
	}
}
