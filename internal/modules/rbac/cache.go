package rbac

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

type cacheEntry struct {
	codes      []string
	active     bool
	generation uint64
	stored     time.Time
}

// maxLoadAttempts bounds reloads when invalidations keep racing a load.
const maxLoadAttempts = 3

var errCacheUnstable = errors.New("permission cache: invalidated repeatedly during load")

// PermissionCache caches user → permission code list and active flag with a TTL.
// Single-process; no cross-instance invalidation. Sufficient for a single application instance.
//
// Every invalidation bumps a global generation. An entry is served only if it
// was loaded under the current generation, and a load that raced an
// invalidation is neither stored nor served, so a late load cannot refill
// revoked codes.
type PermissionCache struct {
	db         *gorm.DB
	ttl        time.Duration
	m          sync.Map      // map[uint64]cacheEntry
	generation atomic.Uint64 // bumped by every invalidation
	mu         sync.Mutex    // guards compare+publish and bump+delete
	// beforePublish is a test hook run between load and the publish critical section.
	beforePublish func()
	// loader is a seam for tests; defaults to the database query.
	loader func(ctx context.Context, userID uint64) ([]string, bool, error)
}

func NewPermissionCache(db *gorm.DB, ttl time.Duration) *PermissionCache {
	p := &PermissionCache{db: db, ttl: ttl}
	p.loader = p.load
	return p
}

// Get returns permission codes for the user (none if the user is disabled or
// deleted). Hits cache if within TTL, else queries DB.
func (p *PermissionCache) Get(ctx context.Context, userID uint64) ([]string, error) {
	e, err := p.entry(ctx, userID)
	if err != nil {
		return nil, err
	}
	return e.codes, nil
}

// Active reports whether the user exists, is not deleted and has status 'enabled'.
func (p *PermissionCache) Active(ctx context.Context, userID uint64) (bool, error) {
	e, err := p.entry(ctx, userID)
	if err != nil {
		return false, err
	}
	return e.active, nil
}

func (p *PermissionCache) entry(ctx context.Context, userID uint64) (cacheEntry, error) {
	for attempt := 0; attempt < maxLoadAttempts; attempt++ {
		gen := p.generation.Load()
		if v, ok := p.m.Load(userID); ok {
			c := v.(cacheEntry)
			if c.generation == gen && time.Since(c.stored) < p.ttl {
				return c, nil
			}
		}
		codes, active, err := p.loader(ctx, userID)
		if err != nil {
			return cacheEntry{}, err
		}
		e := cacheEntry{codes: codes, active: active, generation: gen, stored: time.Now()}
		if p.beforePublish != nil {
			p.beforePublish()
		}
		// The final generation compare and the publish are one critical
		// section, and so are "bump generation" and "delete" in the
		// invalidators; the database load stays outside the lock.
		p.mu.Lock()
		if p.generation.Load() == gen {
			p.m.Store(userID, e)
			p.mu.Unlock()
			return e, nil
		}
		p.mu.Unlock()
		// An invalidation raced the load; discard it and reload.
	}
	// Never serve data that could not be validated against the generation:
	// callers treat an error as deny.
	return cacheEntry{}, errCacheUnstable
}

// InvalidateUser invalidates cached permissions. Call after a role/perm/status
// change for that user. It bumps the global generation (conservatively
// invalidating every entry) so concurrent in-flight loads cannot refill stale data.
func (p *PermissionCache) InvalidateUser(userID uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation.Add(1)
	p.m.Delete(userID)
}

// InvalidateAll clears the entire cache.
func (p *PermissionCache) InvalidateAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation.Add(1)
	p.m.Range(func(k, _ any) bool { p.m.Delete(k); return true })
}

func (p *PermissionCache) load(ctx context.Context, userID uint64) ([]string, bool, error) {
	var status []string
	if err := p.db.WithContext(ctx).Table("users").
		Where("id = ? AND deleted_at IS NULL", userID).
		Pluck("status", &status).Error; err != nil {
		return nil, false, err
	}
	if len(status) == 0 || status[0] != "enabled" {
		return nil, false, nil
	}
	var codes []string
	err := p.db.WithContext(ctx).
		Table("permissions p").
		Select("DISTINCT p.code").
		Joins("JOIN role_permissions rp ON rp.permission_id = p.id").
		Joins("JOIN user_roles ur ON ur.role_id = rp.role_id").
		Where("ur.user_id = ?", userID).
		Where("EXISTS (SELECT 1 FROM roles r WHERE r.id = ur.role_id AND r.deleted_at IS NULL)").
		Pluck("p.code", &codes).Error
	if err != nil {
		return nil, false, err
	}
	return codes, true, nil
}
