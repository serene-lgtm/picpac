package mongodb

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"pack_mate/internal/domain"
)

func verificationPolicy() domain.SMSVerificationPolicy {
	return domain.SMSVerificationPolicy{MaxFailedAttempts: 5, Window: 5 * time.Minute, ReservationTimeout: 30 * time.Second}
}

// TestVerificationConcurrency races two repository instances against one phone.
func TestVerificationConcurrency(t *testing.T) {
	db := smsTestDB(t)
	repos := []*SMSVerificationQuotaRepository{NewSMSVerificationQuotaRepository(db), NewSMSVerificationQuotaRepository(db)}
	p := verificationPolicy()
	for _, tc := range []struct {
		key          string
		prior, total int
	}{{"new", 0, 20}, {"last", 4, 10}} {
		for range tc.prior {
			d, err := repos[0].TryReserve(t.Context(), tc.key, bson.NewObjectID(), p)
			if err != nil || !d.Allowed {
				t.Fatalf("reserve: %+v %v", d, err)
			}
			if ok, err := repos[0].Finalize(t.Context(), d.Reservation, domain.SMSVerificationFailure, p); err != nil || !ok {
				t.Fatalf("failure: %t %v", ok, err)
			}
		}
		var admitted atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range tc.total {
			wg.Go(func() {
				<-start
				r := repos[i%2]
				d, err := r.TryReserve(t.Context(), tc.key, bson.NewObjectID(), p)
				if err != nil {
					t.Error(err)
					return
				}
				if !d.Allowed {
					if d.RetryAfter <= 0 || d.RetryAfter > p.Window {
						t.Errorf("invalid delay: %v", d.RetryAfter)
					}
					return
				}
				admitted.Add(1)
				if ok, err := r.Finalize(t.Context(), d.Reservation, domain.SMSVerificationFailure, p); err != nil || !ok {
					t.Errorf("settle: %t %v", ok, err)
				}
			})
		}
		close(start)
		wg.Wait()
		if int(admitted.Load()) != 5-tc.prior {
			t.Fatalf("prior=%d admitted=%d", tc.prior, admitted.Load())
		}
		d, err := repos[0].TryReserve(t.Context(), tc.key, bson.NewObjectID(), p)
		if err != nil || d.Allowed || d.RetryAfter < 4*time.Minute || d.RetryAfter > 5*time.Minute {
			t.Fatalf("full: %+v %v", d, err)
		}
	}
}

// TestVerificationLifecycle checks retries, mixed outcomes, BSON ObjectIDs and TTL deadlines.
func TestVerificationLifecycle(t *testing.T) {
	r := NewSMSVerificationQuotaRepository(smsTestDB(t))
	ctx := t.Context()
	p := verificationPolicy()
	const key = "mixed"
	reserve := func(id bson.ObjectID) domain.SMSVerificationReservation {
		t.Helper()
		d, err := r.TryReserve(ctx, key, id, p)
		if err != nil || !d.Allowed || d.Reservation.ReservationID != id {
			t.Fatalf("reserve: %+v %v", d, err)
		}
		return d.Reservation
	}
	settle := func(res domain.SMSVerificationReservation, outcome domain.SMSVerificationOutcome, want bool) {
		t.Helper()
		if ok, err := r.Finalize(ctx, res, outcome, p); err != nil || ok != want {
			t.Fatalf("settle: %v %v", ok, err)
		}
	}
	read := func() verificationQuotaDocument {
		t.Helper()
		var doc verificationQuotaDocument
		if err := r.quotas.FindOne(ctx, bson.M{"_id": key}).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	a := reserve(bson.NewObjectID())
	if again := reserve(a.ReservationID); again != a || len(read().Pending) != 1 {
		t.Fatal("duplicate reservation")
	}
	b := reserve(bson.NewObjectID())
	c := reserve(bson.NewObjectID())
	settle(a, domain.SMSVerificationFailure, true)
	settle(a, domain.SMSVerificationFailure, false)
	d := read()
	if len(d.FailedAt) != 1 || len(d.Pending) != 2 || !d.ExpiresAt.Equal(d.FailedAt[0].Add(p.Window)) {
		t.Fatalf("incorrect failure window: %+v", d)
	}
	settle(b, domain.SMSVerificationSuccess, true)
	d = read()
	if len(d.FailedAt) != 0 || len(d.Pending) != 1 || d.Pending[0].ID != c.ReservationID || !d.ExpiresAt.Equal(c.ExpiresAt) {
		t.Fatalf("lost pending: %+v", d)
	}
	settle(c, domain.SMSVerificationFailure, true)
	settle(reserve(bson.NewObjectID()), domain.SMSVerificationUnavailable, true)
	if d = read(); len(d.FailedAt) != 1 || len(d.Pending) != 0 {
		t.Fatalf("provider error changed failures: %+v", d)
	}
}

// TestVerificationExpiry exercises logical expiry even before the TTL monitor runs.
func TestVerificationExpiry(t *testing.T) {
	r := NewSMSVerificationQuotaRepository(smsTestDB(t))
	p := verificationPolicy()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	stale := domain.SMSVerificationReservation{PhoneHash: "expired", ReservationID: bson.NewObjectID(), ExpiresAt: now.Add(-time.Second)}
	_, err := r.quotas.InsertOne(ctx, verificationQuotaDocument{
		PhoneHash: stale.PhoneHash, ExpiresAt: now.Add(p.Window),
		FailedAt: []time.Time{now.Add(-301 * time.Second), now, now, now, now},
		Pending:  []pendingVerification{{ID: stale.ReservationID, ExpiresAt: stale.ExpiresAt}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Finalize(ctx, stale, domain.SMSVerificationSuccess, p); err != nil || ok {
		t.Fatalf("expired success applied: %v %v", ok, err)
	}
	d, err := r.TryReserve(ctx, stale.PhoneHash, bson.NewObjectID(), p)
	if err != nil || !d.Allowed {
		t.Fatalf("slot not recovered: %+v %v", d, err)
	}
	d, err = r.TryReserve(ctx, stale.PhoneHash, bson.NewObjectID(), p)
	if err != nil || d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > p.ReservationTimeout {
		t.Fatalf("pending delay: %+v %v", d, err)
	}
}
