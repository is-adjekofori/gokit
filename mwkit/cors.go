package mwkit

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	defaultCORSAllowedMethods = []string{
		http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
	}
	defaultCORSAllowedHeaders = []string{
		"Accept",
		"Authorization",
		"Content-Type",
	}
)

// CORSConfig configures [Middlewares.CORS].
//
// At least one of AllowedOrigins or AllowOriginFunc must be configured to allow
// cross-origin requests; an empty config denies all cross-origin access.
type CORSConfig struct {
	// AllowedOrigins lists origins permitted to make cross-origin requests.
	// Each entry may be:
	//   - an exact origin (e.g. "https://app.example.com")
	//   - a scheme + subdomain wildcard (e.g. "https://*.example.com")
	//   - the literal wildcard "*" (disallowed when AllowCredentials is true)
	// Trailing slashes on configured origins are trimmed automatically.
	AllowedOrigins []string

	// AllowOriginFunc optionally validates origins dynamically. When non-nil,
	// it is consulted if AllowedOrigins did not already match.
	AllowOriginFunc func(r *http.Request, origin string) bool

	// AllowedMethods lists HTTP methods allowed on cross-origin requests.
	// Defaults to GET, HEAD, POST, PUT, PATCH, DELETE.
	AllowedMethods []string

	// AllowedHeaders lists request headers permitted on cross-origin requests.
	// Defaults to Accept, Authorization, Content-Type. Pass "*" to allow any
	// requested header.
	AllowedHeaders []string

	// ExposedHeaders lists response headers browsers are allowed to read via
	// JavaScript (e.g. "X-Request-ID").
	ExposedHeaders []string

	// AllowCredentials sets Access-Control-Allow-Credentials: true.
	// Cannot be combined with literal "*" in AllowedOrigins.
	AllowCredentials bool

	// MaxAge specifies how long browsers may cache preflight responses.
	// Positive durations of at least 1 second are emitted in
	// Access-Control-Max-Age as integer seconds.
	MaxAge time.Duration

	// OptionsPassthrough forwards preflight OPTIONS requests to the next
	// handler instead of terminating them with 204 No Content.
	OptionsPassthrough bool
}

type subdomainWildcard struct {
	prefix string // e.g. "https://"
	suffix string // e.g. ".example.com" or ".example.com:8443"
}

func (w subdomainWildcard) match(lowerOrigin string) bool {
	if len(lowerOrigin) <= len(w.prefix)+len(w.suffix) {
		return false
	}
	if !strings.HasPrefix(lowerOrigin, w.prefix) || !strings.HasSuffix(lowerOrigin, w.suffix) {
		return false
	}
	sub := lowerOrigin[len(w.prefix) : len(lowerOrigin)-len(w.suffix)]
	if sub[0] == '.' || sub[len(sub)-1] == '.' {
		return false
	}
	// Reject path, query, fragment, or userinfo spoofing inside the wildcard segment.
	return !strings.ContainsAny(sub, "/?#@")
}

