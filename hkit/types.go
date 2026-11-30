package hkit

import "time"

type HTTPConfig struct {
	Addr            string // TCP  e.g. ":8080"
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	ShutdownTimeout time.Duration
}
