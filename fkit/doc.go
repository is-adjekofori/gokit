// Package fkit provides three-state typed domain fields with built-in JSON
// marshaling, database/sql scanning/valuing, and tag-based validation.
//
// # Three-State Lifecycle
//
// Every field tracks three distinct states:
//   - unset: never assigned; [driver.Valuer] returns an error so forgotten
//     fields are not silently written to the database as NULL.
//   - null: explicitly assigned NULL (via SetNull, SetPtr(nil), JSON null, or
//     SQL NULL).
//   - set: holds a concrete typed value.
//
// # Available Field Types
//
//   - [StringField] ([String]) — strings with length, email, UUID, URL, and format rules
//   - [Int64Field] ([Int64]) — 64-bit integers with numeric range rules
//   - [Float64Field] ([Float64]) — floating-point numbers with range rules
//   - [BoolField] ([Bool]) — booleans with SQL 0/1 and text scanning
//   - [DateTimeField] ([DateTime]) — RFC 3339 timestamps with past/future range checks
//   - [EnumStringField] ([EnumString]) — typed string enums validated against allowed values
//   - [PasswordField] ([Password]) — plaintext-to-bcrypt hashed passwords
//   - [ToOneReference] ([Ref]) — foreign-key IDs with an optional loaded entity
package fkit
