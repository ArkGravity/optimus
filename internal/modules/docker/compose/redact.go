package compose

import (
	"bytes"
	"sort"
	"unicode/utf8"
)

const (
	redactMask       = "******"
	truncationMarker = "\n[... output truncated ...]\n"
	minSecretLen     = 4
	// truncatedHeadBytes is the part of an over-long output kept from the
	// start; the rest of the budget keeps the end, where failures appear.
	truncatedHeadBytes = 16 << 10
)

// Redact replaces every secret of at least four bytes with a mask, then caps
// the output at MaxOutputBytes by keeping its head and tail around a marker.
// Longer secrets are replaced first so a secret that contains another is
// never partially leaked; redaction always runs before truncation.
func Redact(out []byte, secrets [][]byte) []byte {
	valid := make([][]byte, 0, len(secrets))
	for _, s := range secrets {
		if len(s) >= minSecretLen {
			valid = append(valid, s)
		}
	}
	sort.SliceStable(valid, func(i, j int) bool { return len(valid[i]) > len(valid[j]) })
	// PostgreSQL TEXT rejects NUL. Strip it before masking so removing it
	// cannot join the pieces of a secret into unmasked text.
	res := bytes.ReplaceAll(out, []byte{0}, nil)
	for _, s := range valid {
		res = bytes.ReplaceAll(res, s, []byte(redactMask))
	}
	// PostgreSQL TEXT also rejects invalid UTF-8.
	res = bytes.ToValidUTF8(res, []byte("\uFFFD"))
	if len(res) <= MaxOutputBytes {
		return res
	}
	// Cut on rune boundaries: the head end backs off, the tail start moves
	// forward, so no rune is split and the result stays within the cap.
	headEnd := truncatedHeadBytes
	for headEnd > 0 && !utf8.RuneStart(res[headEnd]) {
		headEnd--
	}
	tailStart := len(res) - (MaxOutputBytes - truncatedHeadBytes - len(truncationMarker))
	for tailStart < len(res) && !utf8.RuneStart(res[tailStart]) {
		tailStart++
	}
	capped := make([]byte, 0, MaxOutputBytes)
	capped = append(capped, res[:headEnd]...)
	capped = append(capped, truncationMarker...)
	return append(capped, res[tailStart:]...)
}
