// Package scope resolves a user's asset data grants and compiles them into SQL
// predicates. Every policy is evaluated alone: grants are never merged, and a
// zero Grants value denies everything. Only System() is unrestricted.
package scope

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
)

// Family is a policy resource family.
type Family string

const (
	FamilyInstance Family = "instance"
	FamilyNetwork  Family = "network"
	FamilyFirewall Family = "firewall"
	FamilyDatabase Family = "database"
)

// familiesSorted lists every family in byte order, the canonical storage order.
var familiesSorted = []Family{FamilyDatabase, FamilyFirewall, FamilyInstance, FamilyNetwork}

// conditionFamilies are the only families that may carry conditions.
var conditionFamilies = map[Family]bool{FamilyInstance: true, FamilyDatabase: true}

// publicFamilies lists the public resource families of each policy family.
var publicFamilies = map[Family][]string{
	FamilyInstance: {"instance"},
	FamilyNetwork:  {"vpc", "subnet"},
	FamilyFirewall: {"firewall"},
	FamilyDatabase: {"database"},
}

// taglessProviders derives, from the resource tag capability table, the
// providers whose rows of every public family in f carry no collected tags. A
// tag condition never matches such rows. Byte order.
func taglessProviders(f Family) []string {
	var out []string
	for _, p := range resource.TagProviders() {
		supported := false
		for _, pub := range publicFamilies[f] {
			if resource.Capability(p, pub) == resource.TagSupported {
				supported = true
			}
		}
		if !supported {
			out = append(out, p)
		}
	}
	return out
}

