package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const mkitImportPath = "github.com/is-adjekofori/gokit/mkit"

// DiscoveredModel identifies an exported struct type implementing mkit.Migrator.
type DiscoveredModel struct {
	ImportPath string
	PkgName    string
	TypeName   string
	File       string
}

// DiscoverResult holds the project's module root, discovered models, and any
// non-fatal warnings (such as unexported structs implementing Migrate).
type DiscoverResult struct {
	ModuleDir string
	Models    []DiscoveredModel
	Warnings  []string
}

type goListPackage struct {
	Dir        string   `json:"Dir"`
	ImportPath string   `json:"ImportPath"`
	Name       string   `json:"Name"`
	GoFiles    []string `json:"GoFiles"`
}

func discoverModels(workDir string, patterns []string) (*DiscoverResult, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	modDir, err := findModuleDir(workDir)
	if err != nil {
		return nil, err
	}

	pkgs, err := listPackages(workDir, patterns)
	if err != nil {
		return nil, err
	}

	res := &DiscoverResult{ModuleDir: modDir}
	seen := make(map[string]struct{})

	for _, pkg := range pkgs {
		if len(pkg.GoFiles) == 0 {
			continue
		}
		models, warnings, err := scanPackage(pkg)
		if err != nil {
			return nil, err
		}
		res.Warnings = append(res.Warnings, warnings...)
		for _, m := range models {
			key := m.ImportPath + "." + m.TypeName
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			res.Models = append(res.Models, m)
		}
	}

	slices.SortFunc(res.Models, func(a, b DiscoveredModel) int {
		if c := strings.Compare(a.ImportPath, b.ImportPath); c != 0 {
			return c
		}
		return strings.Compare(a.TypeName, b.TypeName)
	})
	return res, nil
}

func findModuleDir(workDir string) (string, error) {
	cmd := exec.Command("go", "env", "GOMOD")
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolve go module root: %w", err)
	}
	gomod := strings.TrimSpace(string(out))
	if gomod == "" || gomod == "/dev/null" || gomod == "NUL" {
		return "", errors.New("no go.mod found in working directory or parent directories")
	}
	return filepath.Dir(gomod), nil
}

func listPackages(workDir string, patterns []string) ([]goListPackage, error) {
	args := append([]string{"list", "-json"}, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("go list failed: %s", msg)
		}
		return nil, fmt.Errorf("go list failed: %w", err)
	}

	dec := json.NewDecoder(&stdout)
	var pkgs []goListPackage
	for {
		var pkg goListPackage
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

type parsedFileInfo struct {
	path        string
	astFile     *ast.File
	mkitAliases map[string]bool
	dotImport   bool
}

func scanPackage(pkg goListPackage) ([]DiscoveredModel, []string, error) {
	fset := token.NewFileSet()
	structTypes := make(map[string]bool)
	parsedFiles := make([]parsedFileInfo, 0, len(pkg.GoFiles))

	for _, name := range pkg.GoFiles {
		fullPath := filepath.Join(pkg.Dir, name)
		af, err := parser.ParseFile(fset, fullPath, nil, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("parse %s: %w", fullPath, err)
		}

		// Record all struct types declared anywhere in this package so methods
		// living in a separate file within the same package are still matched.
		for _, decl := range af.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if _, isStruct := ts.Type.(*ast.StructType); isStruct {
					structTypes[ts.Name.Name] = true
				}
			}
		}

		aliases, dotImport := findMkitImportAliases(af)
		if len(aliases) > 0 || dotImport {
			parsedFiles = append(parsedFiles, parsedFileInfo{
				path:        fullPath,
				astFile:     af,
				mkitAliases: aliases,
				dotImport:   dotImport,
			})
		}
	}

	var models []DiscoveredModel
	var warnings []string

	for _, pf := range parsedFiles {
		for _, decl := range pf.astFile.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "Migrate" {
				continue
			}
			if !hasMigrateSignature(fn, pf.mkitAliases, pf.dotImport) {
				continue
			}
			recvName := receiverTypeName(fn.Recv)
			if recvName == "" || !structTypes[recvName] {
				continue
			}
			if pkg.Name == "main" {
				warnings = append(warnings, fmt.Sprintf("skipping %s.%s in package main: models must live in an importable non-main package", pkg.ImportPath, recvName))
				continue
			}
			if !ast.IsExported(recvName) {
				warnings = append(warnings, fmt.Sprintf("skipping unexported model %s.%s: export the struct so mkit can register it", pkg.ImportPath, recvName))
				continue
			}
			models = append(models, DiscoveredModel{
				ImportPath: pkg.ImportPath,
				PkgName:    pkg.Name,
				TypeName:   recvName,
				File:       pf.path,
			})
		}
	}

	return models, warnings, nil
}

func findMkitImportAliases(af *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImport := false
	for _, imp := range af.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != mkitImportPath {
			continue
		}
		if imp.Name == nil {
			aliases["mkit"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
			continue
		case ".":
			dotImport = true
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImport
}

// hasMigrateSignature checks whether fn matches:
//
//	Migrate(t *<mkit>.TableBuilder)
func hasMigrateSignature(fn *ast.FuncDecl, mkitAliases map[string]bool, dotImport bool) bool {
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	param := fn.Type.Params.List[0]
	// Reject multi-name parameter declarations like (a, b *mkit.TableBuilder).
	if len(param.Names) > 1 {
		return false
	}
	star, ok := param.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		ident, ok := x.X.(*ast.Ident)
		return ok && mkitAliases[ident.Name] && x.Sel.Name == "TableBuilder"
	case *ast.Ident:
		return dotImport && x.Name == "TableBuilder"
	default:
		return false
	}
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) != 1 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	// Support generic receivers if ever used (e.g., *Model[T] -> skipped cleanly
	// since uninstantiated generic types cannot be instantiated with new()).
	ident, ok := expr.(*ast.Ident)
	if !ok {
		return ""
	}
	return ident.Name
}
