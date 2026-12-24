package query

import (
	"errors"
	"strings"
	"testing"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

// TestFilterValidateTagOp covers the tag operator value rules. Absent tag_op
// keeps the legacy rules: any value (including a long one) with a key.
func TestFilterValidateTagOp(t *testing.T) {
	base := func(key, op, value string) Filter {
		return Filter{Page: 1, Size: 20, TagKey: key, TagOp: op, TagValue: value}
	}
	long := strings.Repeat("值", 512)
	for _, test := range []struct {
		name   string
		filter Filter
		ok     bool
	}{
		{"legacy key only", base("env", "", ""), true},
		{"legacy key and value", base("env", "", "prod"), true},
		{"legacy multibyte", base("环境", "", "生产"), true},
		{"legacy long value", base("env", "", long), true},
		{"legacy value without key", base("", "", "prod"), false},
		{"unknown op", base("env", "bogus", ""), false},
		{"op without key", base("", "exists", ""), false},
		{"exists", base("env", "exists", ""), true},
		{"exists with value", base("env", "exists", "prod"), false},
		{"equals", base("env", "equals", "prod"), true},
		{"equals without value", base("env", "equals", ""), false},
		{"equals blank value", base("env", "equals", "  "), false},
		{"empty", base("env", "empty", ""), true},
		{"empty with value", base("env", "empty", "x"), false},
		{"missing", base("env", "missing", ""), true},
		{"missing with value", base("env", "missing", "x"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.filter.Validate()
			if test.ok {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			var biz *apperr.BizError
			if !errors.As(err, &biz) || biz.Code != apperr.CodeValidation || biz.MessageKey != "common.validation" {
				t.Fatalf("Validate() = %#v, want validation error", err)
			}
		})
	}
}

// TestTagOpWhereClauses pins the SQL of each operator; the absent operator
// keeps the legacy clauses byte for byte.
func TestTagOpWhereClauses(t *testing.T) {
	for _, test := range []struct {
		op, value, clause string
		arg               any
	}{
		{"", "", "jsonb_exists(tags, ?)", "env"},
		{"", "prod", "tags @> ?::jsonb", `{"env":"prod"}`},
		{"exists", "", "jsonb_exists(tags, ?)", "env"},
		{"equals", "prod", "tags @> ?::jsonb", `{"env":"prod"}`},
		{"empty", "", "tags_observed_at IS NOT NULL AND tags @> ?::jsonb", `{"env":""}`},
		{"missing", "", "tags_observed_at IS NOT NULL AND NOT jsonb_exists(tags, ?)", "env"},
	} {
		where, args := commonWhere(Filter{TagKey: "env", TagOp: test.op, TagValue: test.value})
		want := "TRUE AND deleted_at IS NULL AND " + test.clause
		if test.op == "empty" || test.op == "missing" {
			want = "TRUE AND deleted_at IS NULL AND (" + test.clause + ")"
		}
		if where != want || len(args) != 1 || args[0] != test.arg {
			t.Fatalf("op %q: where=%q args=%#v, want %q %#v", test.op, where, args, want, test.arg)
		}
	}
}
