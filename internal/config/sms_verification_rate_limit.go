package config

import "fmt"

// SMSVerificationRateLimitConfig controls the shared phone verification window.
type SMSVerificationRateLimitConfig struct {
	Enabled                   *bool `json:"enabled"`
	MaxFailedAttempts         int   `json:"max_failed_attempts"`
	WindowSeconds             int   `json:"window_seconds"`
	ReservationTimeoutSeconds int   `json:"reservation_timeout_seconds"`
}

// Active defaults to enabled only in production.
func (c SMSVerificationRateLimitConfig) Active(env string) bool {
	if c.Enabled == nil {
		return env == "prod"
	}
	return *c.Enabled
}

func (c SMSVerificationRateLimitConfig) validate(env string, auth AuthConfig) error {
	if !c.Active(env) {
		return nil
	}
	if c.MaxFailedAttempts <= 0 || c.WindowSeconds <= 0 {
		return fmt.Errorf("invalid config: auth.sms_verification_rate_limit requires positive limits")
	}
	// Allow both quota writes to finish around the provider call.
	if c.ReservationTimeoutSeconds-6 <= auth.PhoneCode.RequestTimeoutSeconds {
		return fmt.Errorf("invalid config: verification reservation must exceed provider timeout plus 6 seconds")
	}
	return auth.SMSRateLimit.validateSecret(auth.AccessTokenSecret)
}
