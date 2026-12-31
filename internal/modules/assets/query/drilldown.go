package query

import (
	"context"
	"errors"
	"slices"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// RelatedFilter is a statically validated drill-down: the target list shows
// the readable live members of Group on the source SourceKey.
type RelatedFilter struct {
	SourceKey resource.AssetKey
	Group     EdgeGroup
}

// ParseRelationParams applies the drill-down presence rules and the tuple
// matrix for the list of targetFamily: nil, nil when both parameters are
// absent; the typed 40002 when exactly one is present, either is empty,
// relation is not a drillable group of this list, related_to is not a key
// of the group's source family, or the (group, source provider) pair is not
// supported. It runs no query; services call it before any statement.
func ParseRelationParams(relatedTo, relation *string, targetFamily string) (*RelatedFilter, error) {
	if relatedTo == nil && relation == nil {
		return nil, nil
	}
	if relatedTo == nil || relation == nil {
		return nil, invalid("related_to and relation must be given together")
	}
	if *relatedTo == "" || *relation == "" {
		return nil, invalid("related_to and relation must not be empty")
	}
	i := slices.IndexFunc(registry, func(g registeredGroup) bool { return g.ID == *relation })
	if i < 0 {
		return nil, invalid("unknown relation")
	}
	key, err := resource.ParseAssetKey(*relatedTo, registry[i].Source)
	if err != nil {
		return nil, invalid("invalid related_to")
	}
	grp, err := DrillDownGroup(targetFamily, *relation, key.Family, key.Provider)
	if err != nil {
		return nil, err
	}
	return &RelatedFilter{SourceKey: key, Group: grp}, nil
}

// drillDownWhere re-resolves the live source of rf on tx through its family
// detail (resolveSource, shared with Related) and returns the target clause
// "assets.provider = ? AND assets.id IN (<groupMemberIDs>)" with its args.
// live is false, with no target statement to run, when the source is
// hidden, absent or deleted, the group is not eligible for it (resolution
// 7, shared with Related through groupEligible), or the target scope is
// FALSE.
func drillDownWhere(ctx context.Context, tx *gorm.DB, g scope.Grants, rf RelatedFilter) (clause string, args []any, live bool, err error) {
	src, err := resolveSource(ctx, tx, g, rf.Group.Source, rf.SourceKey.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	if !groupEligible(rf.Group, src) {
		return "", nil, false, nil
	}
	ids, idArgs, ok := groupMemberIDs(g, rf.Group, src)
	if !ok {
		return "", nil, false, nil
	}
	return "assets.provider = ? AND assets.id IN (" + ids + ")", append([]any{src.provider}, idArgs...), true, nil
}
