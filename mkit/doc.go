// Package mkit provides a declarative SQL schema and migration toolkit for Go
// domain models.
//
// Models describe only their current database table state by implementing
// [Migrator]:
//
//	type User struct {
//		ID    int64
//		Email string
//	}
//
//	func (User) Migrate(t *mkit.TableBuilder) {
//		t.TableName("users")
//		t.Int64Column("id").PrimaryKey().AutoIncrement()
//		t.StringColumn("email").NotNull().Unique().MaxLen(255)
//	}
//
// Columns are nullable by default unless [ColumnBuilder.NotNull] or
// [ColumnBuilder.PrimaryKey] is called.
//
// Core workflow:
//   - [Collect] validates and normalizes [Migrator] models into a vendor-neutral [Schema].
//   - [Diff] compares schemas (with an optional [RenameResolver] such as
//     [NewPromptResolver]) and emits an upward-only, editable YAML [Changelog].
//   - [Apply], [Replay], and [StepChangelog] validate and reconstruct schema state
//     from changelogs in memory.
//   - [Dialect] renders upward and inferred downward statements offline (see
//     [Preview] and [PreviewDir]); [Provider] embeds [Dialect] and owns live
//     database execution and applied-migration persistence (for example,
//     github.com/is-adjekofori/gokit/mkit/postgres).
//   - [Runner] applies ([Runner.Up], [Runner.UpN]), rolls back ([Runner.Down]),
//     inspects ([Runner.Status]), previews ([Runner.Preview]), and verifies
//     database and model synchronization ([Runner.CheckSync], [Runner.CheckDBSync]).
//   - [CheckDrift] and [CheckDriftDir] detect offline drift between Go models and
//     stored YAML changelogs.
package mkit
