// Package inuse is the one-way dependency surface from credentials into
// Kubernetes clusters. It counts live references and detaches deleted-cluster references
// during credential deletion without exposing the cluster service.
//
// The helper lives in its own tiny sub-package (no transitive k8s deps) so
// credentials/kubeconfig can import it without dragging the rest of the
// cluster module — which would create a credentials -> k8s -> credentials import cycle.
package inuse

import (
	"context"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// CountByKubeconfigID returns the number of LIVE (non-soft-deleted) clusters
// that reference the given kubeconfig.
//
// GORM's default scope honors models.Cluster.DeletedAt (gorm.DeletedAt with
// `gorm:"index"`), so soft-deleted rows are filtered out automatically.
func CountByKubeconfigID(ctx context.Context, db *gorm.DB, kubeconfigID uint64) (int64, error) {
	var n int64
	err := db.WithContext(ctx).
		Model(&models.Cluster{}).
		Where("kubeconfig_id = ?", kubeconfigID).
		Count(&n).Error
	return n, err
}

// DetachDeletedByKubeconfigID clears only historical references. Call after
// locking the credential and checking live references in the same transaction.
func DetachDeletedByKubeconfigID(ctx context.Context, tx *gorm.DB, kubeconfigID uint64) error {
	return tx.WithContext(ctx).Unscoped().Model(&models.Cluster{}).
		Where("kubeconfig_id = ? AND deleted_at IS NOT NULL", kubeconfigID).
		Update("kubeconfig_id", nil).Error
}
