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
// [ColumnBuilder.PrimaryKey] is called. Pass one or more [Migrator] values to
// [Collect] to validate and normalize them into a vendor-neutral [Schema]
// representation.
package mkit
