package service

import (
	"context"
	"errors"
	"testing"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type presetStore struct {
	presets  []domain.PresetItem
	imported []domain.Item
	err      error
}

func (r *presetStore) ListPresets(context.Context) ([]domain.PresetItem, error) {
	return r.presets, r.err
}

func (r *presetStore) UpsertPresets(_ context.Context, items []domain.PresetItem) error {
	r.presets = items
	return r.err
}

func (r *presetStore) ImportPresets(_ context.Context, items []domain.Item) (int64, error) {
	r.imported = items
	return int64(len(items)), r.err
}

func TestPresetCatalog(t *testing.T) {
	ctx := context.Background()
	categorySeeds, err := config.LoadCategorySeeds("../../category.json")
	if err != nil {
		t.Fatal(err)
	}
	cats := &fakeCategoryRepository{}
	for _, c := range categorySeeds.Categories {
		cats.categories = append(cats.categories, domain.Category{ID: bson.NewObjectID(), Key: c.Key, Name: c.Name})
	}
	seeds, err := config.LoadPresetSeeds("../../preset_items.json")
	if err != nil {
		t.Fatal(err)
	}
	store := &presetStore{}
	svc := NewPresetService(store, NewCategoryService(cats))
	if err := svc.Seed(ctx, append(seeds, config.PresetSeed{CategoryKey: "missing"})); err == nil || store.presets != nil {
		t.Fatal("partially seeded invalid catalog")
	}
	if err := svc.Seed(ctx, seeds); err != nil {
		t.Fatal(err)
	}
	groups, err := svc.ListGroups(ctx)
	if err != nil || len(groups) == 0 || groups[0].Category.Key != seeds[0].CategoryKey {
		t.Fatalf("groups: %+v %v", groups, err)
	}
	count := 0
	for _, g := range groups {
		prev := -1
		for _, p := range g.Items {
			if p.SortOrder <= prev || g.Category.ID != p.CategoryID || seeds[p.SortOrder].Key != p.Key {
				t.Fatalf("invalid preset grouping: %+v", p)
			}
			prev = p.SortOrder
			count++
		}
	}
	if count != len(seeds) {
		t.Fatal("incomplete catalog")
	}
	uid := bson.NewObjectID()
	key := seeds[0].Key
	for _, keys := range [][]string{nil, {""}, {key, key}, {key, "missing"}} {
		if _, err := svc.Import(ctx, uid.Hex(), keys); !errors.Is(err, ErrInvalidPresetSelection) || store.imported != nil {
			t.Fatalf("unexpected write for %v: %v", keys, err)
		}
	}
	n, err := svc.Import(ctx, uid.Hex(), []string{key})
	if err != nil || n != 1 {
		t.Fatalf("import: %d %v", n, err)
	}
	item := store.imported[0]
	if item.ID.IsZero() || item.UserID != uid || item.CategoryID != groups[0].Category.ID || item.PresetKey != key || item.IconObjectKey != seeds[0].IconObjectKey || item.Name != seeds[0].Name || len(item.Photos) != 0 || item.Status != domain.ItemStatusCreated {
		t.Fatalf("invalid copy: %+v", item)
	}
	store.err = errors.New("db unavailable")
	if _, err := svc.Import(ctx, uid.Hex(), []string{key}); !errors.Is(err, store.err) {
		t.Fatal(err)
	}
}
