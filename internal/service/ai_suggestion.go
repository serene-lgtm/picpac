package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"pack_mate/internal/domain"
	"pack_mate/internal/dto/request"
	"pack_mate/internal/repository"
	"pack_mate/internal/service/agent"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const defaultPackItemRecommendationLimit = 15

const maxRecommendPackNameRunes = 64
const maxRecommendPackDescriptionRunes = 200
const maxItemDraftTextRunes = 500
const maxItemDraftCount = maxBatchCreateItemsCount
const maxDraftsWithSuggestions = 12
const dailyItemDraftLimit = 3

// ErrItemDraftDailyLimit indicates that the account used all of today's AI parsing calls.
var ErrItemDraftDailyLimit = errors.New("item draft daily limit reached")

var beijingTime = time.FixedZone("UTC+8", 8*60*60)

func itemDraftDay(now time.Time) string {
	return now.In(beijingTime).Format(time.DateOnly)
}

// AISuggestionService defines AI suggestion behavior.
type AISuggestionService interface {
	RecommendPackItems(ctx context.Context, input request.RecommendPackItemsInput) ([]RecommendedItem, error)
	GenerateItemDrafts(ctx context.Context, input request.GenerateItemDraftsInput) ([]ItemDraft, error)
}

// RecommendedItem defines one recommended item summary.
type RecommendedItem struct {
	ID   string
	Name string
}

// ItemDraft defines one AI-extracted item draft.
type ItemDraft struct {
	Name         string
	CategoryID   string
	CategoryKey  string
	CategoryName string
}

type aiSuggestionService struct {
	items       ItemService
	categories  CategoryService
	recommender agent.RecommendationPlanner
	extractor   agent.ItemDraftExtractionAgent
	quota       repository.ItemDraftQuotaRepository
}

// NewAISuggestionService creates an AI suggestion service.
func NewAISuggestionService(items ItemService, categories CategoryService, recommender agent.RecommendationPlanner, extractor agent.ItemDraftExtractionAgent, quota repository.ItemDraftQuotaRepository) AISuggestionService {
	return &aiSuggestionService{
		items:       items,
		categories:  categories,
		recommender: recommender,
		extractor:   extractor,
		quota:       quota,
	}
}

