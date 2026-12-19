package mongodb

import (
	"context"
	"regexp"
	"time"

	"pack_mate/internal/domain"
	"pack_mate/internal/repository"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const itemCollectionName = "items"

type itemDocument struct {
	ID                       bson.ObjectID       `json:"id" bson:"_id,omitempty"`
	UserID                   bson.ObjectID       `json:"user_id" bson:"uid"`
	CategoryID               bson.ObjectID       `json:"category_id" bson:"cid"`
	Name                     string              `json:"name" bson:"nm"`
	Description              string              `json:"description" bson:"desc"`
	IconObjectKey            string              `json:"icon_object_key,omitempty" bson:"iok,omitempty"`
	PresetKey                string              `json:"preset_key,omitempty" bson:"pk,omitempty"`
	Photos                   []itemPhotoDocument `json:"photos" bson:"ph"`
	SourceImageObjectKey     string              `json:"source_image_object_key" bson:"siok,omitempty"`
	ImageThumbnailObjectKey  string              `json:"image_thumbnail_object_key" bson:"itok,omitempty"`
	AIRenderedImageObjectKey string              `json:"ai_rendered_image_object_key" bson:"aiok,omitempty"`
	Status                   domain.ItemStatus   `json:"status" bson:"st"`
	CreatedAt                time.Time           `json:"created_at" bson:"cat"`
	UpdatedAt                time.Time           `json:"updated_at" bson:"uat"`
}

type itemPhotoDocument struct {
	ID               bson.ObjectID `json:"id" bson:"_id"`
	SourceObjectKey  string        `json:"source_object_key" bson:"sok"`
	DisplayObjectKey string        `json:"display_object_key" bson:"dok"`
	CreatedAt        time.Time     `json:"created_at" bson:"cat"`
}

// ItemRepository stores item domain models in MongoDB.
type ItemRepository struct {
	collection *mongo.Collection
}

// NewItemRepository creates a MongoDB-backed item repository.
func NewItemRepository(db *mongo.Database) *ItemRepository {
	return &ItemRepository{
		collection: db.Collection(itemCollectionName),
	}
}

// Create inserts an item document into MongoDB.
func (r *ItemRepository) Create(ctx context.Context, item *domain.Item) error {
	_, err := r.collection.InsertOne(ctx, newItemDocument(item))
	return err
}

// CreateMany inserts item documents into MongoDB in one transaction.
func (r *ItemRepository) CreateMany(ctx context.Context, items []domain.Item) error {
	if len(items) == 0 {
		return nil
	}

	session, err := r.collection.Database().Client().StartSession()
	if err != nil {
		return err
	}
	defer session.EndSession(ctx)

	_, err = session.WithTransaction(ctx, func(sessionCtx context.Context) (any, error) {
		docs := make([]any, 0, len(items))
		for index := range items {
			docs = append(docs, newItemDocument(&items[index]))
		}
		_, err := r.collection.InsertMany(sessionCtx, docs)
		return nil, err
	})
	return err
}

// ListAll returns all non-deleted items ordered by creation time descending.
func (r *ItemRepository) ListAll(ctx context.Context) ([]domain.Item, error) {
	docs, err := r.find(ctx, bson.M{"st": bson.M{"$ne": domain.ItemStatusDeleted}})
	if err != nil {
		return nil, err
	}

	return newDomainItems(docs), nil
}

// ListByUserID returns all items owned by the given user ordered by creation time descending.
func (r *ItemRepository) ListByUserID(ctx context.Context, userID bson.ObjectID) ([]domain.Item, error) {
	docs, err := r.find(ctx, bson.M{
		"uid": userID,
		"st":  bson.M{"$ne": domain.ItemStatusDeleted},
	})
	if err != nil {
		return nil, err
	}

	return newDomainItems(docs), nil
}

// ListByFilter returns non-deleted user items matching the given filters.
func (r *ItemRepository) ListByFilter(ctx context.Context, itemFilter repository.ItemFilter) ([]domain.Item, error) {
	filter := bson.M{
		"uid": itemFilter.UserID,
		"st":  bson.M{"$ne": domain.ItemStatusDeleted},
	}
	if itemFilter.HasCategoryID {
		filter["cid"] = itemFilter.CategoryID
	}
	if itemFilter.HasKeyword {
		filter["$or"] = itemKeywordConditions(itemFilter.Keyword)
	}

	docs, err := r.find(ctx, filter)
	if err != nil {
		return nil, err
	}

	return newDomainItems(docs), nil
}

// SearchByKeyword returns non-deleted items whose names or descriptions contain the keyword.
func (r *ItemRepository) SearchByKeyword(ctx context.Context, keyword string) ([]domain.Item, error) {
	docs, err := r.find(ctx, itemKeywordSearchFilter(keyword))
	if err != nil {
		return nil, err
	}

	return newDomainItems(docs), nil
}

// SearchByKeywordAndUserID returns non-deleted user items whose names or descriptions contain the keyword.
func (r *ItemRepository) SearchByKeywordAndUserID(ctx context.Context, userID bson.ObjectID, keyword string) ([]domain.Item, error) {
	filter := itemKeywordSearchFilter(keyword)
	filter["uid"] = userID

	docs, err := r.find(ctx, filter)
	if err != nil {
		return nil, err
	}

	return newDomainItems(docs), nil
}

// GetByID returns the item with the given ID.
func (r *ItemRepository) GetByID(ctx context.Context, itemID bson.ObjectID) (*domain.Item, error) {
	var doc itemDocument
	if err := r.collection.FindOne(ctx, bson.M{"_id": itemID}).Decode(&doc); err != nil {
		return nil, err
	}

	item := newDomainItem(doc)
	return &item, nil
}

// Update replaces the item document with the given ID.
func (r *ItemRepository) Update(ctx context.Context, item *domain.Item) error {
	doc := newItemDocument(item)
	result, err := r.collection.ReplaceOne(ctx, bson.M{
		"_id": doc.ID,
		"uid": doc.UserID,
		"st":  bson.M{"$ne": domain.ItemStatusDeleted},
	}, doc)
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return mongo.ErrNoDocuments
	}

	return nil
}

