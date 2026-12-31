package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pack_mate/internal/domain"
	"pack_mate/internal/dto/request"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type verificationRepoStub struct {
	deny                    bool
	reserveErr, finalizeErr error
	expired                 bool
	reservation             domain.SMSVerificationReservation
	outcome                 domain.SMSVerificationOutcome
}

// TryReserve simulates the provider-independent admission decision.
func (r *verificationRepoStub) TryReserve(_ context.Context, key string, id bson.ObjectID, _ domain.SMSVerificationPolicy) (domain.SMSVerificationDecision, error) {
	if r.reserveErr != nil {
		return domain.SMSVerificationDecision{}, r.reserveErr
	}
	if r.deny {
		return domain.SMSVerificationDecision{RetryAfter: 42 * time.Second}, nil
	}
	r.reservation = domain.SMSVerificationReservation{PhoneHash: key, ReservationID: id, ExpiresAt: time.Now().Add(30 * time.Second)}
	return domain.SMSVerificationDecision{Allowed: true, Reservation: r.reservation}, nil
}

// Finalize rejects mismatched reservations or cancellation leaking into the settlement.
func (r *verificationRepoStub) Finalize(ctx context.Context, res domain.SMSVerificationReservation, outcome domain.SMSVerificationOutcome, _ domain.SMSVerificationPolicy) (bool, error) {
	if ctx.Err() != nil || res != r.reservation || res.ReservationID.IsZero() {
		return false, errors.New("invalid settlement")
	}
	r.outcome = outcome
	return !r.expired, r.finalizeErr
}

// TestSMSVerificationService ensures a failed or unconfirmed check never creates a session.
func TestSMSVerificationService(t *testing.T) {
	fault := errors.New("private diagnostics")
	for _, tc := range []struct {
		name        string
		repo        verificationRepoStub
		providerErr error
		code        string
		want        domain.SMSVerificationOutcome
		wantErr     error
	}{
		{name: "invalid format", code: "bad"},
		{name: "denied", repo: verificationRepoStub{deny: true}, wantErr: ErrPhoneVerificationRateLimited},
		{name: "store unavailable", repo: verificationRepoStub{reserveErr: fault}, wantErr: ErrSMSServiceUnavailable},
		{name: "wrong code", code: "654321", want: domain.SMSVerificationFailure},
		{name: "provider unavailable", providerErr: fault, want: domain.SMSVerificationUnavailable, wantErr: ErrPhoneVerificationUnavailable},
		{name: "success not committed", repo: verificationRepoStub{finalizeErr: fault}, want: domain.SMSVerificationSuccess, wantErr: ErrSMSServiceUnavailable},
		{name: "late success", repo: verificationRepoStub{expired: true}, want: domain.SMSVerificationSuccess, wantErr: ErrSMSServiceUnavailable},
		{name: "failure not committed", code: "654321", repo: verificationRepoStub{finalizeErr: fault}, want: domain.SMSVerificationFailure, wantErr: ErrSMSServiceUnavailable},
		{name: "release not committed", providerErr: fault, repo: verificationRepoStub{finalizeErr: fault}, want: domain.SMSVerificationUnavailable, wantErr: ErrSMSServiceUnavailable},
		{name: "success", want: domain.SMSVerificationSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := &fakeUserRepository{}
			tokens := &fakeRefreshTokenRepository{}
			provider := &recordingPhoneVerificationService{verifyErr: tc.providerErr}
			cfg := validAuthConfig()
			cfg.SMSVerificationRateLimit.Enabled = nil
			cfg.SMSRateLimit.PhoneHashSecret = strings.Repeat("k", 32)
			s := NewAuthService(users, &fakeAuthIdentityRepository{}, tokens, &fakeUserPasswordCredentialRepository{}, &fakeAuthUploadService{}, provider,
				NewTokenService(cfg.AccessTokenSecret, time.Hour), cfg, "prod", nil, NewSMSVerificationQuotaService(&tc.repo, cfg))
			code := tc.code
			if code == "" {
				code = "123456"
			}
			result, err := s.LoginWithPhone(t.Context(), request.PhoneLoginInput{Phone: "13800138000", Code: code})
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || strings.Contains(err.Error(), fault.Error()) {
					t.Fatalf("wrong public error %v", err)
				}
			} else if tc.code != "" {
				if err == nil || err.Error() != "phone code is invalid" {
					t.Fatalf("expected invalid code: %v", err)
				}
			} else if err != nil || result == nil {
				t.Fatalf("expected login: %v", err)
			}
			if err != nil && (result != nil || users.created != nil || tokens.created != nil) {
				t.Fatal("login side effects despite failure")
			}
			if tc.repo.outcome != tc.want || (tc.want == 0 && provider.verifyCalls != 0) || (tc.want != 0 && provider.verifyCalls != 1) {
				t.Fatalf("outcome=%v calls=%d", tc.repo.outcome, provider.verifyCalls)
			}
			if tc.want != 0 && tc.repo.reservation.PhoneHash != smsPhoneHash([]byte(cfg.SMSRateLimit.PhoneHashSecret), "+8613800138000") {
				t.Fatal("incorrect quota identity")
			}
			var limit *SMSLimitError
			if tc.repo.deny && (!errors.As(err, &limit) || limit.RetryAfter != 42*time.Second) {
				t.Fatal("retry delay not propagated")
			}
		})
	}
}

// TestVerificationDisconnectedCaller still records a known failure after a disconnect.
func TestVerificationDisconnectedCaller(t *testing.T) {
	repo := &verificationRepoStub{}
	s := NewSMSVerificationQuotaService(repo, validAuthConfig())
	res, err := s.Reserve(t.Context(), "+8613800138000")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.RecordFailure(ctx, res); err != nil || repo.outcome != domain.SMSVerificationFailure {
		t.Fatal("lost verification failure after disconnect")
	}
}
