package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/is-adjekofori/gokit/mkit"
	"gopkg.in/yaml.v3"
)

const defaultConfigFilename = "mkit.config.yml"

// Config holds project-level defaults loaded from mkit.config.yml (overridable by CLI flags).
type Config struct {
	Dialect       string   `yaml:"dialect,omitempty"`
	DialectImport string   `yaml:"dialect_import,omitempty"`
	MigrationsDir string   `yaml:"migrations_dir"`
	Numbering     string   `yaml:"numbering"`
	Packages      []string `yaml:"packages"`
	Driver        string   `yaml:"driver,omitempty"`
	DriverImport  string   `yaml:"driver_import,omitempty"`
	DSNEnv        string   `yaml:"dsn_env,omitempty"`
	TableName     string   `yaml:"table_name,omitempty"`
}

func defaultConfig() *Config {
	return &Config{
		MigrationsDir: mkit.DefaultMigrationsDir,
		Numbering:     string(mkit.NumberingSequential),
		Packages:      []string{"."},
	}
}

func loadConfig(workDir, cfgPath string, explicit bool) (*Config, error) {
	cfg := defaultConfig()
	if cfgPath == "" {
		cfgPath = defaultConfigFilename
	}
	fullPath := cfgPath
	if !filepath.IsAbs(fullPath) {
		fullPath = filepath.Join(workDir, fullPath)
	}

	raw, err := os.ReadFile(fullPath)
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", cfgPath, err)
	}

	var parsed Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&parsed); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse config %q: %w", cfgPath, err)
	}

	if v := strings.TrimSpace(parsed.Dialect); v != "" {
		cfg.Dialect = v
	}
	if v := strings.TrimSpace(parsed.DialectImport); v != "" {
		cfg.DialectImport = v
	}
	if v := strings.TrimSpace(parsed.MigrationsDir); v != "" {
		cfg.MigrationsDir = v
	}
	if v := strings.TrimSpace(parsed.Numbering); v != "" {
		cfg.Numbering = v
	}
	if len(parsed.Packages) > 0 {
		cfg.Packages = parsed.Packages
	}
	if v := strings.TrimSpace(parsed.Driver); v != "" {
		cfg.Driver = v
	}
	if v := strings.TrimSpace(parsed.DriverImport); v != "" {
		cfg.DriverImport = v
	}
	if v := strings.TrimSpace(parsed.DSNEnv); v != "" {
		cfg.DSNEnv = v
	}
	if v := strings.TrimSpace(parsed.TableName); v != "" {
		cfg.TableName = v
	}
	return cfg, nil
}

func writeConfigFile(workDir, cfgPath string, cfg *Config, force bool) (string, error) {
	if cfgPath == "" {
		cfgPath = defaultConfigFilename
	}
	fullPath := cfgPath
	if !filepath.IsAbs(fullPath) {
		fullPath = filepath.Join(workDir, fullPath)
	}
	if !force {
		if _, err := os.Stat(fullPath); err == nil {
			return "", fmt.Errorf("config file %q already exists (use --force to overwrite)", cfgPath)
		}
	}

	var buf bytes.Buffer
	buf.WriteString("# mkit configuration — https://github.com/is-adjekofori/gokit\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		_ = enc.Close()
		return "", fmt.Errorf("encode config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("close config encoder: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return "", fmt.Errorf("create config parent dir: %w", err)
	}
	if err := os.WriteFile(fullPath, buf.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("write config %q: %w", cfgPath, err)
	}
	return fullPath, nil
}

func resolvePath(workDir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(workDir, p)
}
