package mkit

import (
	"fmt"
	"slices"
	"strings"
)

// RenameResolver resolves ambiguous removals and additions during [Diff].
//
// Whenever a diff detects both previously-known names missing from the next
// schema and newly-appearing names absent from the previous schema, [Diff]
// queries the resolver for each removed name (while candidate new names remain)
// to determine whether the item was dropped or renamed to one of the candidates.
//
// Returning ("", false, nil) treats oldName as dropped. Returning
// (newName, true, nil) records a rename from oldName to newName (which must be
// an element of candidates).
type RenameResolver interface {
	ResolveTableRename(oldName string, candidates []string) (newName string, renamed bool, err error)
	ResolveColumnRename(table, oldName string, candidates []string) (newName string, renamed bool, err error)
}

type renamePair struct {
	from string
	to   string
}

type tableMatch struct {
	prevName string
	nextName string
}

// Diff compares prev against next and produces an upward-only [Changelog]
// describing how to transition prev into next.
//
// Either prev or next may be nil (treated as an empty schema). If resolver is
// non-nil, it is consulted whenever both removed and newly-added sets are
// non-empty at the table level and then at the column level inside each
// matched or renamed table. If resolver is nil, unmatched removals default to
// drops and unmatched additions default to creates/adds.
//
// Diff returns [ErrNoChanges] if prev and next are equivalent.
func Diff(prev, next *Schema, resolver RenameResolver) (*Changelog, error) {
	prevState := cloneSchema(prev)
	nextState := cloneSchema(next)

	// 1. Resolve table-level matches, renames, drops, and creations.
	tableMatches, tableRenames, droppedTables, createdTableSet, err := resolveTableDiff(prevState, nextState, resolver)
	if err != nil {
		return nil, err
	}

	// 2. Resolve column-level renames per matched table before projecting constraints.
	colRenamesByNextTable := make(map[string][]renamePair, len(tableMatches))
	addedColsByNextTable := make(map[string][]*Column, len(tableMatches))
	droppedColsByNextTable := make(map[string][]string, len(tableMatches))

	for _, m := range tableMatches {
		prevTbl := prevState.Table(m.prevName)
		nextTbl := nextState.Table(m.nextName)

		renames, dropped, added, err := resolveColumnDiff(m.nextName, prevTbl, nextTbl, resolver)
		if err != nil {
			return nil, err
		}
		colRenamesByNextTable[m.nextName] = renames
		droppedColsByNextTable[m.nextName] = dropped
		addedColsByNextTable[m.nextName] = added
	}

	// 3. Build a post-rename projection of prevState so constraints, FKs, and
	// indexes can be compared accurately without spurious drop+add churn when
	// referenced tables or columns are renamed.
	projected := projectRenames(prevState, tableRenames, colRenamesByNextTable)

	var (
		phase1Drops        []Operation // drop constraints & indexes on surviving tables
		phase2DropTables   []Operation // drop removed tables (children before parents)
		phase3RenameTables []Operation // rename tables
		phase4Columns      []Operation // rename, add, alter, drop columns on surviving tables
		phase5CreateTables []Operation // create new tables (parents before children)
		phase6Adds         []Operation // add PKs, uniques, checks, FKs, and indexes
	)

	// Collect Phase 1 (constraint/index drops) and Phase 6 (constraint/index adds)
	// for surviving/renamed tables, plus Phase 4 (column mutations).
	for _, m := range tableMatches {
		projTbl := projected.Table(m.nextName)
		nextTbl := nextState.Table(m.nextName)

		// Indexes to drop (Phase 1) and create (Phase 6).
		dropIdxs, addIdxs := diffIndexes(projTbl.Indexes, nextTbl.Indexes)
		for _, name := range dropIdxs {
			phase1Drops = append(phase1Drops, Operation{
				Type:  OpDropIndex,
				Table: m.prevName,
				Name:  name,
			})
		}
		for _, ix := range addIdxs {
			phase6Adds = append(phase6Adds, Operation{
				Type:  OpCreateIndex,
				Table: m.nextName,
				Index: cloneIndex(ix),
			})
		}

		// Foreign keys to drop (Phase 1) and add (Phase 6).
		dropFKs, addFKs := diffForeignKeys(projTbl.ForeignKeys, nextTbl.ForeignKeys)
		for _, name := range dropFKs {
			phase1Drops = append(phase1Drops, Operation{
				Type:  OpDropForeignKey,
				Table: m.prevName,
				Name:  name,
			})
		}
		for _, fk := range addFKs {
			phase6Adds = append(phase6Adds, Operation{
				Type:       OpAddForeignKey,
				Table:      m.nextName,
				ForeignKey: cloneForeignKey(fk),
			})
		}

		// Unique constraints to drop (Phase 1) and add (Phase 6).
		dropUniques, addUniques := diffUniques(projTbl.Uniques, nextTbl.Uniques)
		for _, name := range dropUniques {
			phase1Drops = append(phase1Drops, Operation{
				Type:  OpDropUnique,
				Table: m.prevName,
				Name:  name,
			})
		}
		for _, u := range addUniques {
			phase6Adds = append(phase6Adds, Operation{
				Type:   OpAddUnique,
				Table:  m.nextName,
				Unique: cloneUnique(u),
			})
		}

		// Check constraints to drop (Phase 1) and add (Phase 6).
		dropChecks, addChecks := diffChecks(projTbl.Checks, nextTbl.Checks)
		for _, name := range dropChecks {
			phase1Drops = append(phase1Drops, Operation{
				Type:  OpDropCheck,
				Table: m.prevName,
				Name:  name,
			})
		}
		for _, c := range addChecks {
			phase6Adds = append(phase6Adds, Operation{
				Type:  OpAddCheck,
				Table: m.nextName,
				Check: cloneCheck(c),
			})
		}

		// Primary key changes.
		pkChanged := !slices.Equal(projTbl.PrimaryKey, nextTbl.PrimaryKey)
		if pkChanged {
			if len(projTbl.PrimaryKey) > 0 {
				phase1Drops = append(phase1Drops, Operation{
					Type:  OpDropPrimaryKey,
					Table: m.prevName,
				})
			}
			if len(nextTbl.PrimaryKey) > 0 {
				phase6Adds = append(phase6Adds, Operation{
					Type:    OpSetPrimaryKey,
					Table:   m.nextName,
					Columns: slices.Clone(nextTbl.PrimaryKey),
				})
			}
		}

		// Phase 4: column renames -> adds -> alters -> drops.
		for _, r := range colRenamesByNextTable[m.nextName] {
			phase4Columns = append(phase4Columns, Operation{
				Type:  OpRenameColumn,
				Table: m.nextName,
				From:  r.from,
				To:    r.to,
			})
		}
		for _, col := range addedColsByNextTable[m.nextName] {
			colCopy := cloneColumn(col)
			// PrimaryKey membership is applied in Phase 6 via OpSetPrimaryKey.
			colCopy.PrimaryKey = false
			phase4Columns = append(phase4Columns, Operation{
				Type:   OpAddColumn,
				Table:  m.nextName,
				Column: colCopy,
			})
		}
		// Compare surviving/renamed columns in nextTbl declaration order.
		for _, nextCol := range nextTbl.Columns {
			projCol := projTbl.Column(nextCol.Name)
			if projCol == nil {
				continue // newly added column, already handled above
			}
			if !columnsEqualIgnoringPK(projCol, nextCol) {
				colCopy := cloneColumn(nextCol)
				colCopy.PrimaryKey = false
				phase4Columns = append(phase4Columns, Operation{
					Type:   OpAlterColumn,
					Table:  m.nextName,
					Column: colCopy,
				})
			}
		}
		for _, colName := range droppedColsByNextTable[m.nextName] {
			phase4Columns = append(phase4Columns, Operation{
				Type:       OpDropColumn,
				Table:      m.nextName,
				ColumnName: colName,
			})
		}
	}

	// Phase 2: Drop removed tables in reverse topological order of prevState
	// (children before parents).
	if len(droppedTables) > 0 {
		dropSet := make(map[string]struct{}, len(droppedTables))
		for _, name := range droppedTables {
			dropSet[name] = struct{}{}
		}
		prevSorted, err := sortTablesTopologically(prevState.Tables)
		if err != nil {
			return nil, fmt.Errorf("%w: previous schema: %v", ErrInvalidSchema, err)
		}
		for _, p := range slices.Backward(prevSorted) {
			name := p.Name
			if _, ok := dropSet[name]; ok {
				phase2DropTables = append(phase2DropTables, Operation{
					Type:  OpDropTable,
					Table: name,
				})
			}
		}
	}

	// Phase 3: Rename tables.
	for _, r := range tableRenames {
		phase3RenameTables = append(phase3RenameTables, Operation{
			Type: OpRenameTable,
			From: r.from,
			To:   r.to,
		})
	}

	// Phase 5: Create new tables in nextState's topological order (parents before
	// children). Indexes for new tables are emitted in Phase 6 so every index
	// creation is an explicit, editable operation.
	if len(createdTableSet) > 0 {
		nextSorted, err := sortTablesTopologically(nextState.Tables)
		if err != nil {
			return nil, fmt.Errorf("%w: next schema: %v", ErrInvalidSchema, err)
		}
		for _, tbl := range nextSorted {
			if _, ok := createdTableSet[tbl.Name]; !ok {
				continue
			}
			tblDef := cloneTable(tbl)
			tblDef.Indexes = nil
			phase5CreateTables = append(phase5CreateTables, Operation{
				Type:     OpCreateTable,
				Table:    tbl.Name,
				TableDef: tblDef,
			})
			for _, ix := range tbl.Indexes {
				phase6Adds = append(phase6Adds, Operation{
					Type:  OpCreateIndex,
					Table: tbl.Name,
					Index: cloneIndex(ix),
				})
			}
		}
	}

	// Assemble all phases in strict safe execution order.
	ops := make([]Operation, 0,
		len(phase1Drops)+len(phase2DropTables)+len(phase3RenameTables)+
			len(phase4Columns)+len(phase5CreateTables)+len(phase6Adds))
	ops = append(ops, phase1Drops...)
	ops = append(ops, phase2DropTables...)
	ops = append(ops, phase3RenameTables...)
	ops = append(ops, phase4Columns...)
	ops = append(ops, phase5CreateTables...)
	ops = append(ops, phase6Adds...)

	if len(ops) == 0 {
		return nil, ErrNoChanges
	}

	return &Changelog{
		Version:    ChangelogVersion,
		Operations: ops,
	}, nil
}

