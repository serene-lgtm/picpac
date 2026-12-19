package mongodb

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"pack_mate/internal/config"
	"pack_mate/internal/domain"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// TestItemDeleteTransaction checks stored references, rollback and legacy reads on an isolated replica set.
func TestItemDeleteTransaction(t *testing.T) {
	uri := os.Getenv("PICPAC_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires a temporary replica set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := New(config.MongoConfig{URI: uri, Database: "item_delete_test_" + bson.NewObjectID().Hex(), ConnectTimeoutSeconds: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	db := conn.Database
	defer func() { _ = db.Drop(ctx) }()
	items, packs, lists := NewItemRepository(db), NewPackRepository(db), NewChecklistRepository(db)
	uid, foreign := bson.NewObjectID(), bson.NewObjectID()
	target := domain.Item{ID: bson.NewObjectID(), UserID: uid, Name: "护照", Status: domain.ItemStatusCreated}
	keep := domain.Item{ID: bson.NewObjectID(), UserID: uid, Status: domain.ItemStatusCreated}
	legacy := domain.Item{ID: bson.NewObjectID(), UserID: uid, Status: domain.ItemStatusDeleted}
	if err := items.CreateMany(ctx, []domain.Item{target, keep, legacy}); err != nil {
		t.Fatal(err)
	}
	makeLine := func(id bson.ObjectID, status domain.LineItemStatus) domain.LineItem {
		return domain.LineItem{ID: bson.NewObjectID(), ReferenceType: domain.LineItemTypeItem, ReferenceID: id, Status: status}
	}
	snapshot := domain.LineItem{
		ID: bson.NewObjectID(), ReferenceType: domain.LineItemTypeSnapshot,
		Snapshot: &domain.ItemSnapshot{Name: target.Name}, Status: domain.LineItemStatusChecked,
	}
	missing := bson.NewObjectID()
	var packIDs, listIDs []bson.ObjectID
	for _, owner := range []bson.ObjectID{uid, uid, foreign} {
		pack := domain.Pack{
			ID: bson.NewObjectID(), UserID: owner, Name: "雪山", Status: domain.PackStatusCreated,
			Items: []bson.ObjectID{target.ID, keep.ID, target.ID, legacy.ID, missing},
		}
		list := domain.Checklist{
			ID: bson.NewObjectID(), UserID: owner, Name: "雪山", Status: domain.ChecklistStatusCreated,
			Items: []domain.LineItem{
				makeLine(target.ID, domain.LineItemStatusChecked),
				snapshot,
				makeLine(keep.ID, domain.LineItemStatusUnchecked),
				makeLine(target.ID, domain.LineItemStatusUnchecked),
				makeLine(legacy.ID, domain.LineItemStatusChecked),
				makeLine(missing, domain.LineItemStatusUnchecked),
			},
		}
		if err := packs.Create(ctx, &pack); err != nil {
			t.Fatal(err)
		}
		if err := lists.Create(ctx, &list); err != nil {
			t.Fatal(err)
		}
		packIDs = append(packIDs, pack.ID)
		listIDs = append(listIDs, list.ID)
	}
	// Reject the last write to verify rollback of both preceding updates.
	setValidator := func(rule bson.M) {
		t.Helper()
		if err := db.RunCommand(ctx, bson.D{{Key: "collMod", Value: checklistCollectionName}, {Key: "validator", Value: rule}}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	setValidator(bson.M{"itm.rid": target.ID})
	if err := items.DeleteByID(ctx, target.ID); err == nil {
		t.Fatal("expected validation failure")
	}
	saved, err := items.GetByID(ctx, target.ID)
	if err != nil || saved.Status != domain.ItemStatusCreated {
		t.Fatalf("item not rolled back: %+v %v", saved, err)
	}
	before, err := packs.GetByID(ctx, packIDs[0])
	if err != nil || !slices.Equal(before.Items, []bson.ObjectID{target.ID, keep.ID, target.ID}) {
		t.Fatalf("pack not rolled back or legacy ID visible: %+v %v", before, err)
	}
	setValidator(bson.M{})
	if err := items.DeleteByID(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if err := items.DeleteByID(ctx, target.ID); !errors.Is(err, mongo.ErrNoDocuments) {
		t.Fatalf("repeated delete: %v", err)
	}
	if err := items.Update(ctx, &target); !errors.Is(err, mongo.ErrNoDocuments) {
		t.Fatalf("stale edit resurrected item: %v", err)
	}
	saved, err = items.GetByID(ctx, target.ID)
	if err != nil || saved.Status != domain.ItemStatusDeleted {
		t.Fatalf("item not soft-deleted: %+v %v", saved, err)
	}
	for i, id := range packIDs {
		var pack packDocument
		var list checklistDocument
		if err := packs.collection.FindOne(ctx, bson.M{"_id": id}).Decode(&pack); err != nil {
			t.Fatal(err)
		}
		if err := lists.collection.FindOne(ctx, bson.M{"_id": listIDs[i]}).Decode(&list); err != nil {
			t.Fatal(err)
		}
		if pack.UserID == foreign {
			if len(pack.Items) != 5 || len(list.Items) != 6 {
				t.Fatal("modified another owner's data")
			}
			continue
		}
		if !slices.Equal(pack.Items, []bson.ObjectID{keep.ID, legacy.ID, missing}) ||
			len(list.Items) != 4 || list.Items[0].ID != snapshot.ID ||
			list.Items[1].ReferenceID != keep.ID || list.Items[2].ReferenceID != legacy.ID ||
			list.Items[3].ReferenceID != missing {
			t.Fatalf("wrong stored references: %+v %+v", pack.Items, list.Items)
		}
		if pack.UpdatedAt.IsZero() || !pack.UpdatedAt.Equal(saved.UpdatedAt) || !list.UpdatedAt.Equal(saved.UpdatedAt) {
			t.Fatal("inconsistent timestamps")
		}
	}
	found, err := packs.SearchByKeywordAndUserID(ctx, uid, "雪山")
	if err != nil || len(found) != 2 || !slices.Equal(found[0].Items, []bson.ObjectID{keep.ID}) {
		t.Fatalf("pack search: %+v %v", found, err)
	}
	checklists, err := lists.ListByUserID(ctx, uid)
	if err != nil || len(checklists) != 2 || len(checklists[0].Items) != 2 {
		t.Fatalf("list results: %+v %v", checklists, err)
	}
	detail, err := lists.GetByID(ctx, listIDs[0])
	if err != nil || len(detail.Items) != 2 ||
		detail.Items[0].Snapshot == nil || detail.Items[0].Snapshot.Name != target.Name ||
		detail.Items[0].Status != domain.LineItemStatusChecked || detail.Items[1].ReferenceID != keep.ID {
		t.Fatalf("checklist detail: %+v %v", detail, err)
	}
}