// DeleteByID soft-deletes an item and removes its references in one transaction.
func (r *ItemRepository) DeleteByID(ctx context.Context, itemID bson.ObjectID) error {
	db := r.collection.Database()
	session, err := db.Client().StartSession()
	if err != nil {
		return err
	}
	defer session.EndSession(ctx)

	_, err = session.WithTransaction(ctx, func(tx context.Context) (any, error) {
		now := time.Now().UTC()
		var item itemDocument
		err := r.collection.FindOneAndUpdate(tx, bson.M{
			"_id": itemID,
			"st":  bson.M{"$ne": domain.ItemStatusDeleted},
		}, bson.M{
			"$set": bson.M{"st": domain.ItemStatusDeleted, "uat": now},
		}, options.FindOneAndUpdate().SetProjection(bson.M{"uid": 1})).Decode(&item)
		if err != nil {
			return nil, err
		}

		_, err = db.Collection(packCollectionName).UpdateMany(tx, bson.M{
			"uid": item.UserID,
			"st":  bson.M{"$ne": domain.PackStatusDeleted},
			"itm": itemID,
		}, bson.M{
			"$pull": bson.M{"itm": itemID},
			"$set":  bson.M{"uat": now},
		})
		if err != nil {
			return nil, err
		}

		reference := bson.M{"rt": domain.LineItemTypeItem, "rid": itemID}
		return db.Collection(checklistCollectionName).UpdateMany(tx, bson.M{
			"uid": item.UserID,
			"st":  bson.M{"$ne": domain.ChecklistStatusDeleted},
			"itm": bson.M{"$elemMatch": reference},
		}, bson.M{
			"$pull": bson.M{"itm": reference},
			"$set":  bson.M{"uat": now},
		})
	})
	return err
}

