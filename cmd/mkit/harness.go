package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"text/template"
)

type harnessOptions struct {
	Action        string // "generate" or "inspect"
	MigrationsDir string
	Name          string
	Numbering     string
	DryRun        bool
	NoPrompt      bool
}

type harnessImport struct {
	Alias string
	Path  string
}

type harnessModel struct {
	PkgAlias string
	TypeName string
}

type harnessTemplateData struct {
	Imports       []harnessImport
	Models        []harnessModel
	Action        string
	MigrationsDir string
	Name          string
	Numbering     string
	DryRun        bool
	NoPrompt      bool
}

const harnessTemplateSrc = `// Code generated temporarily by cmd/mkit. DO NOT EDIT.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/is-adjekofori/gokit/mkit"
{{- range .Imports }}
	{{ .Alias }} {{ printf "%q" .Path }}
{{- end }}
)

func main() {
	models := []mkit.Migrator{
{{- range .Models }}
		new({{ .PkgAlias }}.{{ .TypeName }}),
{{- end }}
	}

	switch {{ printf "%q" .Action }} {
	case "inspect":
		schema, err := mkit.Collect(models...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit inspect: %v\n", err)
			os.Exit(1)
		}
		raw, err := mkit.MarshalSchema(schema)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit inspect: %v\n", err)
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(raw)

	case "generate":
		var resolver mkit.RenameResolver
		if !{{ .NoPrompt }} {
			resolver = mkit.NewPromptResolver(os.Stdin, os.Stdout)
		}
		cf, err := mkit.Generate(
			{{ printf "%q" .MigrationsDir }},
			{{ printf "%q" .Name }},
			models,
			resolver,
			mkit.GenerateOptions{
				Numbering: mkit.NumberingStyle({{ printf "%q" .Numbering }}),
				DryRun:    {{ .DryRun }},
			},
		)
		if errors.Is(err, mkit.ErrNoChanges) {
			fmt.Println("No schema changes detected.")
			return
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit generate: %v\n", err)
			os.Exit(1)
		}
		if {{ .DryRun }} {
			raw, err := mkit.MarshalChangelog(cf.Changelog)
			if err != nil {
				fmt.Fprintf(os.Stderr, "mkit generate: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("# Dry run — would write %s (%d operations)\n", cf.Filename, len(cf.Changelog.Operations))
			os.Stdout.Write(raw)
			return
		}
		fmt.Printf("Created changelog: %s (%d operations)\n", cf.Filename, len(cf.Changelog.Operations))
	}
}
`

var harnessTmpl = template.Must(template.New("harness").Parse(harnessTemplateSrc))

func runHarness(workDir string, disc *DiscoverResult, opts harnessOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	src, err := renderHarnessSource(disc.Models, opts)
	if err != nil {
		return err
	}

	// Place the ephemeral runner inside the user's module root so Go permits
	// importing internal/... packages from the user's project.
	tmpDir, err := os.MkdirTemp(disc.ModuleDir, ".mkit-run-*")
	if err != nil {
		return fmt.Errorf("create temp runner dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	mainFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(mainFile, src, 0o600); err != nil {
		return fmt.Errorf("write temp runner: %w", err)
	}

	cmd := exec.Command("go", "run", mainFile)
	cmd.Dir = workDir
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run discovered models: %w", err)
	}
	return nil
}

func renderHarnessSource(models []DiscoveredModel, opts harnessOptions) ([]byte, error) {
	importSet := make(map[string]struct{})
	for _, m := range models {
		importSet[m.ImportPath] = struct{}{}
	}
	paths := make([]string, 0, len(importSet))
	for p := range importSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	aliasByPath := make(map[string]string, len(paths))
	imports := make([]harnessImport, len(paths))
	for i, p := range paths {
		alias := fmt.Sprintf("pkg%d", i)
		aliasByPath[p] = alias
		imports[i] = harnessImport{Alias: alias, Path: p}
	}

	hModels := make([]harnessModel, len(models))
	for i, m := range models {
		hModels[i] = harnessModel{
			PkgAlias: aliasByPath[m.ImportPath],
			TypeName: m.TypeName,
		}
	}

	data := harnessTemplateData{
		Imports:       imports,
		Models:        hModels,
		Action:        opts.Action,
		MigrationsDir: opts.MigrationsDir,
		Name:          opts.Name,
		Numbering:     opts.Numbering,
		DryRun:        opts.DryRun,
		NoPrompt:      opts.NoPrompt,
	}

	var buf bytes.Buffer
	if err := harnessTmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render runner template: %w", err)
	}
	return buf.Bytes(), nil
}
