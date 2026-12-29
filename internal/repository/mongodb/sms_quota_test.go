package mongodb

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func smsTestDB(t *testing.T) *mongo.Database {
	t.Helper()
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary MongoDB replica set")
	}
	conn, err := New(config.MongoConfig{URI: uri, Database: "sms_test_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := conn.Database.Drop(ctx); err != nil {
			t.Error(err)
		}
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return conn.Database
}

func smsTestPolicy() domain.SMSQuotaPolicy {
	return domain.SMSQuotaPolicy{PhoneInterval: time.Minute, PhoneDailyLimit: 5, GlobalDailyLimit: 150, GlobalMonthlyLimit: 600}
}

// TestSMSQuotaConcurrency races the first send and the final global slot.
func TestSMSQuotaConcurrency(t *testing.T) {
	db := smsTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	now := time.Now().In(time.FixedZone("UTC+8", 8*3600)).Truncate(time.Millisecond)
	policy := smsTestPolicy()
	race := func(samePhone bool, denial domain.SMSLimitReason) {
		t.Helper()
		var allowed atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 20 {
			wg.Go(func() {
				<-start
				key := fmt.Sprintf("hash%d", i)
				if samePhone {
					key = "same"
				}
				decision, err := NewSMSQuotaRepository(db).TryConsume(ctx, key, now, policy)
				if err != nil {
					t.Error(err)
					return
				}
				if decision.Allowed {
					allowed.Add(1)
				} else if decision.Reason != denial {
					t.Errorf("unexpected denial: %+v", decision)
				}
			})
		}
		close(start)
		wg.Wait()
		if allowed.Load() != 1 {
			t.Fatalf("allowed %d sends", allowed.Load())
		}
	}
	race(true, domain.SMSPhoneInterval)
	policy.GlobalMonthlyLimit = 2
	policy.GlobalDailyLimit = 2
	policy.PhoneDailyLimit = 2
	race(false, domain.SMSGlobalMonthly)
	repo := NewSMSQuotaRepository(db)
	var global smsGlobalQuotaDocument
	if err := repo.global.FindOne(ctx, bson.M{}).Decode(&global); err != nil || global.DailyCount != 2 || global.MonthlyCount != 2 {
		t.Fatalf("global=%+v err=%v", global, err)
	}
	if n, err := repo.phones.CountDocuments(ctx, bson.M{}); err != nil || n != 2 {
		t.Fatalf("phones=%d err=%v", n, err)
	}
}

// TestSMSQuotaCalendar verifies lazy resets, restart persistence and denied attempts.
func TestSMSQuotaCalendar(t *testing.T) {
	db := smsTestDB(t)
	ctx := t.Context()
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 30, 23, 55, 30, 0, loc)
	policy := smsTestPolicy()
	check := func(at time.Time, phone string, reason domain.SMSLimitReason, monthCount int) {
		t.Helper()
		d, err := NewSMSQuotaRepository(db).TryConsume(ctx, phone, at, policy)
		if err != nil || d.Allowed != (reason == "") || d.Reason != reason || d.MonthlyCount != monthCount {
			t.Fatalf("%v: %+v err=%v", at, d, err)
		}
	}
	for i := range 5 {
		check(now.Add(time.Duration(i)*time.Minute), "a", "", i+1)
	}
	check(now.Add(4*time.Minute+1*time.Second), "a", domain.SMSPhoneInterval, 0)
	check(now.Add(4*time.Minute+30*time.Second), "a", domain.SMSPhoneInterval, 0)
	check(now.Add(5*time.Minute), "a", "", 6)
	next := now.Add(6 * time.Minute)
	for i := range 4 {
		check(next.Add(time.Duration(i)*time.Minute), "a", "", 7+i)
	}
	check(next.Add(4*time.Minute), "a", domain.SMSPhoneDaily, 0)
	policy.GlobalDailyLimit = 5
	check(next.Add(5*time.Minute), "b", domain.SMSGlobalDaily, 0)
	check(now.AddDate(0, 0, 2), "a", "", 1)
	if _, err := NewSMSQuotaRepository(db).TryConsume(ctx, "b", now, policy); err == nil {
		t.Fatal("stale request advanced a prior window")
	}
	check(now.AddDate(0, 0, 2), "b", "", 2)
}

// TestSMSQuotaRollback forces the second write to fail after the phone write.
func TestSMSQuotaRollback(t *testing.T) {
	db := smsTestDB(t)
	ctx := t.Context()
	repo := NewSMSQuotaRepository(db)
	if err := db.CreateCollection(ctx, repo.global.Name(), options.CreateCollection().SetValidator(bson.M{"mcnt": bson.M{"$lt": 1}})); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.TryConsume(ctx, "hash", time.Now(), smsTestPolicy()); err == nil {
		t.Fatal("expected validation failure")
	}
	if n, err := repo.phones.CountDocuments(ctx, bson.M{}); err != nil || n != 0 {
		t.Fatalf("partial charge: %d %v", n, err)
	}
}