// Resolve live references in one query per result set. Older packs and checklists
// may still contain IDs of deleted or missing items.
func activeItemIDs(ctx context.Context, db *mongo.Database, ids []bson.ObjectID) (map[bson.ObjectID]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var active []bson.ObjectID
	err := db.Collection(itemCollectionName).Distinct(ctx, "_id", bson.M{
		"_id": bson.M{"$in": ids},
		"st":  domain.ItemStatusCreated,
	}).Decode(&active)
	if err != nil {
		return nil, err
	}
	result := make(map[bson.ObjectID]bool, len(active))
	for _, id := range active {
		result[id] = true
	}
	return result, nil
}

func itemKeywordSearchFilter(keyword string) bson.M {
	return bson.M{
		"$or": itemKeywordConditions(keyword),
		"st":  bson.M{"$ne": domain.ItemStatusDeleted},
	}
}

func itemKeywordConditions(keyword string) bson.A {
	keywordPattern := bson.M{
		"$regex":   regexp.QuoteMeta(keyword),
		"$options": "i",
	}

	return bson.A{
		bson.M{"nm": keywordPattern},
		bson.M{"desc": keywordPattern},
	}
}

func (r *ItemRepository) find(ctx context.Context, filter bson.M) ([]itemDocument, error) {
	opts := options.Find().SetSort(bson.D{{Key: "cat", Value: -1}})
	cursor, err := r.collection.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	var docs []itemDocument
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}
	if docs == nil {
		return []itemDocument{}, nil
	}

	return docs, nil
}

func newItemDocument(item *domain.Item) itemDocument {
	return itemDocument{
		ID:            item.ID,
		UserID:        item.UserID,
		CategoryID:    item.CategoryID,
		Name:          item.Name,
		IconObjectKey: item.IconObjectKey,
		PresetKey:     item.PresetKey,
		Description:   item.Description,
		Photos:        newItemPhotoDocuments(item.Photos),
		Status:        item.Status,
		CreatedAt:     item.CreatedAt,
		UpdatedAt:     item.UpdatedAt,
	}
}

func newDomainItem(doc itemDocument) domain.Item {
	return domain.Item{
		ID:            doc.ID,
		UserID:        doc.UserID,
		CategoryID:    doc.CategoryID,
		Name:          doc.Name,
		IconObjectKey: doc.IconObjectKey,
		PresetKey:     doc.PresetKey,
		Description:   doc.Description,
		Photos:        newDomainItemPhotos(doc),
		Status:        doc.Status,
		CreatedAt:     doc.CreatedAt,
		UpdatedAt:     doc.UpdatedAt,
	}
}

func newItemPhotoDocuments(photos []domain.ItemPhoto) []itemPhotoDocument {
	if len(photos) == 0 {
		return nil
	}

	docs := make([]itemPhotoDocument, 0, len(photos))
	for _, photo := range photos {
		docs = append(docs, itemPhotoDocument{
			ID:               photo.ID,
			SourceObjectKey:  photo.SourceObjectKey,
			DisplayObjectKey: photo.DisplayObjectKey,
			CreatedAt:        photo.CreatedAt,
		})
	}

	return docs
}

func newDomainItemPhotos(doc itemDocument) []domain.ItemPhoto {
	if len(doc.Photos) > 0 {
		photos := make([]domain.ItemPhoto, 0, len(doc.Photos))
		for _, photoDoc := range doc.Photos {
			photos = append(photos, domain.ItemPhoto{
				ID:               photoDoc.ID,
				SourceObjectKey:  photoDoc.SourceObjectKey,
				DisplayObjectKey: photoDoc.DisplayObjectKey,
				CreatedAt:        photoDoc.CreatedAt,
			})
		}
		return photos
	}

	if doc.SourceImageObjectKey == "" {
		return nil
	}

	displayObjectKey := doc.SourceImageObjectKey
	if doc.AIRenderedImageObjectKey != "" {
		displayObjectKey = doc.AIRenderedImageObjectKey
	}
	return []domain.ItemPhoto{{
		ID:               doc.ID,
		SourceObjectKey:  doc.SourceImageObjectKey,
		DisplayObjectKey: displayObjectKey,
		CreatedAt:        doc.CreatedAt,
	}}
}

func newDomainItems(docs []itemDocument) []domain.Item {
	items := make([]domain.Item, 0, len(docs))
	for _, doc := range docs {
		items = append(items, newDomainItem(doc))
	}

	return items
}
