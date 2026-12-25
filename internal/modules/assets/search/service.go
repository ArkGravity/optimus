package search

import (
	"context"
	"net/netip"
	"strings"
	"unicode/utf8"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

const (
	defaultPage = 1
	defaultSize = 10
	maxSize     = 50
	maxQRunes   = 128
)

var families = map[string]bool{"instance": true, "vpc": true, "subnet": true, "firewall": true, "database": true}

type repository interface {
	Search(context.Context, scope.Grants, query.SearchCriteria) ([]query.SearchRow, int64, error)
}

type Service struct{ repo repository }

func NewService(repo repository) *Service { return &Service{repo: repo} }

// Search validates the request, resolves its primary criterion and reads one
// page of one family within g.
func (s *Service) Search(ctx context.Context, g scope.Grants, q SearchQuery) (*SearchResponse, error) {
	c, err := criteria(q)
	if err != nil {
		return nil, err
	}
	items, total, err := s.repo.Search(ctx, g, c)
	if err != nil {
		if be, ok := apperr.AsBiz(err); ok {
			return nil, be
		}
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	if items == nil {
		items = []query.SearchRow{}
	}
	return &SearchResponse{Items: items, Total: total, Match: c.Match}, nil
}

func validationError(message string) error {
	return apperr.New(apperr.CodeValidation, "common.validation", message)
}

// ResolveQuery resolves a non-empty, trimmed q. In auto mode ("" or "auto")
// the order is: a full provider:family:id asset key, an IP address, a
// canonical CIDR prefix (host bits set is refused), a single "k=v" tag pair,
// else text. Bare numbers are text. "text" mode skips detection.
func ResolveQuery(q, mode, family string) (query.SearchCriteria, error) {
	c := query.SearchCriteria{Family: family}
	if utf8.RuneCountInString(q) > maxQRunes {
		return c, validationError("q must be at most 128 characters")
	}
	switch mode {
	case "", "auto":
	case "text":
		c.Match, c.Text = query.MatchText, q
		return c, nil
	default:
		return c, validationError("invalid q_mode")
	}
	if parts := strings.Split(q, ":"); len(parts) == 3 && families[parts[1]] {
		if key, err := resource.ParseAssetKey(q, parts[1]); err == nil {
			c.Match = query.MatchAssetKey
			// Another family's key matches nothing here.
			if key.Family == family {
				c.KeyProvider, c.KeyID = key.Provider, key.ID
			}
			return c, nil
		}
	}
	if addr, err := netip.ParseAddr(q); err == nil {
		if addr.Zone() == "" {
			c.Match, c.IP = query.MatchIP, addr.Unmap().String()
			return c, nil
		}
	} else if prefix, err := netip.ParsePrefix(q); err == nil {
		if prefix.Masked() != prefix {
			return c, validationError("CIDR has host bits set")
		}
		c.Match, c.CIDR = query.MatchCIDR, unmapPrefix(prefix).String()
		return c, nil
	}
	if strings.Count(q, "=") == 1 {
		k, v, _ := strings.Cut(q, "=")
		if k = strings.TrimSpace(k); k != "" {
			c.Match, c.TagPairKey, c.TagPairValue = query.MatchTagPair, k, strings.TrimSpace(v)
			return c, nil
		}
	}
	c.Match, c.Text = query.MatchText, q
	return c, nil
}

// unmapPrefix rewrites an IPv4-mapped IPv6 prefix (within ::ffff:0:0/96) as
// the IPv4 prefix it covers, since stored addresses are unmapped like IP
// inputs. Other prefixes are returned unchanged.
func unmapPrefix(prefix netip.Prefix) netip.Prefix {
	if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
	}
	return prefix
}

// criteria validates a request: a known family, at most one of q, ip and
// cidr (a whitespace-only q is absent), q_mode only with q, tag_key when no
// primary criterion is given, and the shared filter rules.
func criteria(in SearchQuery) (query.SearchCriteria, error) {
	family := strings.TrimSpace(in.Family)
	if !families[family] {
		return query.SearchCriteria{}, validationError("family must be one of instance, vpc, subnet, firewall, database")
	}
	q, ip, cidr, mode := strings.TrimSpace(in.Q), strings.TrimSpace(in.IP), strings.TrimSpace(in.CIDR), strings.TrimSpace(in.QMode)
	primaries := 0
	for _, v := range []string{q, ip, cidr} {
		if v != "" {
			primaries++
		}
	}
	if primaries > 1 {
		return query.SearchCriteria{}, validationError("at most one of q, ip and cidr")
	}
	if mode != "" && q == "" {
		return query.SearchCriteria{}, validationError("q_mode requires q")
	}
	page, size := in.Page, in.Size
	if page == 0 {
		page = defaultPage
	}
	if size == 0 {
		size = defaultSize
	}
	if page < 1 || size < 1 || size > maxSize {
		return query.SearchCriteria{}, validationError("page must be positive and size must be between 1 and 50")
	}
	filter := query.Filter{
		Provider:  strings.TrimSpace(in.Provider),
		AccountID: in.AccountID,
		ProjectID: strings.TrimSpace(in.ProjectID),
		Region:    strings.TrimSpace(in.Region),
		TagKey:    strings.TrimSpace(in.TagKey),
		TagOp:     strings.TrimSpace(in.TagOp),
		TagValue:  strings.TrimSpace(in.TagValue),
		Page:      page,
		Size:      size,
	}
	if err := filter.Validate(); err != nil {
		return query.SearchCriteria{}, err
	}
	var c query.SearchCriteria
	switch {
	case q != "":
		var err error
		if c, err = ResolveQuery(q, mode, family); err != nil {
			return query.SearchCriteria{}, err
		}
	case ip != "":
		addr, err := netip.ParseAddr(ip)
		if err != nil || addr.Zone() != "" {
			return query.SearchCriteria{}, validationError("invalid IP address")
		}
		c = query.SearchCriteria{Family: family, Match: query.MatchIP, IP: addr.Unmap().String()}
	case cidr != "":
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return query.SearchCriteria{}, validationError("invalid CIDR")
		}
		if prefix.Masked() != prefix {
			return query.SearchCriteria{}, validationError("CIDR has host bits set")
		}
		c = query.SearchCriteria{Family: family, Match: query.MatchCIDR, CIDR: unmapPrefix(prefix).String()}
	default:
		if filter.TagKey == "" {
			return query.SearchCriteria{}, validationError("q, ip, cidr or tag_key is required")
		}
		c = query.SearchCriteria{Family: family, Match: query.MatchFilters}
	}
	c.Filter = filter
	return c, nil
}
