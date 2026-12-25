# gokit

[![Go Reference](https://pkg.go.dev/badge/github.com/is-adjekofori/gokit.svg)](https://pkg.go.dev/github.com/is-adjekofori/gokit)
[![CI](https://github.com/is-adjekofori/gokit/actions/workflows/ci.yml/badge.svg)](https://github.com/is-adjekofori/gokit/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/is-adjekofori/gokit)](go.mod)
[![License](https://img.shields.io/github/license/is-adjekofori/gokit)](LICENSE)

<p align="center">
  <img src="./logo.png" alt="gokit" width="260" />
</p>

**gokit** is a Swiss Army knife for developing backend api services in Go. It bundles the everyday building blocks—structured errors, HTTP JSON helpers, logging, caching, validation, typed fields, SQL repository helpers, email, and environment configuration—into small, composable packages so you can bootstrap a backend or API project with far less boilerplate.

> **Status (`v0.x` — Pre-release):** `gokit` is currently in early development and open for feedback. Public APIs may change before `v1.0.0`.

## Installation

```bash
go get github.com/is-adjekofori/gokit@latest
```

Import only the kits you need—each kit lives in its own package under `github.com/is-adjekofori/gokit/<kit>`.

## Kits Overview

| Kit                    | Purpose                   | Highlights                                                                                                                                                       |
| ---------------------- | ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [`ckit`](./ckit)       | Cache management          | `Cacher` interface with Redis (`NewRedisCache`) and in-memory mock (`NewMockCache`) implementations                                                              |
| [`dkit`](./dkit)       | Database connection setup | Driver-agnostic `database/sql` pool setup (`Open`) with startup ping, init queries, and SQLite PRAGMA constants                                                  |
| [`ekit`](./ekit)       | Domain error handling     | Separates internal log context (`msg` + wrapped cause) from safe, user-facing `Details()` for API responses                                                      |
| [`fkit`](./fkit)       | Three-state typed fields  | `unset` / `null` / `set` semantics for `string`, `int64`, `float64`, `bool`, `enum`, `password`, `datetime`, and entity references                               |
| [`hkit`](./hkit)       | HTTP JSON helpers         | Strict JSON request decoding (`ReadJSON`), JSON responses (`WriteJSON`), and automatic `ekit.DomainError` → HTTP status mapping                                  |
| [`lkit`](./lkit)       | Structured logging        | Thin `log/slog` wrapper with a swappable `Logger` interface and context-aware fields (`WithFields`)                                                              |
| [`mailkit`](./mailkit) | Email delivery            | `Mailer` interface with SMTP (`NewSMTPMailer`) and development log (`NewLogMailer`) mailers plus Go HTML/text templates                                          |
| [`mkit`](./mkit)       | Declarative migrations    | Fluent `Migrator` schema API, editable YAML changelogs, vendor dialect subpackages ([`mkit/postgres`](./mkit/postgres)), on-the-fly `Runner`, and `cmd/mkit` CLI |
| [`mwkit`](./mwkit)     | HTTP middlewares          | Zero-dependency `net/http` middlewares (`RequestID`, `Logger`, `Recover`, `CORS`) + `Chain`/`Compose` integrated with `lkit` and `hkit`                         |
| [`rkit`](./rkit)       | SQL repository utilities  | Generic `sqlx` CRUD helpers, composable SQL `Filter` builder, joins, and optional cache integration via `ckit`                                                   |
| [`skit`](./skit)       | Environment settings      | Typed environment variable getters (`GetStr`, `GetInt`, `GetBool`, `GetDuration`, `GetList`) with fallback defaults                                              |
| [`vkit`](./vkit)       | Input validation          | Collects validation errors across `fkit` fields and produces a structured `ekit` bad-data error                                                                  |

## Quick Start

Here is a minimal HTTP endpoint combining `skit`, `lkit`, `ekit`, and `hkit`:

```go
package main

import (
	"context"
	"net/http"

	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/hkit"
	"github.com/is-adjekofori/gokit/lkit"
	"github.com/is-adjekofori/gokit/skit"
)

type CreateUserRequest struct {
	Email string `json:"email"`
}

func main() {
	// 1. Read configuration from environment variables with sensible defaults
	addr := skit.GetStr("HTTP_ADDR", ":8080")
	logLevel := skit.GetStr("LOG_LEVEL", "info")

	// 2. Initialize structured logging and HTTP JSON helpers
	log := lkit.New(&lkit.LogConfig{
		Level:  logLevel,
		Format: "json",
	})
	rw := hkit.NewHttpReadWriter(log)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /users", func(w http.ResponseWriter, r *http.Request) {
		var req CreateUserRequest
		if err := rw.ReadJSON(w, r, &req); err != nil {
			rw.BadRequestResponse(w, r, err)
			return
		}

		if req.Email == "" {
			// 3. Separate internal log context from user-facing API details
			err := ekit.ErrorD(
				"create user: missing email",
				ekit.ErrBadData,
				nil,
				"email is required",
			)
			// 4. Automatically logs the error and writes the matching HTTP status + JSON body
			rw.DomainError2HTTPResponse(w, r, err)
			return
		}

		_ = rw.WriteJSON(w, http.StatusCreated, map[string]string{
			"email": req.Email,
		})
	})

	ctx := context.Background()
	log.Info(ctx, "starting server", "addr", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Error(ctx, "server stopped", "error", err)
	}
}
```

## Documentation

Full API reference documentation is generated from GoDoc comments and available on [pkg.go.dev/github.com/is-adjekofori/gokit](https://pkg.go.dev/github.com/is-adjekofori/gokit).

## What's Next

- Expanding `mkit` with additional SQL vendor implementations (such as SQLite and MySQL) on top of the pluggable `Dialect` and `Provider` interfaces.
- Expanding `mwkit` with additional HTTP middlewares (such as rate limiting, auth helpers, and hardening) and dedicated per-kit `README.md` guides.

Feedback and ideas on new dialects, kits, or ergonomics are always welcome!

## Feedback & Contributing

`gokit` is actively looking for early feedback and collaborators! If you try it out in a project:

- **Found a bug or rough edge?** [Open an issue](https://github.com/is-adjekofori/gokit/issues) with a short repro or description of what felt clunky.
- **Have a feature suggestion?** Open an issue or [Discussion](https://github.com/is-adjekofori/gokit/discussions) to propose a new kit, helper, or improvement you'd find useful in your backend projects.
- **Have ideas for `mkit` dialects, providers, or API ergonomics?** Share your use case and feedback in Issues or Discussions—see [`mkit/README.md`](./mkit/README.md) for the current setup and usage guide.
- **Want to contribute code or docs?** Fork the repo, make your changes on a branch, ensure `go vet ./...` and `go test -race ./...` pass, and open a pull request.

## License

This project is licensed under the terms of the [LICENSE](LICENSE) file.
