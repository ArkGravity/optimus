package resource

import "testing"

func TestPublicRef(t *testing.T) {
	for _, c := range []struct {
		kind        RefKind
		raw         string
		readsDetail bool
		want        string
	}{
		{RefGCPPath, "projects/p-1/global/networks/n", false, "global/networks/n"},
		{RefGCPPath, "projects/p-1/global/networks/n", true, "projects/p-1/global/networks/n"},
		{RefNative, "vpc-1", false, "vpc-1"},
		{RefNative, "vpc-1", true, "vpc-1"},
		{RefGCPPath, "global/networks/n", false, "global/networks/n"},
		{RefGCPPath, "", false, ""},
		// Malformed project paths fail closed without account-detail access.
		{RefGCPPath, "projects//global/networks/n", false, ""},
		{RefGCPPath, "projects/p-1", false, ""},
		{RefGCPPath, "projects/p-1/", false, ""},
		{RefGCPPath, "projects/", false, ""},
		{RefGCPPath, "projects/p-1", true, "projects/p-1"},
		{RefNative, "projects/p-1/global/networks/n", false, "projects/p-1/global/networks/n"},
	} {
		if got := PublicRef(c.kind, c.raw, c.readsDetail); got != c.want {
			t.Errorf("PublicRef(%d, %q, %v) = %q, want %q", c.kind, c.raw, c.readsDetail, got, c.want)
		}
	}
}
