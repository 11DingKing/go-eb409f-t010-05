package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds all runtime configuration for the dispatch system.
type Config struct {
	// Addr is the listen address for the HTTP server.
	Addr string

	// AnomalyConfirmTimeout is the deadline for confirming a high-risk
	// anomaly (default 15 minutes).
	AnomalyConfirmTimeout time.Duration

	// ShiftDuration is the default length of a single inspection shift.
	ShiftDuration time.Duration

	// EscalationInterval is how often the background worker checks for
	// overdue tasks and anomalies.
	EscalationInterval time.Duration

	// NotificationMaxRetries is the number of delivery attempts before
	// degrading to manual phone notification.
	NotificationMaxRetries int

	// NotificationRetryDelay is the delay between retry attempts.
	NotificationRetryDelay time.Duration

	// EscalationTarget is the role that receives escalated tasks.
	EscalationTarget string
}

// Default returns a Config populated with production defaults.
func Default() Config {
	return Config{
		Addr:                   ":59317",
		AnomalyConfirmTimeout:  15 * time.Minute,
		ShiftDuration:          8 * time.Hour,
		EscalationInterval:     30 * time.Second,
		NotificationMaxRetries: 3,
		NotificationRetryDelay: 200 * time.Millisecond,
		EscalationTarget:       "duty_chief",
	}
}

// FromEnv returns a Config with values overridden from environment variables.
func FromEnv() Config {
	c := Default()
	if v := os.Getenv("ESD_ADDR"); v != "" {
		c.Addr = v
	}
	if v := os.Getenv("ESD_PORT"); v != "" {
		c.Addr = ":" + v
	}
	if v := os.Getenv("ESD_ANOMALY_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.AnomalyConfirmTimeout = d
		}
	}
	if v := os.Getenv("ESD_SHIFT_DURATION"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.ShiftDuration = d
		}
	}
	if v := os.Getenv("ESD_ESCALATION_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.EscalationInterval = d
		}
	}
	if v := os.Getenv("ESD_NOTIFY_RETRIES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.NotificationMaxRetries = n
		}
	}
	if v := os.Getenv("ESD_NOTIFY_RETRY_DELAY"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.NotificationRetryDelay = d
		}
	}
	if v := os.Getenv("ESD_ESCALATION_TARGET"); v != "" {
		c.EscalationTarget = v
	}
	return c
}
