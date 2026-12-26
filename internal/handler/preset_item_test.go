package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pack_mate/internal/domain"
	"pack_mate/internal/service"

	"github.com/gin-gonic/gin"
)

type testCatalog struct{ uid string }

func (s *testCatalog) ListGroups(context.Context) ([]domain.PresetGroup, error) {
	return []domain.PresetGroup{{Category: domain.Category{Key: "electronics", Name: "电子设备"}, Items: []domain.PresetItem{{Key: "phone", Name: "手机", IconObjectKey: "item_icons/electronics/phone.webp"}}}}, nil
}

func (s *testCatalog) Import(_ context.Context, uid string, keys []string) (int64, error) {
	s.uid = uid
	if len(keys) != 1 || keys[0] != "phone" {
		return 0, service.ErrInvalidPresetSelection
	}
	return 1, nil
}

func TestPresetHandlers(t *testing.T) {
	catalog := &testCatalog{}
	h := NewPresetHandler(catalog, fakeObjectURLSigner{})
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(currentUserIDKey, "authenticated") })
	router.GET("/", h.List)
	router.POST("/", h.Import)
	for _, tc := range []struct {
		method, body string
		status       int
		want         string
	}{
		{"GET", "", 200, `"icon_url":"https://signed.example/item_icons/electronics/phone.webp`},
		{"POST", `{"item_keys":["phone"],"user_id":"other"}`, 200, `"created_count":1`},
		{"POST", `{"item_keys":["bad"]}`, 400, "invalid item_keys"},
		{"POST", `{"item_keys":[]}`, 400, "invalid item_keys"},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body)))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("unexpected result: %d %s", w.Code, w.Body)
		}
		if tc.method == http.MethodPost && w.Code == 200 && catalog.uid != "authenticated" {
			t.Fatal("wrong user")
		}
	}
}

func TestCoverPrefersPhotoThenPresetIconThenEmpty(t *testing.T) {
	h := NewItemHandler(nil, nil, fakeObjectURLSigner{})
	item := &domain.Item{IconObjectKey: "item_icons/electronics/phone.webp", Photos: []domain.ItemPhoto{{DisplayObjectKey: "photo.jpg", SourceObjectKey: "original.jpg"}}}
	for _, want := range []string{"photo.jpg", "phone.webp"} {
		r, err := h.buildItemResponse(context.Background(), item)
		if err != nil || !strings.Contains(r.CoverImageURL, want) || len(r.Photos) != len(item.Photos) || (r.IconURL == "") != (item.IconObjectKey == "") {
			t.Fatalf("expected %s: %+v, %v", want, r, err)
		}
		item.Photos = nil
	}
	item.IconObjectKey = ""
	r, err := NewItemHandler(nil, nil, nil).buildItemResponse(context.Background(), item)
	if err != nil || r.CoverImageURL != "" || r.IconURL != "" {
		t.Fatalf("expected empty cover without signing: %+v, %v", r, err)
	}
}