// Equal reports whether s and other describe the exact same database schema,
// ignoring column slice ordering within a table (since SQL ALTER TABLE ADD
// COLUMN appends columns).
func (s *Schema) Equal(other *Schema) bool {
	a := cloneSchema(s)
	b := cloneSchema(other)
	if len(a.Tables) != len(b.Tables) {
		return false
	}
	for _, ta := range a.Tables {
		tb := b.Table(ta.Name)
		if tb == nil || !tablesEqual(ta, tb) {
			return false
		}
	}
	return true
}

func tablesEqual(a, b *Table) bool {
	if a.Name != b.Name || len(a.Columns) != len(b.Columns) {
		return false
	}
	if !slices.Equal(a.PrimaryKey, b.PrimaryKey) {
		return false
	}
	for _, ca := range a.Columns {
		cb := b.Column(ca.Name)
		if cb == nil || ca.PrimaryKey != cb.PrimaryKey || !columnsEqualIgnoringPK(ca, cb) {
			return false
		}
	}
	if len(a.Uniques) != len(b.Uniques) || len(a.Checks) != len(b.Checks) ||
		len(a.ForeignKeys) != len(b.ForeignKeys) || len(a.Indexes) != len(b.Indexes) {
		return false
	}
	dropU, addU := diffUniques(a.Uniques, b.Uniques)
	dropC, addC := diffChecks(a.Checks, b.Checks)
	dropFK, addFK := diffForeignKeys(a.ForeignKeys, b.ForeignKeys)
	dropIx, addIx := diffIndexes(a.Indexes, b.Indexes)
	return len(dropU) == 0 && len(addU) == 0 &&
		len(dropC) == 0 && len(addC) == 0 &&
		len(dropFK) == 0 && len(addFK) == 0 &&
		len(dropIx) == 0 && len(addIx) == 0
}

