package datapolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"gorm.io/datatypes"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
)

// Limits mirrored from the asset_access_policies CHECKs (migration 00025).
const (
	maxNameLen        = 128
	maxDescriptionLen = 512
	maxRegions        = 50
	maxRegionLen      = 128
	maxPatternLen     = 128
	maxTagPairs       = 10
	maxTagPresent     = 10
	maxTagLen         = 128
)

const (
	kindResourceRead  = "resource_read"
	kindAccountAction = "account_action"
	modeOne           = "one"
	modeAll           = "all"
)

var (
	validFamilies     = []string{"database", "firewall", "instance", "network"}
	conditionFamilies = []string{"database", "instance"}
	validActions      = []string{"operate", "manage"}
)

// maxBodyBytes caps a policy request body; a longer body fails to decode.
const maxBodyBytes = 1 << 20

func invalidBody() error {
	return apperr.New(apperr.CodeValidation, "common.validation", "invalid request body")
}

// decodeInput strictly decodes a create, update or preview body: one JSON
// object, no unknown fields (a typo such as "region" must not silently drop a
// restriction), no trailing data, and tag_exact values that are JSON strings
// (null or numbers are rejected; "" is a legitimate value).
func decodeInput(r io.Reader) (PolicyInput, error) {
	var aux struct {
		PolicyInput
		// Shadows PolicyInput.TagExact so each value can be type-checked.
		TagExact map[string]json.RawMessage `json:"tag_exact"`
	}
	dec := json.NewDecoder(io.LimitReader(r, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&aux); err != nil {
		return PolicyInput{}, invalidBody()
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return PolicyInput{}, invalidBody()
	}
	in := aux.PolicyInput
	in.TagExact = nil
	if aux.TagExact != nil {
		in.TagExact = make(map[string]string, len(aux.TagExact))
		for k, raw := range aux.TagExact {
			raw = bytes.TrimSpace(raw)
			var v string
			if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &v) != nil {
				return PolicyInput{}, invalid("tag_exact_invalid", "exact tag values must be strings")
			}
			in.TagExact[k] = v
		}
	}
	return in, nil
}

// validID reports whether id fits the BIGINT columns.
func validID(id uint64) bool { return id <= math.MaxInt64 }

// normalized is a validated input in storage form. policy has no ID,
// CreatedBy or timestamps.
type normalized struct {
	policy      models.AssetAccessPolicy
	subjectType string
	subjectID   uint64
}

func invalid(key, msg string) error {
	return apperr.New(apperr.CodeValidation, "data_policy."+key, msg)
}

// cleanText reports whether s is valid UTF-8 without NUL bytes (PostgreSQL
// text cannot store NUL) and at most maxLen characters.
func cleanText(s string, maxLen int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= maxLen
}