// CORS returns a Cross-Origin Resource Sharing middleware configured by cfg.
//
// CORS panics at construction time if cfg.AllowCredentials is true while
// cfg.AllowedOrigins contains the literal wildcard "*", because browsers reject
// wildcard origins with credentials and reflecting arbitrary origins with
// credentials is unsafe.
func (m *Middlewares) CORS(cfg CORSConfig) Middleware {
	var (
		allowAllOrigins bool
		exactOrigins    = make(map[string]struct{}, len(cfg.AllowedOrigins))
		wildcards       []subdomainWildcard
	)

	for _, raw := range cfg.AllowedOrigins {
		o := strings.TrimRight(strings.TrimSpace(raw), "/")
		if o == "" {
			continue
		}
		if o == "*" {
			if cfg.AllowCredentials {
				panic(`mwkit: CORS AllowCredentials cannot be combined with wildcard AllowedOrigins "*"`)
			}
			allowAllOrigins = true
			continue
		}
		lower := strings.ToLower(o)
		if idx := strings.Index(lower, "://*."); idx > 0 {
			prefix := lower[:idx+len("://")]
			suffix := lower[idx+len("://*"):]
			if len(suffix) > 1 && !strings.Contains(suffix, "*") {
				wildcards = append(wildcards, subdomainWildcard{
					prefix: prefix,
					suffix: suffix,
				})
				continue
			}
		}
		exactOrigins[lower] = struct{}{}
	}

	rawMethods := cfg.AllowedMethods
	if len(rawMethods) == 0 {
		rawMethods = defaultCORSAllowedMethods
	}
	allowedMethodsSet := make(map[string]struct{}, len(rawMethods))
	allowedMethodsList := make([]string, 0, len(rawMethods))
	for _, method := range rawMethods {
		upper := strings.ToUpper(strings.TrimSpace(method))
		if upper == "" {
			continue
		}
		if _, dup := allowedMethodsSet[upper]; dup {
			continue
		}
		allowedMethodsSet[upper] = struct{}{}
		allowedMethodsList = append(allowedMethodsList, upper)
	}
	allowedMethodsHeader := strings.Join(allowedMethodsList, ", ")

	rawHeaders := cfg.AllowedHeaders
	if len(rawHeaders) == 0 {
		rawHeaders = defaultCORSAllowedHeaders
	}
	var (
		allowAllHeaders    bool
		allowedHeadersSet  = make(map[string]struct{}, len(rawHeaders))
		allowedHeadersList = make([]string, 0, len(rawHeaders))
	)
	for _, h := range rawHeaders {
		trimmed := strings.TrimSpace(h)
		if trimmed == "" {
			continue
		}
		if trimmed == "*" {
			allowAllHeaders = true
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, dup := allowedHeadersSet[lower]; dup {
			continue
		}
		allowedHeadersSet[lower] = struct{}{}
		allowedHeadersList = append(allowedHeadersList, trimmed)
	}
	allowedHeadersHeader := strings.Join(allowedHeadersList, ", ")

	var exposedList []string
	for _, h := range cfg.ExposedHeaders {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			exposedList = append(exposedList, trimmed)
		}
	}
	exposedHeadersHeader := strings.Join(exposedList, ", ")

	var maxAgeHeader string
	if secs := int(cfg.MaxAge / time.Second); secs > 0 {
		maxAgeHeader = strconv.Itoa(secs)
	}

	isOriginAllowed := func(r *http.Request, origin string) bool {
		if origin == "" {
			return false
		}
		if allowAllOrigins {
			return true
		}
		lower := strings.ToLower(origin)
		if _, ok := exactOrigins[lower]; ok {
			return true
		}
		for _, wc := range wildcards {
			if wc.match(lower) {
				return true
			}
		}
		if cfg.AllowOriginFunc != nil {
			return cfg.AllowOriginFunc(r, origin)
		}
		return false
	}

	areHeadersAllowed := func(reqHeaders string) (string, bool) {
		if strings.TrimSpace(reqHeaders) == "" {
			return "", true
		}
		parts := strings.Split(reqHeaders, ",")
		cleaned := make([]string, 0, len(parts))
		for _, p := range parts {
			name := strings.TrimSpace(p)
			if name == "" {
				continue
			}
			if !allowAllHeaders {
				if _, ok := allowedHeadersSet[strings.ToLower(name)]; !ok {
					return "", false
				}
			}
			cleaned = append(cleaned, name)
		}
		if allowAllHeaders {
			return strings.Join(cleaned, ", "), true
		}
		return allowedHeadersHeader, true
	}

	allowOriginValue := func(origin string) string {
		if allowAllOrigins {
			return "*"
		}
		return origin
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			headers := w.Header()
			addVary(headers, "Origin")

			origin := r.Header.Get("Origin")
			reqMethod := r.Header.Get("Access-Control-Request-Method")
			isPreflight := r.Method == http.MethodOptions && origin != "" && reqMethod != ""

			if isPreflight {
				addVary(headers, "Access-Control-Request-Method")
				addVary(headers, "Access-Control-Request-Headers")

				if isOriginAllowed(r, origin) {
					_, methodOK := allowedMethodsSet[strings.ToUpper(strings.TrimSpace(reqMethod))]
					allowHdrs, headersOK := areHeadersAllowed(r.Header.Get("Access-Control-Request-Headers"))

					if methodOK && headersOK {
						headers.Set("Access-Control-Allow-Origin", allowOriginValue(origin))
						if allowedMethodsHeader != "" {
							headers.Set("Access-Control-Allow-Methods", allowedMethodsHeader)
						}
						if allowHdrs != "" {
							headers.Set("Access-Control-Allow-Headers", allowHdrs)
						}
						if cfg.AllowCredentials {
							headers.Set("Access-Control-Allow-Credentials", "true")
						}
						if maxAgeHeader != "" {
							headers.Set("Access-Control-Max-Age", maxAgeHeader)
						}
					}
				}

				if cfg.OptionsPassthrough {
					next.ServeHTTP(w, r)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}

			if isOriginAllowed(r, origin) {
				headers.Set("Access-Control-Allow-Origin", allowOriginValue(origin))
				if cfg.AllowCredentials {
					headers.Set("Access-Control-Allow-Credentials", "true")
				}
				if exposedHeadersHeader != "" {
					headers.Set("Access-Control-Expose-Headers", exposedHeadersHeader)
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

func addVary(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for token := range strings.SplitSeq(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(token), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}
