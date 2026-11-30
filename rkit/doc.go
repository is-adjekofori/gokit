// Package rkit provides SQL repository helpers built on [github.com/jmoiron/sqlx],
// a composable [Filter] builder, and optional read-through caching and cache
// invalidation via [ckit.Cacher].
//
// Queries use "?" placeholders internally and are rebound automatically using
// [DefaultDriverName] (defaults to "pgx" for PostgreSQL $1/$2 placeholders).
// All repository helpers return structured [ekit.DomainError] values (such as
// [ekit.ErrNotFound] and [ekit.ErrInternal]).
package rkit
