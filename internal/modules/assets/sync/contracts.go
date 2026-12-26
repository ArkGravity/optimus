package sync

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

type Scope = account.Scope

// Unit describes one authoritative provider-native collection boundary.
type Unit struct {
	Key, ResourceType, LocationType, Location, Region, Zone string
	Scope                                                   Scope
	Budget                                                  time.Duration
	// Attempt and SweepAt are the DB token and DB sweep time returned when the
	// unit's run was admitted; publishers use SweepAt as their sweep start.
	Attempt int64
	SweepAt time.Time
}

type Plan struct {
	Units             []Unit
	ExternalAccountID string
}

type Stats struct{ Seen, SoftDeleted int64 }

// ErrIdentityVerification marks a failed fresh-key identity check. The engine
// stops the account rather than trying additional units with unverified keys.
var ErrIdentityVerification = errors.New("provider identity verification failed")

// SafeWarning reports a degraded but publishable unit. Every field is
// payload-free: Code is a fixed business code, NativeCode a filtered provider
// error code and Site a build-time constant naming the degraded read.
type SafeWarning struct{ Code, NativeCode, Site string }

// Snapshot is constructed by internal provider adapters after all pages succeed.
// Publish captures typed native rows, never SDK clients or response objects.
// Warnings are logged by the engine only after Publish commits.
type Snapshot struct {
	Complete bool
	Publish  func(context.Context, *gorm.DB) (Stats, error)
	Warnings []SafeWarning
	// Attempt and SweepAt are copied from the fetched Unit; the publish fence
	// rejects a snapshot whose values differ from its run row.
	Attempt int64
	SweepAt time.Time
}

type Provider interface {
	Name() string
	Plan(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error)
	Fetch(context.Context, Unit, *credentials.CloudKey) (Snapshot, error)
}
