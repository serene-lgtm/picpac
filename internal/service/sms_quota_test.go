package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"
	"pack_mate/internal/dto/request"
)

type fakeSMSRepo struct {
	keys  []string
	usage domain.SMSQuotaUsage
	err   error
}

// TryConsume records the normalized key and charges only successful decisions.
func (r *fakeSMSRepo) TryConsume(_ context.Context, key string, now time.Time, p domain.SMSQuotaPolicy) (domain.SMSQuotaDecision, error) {
	r.keys = append(r.keys, key)
	if r.err != nil {
		return domain.SMSQuotaDecision{}, r.err
	}
	d := p.Check(now, r.usage)
	if d.Allowed {
		r.usage.PhoneDaily++
		r.usage.LastSent = now
		r.usage.GlobalDaily++
		r.usage.GlobalMonthly++
	}
	return d, nil
}

func smsQuotaFixture(repo *fakeSMSRepo) *smsQuotaService {
	cfg := validAuthConfig()
	cfg.PhoneCode.IntervalSeconds = 60
	cfg.SMSRateLimit = config.SMSRateLimitConfig{
		PhoneDailyLimit: 5, GlobalDailyLimit: 150, GlobalMonthlyLimit: 600,
		PhoneHashSecret: strings.Repeat("a", 32),
	}
	quota := NewSMSQuotaService(repo, cfg).(*smsQuotaService)
	quota.now = func() time.Time { return time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC) }
	return quota
}

// TestSMSQuotaReasons checks Beijing resets, longest wait and public errors.
func TestSMSQuotaReasons(t *testing.T) {
	now := smsQuotaFixture(nil).now()
	for _, tc := range []struct {
		usage  domain.SMSQuotaUsage
		public error
		wait   time.Duration
	}{
		{domain.SMSQuotaUsage{LastSent: now.Add(-59 * time.Second)}, ErrPhoneCodeRateLimited, time.Second},
		{domain.SMSQuotaUsage{PhoneDaily: 5, LastSent: now}, ErrPhoneCodeDailyLimit, 10 * time.Hour},
		{domain.SMSQuotaUsage{GlobalDaily: 150}, ErrSMSServiceUnavailable, 10 * time.Hour},
		{domain.SMSQuotaUsage{GlobalMonthly: 600, PhoneDaily: 5}, ErrSMSServiceUnavailable, 58 * time.Hour},
	} {
		repo := &fakeSMSRepo{usage: tc.usage}
		err := smsQuotaFixture(repo).TryConsume(t.Context(), "+8613800138000")
		var limit *SMSLimitError
		if !errors.As(err, &limit) || !errors.Is(err, tc.public) || limit.RetryAfter != tc.wait || repo.usage != tc.usage {
			t.Fatalf("usage=%+v limit=%+v err=%v", tc.usage, limit, err)
		}
	}
}

type smsTestSender struct {
	recordingPhoneVerificationService
	calls int
}

// SendCode simulates an unsuccessful attempt with no actual network calls.
func (s *smsTestSender) SendCode(context.Context, string) error {
	s.calls++
	return s.err
}

// TestSMSSendChargesAttempts checks normalization, no refund and fail-closed storage.
func TestSMSSendChargesAttempts(t *testing.T) {
	for _, failure := range []error{nil, context.DeadlineExceeded, errPhoneCodeRateLimited} {
		repo := &fakeSMSRepo{}
		sender := &smsTestSender{}
		sender.err = failure
		svc := &authService{env: "prod", verification: sender, limitSMS: true, smsQuota: smsQuotaFixture(repo)}
		send := func(phone string) error {
			return svc.SendPhoneCode(t.Context(), request.SendPhoneCodeInput{Phone: phone})
		}
		if err := send("123"); err == nil || len(repo.keys) > 0 || sender.calls > 0 {
			t.Fatal("invalid phone reached quota or provider")
		}
		if err := send("13800138000"); !errors.Is(err, failure) {
			t.Fatalf("first send: %v", err)
		}
		if err := send(" +8613800138000 "); !errors.Is(err, ErrPhoneCodeRateLimited) || sender.calls != 1 || repo.usage.GlobalMonthly != 1 || repo.usage.PhoneDaily != 1 {
			t.Fatalf("second send: %v %+v", err, repo)
		}
		if len(repo.keys) != 2 || repo.keys[0] != repo.keys[1] || len(repo.keys[0]) != 64 || strings.Contains(repo.keys[0], "13800138000") {
			t.Fatal("expected one pseudonymous key for both forms")
		}
		repo.err = errors.New("private database details")
		if err := send("13800138000"); err != ErrSMSServiceUnavailable || sender.calls != 1 {
			t.Fatalf("storage failure: %v", err)
		}
		svc.smsQuota = nil
		if err := send("13800138000"); err != ErrSMSServiceUnavailable || sender.calls != 1 {
			t.Fatal("missing limiter allowed a send")
		}
	}
}

// TestDevSMSQuota exercises limits in dev without contacting PNVS.
func TestDevSMSQuota(t *testing.T) {
	sender := &smsTestSender{}
	svc := &authService{env: "dev", verification: sender, limitSMS: true, smsQuota: smsQuotaFixture(&fakeSMSRepo{})}
	input := request.SendPhoneCodeInput{Phone: "13800138000"}
	if err := svc.SendPhoneCode(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if err := svc.SendPhoneCode(t.Context(), input); !errors.Is(err, ErrPhoneCodeRateLimited) || sender.calls != 0 {
		t.Fatal("dev must simulate the provider")
	}
}
