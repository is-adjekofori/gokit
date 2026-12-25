package mkit

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// AppliedRecord describes a single applied migration persisted by a [Provider].
type AppliedRecord struct {
	Version   string
	Name      string
	Checksum  string
	AppliedAt time.Time
}

// Provider executes migrations and persists [AppliedRecord] history.
//
// Provider embeds [Dialect] so callers retain full transparency over rendered
// statements (including offline [Runner.Preview]). All communication with the
// database engine—including connections, transactions, and how or where applied
// migration records are stored—is owned completely by the Provider.
type Provider interface {
	Dialect

	// LoadApplied returns all previously applied migration records.
	//
	// Implementations MUST be strictly read-only: if the provider's persistence
	// store has not been initialized yet, LoadApplied must return an empty slice
	// and a nil error without mutating the store.
	LoadApplied(ctx context.Context) ([]AppliedRecord, error)

	// ApplyUp executes the upward operations for cl (relative to prev) and
	// persists record atomically where supported by the engine, lazily
	// initializing the provider's persistence store if needed. It returns the
	// rendered statements executed for cl (excluding any internal bootstrap).
	ApplyUp(ctx context.Context, cl *Changelog, prev *Schema, record AppliedRecord) ([]string, error)

	// ApplyDown executes the inferred rollback operations for cl (relative to
	// prev) and removes the persisted record for version atomically where
	// supported by the engine. It returns the rendered rollback statements.
	ApplyDown(ctx context.Context, cl *Changelog, prev *Schema, version string) ([]string, error)
}

// ProviderConstructor opens a live [Provider] from a DSN and returns an optional
// cleanup function (for example, closing the underlying connection pool).
type ProviderConstructor func(ctx context.Context, dsn string) (Provider, func() error, error)

var (
	providerMu       sync.RWMutex
	providerRegistry = map[string]ProviderConstructor{}
)

// RegisterProvider registers a [ProviderConstructor] under name (normalized
// lowercase) plus any optional aliases (for example, "postgresql") so CLI tools
// and dynamic callers can open a live [Provider] via [OpenProvider].
func RegisterProvider(name string, opener ProviderConstructor, aliases ...string) error {
	if opener == nil {
		return fmt.Errorf("%w: provider opener must not be nil", ErrUnknownProvider)
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return fmt.Errorf("%w: provider name must not be empty", ErrUnknownProvider)
	}

	providerMu.Lock()
	defer providerMu.Unlock()
	providerRegistry[key] = opener
	for _, alias := range aliases {
		if ak := strings.ToLower(strings.TrimSpace(alias)); ak != "" {
			providerRegistry[ak] = opener
		}
	}
	return nil
}

// HasProvider reports whether a [ProviderConstructor] is registered under name
// (case-insensitive).
func HasProvider(name string) bool {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return false
	}
	providerMu.RLock()
	_, ok := providerRegistry[key]
	providerMu.RUnlock()
	return ok
}

// OpenProvider resolves a registered [ProviderConstructor] by name (case-insensitive)
// and opens a live [Provider] using dsn. The returned cleanup function is
// always non-nil and should be deferred by the caller.
func OpenProvider(ctx context.Context, name, dsn string) (Provider, func() error, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, nil, fmt.Errorf("%w: provider name is required", ErrUnknownProvider)
	}
	providerMu.RLock()
	opener, ok := providerRegistry[key]
	providerMu.RUnlock()
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q (is the provider package imported?)", ErrUnknownProvider, name)
	}

	p, closeFn, err := opener(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		if closeFn != nil {
			_ = closeFn()
		}
		return nil, nil, fmt.Errorf("%w: provider %q returned nil", ErrUnknownProvider, name)
	}
	if closeFn == nil {
		closeFn = func() error { return nil }
	}
	return p, closeFn, nil
}