// evidenceProviders derives the providers whose rows in f match a tag
// condition only when tags_observed_at is set. Byte order.
func evidenceProviders(f Family) []string {
	var out []string
	for _, p := range resource.TagProviders() {
		for _, pub := range publicFamilies[f] {
			if resource.RequiresEvidence(p, pub) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// FamilyOf maps a public resource family name to its policy family.
func FamilyOf(public string) (Family, bool) {
	switch public {
	case "instance":
		return FamilyInstance, true
	case "vpc", "subnet":
		return FamilyNetwork, true
	case "firewall":
		return FamilyFirewall, true
	case "database":
		return FamilyDatabase, true
	}
	return "", false
}

func validFamily(f Family) bool {
	return slices.Contains(familiesSorted, f)
}

// Action is an account action a grant may allow.
type Action string

const (
	ActionOperate Action = "operate" // manual sync
	ActionManage  Action = "manage"  // operate + edit + delete
)

// ReadGrant is one resource_read policy.
type ReadGrant struct {
	PolicyID    uint64
	AllAccounts bool
	AccountID   uint64
	Families    []Family
	Regions     []string
	NamePattern string
	TagExact    map[string]string
	TagPresent  []string
}

func (r ReadGrant) hasFamily(f Family) bool { return slices.Contains(r.Families, f) }

func (r ReadGrant) hasTagConditions() bool { return len(r.TagExact) > 0 || len(r.TagPresent) > 0 }

func (r ReadGrant) hasConditions() bool {
	return len(r.Regions) > 0 || r.NamePattern != "" || r.hasTagConditions()
}

func (r ReadGrant) coversAccount(accountID uint64) bool {
	return r.AllAccounts || (accountID != 0 && r.AccountID == accountID)
}

// wholeAccount reports whether the grant reads all four families without
// conditions.
func (r ReadGrant) wholeAccount() bool {
	if r.hasConditions() {
		return false
	}
	for _, f := range familiesSorted {
		if !r.hasFamily(f) {
			return false
		}
	}
	return true
}

// ActionGrant is one account_action policy.
type ActionGrant struct {
	PolicyID    uint64
	AllAccounts bool
	AccountID   uint64
	Action      Action
}

func (a ActionGrant) coversAccount(accountID uint64) bool {
	return a.AllAccounts || (accountID != 0 && a.AccountID == accountID)
}

// Grants is a user's effective data scope. The zero value denies everything.
type Grants struct {
	Read    []ReadGrant
	Actions []ActionGrant
	system  bool
}

// System returns the explicit unrestricted scope for non-HTTP callers (sync,
// cron, integrity checks).
func System() Grants { return Grants{system: true} }

// Columns names the projection columns a predicate references.
type Columns struct {
	Account, Region, Name, Tags, Provider, TagsObservedAt string
}

// DefaultColumns matches the unified asset projection.
var DefaultColumns = Columns{"cloud_account_id", "region", "name", "tags", "provider", "tags_observed_at"}

// Predicate compiles the read scope for a family against DefaultColumns.
func (g Grants) Predicate(f Family) (string, []any) {
	return g.PredicateCols(f, DefaultColumns)
}

// PredicateCols compiles the read scope for a family into a SQL boolean
// expression: FALSE when no grant covers the family, TRUE for System() or an
// all-accounts grant without conditions, else a parenthesised OR of per-grant
// ANDs.
func (g Grants) PredicateCols(f Family, c Columns) (string, []any) {
	if g.system {
		return "TRUE", nil
	}
	var matching []ReadGrant
	for _, r := range g.Read {
		if r.hasFamily(f) {
			if r.AllAccounts && !r.hasConditions() {
				return "TRUE", nil
			}
			matching = append(matching, r)
		}
	}
	var branches []string
	var args []any
	for _, r := range matching {
		sql, a, ok := branch(r, f, c)
		if !ok {
			continue
		}
		branches = append(branches, sql)
		args = append(args, a...)
	}
	if len(branches) == 0 {
		return "FALSE", nil
	}
	return "(" + strings.Join(branches, " OR ") + ")", args
}

// branch compiles one grant. ok is false when the grant can match no row
// (fail closed), in which case it is omitted from the OR.
func branch(r ReadGrant, f Family, c Columns) (string, []any, bool) {
	var parts []string
	var args []any
	if !r.AllAccounts {
		if r.AccountID == 0 || c.Account == "" {
			return "", nil, false
		}
		parts = append(parts, c.Account+" = ?")
		args = append(args, r.AccountID)
	}
	if len(r.Regions) > 0 {
		// Global rows carry an empty region and never match a region list,
		// so empty entries are dropped; a list of only empty entries matches
		// nothing.
		regions := make(models.StringArray, 0, len(r.Regions))
		for _, reg := range r.Regions {
			if reg != "" {
				regions = append(regions, reg)
			}
		}
		if len(regions) == 0 || c.Region == "" {
			return "", nil, false
		}
		parts = append(parts, c.Region+" = ANY(?::text[])")
		args = append(args, regions)
	}
	if r.NamePattern != "" {
		if c.Name == "" {
			return "", nil, false
		}
		parts = append(parts, c.Name+` ILIKE ? ESCAPE '\'`)
		args = append(args, globToLike(r.NamePattern))
	}
	if r.hasTagConditions() {
		if c.Tags == "" {
			return "", nil, false
		}
		if len(r.TagExact) > 0 {
			raw, err := json.Marshal(r.TagExact)
			if err != nil {
				return "", nil, false
			}
			parts = append(parts, c.Tags+" @> ?::jsonb")
			args = append(args, string(raw))
		}
		for _, k := range r.TagPresent {
			parts = append(parts, "jsonb_exists("+c.Tags+", ?)")
			args = append(args, k)
		}
		if tagless := taglessProviders(f); len(tagless) > 0 {
			if c.Provider == "" {
				return "", nil, false
			}
			parts = append(parts, c.Provider+" <> ALL(?::text[])")
			args = append(args, models.StringArray(tagless))
		}
		// Provider names come from the static capability table, never from
		// request input, so they are inlined as literals.
		for _, p := range evidenceProviders(f) {
			if c.Provider == "" || c.TagsObservedAt == "" {
				return "", nil, false
			}
			parts = append(parts, "("+c.Provider+" <> '"+p+"' OR "+c.TagsObservedAt+" IS NOT NULL)")
		}
	}
	if len(parts) == 0 {
		// Unreachable: an all-accounts grant without conditions returns TRUE
		// earlier. Fail closed rather than emit an empty branch.
		return "", nil, false
	}
	return "(" + strings.Join(parts, " AND ") + ")", args, true
}

// globToLike turns a `*`-only glob into an ILIKE pattern with ESCAPE '\'.
func globToLike(glob string) string {
	s := strings.ReplaceAll(glob, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return strings.ReplaceAll(s, `*`, `%`)
}

// idPredicate renders col IN (...) for a sorted, duplicate-free ID set.
func idPredicate(col string, all bool, ids map[uint64]struct{}) (string, []any) {
	if all {
		return "TRUE", nil
	}
	if len(ids) == 0 {
		return "FALSE", nil
	}
	sorted := make([]uint64, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	args := make([]any, len(sorted))
	marks := make([]string, len(sorted))
	for i, id := range sorted {
		args[i] = id
		marks[i] = "?"
	}
	return col + " IN (" + strings.Join(marks, ", ") + ")", args
}

// AccountVisiblePredicate matches accounts covered by any read or action grant.
func (g Grants) AccountVisiblePredicate(col string) (string, []any) {
	ids := map[uint64]struct{}{}
	all := g.system
	for _, r := range g.Read {
		if r.AllAccounts {
			all = true
		} else if r.AccountID != 0 {
			ids[r.AccountID] = struct{}{}
		}
	}
	for _, a := range g.Actions {
		if a.AllAccounts {
			all = true
		} else if a.AccountID != 0 {
			ids[a.AccountID] = struct{}{}
		}
	}
	return idPredicate(col, all, ids)
}

// ReadAccountPredicate matches accounts covered by any read grant. Action
// grants never count: an account action does not imply data read.
func (g Grants) ReadAccountPredicate(col string) (string, []any) {
	ids := map[uint64]struct{}{}
	all := g.system
	for _, r := range g.Read {
		if r.AllAccounts {
			all = true
		} else if r.AccountID != 0 {
			ids[r.AccountID] = struct{}{}
		}
	}
	return idPredicate(col, all, ids)
}

// WholeAccountReadPredicate matches accounts covered by a single read grant
// with all four families and no conditions.
func (g Grants) WholeAccountReadPredicate(col string) (string, []any) {
	ids := map[uint64]struct{}{}
	all := g.system
	for _, r := range g.Read {
		if !r.wholeAccount() {
			continue
		}
		if r.AllAccounts {
			all = true
		} else if r.AccountID != 0 {
			ids[r.AccountID] = struct{}{}
		}
	}
	return idPredicate(col, all, ids)
}

// WholeAccountRead reports whether one grant reads the whole account.
func (g Grants) WholeAccountRead(accountID uint64) bool {
	if g.system {
		return true
	}
	for _, r := range g.Read {
		if r.wholeAccount() && r.coversAccount(accountID) {
			return true
		}
	}
	return false
}

// ReadsAccountDetail reports whether g may read the account's detail and its
// identifiers (external account ID, project ID, resource owner IDs): one
// whole-account read grant or manage on the account.
func (g Grants) ReadsAccountDetail(accountID uint64) bool {
	return g.WholeAccountRead(accountID) || g.Can(ActionManage, accountID)
}

// AccountDetailPredicate matches the accounts for which ReadsAccountDetail
// holds. It returns "TRUE" or "FALSE" when the answer does not depend on col.
func (g Grants) AccountDetailPredicate(col string) (string, []any) {
	whole, wholeArgs := g.WholeAccountReadPredicate(col)
	manage, manageArgs := g.ActionPredicate(col, ActionManage)
	switch {
	case whole == "TRUE" || manage == "TRUE":
		return "TRUE", nil
	case whole == "FALSE":
		return manage, manageArgs
	case manage == "FALSE":
		return whole, wholeArgs
	}
	return "(" + whole + " OR " + manage + ")", append(append([]any{}, wholeArgs...), manageArgs...)
}

// CanSeeAccount reports whether any read or action grant covers the account.
func (g Grants) CanSeeAccount(accountID uint64) bool {
	if g.system {
		return true
	}
	for _, r := range g.Read {
		if r.coversAccount(accountID) {
			return true
		}
	}
	for _, a := range g.Actions {
		if a.coversAccount(accountID) {
			return true
		}
	}
	return false
}

// Can reports whether an action grant allows a on the account. manage implies
// operate.
func (g Grants) Can(a Action, accountID uint64) bool {
	if g.system {
		return true
	}
	for _, ag := range g.Actions {
		if !ag.coversAccount(accountID) {
			continue
		}
		if ag.Action == a || (ag.Action == ActionManage && a == ActionOperate) {
			return true
		}
	}
	return false
}

// ActionPredicate matches accounts on which an action grant allows a, with the
// same semantics as Can (manage implies operate).
func (g Grants) ActionPredicate(col string, a Action) (string, []any) {
	ids := map[uint64]struct{}{}
	all := g.system
	for _, ag := range g.Actions {
		if ag.Action != a && !(ag.Action == ActionManage && a == ActionOperate) {
			continue
		}
		if ag.AllAccounts {
			all = true
		} else if ag.AccountID != 0 {
			ids[ag.AccountID] = struct{}{}
		}
	}
	return idPredicate(col, all, ids)
}

// CanCreateAccount reports whether the scope holds manage on all accounts.
func (g Grants) CanCreateAccount() bool {
	if g.system {
		return true
	}
	for _, ag := range g.Actions {
		if ag.AllAccounts && ag.Action == ActionManage {
			return true
		}
	}
	return false
}

// HasRead reports whether the scope holds any read grant.
func (g Grants) HasRead() bool { return g.system || len(g.Read) > 0 }

// ReadFamilies returns the families any read grant covers, in byte order.
func (g Grants) ReadFamilies() []Family {
	if g.system {
		return slices.Clone(familiesSorted)
	}
	var out []Family
	for _, f := range familiesSorted {
		for _, r := range g.Read {
			if r.hasFamily(f) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}
