// Package changes owns asset change records: Projection v1, the canonical
// address normaliser and the field diff.
//
// Import rule: changes works on scalar context only. Besides the standard
// library it may import internal/models, internal/modules/assets/unitspec,
// gorm.io/gorm and gorm.io/datatypes, and never the account, sync, query or
// scope packages (imports_test.go enforces this).
package changes
