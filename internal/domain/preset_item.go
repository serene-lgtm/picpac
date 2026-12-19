package domain

import "go.mongodb.org/mongo-driver/v2/bson"

// PresetItem is a shared template for a personal item.
type PresetItem struct {
	Key           string        `json:"key"`
	Name          string        `json:"name"`
	CategoryID    bson.ObjectID `json:"category_id"`
	IconObjectKey string        `json:"icon_object_key"`
	SortOrder     int           `json:"sort_order"`
}

// PresetGroup contains templates in catalog order.
type PresetGroup struct {
	Category Category
	Items    []PresetItem
}
