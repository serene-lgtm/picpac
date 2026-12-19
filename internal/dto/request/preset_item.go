package request

// ImportPresetsInput selects templates by stable key.
type ImportPresetsInput struct {
	ItemKeys []string `json:"item_keys"`
}
