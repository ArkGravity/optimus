package role

import (
	"context"
	"errors"
	"strconv"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

type Service struct {
	repo  *Repo
	cache *rbac.PermissionCache
	audit *audit.Recorder
}

func NewService(repo *Repo, cache *rbac.PermissionCache, rec *audit.Recorder) *Service {
	return &Service{repo: repo, cache: cache, audit: rec}
}

func (s *Service) Repo() *Repo { return s.repo }

func (s *Service) List(ctx context.Context) ([]Summary, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for _, r := range rows {
		out = append(out, toSummary(r))
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uint64) (*Detail, error) {
	m, err := s.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeNotFound, "common.not_found", "role not found")
		}
		return nil, err
	}
	codes, err := s.repo.ListPermissionCodes(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Detail{Summary: toSummary(*m), PermissionCodes: codes}, nil
}

func (s *Service) Create(ctx context.Context, actorID uint64, ip, ua string, req CreateRequest) (*Detail, error) {
	if _, err := s.repo.FindByCode(ctx, req.Code); err == nil {
		return nil, apperr.New(apperr.CodeRoleAlreadyExists, "role.exists", "role code already in use")
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	m := &models.Role{Code: req.Code, Name: req.Name, Description: req.Description, IsBuiltin: false}
	if err := s.repo.Create(ctx, m); err != nil {
		return nil, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		UserID: &actorID, Action: "role.create", TargetType: "role", TargetID: strconv.FormatUint(m.ID, 10),
		Payload: map[string]any{"after": map[string]any{"code": m.Code, "name": m.Name}},
		IP:      ip, UserAgent: ua,
	})
	return s.Get(ctx, m.ID)
}

func (s *Service) Update(ctx context.Context, actorID uint64, ip, ua string, id uint64, req UpdateRequest) (*Detail, error) {
	before, err := s.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeNotFound, "common.not_found", "role not found")
		}
		return nil, err
	}
	fields := map[string]any{}
	if req.Name != nil {
		fields["name"] = *req.Name
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if err := s.repo.Update(ctx, id, fields); err != nil {
		return nil, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		UserID: &actorID, Action: "role.update", TargetType: "role", TargetID: strconv.FormatUint(before.ID, 10),
		Payload: map[string]any{"changed": fields},
		IP:      ip, UserAgent: ua,
	})
	return s.Get(ctx, id)
}

func (s *Service) Delete(ctx context.Context, actorID uint64, ip, ua string, id uint64) error {
	before, err := s.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperr.New(apperr.CodeNotFound, "common.not_found", "role not found")
		}
		return err
	}
	if before.IsBuiltin {
		return apperr.New(apperr.CodeBuiltinRoleImmutable, "role.builtin", "built-in role cannot be deleted")
	}
	// The soft delete, removal of the role's data policies and the audit
	// event commit or roll back together.
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, policyIDs, err := SoftDeleteTx(tx, id)
		if err != nil {
			return err
		}
		return s.audit.WithTx(tx).Record(ctx, audit.Event{
			UserID: &actorID, Action: "role.delete", TargetType: "role", TargetID: strconv.FormatUint(before.ID, 10),
			Payload: map[string]any{"before": map[string]any{"code": before.Code}, "policy_ids": policyIDs},
			IP:      ip, UserAgent: ua,
		})
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperr.New(apperr.CodeNotFound, "common.not_found", "role not found")
		}
		return err
	}
	// Bump the generation even for roles without members.
	s.cache.InvalidateAll()
	return nil
}

func (s *Service) SetPermissions(ctx context.Context, actorID uint64, ip, ua string, id uint64, codes []string) error {
	if _, err := s.repo.Get(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperr.New(apperr.CodeNotFound, "common.not_found", "role not found")
		}
		return err
	}
	if err := s.repo.SetPermissionsByCode(ctx, id, codes); err != nil {
		return err
	}
	s.cache.InvalidateAll()
	_ = s.audit.Record(ctx, audit.Event{
		UserID: &actorID, Action: "role.set_permissions", TargetType: "role", TargetID: strconv.FormatUint(id, 10),
		Payload: map[string]any{"codes": codes},
		IP:      ip, UserAgent: ua,
	})
	return nil
}

func toSummary(r models.Role) Summary {
	return Summary{
		ID: r.ID, Code: r.Code, Name: r.Name, Description: r.Description,
		IsBuiltin: r.IsBuiltin, CreatedAt: r.CreatedAt,
	}
}
