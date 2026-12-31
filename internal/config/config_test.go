package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPhoneVerificationEnvironment(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"dev", "prod", "", "production"} {
		t.Run(env, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			body := fmt.Sprintf(`{
				"env":%q,
				"server":{"port":"8080"},
				"oss":{"endpoint":"test","bucket_name":"test","access_key_id":"test","access_key_secret":"test","public_base_url":"test"},
				"dashscope":{"api_key":"test","image_model":"test"},
				"deepseek":{"api_key":"test","model":"test","base_url":"test"},
				"mongo":{"uri":"test","database":"test"},
				"auth":{"access_token_secret":"test","sms_rate_limit":{"phone_hash_secret":"0123456789abcdef0123456789abcdef"},"phone_code":{"dev_fixed_code":"654321","access_key_id":"pnvs-id","access_key_secret":"pnvs-secret","security_token":"pnvs-token","scheme_name":"scheme","sign_name":"sign","template_code":"100001","request_timeout_seconds":15,"valid_time_seconds":240,"interval_seconds":90,"duplicate_policy":2}}
			}`, env)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if env != "dev" && env != "prod" {
				if err == nil {
					t.Fatal("invalid environment must not enable dev authentication")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Env != env || cfg.Auth.PhoneCode != (AliyunPNVSConfig{
				DevFixedCode: "654321",
				AccessKeyID:  "pnvs-id", AccessKeySecret: "pnvs-secret", SecurityToken: "pnvs-token",
				SchemeName: "scheme", SignName: "sign", TemplateCode: "100001",
				RequestTimeoutSeconds: 15, ValidTimeSeconds: 240, IntervalSeconds: 90, DuplicatePolicy: 2,
			}) {
				t.Fatal("environment or PNVS settings were not loaded")
			}
		})
	}
}

// TestSMSRateLimitConfig checks deployment defaults and invalid production settings.
func TestSMSRateLimitConfig(t *testing.T) {
	cfg := SMSRateLimitConfig{PhoneDailyLimit: 5, GlobalDailyLimit: 150, GlobalMonthlyLimit: 600}
	if cfg.Active("dev") || !cfg.Active("prod") || cfg.validate("dev", "") != nil {
		t.Fatal("wrong environment defaults")
	}
	if cfg.validate("prod", "") == nil {
		t.Fatal("missing secret accepted")
	}
	cfg.PhoneHashSecret = "0123456789abcdef0123456789abcdef"
	if cfg.validate("prod", "jwt") != nil || cfg.validate("prod", cfg.PhoneHashSecret) == nil {
		t.Fatal("require an independent secret")
	}
	for _, limits := range [][3]int{{0, 150, 600}, {-1, 150, 600}, {5, 4, 600}, {5, 150, 100}} {
		cfg.PhoneDailyLimit, cfg.GlobalDailyLimit, cfg.GlobalMonthlyLimit = limits[0], limits[1], limits[2]
		if cfg.validate("prod", "jwt") == nil {
			t.Fatalf("invalid quota accepted: %v", limits)
		}
	}
}

// TestVerificationRateLimitConfig checks independent activation and shared secret validation.
func TestVerificationRateLimitConfig(t *testing.T) {
	off := false
	auth := AuthConfig{SMSRateLimit: SMSRateLimitConfig{Enabled: &off}, PhoneCode: AliyunPNVSConfig{RequestTimeoutSeconds: 10}}
	c := SMSVerificationRateLimitConfig{MaxFailedAttempts: 5, WindowSeconds: 300, ReservationTimeoutSeconds: 30}
	if c.Active("dev") || !c.Active("prod") || c.validate("prod", auth) == nil {
		t.Fatal("verification requires a secret even when sending limits are disabled")
	}
	auth.SMSRateLimit.PhoneHashSecret = "0123456789abcdef0123456789abcdef"
	if err := c.validate("prod", auth); err != nil {
		t.Fatal(err)
	}
	for _, limits := range [][3]int{{0, 300, 30}, {5, 0, 30}, {5, 300, 16}} {
		c.MaxFailedAttempts, c.WindowSeconds, c.ReservationTimeoutSeconds = limits[0], limits[1], limits[2]
		if c.validate("prod", auth) == nil {
			t.Fatalf("invalid limits: %v", limits)
		}
	}
}
