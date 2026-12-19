package mongodb

import (
	"context"

	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const presetCollectionName = "preset_items"

type presetDocument struct {
	ID            bson.ObjectID `json:"id" bson:"_id,omitempty"`
	Key           string        `json:"key" bson:"key"`
	Name          string        `json:"name" bson:"nm"`
	CategoryID    bson.ObjectID `json:"category_id" bson:"cid"`
	IconObjectKey string        `json:"icon_object_key" bson:"iok"`
	SortOrder     int           `json:"sort_order" bson:"ord"`
}

// PresetRepository stores shared templates and imports into the items collection.
type PresetRepository struct {
	presets, items *mongo.Collection
}

// NewPresetRepository binds both collections to the same database.
func NewPresetRepository(db *mongo.Database) *PresetRepository {
	return &PresetRepository{db.Collection(presetCollectionName), db.Collection(itemCollectionName)}
}

// ListPresets returns a stable order even when older entries share a position.
func (r *PresetRepository) ListPresets(ctx context.Context) ([]domain.PresetItem, error) {
	cursor, err := r.presets.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "ord", Value: 1}, {Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = cursor.Close(ctx) }()
	var docs []presetDocument
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}
	items := make([]domain.PresetItem, 0, len(docs))
	for _, d := range docs {
		items = append(items, domain.PresetItem{
			Key: d.Key, Name: d.Name, CategoryID: d.CategoryID,
			IconObjectKey: d.IconObjectKey, SortOrder: d.SortOrder,
		})
	}
	return items, nil
}

// UpsertPresets preserves existing IDs and leaves unlisted templates untouched.
func (r *PresetRepository) UpsertPresets(ctx context.Context, items []domain.PresetItem) error {
	writes := make([]mongo.WriteModel, 0, len(items))
	for _, p := range items {
		doc := presetDocument{
			Key: p.Key, Name: p.Name, CategoryID: p.CategoryID,
			IconObjectKey: p.IconObjectKey, SortOrder: p.SortOrder,
		}
		writes = append(writes, mongo.NewUpdateOneModel().SetFilter(bson.M{"key": p.Key}).SetUpdate(bson.M{"$set": doc}).SetUpsert(true))
	}
	_, err := bulkUpsert(ctx, r.presets, writes)
	return err
}

// ImportPresets inserts missing copies without overwriting user changes on retries.
func (r *PresetRepository) ImportPresets(ctx context.Context, items []domain.Item) (int64, error) {
	writes := make([]mongo.WriteModel, 0, len(items))
	for i := range items {
		doc := newItemDocument(&items[i])
		filter := bson.M{"uid": doc.UserID, "pk": doc.PresetKey, "st": domain.ItemStatusCreated}
		writes = append(writes, mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(bson.M{"$setOnInsert": doc}).SetUpsert(true))
	}
	return bulkUpsert(ctx, r.items, writes)
}

func bulkUpsert(ctx context.Context, collection *mongo.Collection, writes []mongo.WriteModel) (int64, error) {
	session, err := collection.Database().Client().StartSession()
	if err != nil {
		return 0, err
	}
	defer session.EndSession(ctx)
	var count int64
	_, err = session.WithTransaction(ctx, func(tx context.Context) (any, error) {
		result, err := collection.BulkWrite(tx, writes)
		if err != nil {
			return nil, err
		}
		count = result.UpsertedCount
		return nil, nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
