package resource

import "strings"

// RefKind names the form of a stored reference for the public reference
// contract.
type RefKind int

const (
	// RefNative is a provider-native ID (AWS, Aliyun), returned unchanged.
	RefNative RefKind = iota
	// RefGCPPath is a canonical GCP path "projects/<id>/...".
	RefGCPPath
)

const gcpProjectPrefix = "projects/"

// PublicRef returns the viewer-safe form: RefGCPPath strips a leading
// "projects/<id>/" unless readsDetail; RefNative is returned unchanged.
// A value without the "projects/" prefix is returned unchanged; one with the
// prefix that is not "projects/<id>/<non-empty tail>" fails closed to "".
func PublicRef(kind RefKind, raw string, readsDetail bool) string {
	if kind != RefGCPPath || readsDetail {
		return raw
	}
	rest, ok := strings.CutPrefix(raw, gcpProjectPrefix)
	if !ok {
		return raw
	}
	project, tail, ok := strings.Cut(rest, "/")
	if !ok || project == "" || tail == "" {
		return ""
	}
	return tail
}
