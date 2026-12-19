package response

// PresetItem contains a signed icon URL for a selectable item.
type PresetItem struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	IconURL string `json:"icon_url"`
}

// PresetGroup represents a nonempty category of presets.
type PresetGroup struct {
	CategoryKey  string       `json:"category_key"`
	CategoryName string       `json:"category_name"`
	Items        []PresetItem `json:"items"`
}
