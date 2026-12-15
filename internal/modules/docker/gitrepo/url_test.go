package gitrepo

import "testing"

func TestValidateURL(t *testing.T) {
	ok := map[string]string{
		"https://example.com/o/r.git":   "https",
		"ssh://git@example.com/o/r.git": "ssh",
		"git@example.com:o/r.git":       "ssh",
	}
	for u, p := range ok {
		got, err := validateURL(u)
		if err != nil || got != p {
			t.Fatalf("%s: got %q %v", u, got, err)
		}
	}
	for _, u := range []string{"", "http://example.com/r", "file:///x", "https://u:p@example.com/r", "ssh://u:p@example.com/r", "git:secret@example.com:o/r.git", "https://token@example.com/o/r.git"} {
		if _, err := validateURL(u); err == nil {
			t.Fatalf("%s should be rejected", u)
		}
	}
}
