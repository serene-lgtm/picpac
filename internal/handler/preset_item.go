package handler

import (
	"context"
	"errors"
	"net/http"

	"pack_mate/internal/domain"
	"pack_mate/internal/dto/request"
	"pack_mate/internal/dto/response"
	"pack_mate/internal/service"

	"github.com/gin-gonic/gin"
)

// PresetCatalog provides authenticated preset browsing and import.
type PresetCatalog interface {
	ListGroups(context.Context) ([]domain.PresetGroup, error)
	Import(context.Context, string, []string) (int64, error)
}

// PresetHandler handles preset item requests.
type PresetHandler struct {
	catalog PresetCatalog
	signer  service.ObjectURLSigner
}

// NewPresetHandler constructs a preset HTTP handler.
func NewPresetHandler(catalog PresetCatalog, signer service.ObjectURLSigner) *PresetHandler {
	return &PresetHandler{catalog: catalog, signer: signer}
}

// List returns grouped presets with temporary OSS URLs.
func (h *PresetHandler) List(c *gin.Context) {
	ctx := c.Request.Context()
	groups, err := h.catalog.ListGroups(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list preset items failed"})
		return
	}
	out := make([]response.PresetGroup, 0, len(groups))
	for _, g := range groups {
		group := response.PresetGroup{CategoryKey: g.Category.Key, CategoryName: g.Category.Name}
		for _, p := range g.Items {
			url, err := h.signer.SignGetURL(ctx, p.IconObjectKey)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "sign preset icon failed"})
				return
			}
			group.Items = append(group.Items, response.PresetItem{Key: p.Key, Name: p.Name, IconURL: url})
		}
		out = append(out, group)
	}
	c.JSON(http.StatusOK, gin.H{"groups": out})
}

// Import creates personal items from the supplied keys.
func (h *PresetHandler) Import(c *gin.Context) {
	userID, ok := CurrentUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authorization is required"})
		return
	}
	var input request.ImportPresetsInput
	if err := c.ShouldBindJSON(&input); err != nil || len(input.ItemKeys) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid item_keys"})
		return
	}
	n, err := h.catalog.Import(c.Request.Context(), userID, input.ItemKeys)
	if errors.Is(err, service.ErrInvalidPresetSelection) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid item_keys"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "import preset items failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"created_count": n})
}
