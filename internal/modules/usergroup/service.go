package usergroup

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
)

// Service manages user groups. Groups carry only asset data policies: they
// never grant role permissions, so no change here touches the permission
// cache. Grants are resolved per request (assets/scope), so membership and
// deletion changes apply to the next request without invalidation.
type Service struct {
	repo  *Repo
	audit *audit.Recorder
}

func NewService(repo *Repo, rec *audit.Recorder) *Service {
	return &Service{repo: repo, audit: rec}
}

func (s *Service) Repo() *Repo { return s.repo }

const targetType = "user_group"

func errNotFound() error {
	return apperr.New(apperr.CodeNotFound, "common.not_found", "user group not found")
}

func errExists() error {
	return apperr.New(apperr.CodeUserGroupAlreadyExists, "user_group.exists", "user group code already in use")
}

func mapNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errNotFound()
	}
	return err
}

func (s *Service) List(ctx context.Context) ([]Summary, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for _, r := range rows {
		sum := toSummary(r.UserGroup)
		sum.MemberCount = r.MemberCount
		out = append(out, sum)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uint64) (*Detail, error) {
	m, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	members, err := s.repo.Members(ctx, id)
	if err != nil {
		return nil, err
	}
	sum := toSummary(*m)
	sum.MemberCount = int64(len(members))
	return &Detail{Summary: sum, Members: members}, nil
}

func (s *Service) Create(ctx context.Context, actorID uint64, ip, ua string, req CreateRequest) (*Detail, error) {
	taken, err := s.repo.CodeInUse(ctx, req.Code)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errExists()
	}
	m := &models.UserGroup{Code: req.Code, Name: req.Name, Description: req.Description}
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := CreateTx(tx, m); err != nil {
			return err
		}
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: &actorID, Action: "user_group.create", TargetType: targetType, TargetID: idStr(m.ID),
			Payload: map[string]any{"after": map[string]any{"code": m.Code, "name": m.Name}},
			IP:      ip, UserAgent: ua,
		})
	})
	if errors.Is(err, errCodeTaken) {
		return nil, errExists()
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, m.ID)
}

func (s *Service) Update(ctx context.Context, actorID uint64, ip, ua string, id uint64, req UpdateRequest) (*Detail, error) {
	fields := map[string]any{}
	if req.Name != nil {
		fields["name"] = *req.Name
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if len(fields) == 0 {
		// Nothing to change: no write and no audit event.
		return s.Get(ctx, id)
	}
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := LockTx(tx, id); err != nil {
			return err
		}
		if err := tx.Model(&models.UserGroup{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return err
		}
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: &actorID, Action: "user_group.update", TargetType: targetType, TargetID: idStr(id),
			Payload: map[string]any{"changed": fields},
			IP:      ip, UserAgent: ua,
		})
	})
	if err != nil {
		return nil, mapNotFound(err)
	}
	return s.Get(ctx, id)
}

// SetMembers replaces the group's member set. Every ID must name a live user;
// otherwise nothing changes.
func (s *Service) SetMembers(ctx context.Context, actorID uint64, ip, ua string, id uint64, userIDs []uint64) (*Detail, error) {
	want := slices.Clone(userIDs)
	slices.Sort(want)
	want = slices.Compact(want)
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := LockTx(tx, id); err != nil {
			return err
		}
		live, err := LiveUserIDsTx(tx, want)
		if err != nil {
			return err
		}
		if len(live) != len(want) {
			return apperr.New(apperr.CodeValidation, "user_group.invalid_members", "one or more users do not exist")
		}
		before, err := ReplaceMembersTx(tx, id, want)
		if err != nil {
			return err
		}
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: &actorID, Action: "user_group.set_members", TargetType: targetType, TargetID: idStr(id),
			Payload: map[string]any{"added": diff(want, before), "removed": diff(before, want)},
			IP:      ip, UserAgent: ua,
		})
	})
	if err != nil {
		return nil, mapNotFound(err)
	}
	return s.Get(ctx, id)
}

// Delete soft-deletes the group and deletes its memberships and data policies
// together with the audit event in one transaction.
func (s *Service) Delete(ctx context.Context, actorID uint64, ip, ua string, id uint64) error {
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		before, err := LockTx(tx, id)
		if err != nil {
			return err
		}
		policyIDs, members, err := SoftDeleteTx(tx, id)
		if err != nil {
			return err
		}
		slices.Sort(policyIDs)
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: &actorID, Action: "user_group.delete", TargetType: targetType, TargetID: idStr(id),
			Payload: map[string]any{
				"before":       map[string]any{"code": before.Code},
				"policy_ids":   policyIDs,
				"member_count": members,
			},
			IP: ip, UserAgent: ua,
		})
	})
	return mapNotFound(err)
}

// diff returns the elements of a (sorted) that are not in b (sorted).
func diff(a, b []uint64) []uint64 {
	out := []uint64{}
	for _, v := range a {
		if _, found := slices.BinarySearch(b, v); !found {
			out = append(out, v)
		}
	}
	return out
}

func idStr(id uint64) string { return strconv.FormatUint(id, 10) }

func toSummary(m models.UserGroup) Summary {
	return Summary{
		ID: m.ID, Code: m.Code, Name: m.Name, Description: m.Description,
		CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
}
