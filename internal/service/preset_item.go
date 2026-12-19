package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"
	"pack_mate/internal/repository"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ErrInvalidPresetSelection indicates empty, duplicate or unknown keys.
var ErrInvalidPresetSelection = errors.New("invalid item_keys")

// PresetService manages the shared catalog and creates independent personal copies.
type PresetService struct {
	repo       repository.PresetRepository
	categories CategoryService
}

// NewPresetService creates a preset catalog service.
func NewPresetService(repo repository.PresetRepository, categories CategoryService) *PresetService {
	return &PresetService{repo: repo, categories: categories}
}

// Seed resolves system categories before writing any presets.
func (s *PresetService) Seed(ctx context.Context, seeds []config.PresetSeed) error {
	categories, err := s.categories.ListCategories(ctx)
	if err != nil {
		return err
	}
	ids := make(map[string]bson.ObjectID, len(categories))
	for _, c := range categories {
		ids[c.Key] = c.ID
	}
	items := make([]domain.PresetItem, 0, len(seeds))
	for i, p := range seeds {
		id, ok := ids[p.CategoryKey]
		if !ok {
			return fmt.Errorf("preset %q: unknown category %q", p.Key, p.CategoryKey)
		}
		items = append(items, domain.PresetItem{Key: p.Key, Name: p.Name, CategoryID: id, IconObjectKey: p.IconObjectKey, SortOrder: i})
	}
	return s.repo.UpsertPresets(ctx, items)
}

// ListGroups orders categories by first appearance and items by seed order.
func (s *PresetService) ListGroups(ctx context.Context) ([]domain.PresetGroup, error) {
	items, err := s.repo.ListPresets(ctx)
	if err != nil {
		return nil, err
	}
	categories, err := s.categories.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[bson.ObjectID]domain.Category, len(categories))
	for _, c := range categories {
		byID[c.ID] = c
	}
	indexes := make(map[bson.ObjectID]int)
	groups := make([]domain.PresetGroup, 0)
	for _, p := range items {
		i, ok := indexes[p.CategoryID]
		if !ok {
			c, found := byID[p.CategoryID]
			if !found {
				return nil, fmt.Errorf("missing category for preset %q", p.Key)
			}
			i = len(groups)
			indexes[p.CategoryID] = i
			groups = append(groups, domain.PresetGroup{Category: c})
		}
		groups[i].Items = append(groups[i].Items, p)
	}
	return groups, nil
}

// Import copies only server-defined fields for the authenticated user.
func (s *PresetService) Import(ctx context.Context, userID string, keys []string) (int64, error) {
	uid, err := parseObjectID(userID)
	if err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, ErrInvalidPresetSelection
	}
	presets, err := s.repo.ListPresets(ctx)
	if err != nil {
		return 0, err
	}
	available := make(map[string]domain.PresetItem, len(presets))
	for _, p := range presets {
		available[p.Key] = p
	}
	if len(keys) > len(available) {
		return 0, ErrInvalidPresetSelection
	}
	now := time.Now().UTC()
	items := make([]domain.Item, 0, len(keys))
	for _, key := range keys {
		p, ok := available[key]
		if !ok {
			return 0, ErrInvalidPresetSelection
		}
		delete(available, key)
		items = append(items, domain.Item{
			ID: bson.NewObjectID(), UserID: uid, Name: p.Name, CategoryID: p.CategoryID,
			IconObjectKey: p.IconObjectKey, PresetKey: p.Key, Status: domain.ItemStatusCreated, CreatedAt: now, UpdatedAt: now,
		})
	}
	return s.repo.ImportPresets(ctx, items)
}
