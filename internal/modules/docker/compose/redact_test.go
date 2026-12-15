package compose_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

func TestRedact_EnvValuesAndToken(t *testing.T) {
	in := []byte("pw=s3cr3t-pw tok=ghp_abc123 short=abc")
	out := string(compose.Redact(in, [][]byte{[]byte("s3cr3t-pw"), []byte("ghp_abc123"), []byte("abc")}))
	require.Equal(t, "pw=****** tok=****** short=abc", out)

	big := []byte(strings.Repeat("x", compose.MaxOutputBytes+100))
	res := string(compose.Redact(big, nil))
	require.Contains(t, res, truncated)
	require.LessOrEqual(t, len(res), compose.MaxOutputBytes)
}

const truncated = "\n[... output truncated ...]\n"

func TestRedact_TruncationKeepsHeadAndTail(t *testing.T) {
	in := "HEAD-START\n" + strings.Repeat("pull layer progress\n", 20000) + "up failed: port is already allocated\n"
	out := string(compose.Redact([]byte(in), nil))
	require.LessOrEqual(t, len(out), compose.MaxOutputBytes)
	require.True(t, strings.HasPrefix(out, "HEAD-START\n"), "the head is kept")
	require.True(t, strings.HasSuffix(out, "up failed: port is already allocated\n"), "the tail is kept")
	require.Equal(t, 1, strings.Count(out, truncated))
	head, _, found := strings.Cut(out, truncated)
	require.True(t, found)
	require.LessOrEqual(t, len(head), 16<<10)
	require.Greater(t, len(out)-len(head), 32<<10, "most of the budget goes to the tail")

	// Output within the cap is unchanged.
	small := strings.Repeat("y", compose.MaxOutputBytes)
	require.Equal(t, small, string(compose.Redact([]byte(small), nil)))
}

func TestRedact_RedactsBeforeTruncating(t *testing.T) {
	// A secret straddling the head cut and one straddling the tail cut are
	// both masked: redaction runs on the full output first.
	secret := []byte("super-secret-value")
	in := append([]byte(strings.Repeat("a", (16<<10)-5)), secret...)
	in = append(in, []byte(strings.Repeat("b", 100<<10))...)
	in = append(in, secret...)
	in = append(in, []byte(strings.Repeat("c", (48<<10)-40))...)
	out := string(compose.Redact(in, [][]byte{secret}))
	require.NotContains(t, out, "secret")
	require.NotContains(t, out, "super")
	require.LessOrEqual(t, len(out), compose.MaxOutputBytes)
}

func TestRedact_LongerSecretFirst(t *testing.T) {
	out := string(compose.Redact([]byte("abcd-efgh"), [][]byte{[]byte("abcd"), []byte("abcd-efgh")}))
	require.Equal(t, "******", out)
}

func TestRedact_ValidUTF8AndNoNUL(t *testing.T) {
	// 3-byte runes straddle every possible head and tail cut point.
	for shift := 0; shift < 3; shift++ {
		in := []byte(strings.Repeat("x", shift) + strings.Repeat("\u20ac", compose.MaxOutputBytes))
		out := compose.Redact(in, nil)
		require.True(t, utf8.Valid(out), "shift %d", shift)
		require.Contains(t, string(out), truncated)
		require.NotContains(t, string(out), "\ufffd", "no rune is split")
		require.LessOrEqual(t, len(out), compose.MaxOutputBytes)
	}

	out := compose.Redact([]byte("a\x00b\xff\xfec"), nil)
	require.True(t, utf8.Valid(out))
	require.NotContains(t, string(out), "\x00")
	require.Equal(t, "ab\ufffdc", string(out))

	// NUL is stripped before masking, so it cannot split a secret.
	out = compose.Redact([]byte("v=hun\x00ter2-env\x00"), [][]byte{[]byte("hunter2-env")})
	require.Equal(t, "v=******", string(out))
}
