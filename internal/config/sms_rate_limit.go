package config

import (
	"fmt"
	"strings"
)

// SMSRateLimitConfig controls the shared SMS send budget.
type SMSRateLimitConfig struct {
	Enabled            *bool  `json:"enabled"`
	PhoneDailyLimit    int    `json:"phone_daily_limit"`
	GlobalDailyLimit   int    `json:"global_daily_limit"`
	GlobalMonthlyLimit int    `json:"global_monthly_limit"`
	PhoneHashSecret    string `json:"phone_hash_secret"`
}

// Active defaults to enabled only in production.
func (c SMSRateLimitConfig) Active(env string) bool {
	if c.Enabled == nil {
		return env == "prod"
	}
	return *c.Enabled
}

func (c SMSRateLimitConfig) validate(env, jwtSecret string) error {
	if !c.Active(env) {
		return nil
	}
	if c.PhoneDailyLimit <= 0 || c.PhoneDailyLimit > c.GlobalDailyLimit || c.GlobalDailyLimit > c.GlobalMonthlyLimit {
		return fmt.Errorf("invalid config: require 0 < phone_daily_limit <= global_daily_limit <= global_monthly_limit")
	}
	return c.validateSecret(jwtSecret)
}

func (c SMSRateLimitConfig) validateSecret(jwtSecret string) error {
	secret := strings.TrimSpace(c.PhoneHashSecret)
	if len(secret) < 32 || secret == strings.TrimSpace(jwtSecret) || strings.HasPrefix(secret, "${") {
		return fmt.Errorf("invalid config: auth.sms_rate_limit.phone_hash_secret requires a separate secret of at least 32 bytes")
	}
	return nil
}
