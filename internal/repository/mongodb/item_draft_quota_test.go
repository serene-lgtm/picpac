package mongodb

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pack_mate/internal/config"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// TestItemDraftQuotaConcurrency checks the actual MongoDB update across concurrent callers.
func TestItemDraftQuotaConcurrency(t *testing.T) {
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary MongoDB instance")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := New(config.MongoConfig{URI: uri, Database: "draft_quota_test_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	defer func() { _ = conn.Database.Drop(ctx) }()
	repo := NewItemDraftQuotaRepository(conn.Database)
	user := bson.NewObjectID()
	run := func(day string) {
		t.Helper()
		var wg sync.WaitGroup
		var allowed atomic.Int32
		for range 32 {
			wg.Go(func() {
				ok, err := repo.TryConsume(ctx, user, day, 3)
				if err != nil {
					t.Error(err)
				}
				if ok {
					allowed.Add(1)
				}
			})
		}
		wg.Wait()
		if allowed.Load() != 3 {
			t.Fatalf("%s: expected 3 reservations, got %d", day, allowed.Load())
		}
	}
	run("2026-12-31")
	run("2027-01-01")
	for _, day := range []string{"2026-12-31", "2027-01-01"} {
		if ok, err := repo.TryConsume(ctx, user, day, 3); err != nil || ok {
			t.Fatalf("unexpected reservation on %s: %v, %v", day, ok, err)
		}
	}
	if ok, err := repo.TryConsume(ctx, bson.NewObjectID(), "2027-01-01", 3); err != nil || !ok {
		t.Fatalf("other account should have quota: %v, %v", ok, err)
	}
}
