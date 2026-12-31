package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"
	"pack_mate/internal/repository"
)

var (
	// ErrPhoneCodeDailyLimit indicates the phone has no remaining sends today.
	ErrPhoneCodeDailyLimit = errors.New("phone code daily limit reached")
	// ErrSMSServiceUnavailable hides global quota and storage details.
	ErrSMSServiceUnavailable = errors.New("sms service unavailable")
)

// SMSLimitError carries a retry delay alongside a stable public error.
type SMSLimitError struct {
	Cause      error
	RetryAfter time.Duration
}

// Error returns only the public error.
func (e *SMSLimitError) Error() string { return e.Cause.Error() }

// Unwrap preserves errors.Is support for the handler.
func (e *SMSLimitError) Unwrap() error { return e.Cause }

// SMSQuotaService charges attempts before contacting the SMS provider.
type SMSQuotaService interface {
	TryConsume(ctx context.Context, normalizedPhone string) error
}

type smsQuotaService struct {
	repo   repository.SMSQuotaRepository
	secret []byte
	policy domain.SMSQuotaPolicy
	now    func() time.Time
}

// NewSMSQuotaService builds a limiter from validated authentication settings.
func NewSMSQuotaService(repo repository.SMSQuotaRepository, cfg config.AuthConfig) SMSQuotaService {
	limits := cfg.SMSRateLimit
	return &smsQuotaService{
		repo:   repo,
		secret: []byte(limits.PhoneHashSecret),
		now:    time.Now,
		policy: domain.SMSQuotaPolicy{
			PhoneInterval:      time.Duration(cfg.PhoneCode.IntervalSeconds) * time.Second,
			PhoneDailyLimit:    limits.PhoneDailyLimit,
			GlobalDailyLimit:   limits.GlobalDailyLimit,
			GlobalMonthlyLimit: limits.GlobalMonthlyLimit,
		},
	}
}

func smsPhoneHash(secret []byte, normalizedPhone string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(normalizedPhone))
	return hex.EncodeToString(mac.Sum(nil))
}

// TryConsume permanently charges the phone and site even if the subsequent send fails.
func (s *smsQuotaService) TryConsume(ctx context.Context, normalizedPhone string) error {
	key := smsPhoneHash(s.secret, normalizedPhone)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	now := s.now().In(beijingTime)
	decision, err := s.repo.TryConsume(ctx, key, now, s.policy)
	if err != nil {
		slog.Error("sms_quota_unavailable")
		return ErrSMSServiceUnavailable
	}
	if !decision.Allowed {
		cause := ErrSMSServiceUnavailable
		switch decision.Reason {
		case domain.SMSPhoneInterval:
			cause = ErrPhoneCodeRateLimited
		case domain.SMSPhoneDaily:
			cause = ErrPhoneCodeDailyLimit
		}
		slog.Info("sms_rate_limited", "reason", decision.Reason)
		return &SMSLimitError{Cause: cause, RetryAfter: decision.RetryAt.Sub(s.now())}
	}
	count, limit := decision.MonthlyCount, s.policy.GlobalMonthlyLimit
	for _, pct := range []int{80, 90, 100} {
		if (count-1)*100 < limit*pct && count*100 >= limit*pct {
			slog.Warn("sms_quota_warning", "monthly_count", count, "monthly_limit", limit, "percent", pct)
		}
	}
	return nil
}
