package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"
	"pack_mate/internal/repository"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ErrPhoneVerificationRateLimited indicates that all verification slots are occupied.
var ErrPhoneVerificationRateLimited = errors.New("phone code verification too frequently")

// SMSVerificationQuotaService tracks checks independently of the SMS send budget.
type SMSVerificationQuotaService interface {
	Reserve(ctx context.Context, normalizedPhone string) (domain.SMSVerificationReservation, error)
	RecordSuccess(context.Context, domain.SMSVerificationReservation) error
	RecordFailure(context.Context, domain.SMSVerificationReservation) error
	Release(context.Context, domain.SMSVerificationReservation) error
}

type smsVerificationQuotaService struct {
	repo   repository.SMSVerificationQuotaRepository
	secret []byte
	policy domain.SMSVerificationPolicy
}

// NewSMSVerificationQuotaService uses the same phone identity as the sending quota.
func NewSMSVerificationQuotaService(repo repository.SMSVerificationQuotaRepository, cfg config.AuthConfig) SMSVerificationQuotaService {
	c := cfg.SMSVerificationRateLimit
	return &smsVerificationQuotaService{
		repo: repo, secret: []byte(cfg.SMSRateLimit.PhoneHashSecret),
		policy: domain.SMSVerificationPolicy{
			MaxFailedAttempts:  c.MaxFailedAttempts,
			Window:             time.Duration(c.WindowSeconds) * time.Second,
			ReservationTimeout: time.Duration(c.ReservationTimeoutSeconds) * time.Second,
		},
	}
}

// Reserve claims a slot before contacting the provider.
func (s *smsVerificationQuotaService) Reserve(ctx context.Context, phone string) (domain.SMSVerificationReservation, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d, err := s.repo.TryReserve(ctx, smsPhoneHash(s.secret, phone), bson.NewObjectID(), s.policy)
	if err != nil {
		slog.Error("sms_verification_quota_unavailable")
		return domain.SMSVerificationReservation{}, ErrSMSServiceUnavailable
	}
	if !d.Allowed {
		slog.Info("sms_verification_rate_limited", "retry_after", d.RetryAfter)
		return domain.SMSVerificationReservation{}, &SMSLimitError{Cause: ErrPhoneVerificationRateLimited, RetryAfter: d.RetryAfter}
	}
	return d.Reservation, nil
}

// RecordSuccess clears failures while retaining other in-flight checks.
func (s *smsVerificationQuotaService) RecordSuccess(ctx context.Context, res domain.SMSVerificationReservation) error {
	return s.finalize(ctx, res, domain.SMSVerificationSuccess)
}

// RecordFailure converts this reservation into one failure.
func (s *smsVerificationQuotaService) RecordFailure(ctx context.Context, res domain.SMSVerificationReservation) error {
	return s.finalize(ctx, res, domain.SMSVerificationFailure)
}

// Release frees the slot without charging for a provider outage.
func (s *smsVerificationQuotaService) Release(ctx context.Context, res domain.SMSVerificationReservation) error {
	return s.finalize(ctx, res, domain.SMSVerificationUnavailable)
}

func (s *smsVerificationQuotaService) finalize(ctx context.Context, res domain.SMSVerificationReservation, outcome domain.SMSVerificationOutcome) error {
	// A disconnected caller must not prevent recording a known result.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	applied, err := s.repo.Finalize(ctx, res, outcome, s.policy)
	if err != nil {
		slog.Error("sms_verification_finalize_failed")
		return ErrSMSServiceUnavailable
	}
	if !applied {
		slog.Warn("sms_verification_reservation_expired")
		return ErrSMSServiceUnavailable
	}
	return nil
}