// RecommendPackItems recommends existing item summaries for a pack name.
func (s *aiSuggestionService) RecommendPackItems(ctx context.Context, input request.RecommendPackItemsInput) ([]RecommendedItem, error) {
	if s.recommender == nil {
		return nil, fmt.Errorf("recommendation planner is not configured")
	}
	userID := strings.TrimSpace(input.UserID)
	if userID == "" {
		return nil, fmt.Errorf("invalid input")
	}

	packName := strings.TrimSpace(input.PackName)
	if packName == "" {
		return nil, fmt.Errorf("pack_name is required")
	}
	if utf8.RuneCountInString(packName) > maxRecommendPackNameRunes {
		return nil, fmt.Errorf("pack_name is too long")
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(description) > maxRecommendPackDescriptionRunes {
		return nil, fmt.Errorf("description is too long")
	}

	items, err := s.items.ListItems(ctx, request.ListItemsInput{UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("list items failed: %w", err)
	}
	if len(items) == 0 {
		return []RecommendedItem{}, nil
	}

	categories, err := s.categories.ListCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("list categories failed: %w", err)
	}
	categoryByID := mapCategoryByID(categories)
	candidates, refToItem := buildItemRecommendationCandidates(items, categoryByID)
	if len(candidates) == 0 {
		return []RecommendedItem{}, nil
	}

	result, err := s.recommender.Recommend(ctx, agent.RecommendationInput{
		Scenario: "pack_item_recommendation",
		Subject: agent.RecommendationSubject{
			Type:        "pack",
			Name:        packName,
			Description: description,
		},
		Limit:      defaultPackItemRecommendationLimit,
		Candidates: candidates,
	})
	if err != nil {
		return nil, fmt.Errorf("recommend pack items failed: %w", err)
	}
	if result == nil {
		return []RecommendedItem{}, nil
	}

	return normalizeRecommendedItems(result.Refs, refToItem, defaultPackItemRecommendationLimit), nil
}

// GenerateItemDrafts extracts item drafts from natural language.
func (s *aiSuggestionService) GenerateItemDrafts(ctx context.Context, input request.GenerateItemDraftsInput) ([]ItemDraft, error) {
	if s.extractor == nil {
		return nil, fmt.Errorf("item draft extractor is not configured")
	}
	userID, err := bson.ObjectIDFromHex(strings.TrimSpace(input.UserID))
	if err != nil {
		return nil, fmt.Errorf("invalid input")
	}
	text := strings.TrimSpace(input.Text)
	if text == "" {
		return nil, fmt.Errorf("text is required")
	}
	if utf8.RuneCountInString(text) > maxItemDraftTextRunes {
		return nil, fmt.Errorf("text is too long")
	}

	categories, err := s.categories.ListCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("list categories failed: %w", err)
	}
	categoryByKey := mapCategoryByKey(categories)
	if _, ok := categoryByKey[defaultCategoryKey]; !ok {
		return nil, fmt.Errorf("default category not found")
	}
	agentCategories := buildItemDraftCategories(categories)

	// Reserve before the external call. Failed or empty AI responses still count.
	allowed, err := s.quota.TryConsume(ctx, userID, itemDraftDay(time.Now()), dailyItemDraftLimit)
	if err != nil {
		return nil, fmt.Errorf("reserve item draft quota: %w", err)
	}
	if !allowed {
		return nil, ErrItemDraftDailyLimit
	}

	suggestionLimit := itemDraftSuggestionLimit(text)
	drafts, err := s.extractor.ExtractItemDrafts(ctx, agent.ItemDraftExtractionInput{
		Text:               text,
		Categories:         agentCategories,
		MaxItems:           maxItemDraftCount,
		MaxWithSuggestions: suggestionLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("extract item drafts failed: %w", err)
	}

	return normalizeItemDrafts(drafts, categoryByKey, text, suggestionLimit), nil
}

func mapCategoryByID(categories []domain.Category) map[bson.ObjectID]domain.Category {
	categoryByID := make(map[bson.ObjectID]domain.Category, len(categories))
	for _, category := range categories {
		categoryByID[category.ID] = category
	}
	return categoryByID
}

func mapCategoryByKey(categories []domain.Category) map[string]domain.Category {
	categoryByKey := make(map[string]domain.Category, len(categories))
	for _, category := range categories {
		categoryByKey[category.Key] = category
	}
	return categoryByKey
}

func buildItemDraftCategories(categories []domain.Category) []agent.ItemDraftCategory {
	agentCategories := make([]agent.ItemDraftCategory, 0, len(categories))
	for _, category := range categories {
		agentCategories = append(agentCategories, agent.ItemDraftCategory{
			Key:  category.Key,
			Name: category.Name,
		})
	}
	return agentCategories
}

// Match clear list-size requests only. Durations, party sizes and individual
// item quantities (e.g. “带两件外套”) must not shrink the whole list.
var draftCountRequest = regexp.MustCompile(
	`(?:^|[，。！？,!?、]|帮我|给我|请)(?:最多|总共|一共|只要|只需|只)?(?:给我)?(?:推荐|列出|列|准备)?` +
		`([0-9]{1,2}|十一|[一二两三四五六七八九十])[件种项个](?:最重要的|必备的?)?(?:东西|物品|装备|用品|[，。！？,!?、]|$)`,
)

func itemDraftSuggestionLimit(text string) int {
	match := draftCountRequest.FindStringSubmatch(strings.Join(strings.Fields(text), ""))
	if match == nil {
		return maxDraftsWithSuggestions
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		n = map[string]int{"一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5, "六": 6, "七": 7, "八": 8, "九": 9, "十": 10, "十一": 11}[match[1]]
	}
	return min(n, maxDraftsWithSuggestions)
}

// Medical supplies should not be inferred from a destination alone.
var medicalRequest = regexp.MustCompile(`药|医|急救|救护|护理|消毒|绷带|创可贴|medicin|medication|firstaid`)
var oxygenRequest = regexp.MustCompile(`氧气|供氧|吸氧|氧瓶|氧罐|oxygen`)

func normalizeItemDrafts(drafts []agent.ItemDraft, categoryByKey map[string]domain.Category, text string, suggestionLimit int) []ItemDraft {
	// A model may put inferred items in the wrong array. Only literal names
	// get priority and the larger explicit-list budget.
	source := normalizeItemDraftNameKey(text)
	allowMedical, allowOxygen := medicalRequest.MatchString(source), oxygenRequest.MatchString(source)
	explicit, suggested := make([]agent.ItemDraft, 0, len(drafts)), []agent.ItemDraft{}
	for _, draft := range drafts {
		name := normalizeItemDraftNameKey(draft.Name)
		named := strings.Contains(source, name)
		if named && !draft.Suggested {
			explicit = append(explicit, draft)
			continue
		}
		isMedical := strings.TrimSpace(draft.CategoryKey) == "medicine" || strings.HasSuffix(name, "药")
		if !named && !allowMedical && isMedical {
			continue
		}
		if !named && !allowOxygen && oxygenRequest.MatchString(name) {
			continue
		}
		suggested = append(suggested, draft)
	}
	normalized := make([]ItemDraft, 0, min(len(drafts), maxItemDraftCount))
	seen := make(map[string]struct{}, len(drafts))
	defaultCategory := categoryByKey[defaultCategoryKey]
	for i, draft := range append(explicit, suggested...) {
		if len(normalized) >= maxItemDraftCount || (i >= len(explicit) && len(normalized) >= suggestionLimit) {
			break
		}
		name := strings.TrimSpace(draft.Name)
		if name == "" {
			continue
		}
		key := normalizeItemDraftNameKey(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		category, ok := categoryByKey[strings.TrimSpace(draft.CategoryKey)]
		if !ok {
			category = defaultCategory
		}
		normalized = append(normalized, ItemDraft{
			Name:         name,
			CategoryID:   category.ID.Hex(),
			CategoryKey:  category.Key,
			CategoryName: category.Name,
		})
	}
	return normalized
}

func normalizeItemDraftNameKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(name)), ""))
}

