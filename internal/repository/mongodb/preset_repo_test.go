package mongodb

import (
	"context"
	"os"
	"testing"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestPresetItemDocumentRoundTrip(t *testing.T) {
	item := domain.Item{IconObjectKey: "item_icons/electronics/phone.webp", PresetKey: "phone"}
	got := newDomainItem(newItemDocument(&item))
	if got.IconObjectKey != item.IconObjectKey || got.PresetKey != item.PresetKey || len(got.Photos) != 0 {
		t.Fatalf("bad copy: %+v", got)
	}
	raw, err := bson.Marshal(newItemDocument(&domain.Item{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bson.Raw(raw).LookupErr("pk"); err == nil {
		t.Fatal("non-preset items should not participate in the unique index")
	}
}

// TestPresetTransactions exercises an isolated database on an opt-in disposable replica set.
func TestPresetTransactions(t *testing.T) {
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary replica set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := New(config.MongoConfig{URI: uri, Database: "preset_test_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	repo := NewPresetRepository(conn.Database)
	items := NewItemRepository(conn.Database)
	cat := bson.NewObjectID()
	presets := []domain.PresetItem{{Key: "phone", Name: "手机", CategoryID: cat, SortOrder: 0}, {Key: "charger", Name: "充电器", CategoryID: cat, SortOrder: 1}}
	if err := repo.UpsertPresets(ctx, presets); err != nil {
		t.Fatal(err)
	}
	getPreset := func() presetDocument {
		var doc presetDocument
		if err := repo.presets.FindOne(ctx, bson.M{"key": "phone"}).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	before := getPreset()
	presets[0].Name = "移动电话"
	if err := repo.UpsertPresets(ctx, presets[:1]); err != nil {
		t.Fatal(err)
	}
	if after := getPreset(); after.ID != before.ID || after.Name != presets[0].Name {
		t.Fatalf("unstable upsert: %+v", after)
	}
	got, err := repo.ListPresets(ctx)
	if err != nil || len(got) != 2 || got[1].Key != "charger" {
		t.Fatalf("unlisted entry lost: %v %v", got, err)
	}
	uid := bson.NewObjectID()
	makeItem := func() domain.Item {
		return domain.Item{ID: bson.NewObjectID(), UserID: uid, CategoryID: cat, Name: "手机", PresetKey: "phone", IconObjectKey: "item_icons/electronics/phone.webp", Status: domain.ItemStatusCreated}
	}
	first := makeItem()
	importOne := func(item domain.Item, want int64) {
		n, err := repo.ImportPresets(ctx, []domain.Item{item})
		if err != nil || n != want {
			t.Fatalf("expected %d new items, got %d (%v)", want, n, err)
		}
	}
	importOne(first, 1)
	first.Name = "我的手机"
	if err := items.Update(ctx, &first); err != nil {
		t.Fatal(err)
	}
	importOne(makeItem(), 0)
	saved, err := items.GetByID(ctx, first.ID)
	if err != nil || saved.Name != first.Name || saved.IconObjectKey != first.IconObjectKey {
		t.Fatalf("overwrote personal copy: %+v %v", saved, err)
	}
	other := makeItem()
	other.UserID = bson.NewObjectID()
	importOne(other, 1)
	broken := makeItem()
	broken.PresetKey = "charger"
	conflict := broken
	conflict.PresetKey = "other"
	if _, err := repo.ImportPresets(ctx, []domain.Item{broken, conflict}); err == nil {
		t.Fatal("expected duplicate _id error")
	}
	if all, err := items.ListByUserID(ctx, uid); err != nil || len(all) != 1 {
		t.Fatalf("partial transaction: %+v %v", all, err)
	}
	if err := items.DeleteByID(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	importOne(makeItem(), 1)
}
