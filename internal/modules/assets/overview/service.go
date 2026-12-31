package overview

import (
	"context"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

// countsMode is how the response carries counts and tag gaps: "inline" in
// the response itself, or "separate" (null here, read per family).
const countsMode = "inline"

// Deps are the reads the overview composes. Every read runs on the
// transaction and as_of that Snapshot yields.
type Deps struct {
	Snapshot interface {
		ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error
	}
	Counts interface {
		OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]query.FamilyRegionCount, error)
		OverviewFamilyCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, provider string) ([]query.FamilyRegionCount, error)
	}
	Accounts interface {
		ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error)
	}
	Rounds interface {
		RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*runs.RoundSummary, error)
	}
	History interface {
		RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes history.CallerCodes, asOf time.Time, provider string) (history.RecentChanges, error)
		FactsTx(ctx context.Context, tx *gorm.DB, cfg history.FactsConfig, asOf time.Time) (history.HistoryFacts, error)
	}
	Facts history.FactsConfig
}

// Service reads the overview. Reads write no audit rows.
type Service struct{ d Deps }

func NewService(d Deps) *Service { return &Service{d: d} }

// Get reads every tile in one read-only REPEATABLE READ transaction with one
// as_of. The provider is validated before the transaction opens and narrows
// every tile; the caller's grants are read once from ctx.
func (s *Service) Get(ctx context.Context, q Query, codes history.CallerCodes) (*Response, error) {
	provider := ""
	if q.Provider != nil {
		switch *q.Provider {
		case "aws", "aliyun", "gcp":
			provider = *q.Provider
		default:
			return nil, apperr.New(apperr.CodeValidation, "common.validation", "invalid asset provider")
		}
	}
	g := scope.FromContext(ctx)
	var resp *Response
	err := s.d.Snapshot.ReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		accounts, err := s.d.Accounts.ReadAccountsTx(ctx, tx, g, provider)
		if err != nil {
			return err
		}
		rows, err := s.d.Counts.OverviewCountsTx(ctx, tx, g, provider)
		if err != nil {
			return err
		}
		sync, err := s.syncTile(ctx, tx, g, codes, asOf, provider)
		if err != nil {
			return err
		}
		recent, err := s.d.History.RecentTx(ctx, tx, g, codes, asOf, provider)
		if err != nil {
			return err
		}
		facts, err := s.d.History.FactsTx(ctx, tx, s.d.Facts, asOf)
		if err != nil {
			return err
		}
		counts, gaps := toTiles(rows)
		resp = &Response{
			AsOf:          history.Instant(asOf),
			CountsMode:    countsMode,
			Accounts:      AccountsTile{InReadScope: accounts},
			Counts:        counts,
			TagGaps:       gaps,
			Sync:          sync,
			RecentChanges: recent,
			History:       facts,
		}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return resp, nil
}

// syncTile is nil without both codes. The summary runs only with both codes
// and a whole-account predicate other than FALSE; zero whole-read accounts
// give {0, nil}.
func (s *Service) syncTile(ctx context.Context, tx *gorm.DB, g scope.Grants, codes history.CallerCodes, asOf time.Time, provider string) (*SyncTile, error) {
	if !codes.SyncRead || !codes.ResourceRead {
		return nil, nil
	}
	if whole, _ := g.WholeAccountReadPredicate("a.id"); whole == "FALSE" {
		return &SyncTile{}, nil
	}
	summary, err := s.d.Rounds.RoundSummaryTx(ctx, tx, g, asOf, provider)
	if err != nil {
		return nil, err
	}
	if summary == nil || summary.Accounts == 0 {
		return &SyncTile{}, nil
	}
	return &SyncTile{WholeAccountAccounts: summary.Accounts, Summary: summary}, nil
}

// toTiles maps the scoped family counts to the counts tile and one tag-gap
// row per (family, provider), summed over regions in the input order.
// Unknown and Untagged are kept only for pairs whose tag capability is
// supported.
func toTiles(rows []query.FamilyRegionCount) ([]CountRow, []TagGapRow) {
	counts := make([]CountRow, 0, len(rows))
	gaps := []TagGapRow{}
	index := map[[2]string]int{}
	for _, r := range rows {
		counts = append(counts, CountRow{Family: r.Family, Provider: r.Provider, Region: r.Region, Live: r.Live})
		key := [2]string{r.Family, r.Provider}
		i, seen := index[key]
		if !seen {
			i = len(gaps)
			index[key] = i
			capability := resource.Capability(r.Provider, r.Family)
			gap := TagGapRow{Family: r.Family, Provider: r.Provider, Capability: string(capability)}
			if capability == resource.TagSupported {
				gap.Unknown, gap.Untagged = new(int64), new(int64)
			}
			gaps = append(gaps, gap)
		}
		gap := &gaps[i]
		gap.Live += r.Live
		if gap.Unknown != nil {
			*gap.Unknown += r.Unknown
			*gap.Untagged += r.Untagged
		}
	}
	return counts, gaps
}

// mapError keeps typed validation errors and turns every other failure into
// a generic database error; the cause is kept for logs and never reaches
// the response.
func mapError(err error) error {
	if be, ok := apperr.AsBiz(err); ok && be.Code == apperr.CodeValidation {
		return be
	}
	return apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
}