func buildItemRecommendationCandidates(items []domain.Item, categoryByID map[bson.ObjectID]domain.Category) ([]agent.RecommendationCandidate, map[string]RecommendedItem) {
	candidates := make([]agent.RecommendationCandidate, 0, len(items))
	refToItem := make(map[string]RecommendedItem, len(items))
	for index, item := range items {
		ref := fmt.Sprintf("i%d", index+1)
		category := categoryByID[item.CategoryID]
		candidates = append(candidates, agent.RecommendationCandidate{
			Ref:         ref,
			Name:        item.Name,
			Description: item.Description,
			Attributes: map[string]string{
				"category_key":  category.Key,
				"category_name": category.Name,
			},
		})
		refToItem[ref] = RecommendedItem{
			ID:   item.ID.Hex(),
			Name: item.Name,
		}
	}
	return candidates, refToItem
}

func normalizeRecommendedItems(itemRefs []string, refToItem map[string]RecommendedItem, limit int) []RecommendedItem {
	recommendedItems := make([]RecommendedItem, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, ref := range itemRefs {
		ref = strings.TrimSpace(ref)
		item, ok := refToItem[ref]
		if !ok {
			continue
		}
		if _, ok := seen[item.ID]; ok {
			continue
		}
		seen[item.ID] = struct{}{}
		recommendedItems = append(recommendedItems, item)
		if len(recommendedItems) == limit {
			break
		}
	}
	return recommendedItems
}