// ---------- rename resolution helpers ----------

func resolveTableDiff(
	prev, next *Schema,
	resolver RenameResolver,
) (matches []tableMatch, renames []renamePair, dropped []string, created map[string]struct{}, err error) {
	prevSet := make(map[string]struct{}, len(prev.Tables))
	for _, t := range prev.Tables {
		prevSet[t.Name] = struct{}{}
	}
	nextSet := make(map[string]struct{}, len(next.Tables))
	for _, t := range next.Tables {
		nextSet[t.Name] = struct{}{}
	}

	var removed []string
	for name := range prevSet {
		if _, ok := nextSet[name]; ok {
			matches = append(matches, tableMatch{prevName: name, nextName: name})
		} else {
			removed = append(removed, name)
		}
	}
	var added []string
	for name := range nextSet {
		if _, ok := prevSet[name]; !ok {
			added = append(added, name)
		}
	}
	slices.Sort(removed)
	slices.Sort(added)

	if len(removed) > 0 && len(added) > 0 && resolver != nil {
		candidates := slices.Clone(added)
		for _, oldName := range removed {
			if len(candidates) == 0 {
				dropped = append(dropped, oldName)
				continue
			}
			newName, isRename, rerr := resolver.ResolveTableRename(oldName, slices.Clone(candidates))
			if rerr != nil {
				return nil, nil, nil, nil, rerr
			}
			if !isRename {
				dropped = append(dropped, oldName)
				continue
			}
			idx := slices.Index(candidates, newName)
			if idx < 0 {
				return nil, nil, nil, nil, fmt.Errorf("%w: resolver returned unknown table rename target %q for %q", ErrInvalidOperation, newName, oldName)
			}
			candidates = slices.Delete(candidates, idx, idx+1)
			renames = append(renames, renamePair{from: oldName, to: newName})
			matches = append(matches, tableMatch{prevName: oldName, nextName: newName})
		}
		added = candidates
	} else {
		dropped = removed
	}

	created = make(map[string]struct{}, len(added))
	for _, name := range added {
		created[name] = struct{}{}
	}

	slices.SortFunc(matches, func(a, b tableMatch) int { return strings.Compare(a.nextName, b.nextName) })
	slices.SortFunc(renames, func(a, b renamePair) int { return strings.Compare(a.from, b.from) })
	return matches, renames, dropped, created, nil
}

