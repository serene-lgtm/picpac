package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"pack_mate/internal/config"
	"pack_mate/internal/repository/mongodb"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// TestSMSRoute exercises the unauthenticated HTTP route against isolated real counters without PNVS.
func TestSMSRoute(t *testing.T) {
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary MongoDB replica set")
	}
	db, err := mongodb.New(config.MongoConfig{URI: uri, Database: "sms_route_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Database.Drop(t.Context()); err != nil {
			t.Error(err)
		}
		if err := db.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	enabled := true
	cfg := &config.Configuration{Env: "dev"}
	cfg.Auth.PhoneCode.IntervalSeconds = 60
	cfg.Auth.SMSRateLimit = config.SMSRateLimitConfig{Enabled: &enabled, PhoneHashSecret: strings.Repeat("t", 32), PhoneDailyLimit: 2, GlobalDailyLimit: 2, GlobalMonthlyLimit: 3}
	router, err := newRouter(cfg, nil, db.Database)
	if err != nil {
		t.Fatal(err)
	}
	send := func(phone string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/phone/code", strings.NewReader(`{"phone":"`+phone+`"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("want %d got %d %s", want, rec.Code, rec.Body)
		}
		if want == 429 {
			seconds, err := strconv.Atoi(rec.Header().Get("Retry-After"))
			if err != nil || seconds < 1 || seconds > 60 {
				t.Fatal("missing or invalid cooldown")
			}
		}
	}
	send("invalid", 400)
	send("13800138000", 200)
	send("+8613800138000", 429)
	send("13800138001", 200)
	send("13800138002", 503)
}
