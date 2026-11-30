package hkit

import "time"

// HTTPConfig holds common HTTP server address and timeout settings.
type HTTPConfig struct {
	Addr            string        // TCP address to listen on, e.g. ":8080".
	ReadTimeout     time.Duration // Maximum duration for reading the entire request.
	WriteTimeout    time.Duration // Maximum duration before timing out writes of the response.
	IdleTimeout     time.Duration // Maximum amount of time to wait for the next keep-alive request.
	ShutdownTimeout time.Duration // Grace period for in-flight requests during server shutdown.
}