func resolveColumnDiff(
	tableName string,
	prevTbl, nextTbl *Table,
	resolver RenameResolver,
) (renames []renamePair, dropped []string, added []*Column, err error) {
	prevSet := make(map[string]struct{}, len(prevTbl.Columns))
	for _, c := range prevTbl.Columns {
		prevSet[c.Name] = struct{}{}
	}
	nextSet := make(map[string]struct{}, len(nextTbl.Columns))
	for _, c := range nextTbl.Columns {
		nextSet[c.Name] = struct{}{}
	}

	var removed []string
	for name := range prevSet {
		if _, ok := nextSet[name]; !ok {
			removed = append(removed, name)
		}
	}
	var addedNames []string
	for name := range nextSet {
		if _, ok := prevSet[name]; !ok {
			addedNames = append(addedNames, name)
		}
	}
	slices.Sort(removed)
	slices.Sort(addedNames)

	if len(removed) > 0 && len(addedNames) > 0 && resolver != nil {
		candidates := slices.Clone(addedNames)
		for _, oldName := range removed {
			if len(candidates) == 0 {
				dropped = append(dropped, oldName)
				continue
			}
			newName, isRename, rerr := resolver.ResolveColumnRename(tableName, oldName, slices.Clone(candidates))
			if rerr != nil {
				return nil, nil, nil, rerr
			}
			if !isRename {
				dropped = append(dropped, oldName)
				continue
			}
			idx := slices.Index(candidates, newName)
			if idx < 0 {
				return nil, nil, nil, fmt.Errorf("%w: resolver returned unknown column rename target %q for %q.%q", ErrInvalidOperation, newName, tableName, oldName)
			}
			candidates = slices.Delete(candidates, idx, idx+1)
			renames = append(renames, renamePair{from: oldName, to: newName})
		}
		addedNames = candidates
	} else {
		dropped = removed
	}

	// Preserve declaration order from nextTbl for added columns.
	addedSet := make(map[string]struct{}, len(addedNames))
	for _, name := range addedNames {
		addedSet[name] = struct{}{}
	}
	for _, col := range nextTbl.Columns {
		if _, ok := addedSet[col.Name]; ok {
			added = append(added, col)
		}
	}

	slices.SortFunc(renames, func(a, b renamePair) int { return strings.Compare(a.from, b.from) })
	slices.Sort(dropped)
	return renames, dropped, added, nil
}

// projectRenames clones prev and applies all resolved table and column renames
// (propagating references across PKs, uniques, indexes, and FKs) so diffing
// constraints and column attributes reflects post-rename identities.
func projectRenames(prev *Schema, tableRenames []renamePair, colRenamesByNextTable map[string][]renamePair) *Schema {
	proj := cloneSchema(prev)
	for _, r := range tableRenames {
		_ = applyRenameTable(proj, 0, Operation{Type: OpRenameTable, From: r.from, To: r.to})
	}
	tableNames := make([]string, 0, len(colRenamesByNextTable))
	for name := range colRenamesByNextTable {
		tableNames = append(tableNames, name)
	}
	slices.Sort(tableNames)
	for _, tblName := range tableNames {
		for _, r := range colRenamesByNextTable[tblName] {
			_ = applyRenameColumn(proj, 0, Operation{Type: OpRenameColumn, Table: tblName, From: r.from, To: r.to})
		}
	}
	return proj
}

