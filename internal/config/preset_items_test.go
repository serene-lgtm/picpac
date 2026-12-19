package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidPresetFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.json")
	const valid = `{"key":"phone","name":"手机","category_key":"electronics","icon_object_key":"item_icons/electronics/phone.webp"}`
	for _, data := range []string{``, `{"items":[]}`, `{"items":[` + valid + "," + valid + `]}`, `{"items":[{"key":"phone","name":"手机","category_key":"electronics","icon_object_key":"https://test/phone.webp"}]}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPresetSeeds(path); err == nil {
			t.Fatalf("accepted %q", data)
		}
	}
}
