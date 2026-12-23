package rbac

import "context"

// SetLoaderForTest replaces the DB loader so cache concurrency can be tested
// without a database.
func (p *PermissionCache) SetLoaderForTest(f func(ctx context.Context, userID uint64) ([]string, bool, error)) {
	p.loader = f
}