// ---------- element comparison helpers ----------

func columnsEqualIgnoringPK(a, b *Column) bool {
	return a.Name == b.Name &&
		a.Type == b.Type &&
		a.RawType == b.RawType &&
		a.MaxLen == b.MaxLen &&
		a.Precision == b.Precision &&
		a.Scale == b.Scale &&
		slices.Equal(a.EnumValues, b.EnumValues) &&
		a.AutoIncrement == b.AutoIncrement &&
		a.NotNull == b.NotNull &&
		a.Unique == b.Unique &&
		a.Default == b.Default &&
		a.Check == b.Check
}

func diffUniques(prev, next []*UniqueConstraint) (dropNames []string, add []*UniqueConstraint) {
	prevMap := make(map[string]*UniqueConstraint, len(prev))
	for _, u := range prev {
		prevMap[u.Name] = u
	}
	nextMap := make(map[string]*UniqueConstraint, len(next))
	for _, u := range next {
		nextMap[u.Name] = u
	}
	for _, u := range prev {
		nu, ok := nextMap[u.Name]
		if !ok || !slices.Equal(u.Columns, nu.Columns) {
			dropNames = append(dropNames, u.Name)
		}
	}
	for _, u := range next {
		pu, ok := prevMap[u.Name]
		if !ok || !slices.Equal(pu.Columns, u.Columns) {
			add = append(add, u)
		}
	}
	slices.Sort(dropNames)
	slices.SortFunc(add, func(a, b *UniqueConstraint) int { return strings.Compare(a.Name, b.Name) })
	return dropNames, add
}

func diffChecks(prev, next []*CheckConstraint) (dropNames []string, add []*CheckConstraint) {
	prevMap := make(map[string]*CheckConstraint, len(prev))
	for _, c := range prev {
		prevMap[c.Name] = c
	}
	nextMap := make(map[string]*CheckConstraint, len(next))
	for _, c := range next {
		nextMap[c.Name] = c
	}
	for _, c := range prev {
		nc, ok := nextMap[c.Name]
		if !ok || c.Expr != nc.Expr {
			dropNames = append(dropNames, c.Name)
		}
	}
	for _, c := range next {
		pc, ok := prevMap[c.Name]
		if !ok || pc.Expr != c.Expr {
			add = append(add, c)
		}
	}
	slices.Sort(dropNames)
	slices.SortFunc(add, func(a, b *CheckConstraint) int { return strings.Compare(a.Name, b.Name) })
	return dropNames, add
}

func diffForeignKeys(prev, next []*ForeignKey) (dropNames []string, add []*ForeignKey) {
	prevMap := make(map[string]*ForeignKey, len(prev))
	for _, fk := range prev {
		prevMap[fk.Name] = fk
	}
	nextMap := make(map[string]*ForeignKey, len(next))
	for _, fk := range next {
		nextMap[fk.Name] = fk
	}
	for _, fk := range prev {
		nfk, ok := nextMap[fk.Name]
		if !ok || *fk != *nfk {
			dropNames = append(dropNames, fk.Name)
		}
	}
	for _, fk := range next {
		pfk, ok := prevMap[fk.Name]
		if !ok || *pfk != *fk {
			add = append(add, fk)
		}
	}
	slices.Sort(dropNames)
	slices.SortFunc(add, func(a, b *ForeignKey) int { return strings.Compare(a.Name, b.Name) })
	return dropNames, add
}

func diffIndexes(prev, next []*Index) (dropNames []string, add []*Index) {
	prevMap := make(map[string]*Index, len(prev))
	for _, ix := range prev {
		prevMap[ix.Name] = ix
	}
	nextMap := make(map[string]*Index, len(next))
	for _, ix := range next {
		nextMap[ix.Name] = ix
	}
	for _, ix := range prev {
		nix, ok := nextMap[ix.Name]
		if !ok || ix.Unique != nix.Unique || !slices.Equal(ix.Columns, nix.Columns) {
			dropNames = append(dropNames, ix.Name)
		}
	}
	for _, ix := range next {
		pix, ok := prevMap[ix.Name]
		if !ok || pix.Unique != ix.Unique || !slices.Equal(pix.Columns, ix.Columns) {
			add = append(add, ix)
		}
	}
	slices.Sort(dropNames)
	slices.SortFunc(add, func(a, b *Index) int { return strings.Compare(a.Name, b.Name) })
	return dropNames, add
}
