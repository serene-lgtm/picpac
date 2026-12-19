package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pack_mate/internal/config"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/drivertest"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/xoptions"
)

// TestLoadPresetSeeds checks startup from the repository root, cmd and an explicit path.
func TestLoadPresetSeeds(t *testing.T) {
	root := t.TempDir()
	cmd := filepath.Join(root, "cmd")
	if err := os.Mkdir(cmd, 0700); err != nil {
		t.Fatal(err)
	}
	const data = `{"items":[{"key":"phone","name":"手机","category_key":"electronics","icon_object_key":"item_icons/electronics/phone.webp"}]}`
	path := filepath.Join(root, "preset_items.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PICPAC_PRESET_CONFIG", "")
	for _, dir := range []string{root, cmd} {
		t.Chdir(dir)
		items, err := loadPresetSeeds()
		if err != nil || len(items) != 1 || items[0].Key != "phone" {
			t.Fatalf("load in %s: %v, %v", dir, items, err)
		}
	}
	t.Setenv("PICPAC_PRESET_CONFIG", filepath.Join(root, "missing.json"))
	if _, err := loadPresetSeeds(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing override must not fall back to defaults: %v", err)
	}
	if err := os.WriteFile("preset_items.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PICPAC_PRESET_CONFIG", "")
	if _, err := loadPresetSeeds(); err == nil {
		t.Fatal("invalid local file was ignored")
	}
	t.Setenv("PICPAC_PRESET_CONFIG", path)
	if _, err := loadPresetSeeds(); err != nil {
		t.Fatal(err)
	}
}

// TestSeedCatalog checks category initialization and keyed preset upserts without a live database.
func TestSeedCatalog(t *testing.T) {
	id := bson.NewObjectID()
	ok := bson.D{{Key: "ok", Value: 1}}
	updated := bson.D{{Key: "ok", Value: 1}, {Key: "n", Value: 1}}
	found := bson.D{{Key: "ok", Value: 1}, {Key: "cursor", Value: bson.M{
		"id": int64(0), "ns": "test.categories",
		"firstBatch": bson.A{bson.M{"_id": id, "key": "electronics"}},
	}}}
	opts := options.Client()
	deployment := drivertest.NewMockDeployment(updated, found, updated, ok)
	if err := xoptions.SetInternalClientOptions(opts, "deployment", deployment); err != nil {
		t.Fatal(err)
	}
	var commands []bson.Raw
	opts.SetMonitor(&event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) {
		commands = append(commands, e.Command)
	}})
	client, err := mongo.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	categories := []config.CategorySeedConfig{{Key: "electronics", Name: "电子设备"}}
	presets := []config.PresetSeed{{Key: "phone", Name: "手机", CategoryKey: "electronics", IconObjectKey: "item_icons/electronics/phone.webp"}}
	if err := seedCatalog(t.Context(), client.Database("test"), categories, presets); err != nil {
		t.Fatal(err)
	}
	if len(commands) != 4 || commands[0].Lookup("update").StringValue() != "categories" ||
		commands[1].Lookup("find").StringValue() != "categories" ||
		commands[2].Lookup("update").StringValue() != "preset_items" ||
		commands[3].Lookup("commitTransaction").Type == 0 {
		t.Fatalf("unexpected startup commands: %v", commands)
	}
	update := commands[2].Lookup("updates", "0").Document()
	if !update.Lookup("upsert").Boolean() || update.Lookup("q", "key").StringValue() != "phone" ||
		update.Lookup("u", "$set", "cid").ObjectID() != id {
		t.Fatalf("unexpected preset upsert: %v", update)
	}
}