// cleanList validates every element (non-empty, clean, at most maxLen
// characters), then returns the elements deduplicated and sorted in byte
// order. The result is never nil, matching the NOT NULL '{}' columns.
func cleanList(in []string, maxLen int) (models.StringArray, bool) {
	out := make(models.StringArray, 0, len(in))
	for _, s := range in {
		if s == "" || !cleanText(s, maxLen) {
			return nil, false
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out), true
}

// validate checks in against every schema CHECK and limit and returns it in
// storage form. Families, regions and present-tag keys are deduplicated and
// sorted. When saving is false (preview) the subject and the all-accounts
// confirmation are not required. Account liveness and enabled regions are
// checked by the service against the locked account row (checkRegions).
func validate(in PolicyInput, saving bool) (*normalized, error) {
	n := &normalized{}
	p := &n.policy

	name := strings.TrimSpace(in.Name)
	if saving && name == "" {
		return nil, invalid("name_required", "name is required")
	}
	if !cleanText(name, maxNameLen) {
		return nil, invalid("name_invalid", "name is invalid or too long")
	}
	if !cleanText(in.Description, maxDescriptionLen) {
		return nil, invalid("description_invalid", "description is invalid or too long")
	}
	p.Name, p.Description = name, in.Description

	if saving || in.SubjectType != "" || in.SubjectID != 0 {
		if in.SubjectID == 0 {
			return nil, invalid("subject_required", "subject is required")
		}
		if !validID(in.SubjectID) {
			return nil, invalid("subject_invalid_id", "subject ID is out of range")
		}
		id := in.SubjectID
		switch in.SubjectType {
		case SubjectUser:
			p.UserID = &id
		case SubjectGroup:
			p.GroupID = &id
		case SubjectRole:
			p.RoleID = &id
		default:
			return nil, invalid("subject_type_invalid", "subject type must be user, group or role")
		}
		n.subjectType, n.subjectID = in.SubjectType, id
	}

	switch in.AccountMode {
	case modeOne:
		if in.CloudAccountID == nil || *in.CloudAccountID == 0 {
			return nil, invalid("account_required", "a cloud account is required")
		}
		if !validID(*in.CloudAccountID) {
			return nil, invalid("account_invalid_id", "cloud account ID is out of range")
		}
		id := *in.CloudAccountID
		p.CloudAccountID = &id
	case modeAll:
		if in.CloudAccountID != nil {
			return nil, invalid("account_conflict", "an all-accounts policy names no account")
		}
		if saving && !in.ConfirmAllAccounts {
			return nil, invalid("confirm_all_accounts", "all accounts, including future accounts, must be confirmed")
		}
	default:
		return nil, invalid("account_mode_invalid", "account mode must be one or all")
	}
	p.AccountMode = in.AccountMode

	families, ok := cleanList(in.Families, 16)
	if !ok {
		return nil, invalid("families_invalid", "families are invalid")
	}
	regions, ok := cleanList(in.Regions, maxRegionLen)
	if !ok || len(regions) > maxRegions {
		return nil, invalid("regions_invalid", "regions are invalid or too many")
	}
	tagPresent, ok := cleanList(in.TagPresent, maxTagLen)
	if !ok || len(tagPresent) > maxTagPresent {
		return nil, invalid("tag_present_invalid", "present tag keys are invalid or too many")
	}
	if !cleanText(in.NamePattern, maxPatternLen) {
		return nil, invalid("name_pattern_invalid", "name pattern is invalid or too long")
	}
	if len(in.TagExact) > maxTagPairs {
		return nil, invalid("tag_exact_invalid", "too many exact tags")
	}
	for k, v := range in.TagExact {
		if k == "" || !cleanText(k, maxTagLen) || !cleanText(v, maxTagLen) {
			return nil, invalid("tag_exact_invalid", "exact tags are invalid or too long")
		}
	}
	hasConditions := len(regions) > 0 || in.NamePattern != "" || len(in.TagExact) > 0 || len(tagPresent) > 0

	switch in.Kind {
	case kindResourceRead:
		if in.Action != "" {
			return nil, invalid("action_not_allowed", "a resource read policy has no action")
		}
		if len(families) == 0 {
			return nil, invalid("families_required", "at least one family is required")
		}
		for _, f := range families {
			if !slices.Contains(validFamilies, f) {
				return nil, invalid("families_invalid", "families are invalid")
			}
		}
		if hasConditions {
			for _, f := range families {
				if !slices.Contains(conditionFamilies, f) {
					return nil, invalid("conditions_not_allowed", "conditions are allowed only for instance and database")
				}
			}
		}
		if len(regions) > 0 && in.AccountMode != modeOne {
			return nil, invalid("regions_need_account", "region conditions require a single account")
		}
	case kindAccountAction:
		if !slices.Contains(validActions, in.Action) {
			return nil, invalid("action_invalid", "action must be operate or manage")
		}
		if len(families) > 0 || hasConditions {
			return nil, invalid("action_with_read_fields", "an account action policy has no families or conditions")
		}
		action := in.Action
		p.Action = &action
	default:
		return nil, invalid("kind_invalid", "kind must be resource_read or account_action")
	}
	p.Kind = in.Kind

	p.Families, p.Regions, p.TagPresent = families, regions, tagPresent
	if in.NamePattern != "" {
		pattern := in.NamePattern
		p.NamePattern = &pattern
	}
	tags := in.TagExact
	if tags == nil {
		tags = map[string]string{}
	}
	raw, err := json.Marshal(tags)
	if err != nil {
		return nil, invalid("tag_exact_invalid", "exact tags are invalid")
	}
	p.TagExact = datatypes.JSON(raw)
	return n, nil
}

// checkRegions requires every region to be enabled on the target account.
func checkRegions(regions, enabled []string) error {
	for _, r := range regions {
		if !slices.Contains(enabled, r) {
			return invalid("region_not_enabled", "a region is not enabled on the account")
		}
	}
	return nil
}
