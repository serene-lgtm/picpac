package config

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// PresetSeed defines one entry in preset_items.json.
type PresetSeed struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	CategoryKey   string `json:"category_key"`
	IconObjectKey string `json:"icon_object_key"`
}

// LoadPresetSeeds validates the full catalog before connecting to MongoDB.
func LoadPresetSeeds(path string) ([]PresetSeed, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Items []PresetSeed `json:"items"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	if len(file.Items) == 0 {
		return nil, fmt.Errorf("preset items are required")
	}
	keyPattern := regexp.MustCompile("^[a-z0-9_]+$")
	seen := make(map[string]bool)
	for i, p := range file.Items {
		if !keyPattern.MatchString(p.Key) || !keyPattern.MatchString(p.CategoryKey) || strings.TrimSpace(p.Name) == "" || seen[p.Key] {
			return nil, fmt.Errorf("invalid or duplicate preset at items[%d]: %q", i, p.Key)
		}
		if p.IconObjectKey != "item_icons/"+p.CategoryKey+"/"+p.Key+".webp" {
			return nil, fmt.Errorf("invalid icon_object_key for preset %q", p.Key)
		}
		seen[p.Key] = true
		file.Items[i].Name = strings.TrimSpace(p.Name)
	}
	return file.Items, nil
}
