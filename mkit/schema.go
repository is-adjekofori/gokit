package mkit

// SchemaVersion is the current schema format version stored in [Schema.Version].
const SchemaVersion = 1

// ColumnType identifies a canonical, vendor-neutral column type.
type ColumnType string

const (
	TypeString   ColumnType = "string"
	TypeInt      ColumnType = "int"
	TypeInt64    ColumnType = "int64"
	TypeFloat64  ColumnType = "float64"
	TypeDecimal  ColumnType = "decimal"
	TypeBool     ColumnType = "bool"
	TypeDateTime ColumnType = "datetime"
	TypeDate     ColumnType = "date"
	TypeBytes    ColumnType = "bytes"
	TypeUUID     ColumnType = "uuid"
	TypeJSON     ColumnType = "json"
	TypeEnum     ColumnType = "enum"
	TypeCustom   ColumnType = "custom"
)

// Schema represents the complete, normalized current state of all registered
// tables. Tables are ordered topologically (parent tables before referencing
// child tables) with alphabetical tie-breaking.
type Schema struct {
	Version int      `yaml:"version"`
	Tables  []*Table `yaml:"tables"`
}

// Table returns the table with the given name, or nil if it does not exist.
func (s *Schema) Table(name string) *Table {
	if s == nil {
		return nil
	}
	for _, tbl := range s.Tables {
		if tbl.Name == name {
			return tbl
		}
	}
	return nil
}

// Table represents the normalized schema definition of a single SQL table.
type Table struct {
	Name        string              `yaml:"name"`
	Columns     []*Column           `yaml:"columns"`
	PrimaryKey  []string            `yaml:"primary_key,omitempty"`
	Uniques     []*UniqueConstraint `yaml:"uniques,omitempty"`
	Checks      []*CheckConstraint  `yaml:"checks,omitempty"`
	ForeignKeys []*ForeignKey       `yaml:"foreign_keys,omitempty"`
	Indexes     []*Index            `yaml:"indexes,omitempty"`
}

// Column returns the column with the given name, or nil if it does not exist.
func (t *Table) Column(name string) *Column {
	if t == nil {
		return nil
	}
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Column represents the normalized definition of a single SQL table column.
type Column struct {
	Name          string     `yaml:"name"`
	Type          ColumnType `yaml:"type"`
	RawType       string     `yaml:"raw_type,omitempty"`
	MaxLen        int        `yaml:"max_len,omitempty"`
	Precision     int        `yaml:"precision,omitempty"`
	Scale         int        `yaml:"scale,omitempty"`
	EnumValues    []string   `yaml:"enum_values,omitempty"`
	PrimaryKey    bool       `yaml:"primary_key,omitempty"`
	AutoIncrement bool       `yaml:"auto_increment,omitempty"`
	NotNull       bool       `yaml:"not_null,omitempty"`
	Unique        bool       `yaml:"unique,omitempty"`
	Default       string     `yaml:"default,omitempty"`
	Check         string     `yaml:"check,omitempty"`
}

// ForeignKey represents a foreign key relationship from Column to
// RefTable(RefColumn).
type ForeignKey struct {
	Name      string            `yaml:"name"`
	Column    string            `yaml:"column"`
	RefTable  string            `yaml:"ref_table"`
	RefColumn string            `yaml:"ref_column"`
	OnDelete  ReferentialAction `yaml:"on_delete,omitempty"`
	OnUpdate  ReferentialAction `yaml:"on_update,omitempty"`
}

// Index represents a database index across one or more columns.
type Index struct {
	Name    string   `yaml:"name"`
	Columns []string `yaml:"columns"`
	Unique  bool     `yaml:"unique,omitempty"`
}

// UniqueConstraint represents a table-level UNIQUE constraint across one or
// more columns.
type UniqueConstraint struct {
	Name    string   `yaml:"name"`
	Columns []string `yaml:"columns"`
}

// CheckConstraint represents a table-level CHECK constraint.
type CheckConstraint struct {
	Name string `yaml:"name"`
	Expr string `yaml:"expr"`
}
