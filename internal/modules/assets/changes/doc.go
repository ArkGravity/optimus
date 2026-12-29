// Package changes owns asset change records: Projection v1, the canonical
// address normaliser, the field diff and the per-table projector registry
// bound from unitspec.
//
// Import rule: changes works on scalar context only. Besides the standard
// library it may import internal/models, internal/modules/assets/unitspec,
// gorm.io/gorm and gorm.io/datatypes, and never the account, sync, query or
// scope packages (imports_test.go enforces this).
package changes
