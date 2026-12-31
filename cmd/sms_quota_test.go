package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/repository/mongodb"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/bcrypt"
)

func smsRouteDB(t *testing.T) *mongo.Database {
	t.Helper()
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary MongoDB replica set")
	}
	db, err := mongodb.New(config.MongoConfig{URI: uri, Database: "sms_route_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := db.Database.Drop(ctx); err != nil {
			t.Error(err)
		}
		if err := db.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return db.Database
}

// TestSMSRoute exercises the unauthenticated HTTP route against isolated real counters without PNVS.
func TestSMSRoute(t *testing.T) {
	db := smsRouteDB(t)
	enabled := true
	cfg := &config.Configuration{Env: "dev"}
	cfg.Auth.PhoneCode.IntervalSeconds = 60
	cfg.Auth.SMSRateLimit = config.SMSRateLimitConfig{Enabled: &enabled, PhoneHashSecret: strings.Repeat("t", 32), PhoneDailyLimit: 2, GlobalDailyLimit: 2, GlobalMonthlyLimit: 3}
	router, err := newRouter(cfg, nil, db)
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

// TestSMSVerificationRoutes exercises shared limits using the local dev verifier.
func TestSMSVerificationRoutes(t *testing.T) {
	db := smsRouteDB(t)
	enabled := true
	cfg := &config.Configuration{Env: "dev"}
	cfg.Auth.AccessTokenSecret = "test-secret"
	cfg.Auth.AccessTokenTTLSeconds = 3600
	cfg.Auth.RefreshTokenTTLSeconds = 86400
	cfg.Auth.Password.BcryptCost = bcrypt.MinCost
	cfg.Auth.SMSRateLimit.PhoneHashSecret = strings.Repeat("v", 32)
	cfg.Auth.SMSVerificationRateLimit = config.SMSVerificationRateLimitConfig{
		Enabled: &enabled, MaxFailedAttempts: 5, WindowSeconds: 300, ReservationTimeoutSeconds: 30,
	}
	router, err := newRouter(cfg, nil, db)
	if err != nil {
		t.Fatal(err)
	}
	post := func(path, body, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: status %d, want %d", path, rec.Code, want)
		}
		if want == 429 {
			wait, err := strconv.Atoi(rec.Header().Get("Retry-After"))
			if err != nil || wait < 290 || wait > 300 || rec.Body.String() != `{"error":"phone code verification too frequently"}` {
				t.Fatalf("invalid verification limit response: %v %s", rec.Header(), rec.Body)
			}
		}
		return rec
	}
	const (
		login      = "phone/code/login"
		reset      = "password/reset"
		correct    = `{"phone":"13800138000","code":"123456"}`
		wrong      = `{"phone":"+8613800138000","code":"654321"}`
		password   = `{"phone":"13800138000","password":"OldPass2026!"}`
		wrongReset = `{"phone":"13800138000","code":"654321","new_password":"NewPass2026!"}`
	)
	post(login, wrong, "", 400)
	var session struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(post(login, correct, "", 200).Body.Bytes(), &session); err != nil || session.AccessToken == "" {
		t.Fatal("missing test session")
	}
	token := session.AccessToken
	post("password/setup", password, token, 200)
	post(reset, wrongReset, "", 401)
	post(reset, strings.Replace(wrongReset, "13800138000", "13900139000", 1), token, 403)
	post(login, `{"phone":"13800138000","code":"a"}`, "", 400)
	post(login, wrong, "", 400)
	post("phone/login", wrong, "", 400)
	post(login, wrong, "", 400)
	post(reset, wrongReset, token, 400)
	post("phone/code", `{"phone":"13800138000"}`, "", 200)
	post(reset, wrongReset, token, 400)
	post(login, correct, "", 429)
	post("phone/login", correct, "", 429)
	post(reset, strings.Replace(wrongReset, "654321", "123456", 1), token, 429)
	post("phone/password/login", password, "", 200)
	post("phone/code", `{"phone":"13800138000"}`, "", 200)
	post(login, strings.Replace(correct, "13800138000", "13900139000", 1), "", 200)
}
