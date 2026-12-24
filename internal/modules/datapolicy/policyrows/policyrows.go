// Package policyrows deletes the asset access policies that reference a
// parent row (cloud account, user, user group or role) being deleted. It is a
// leaf package so the account, user, role and user-group repositories share
// one lock order without importing the datapolicy module.
package policyrows

import (
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// Column names the policy column that references the deleted parent.
type Column string

const (
	ByAccount Column = "cloud_account_id"
	ByUser    Column = "user_id"
	ByGroup   Column = "group_id"
	ByRole    Column = "role_id"
)

func (c Column) valid() bool {
	switch c {
	case ByAccount, ByUser, ByGroup, ByRole:
		return true
	}
	return false
}

// DeleteTx locks the policies whose column equals id FOR UPDATE in ascending
// ID order, then deletes the locked rows and returns their IDs ascending.
// The caller must already hold the parent row lock, so no new matching
// policy can appear. Every cascade (account deletion and subject deletion)
// takes policy row locks in the same order, so two cascades over
// overlapping policies wait on each other instead of deadlocking; rows the
// other cascade deleted while this one waited are skipped.
func DeleteTx(tx *gorm.DB, col Column, id uint64) ([]uint64, error) {
	if !col.valid() {
		return nil, gorm.ErrInvalidField
	}
	locked := []uint64{}
	if err := tx.Raw(`SELECT id FROM asset_access_policies WHERE `+string(col)+` = ? ORDER BY id FOR UPDATE`, id).
		Scan(&locked).Error; err != nil {
		return nil, err
	}
	if len(locked) == 0 {
		return []uint64{}, nil
	}
	// The locked IDs travel as one bigint[] literal: a slice would expand to
	// one bind parameter per ID and overflow the protocol's 65,535 limit.
	deleted := []uint64{}
	if err := tx.Raw(`DELETE FROM asset_access_policies WHERE id = ANY(?::bigint[]) AND `+string(col)+` = ? RETURNING id`,
		bigintArray(locked), id).Scan(&deleted).Error; err != nil {
		return nil, err
	}
	slices.Sort(deleted)
	return deleted, nil
}

// bigintArray renders ids as a PostgreSQL array literal, e.g. {1,2,3}.
func bigintArray(ids []uint64) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(id, 10))
	}
	b.WriteByte('}')
	return b.String()
}
