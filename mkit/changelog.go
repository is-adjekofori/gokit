package mkit

// ChangelogVersion is the current changelog format version stored in
// [Changelog.Version].
const ChangelogVersion = 1

// Changelog is an imperative, vendor-neutral description of upward operations
// that transition a [Schema] from its previous state to a new state.
//
// Changelogs are designed to be serialized to human-readable YAML files that
// developers can review and edit before generating or applying SQL. Downward
// (rollback) SQL is inferred by a [Dialect] from an upward Changelog plus the
// prior [Schema] state.
type Changelog struct {
	Version    int         `yaml:"version"`
	Name       string      `yaml:"name,omitempty"`
	Operations []Operation `yaml:"operations"`
}

// OperationType identifies the kind of schema transition described by an
// [Operation].
type OperationType string

const (
	OpCreateTable    OperationType = "create_table"
	OpDropTable      OperationType = "drop_table"
	OpRenameTable    OperationType = "rename_table"
	OpAddColumn      OperationType = "add_column"
	OpDropColumn     OperationType = "drop_column"
	OpRenameColumn   OperationType = "rename_column"
	OpAlterColumn    OperationType = "alter_column"
	OpSetPrimaryKey  OperationType = "set_primary_key"
	OpDropPrimaryKey OperationType = "drop_primary_key"
	OpAddUnique      OperationType = "add_unique"
	OpDropUnique     OperationType = "drop_unique"
	OpAddCheck       OperationType = "add_check"
	OpDropCheck      OperationType = "drop_check"
	OpAddForeignKey  OperationType = "add_foreign_key"
	OpDropForeignKey OperationType = "drop_foreign_key"
	OpCreateIndex    OperationType = "create_index"
	OpDropIndex      OperationType = "drop_index"
)

// Operation is a single upward schema mutation inside a [Changelog].
// Only the fields relevant to Type are populated; unused fields are omitted
// during YAML serialization for readability.
type Operation struct {
	Type       OperationType     `yaml:"type"`
	Table      string            `yaml:"table,omitempty"`
	From       string            `yaml:"from,omitempty"`        // RenameTable, RenameColumn
	To         string            `yaml:"to,omitempty"`          // RenameTable, RenameColumn
	TableDef   *Table            `yaml:"table_def,omitempty"`   // CreateTable
	Column     *Column           `yaml:"column,omitempty"`      // AddColumn, AlterColumn
	ColumnName string            `yaml:"column_name,omitempty"` // DropColumn
	Columns    []string          `yaml:"columns,omitempty"`     // SetPrimaryKey
	Unique     *UniqueConstraint `yaml:"unique,omitempty"`      // AddUnique
	Check      *CheckConstraint  `yaml:"check,omitempty"`       // AddCheck
	ForeignKey *ForeignKey       `yaml:"foreign_key,omitempty"` // AddForeignKey
	Index      *Index            `yaml:"index,omitempty"`       // CreateIndex
	Name       string            `yaml:"name,omitempty"`        // DropUnique, DropCheck, DropForeignKey, DropIndex
}
