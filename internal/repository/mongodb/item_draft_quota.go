package mongodb

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ItemDraftQuotaRepository stores one daily counter per account.
type ItemDraftQuotaRepository struct {
	collection *mongo.Collection
}

// NewItemDraftQuotaRepository creates the shared counter store for AI item drafts.
func NewItemDraftQuotaRepository(db *mongo.Database) *ItemDraftQuotaRepository {
	return &ItemDraftQuotaRepository{collection: db.Collection("item_draft_quotas")}
}

// TryConsume atomically reserves one call. A delayed request cannot reset a newer day.
func (r *ItemDraftQuotaRepository) TryConsume(ctx context.Context, userID bson.ObjectID, day string, limit int) (bool, error) {
	newDay := bson.M{"$lt": bson.A{bson.M{"$ifNull": bson.A{"$day", ""}}, day}}
	hasRoom := bson.M{"$and": bson.A{
		bson.M{"$eq": bson.A{"$day", day}},
		bson.M{"$lt": bson.A{"$cnt", limit}},
	}}
	// No change means the request was denied, even when several servers race.
	next := bson.M{"$switch": bson.M{
		"branches": bson.A{
			bson.M{"case": newDay, "then": bson.M{"_id": userID, "day": day, "cnt": 1}},
			bson.M{"case": hasRoom, "then": bson.M{"_id": userID, "day": day, "cnt": bson.M{"$add": bson.A{"$cnt", 1}}}},
		},
		"default": "$$ROOT",
	}}
	result, err := r.collection.UpdateOne(ctx, bson.M{"_id": userID},
		mongo.Pipeline{{{Key: "$replaceWith", Value: next}}}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		return false, err
	}
	return result.UpsertedCount == 1 || result.ModifiedCount == 1, nil
}
