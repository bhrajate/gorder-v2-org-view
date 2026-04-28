package config

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// Requirement is a single check performed at startup. If Value is
// empty (after viper env/yaml resolution) the service refuses to
// start with a multi-line error listing everything that is missing.
// Using a slice of Requirements (rather than failing on the first)
// surfaces every misconfiguration in one restart.
type Requirement struct {
	Key  string
	Hint string // shown in the error message to nudge operators toward the fix
}

// Validate checks that every required key is non-empty. Intended to
// be called by each service's main right after config load, before
// any adapter construction — that way construction itself can assume
// non-empty strings and not re-check.
func Validate(required []Requirement) error {
	var missing []string
	for _, r := range required {
		if strings.TrimSpace(viper.GetString(r.Key)) == "" {
			line := r.Key
			if r.Hint != "" {
				line += " (" + r.Hint + ")"
			}
			missing = append(missing, line)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("config validation failed; missing keys:\n  - %s",
		strings.Join(missing, "\n  - "))
}

// CommonRequirements are the checks every service shares: broker,
// jaeger and discovery endpoints. Each service appends its own
// domain-specific ones on top.
func CommonRequirements() []Requirement {
	return []Requirement{
		{Key: "jaeger.url", Hint: "set JAEGER_URL or add jaeger.url to global.yaml"},
		{Key: "consul.addr", Hint: "set CONSUL_ADDR or add consul.addr to global.yaml"},
		{Key: "rabbitmq.user", Hint: "set RABBITMQ_USER"},
		{Key: "rabbitmq.password", Hint: "set RABBITMQ_PASSWORD (Secret in prod)"},
		{Key: "rabbitmq.host", Hint: "set RABBITMQ_HOST"},
		{Key: "rabbitmq.port", Hint: "set RABBITMQ_PORT"},
	}
}
