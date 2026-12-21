package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"pack_mate/internal/domain"
	"pack_mate/internal/dto/request"
	"pack_mate/internal/service/agent"
	"pack_mate/internal/service/llm"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type fakeAIItemService struct {
	items []domain.Item
	err   error
	input request.ListItemsInput
}

func (s *fakeAIItemService) CreateItem(_ context.Context, _ request.CreateItemInput) (*domain.Item, error) {
	return nil, nil
}

func (s *fakeAIItemService) CreateItemsBatch(_ context.Context, _ request.BatchCreateItemsInput) ([]domain.Item, error) {
	return nil, nil
}

func (s *fakeAIItemService) ListItems(_ context.Context, input request.ListItemsInput) ([]domain.Item, error) {
	if s.err != nil {
		return nil, s.err
	}
	s.input = input
	return s.items, nil
}

func (s *fakeAIItemService) GetItem(_ context.Context, _ string, _ string) (*domain.Item, error) {
	return nil, nil
}

func (s *fakeAIItemService) UpdateItem(_ context.Context, _ string, _ string, _ request.UpdateItemInput) (*domain.Item, error) {
	return nil, nil
}

func (s *fakeAIItemService) DeleteItem(_ context.Context, _ string, _ string) error {
	return nil
}

type fakeAICategoryService struct {
	categories []domain.Category
	err        error
}

func (s *fakeAICategoryService) ListCategories(_ context.Context) ([]domain.Category, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.categories, nil
}

func (s *fakeAICategoryService) GetCategory(_ context.Context, _ string) (*domain.Category, error) {
	return nil, nil
}

func (s *fakeAICategoryService) GetCategoryByID(_ context.Context, _ bson.ObjectID) (*domain.Category, error) {
	return nil, nil
}

func (s *fakeAICategoryService) ResolveCategoryID(_ context.Context, _ string) (bson.ObjectID, error) {
	return bson.NilObjectID, nil
}

type fakeRecommendationAgent struct {
	refs   []string
	err    error
	called bool
	input  agent.RecommendationInput
}

type fakeItemDraftExtractionAgent struct {
	drafts []agent.ItemDraft
	err    error
	called bool
	input  agent.ItemDraftExtractionInput
}

func (a *fakeItemDraftExtractionAgent) ExtractItemDrafts(_ context.Context, input agent.ItemDraftExtractionInput) ([]agent.ItemDraft, error) {
	a.called = true
	a.input = input
	if a.err != nil {
		return nil, a.err
	}
	return a.drafts, nil
}

func (a *fakeRecommendationAgent) Recommend(_ context.Context, input agent.RecommendationInput) (*agent.RecommendationResult, error) {
	a.called = true
	a.input = input
	if a.err != nil {
		return nil, a.err
	}
	return &agent.RecommendationResult{Refs: a.refs}, nil
}

func TestAISuggestionRecommendsExistingItems(t *testing.T) {
	t.Parallel()

	userID := bson.NewObjectID().Hex()
	categoryID := bson.NewObjectID()
	items := make([]domain.Item, 0, 17)
	for index := range 17 {
		items = append(items, domain.Item{
			ID:          bson.NewObjectID(),
			UserID:      bson.NewObjectID(),
			CategoryID:  categoryID,
			Name:        fmt.Sprintf("item %d", index+1),
			Description: "description",
		})
	}
	refs := []string{"i1", "i2", "i2", "i99"}
	for index := 3; index <= 17; index++ {
		refs = append(refs, fmt.Sprintf("i%d", index))
	}
	recommender := &fakeRecommendationAgent{refs: refs}
	svc := NewAISuggestionService(
		&fakeAIItemService{items: items},
		&fakeAICategoryService{categories: []domain.Category{{ID: categoryID, Key: "electronics", Name: "电子设备"}}},
		recommender,
		&fakeItemDraftExtractionAgent{},
		&fakeDraftQuota{},
	)

	recommendedItems, err := svc.RecommendPackItems(context.Background(), request.RecommendPackItemsInput{
		UserID:      userID,
		PackName:    "日本出差",
		Description: "东京 5 天",
	})
	if err != nil {
		t.Fatalf("RecommendPackItems returned error: %v", err)
	}
	if len(recommendedItems) != defaultPackItemRecommendationLimit {
		t.Fatalf("expected %d recommendations, got %d", defaultPackItemRecommendationLimit, len(recommendedItems))
	}
	if recommendedItems[0].ID != items[0].ID.Hex() || recommendedItems[0].Name != "item 1" {
		t.Fatalf("unexpected first recommendation: %+v", recommendedItems[0])
	}
	if recommendedItems[1].ID != items[1].ID.Hex() || recommendedItems[2].ID != items[2].ID.Hex() {
		t.Fatalf("unexpected recommendation order: %+v", recommendedItems[:3])
	}
	if recommender.input.Limit != defaultPackItemRecommendationLimit {
		t.Fatalf("expected recommender limit %d, got %d", defaultPackItemRecommendationLimit, recommender.input.Limit)
	}
	if recommender.input.Scenario != "pack_item_recommendation" || recommender.input.Subject.Type != "pack" {
		t.Fatalf("unexpected recommender context: %+v", recommender.input)
	}
	if recommender.input.Candidates[0].Ref != "i1" || recommender.input.Candidates[0].Attributes["category_key"] != "electronics" {
		t.Fatalf("unexpected recommender candidate: %+v", recommender.input.Candidates[0])
	}
}

func TestAISuggestionReturnsEmptyWhenUserHasNoItems(t *testing.T) {
	t.Parallel()

	recommender := &fakeRecommendationAgent{}
	svc := NewAISuggestionService(
		&fakeAIItemService{},
		&fakeAICategoryService{},
		recommender,
		&fakeItemDraftExtractionAgent{},
		&fakeDraftQuota{},
	)

	recommendedItems, err := svc.RecommendPackItems(context.Background(), request.RecommendPackItemsInput{
		UserID:   bson.NewObjectID().Hex(),
		PackName: "周末露营",
	})
	if err != nil {
		t.Fatalf("RecommendPackItems returned error: %v", err)
	}
	if len(recommendedItems) != 0 {
		t.Fatalf("expected empty recommendations, got %+v", recommendedItems)
	}
	if recommender.called {
		t.Fatalf("expected recommender not to be called")
	}
}

func TestAISuggestionRequiresPackName(t *testing.T) {
	t.Parallel()

	svc := NewAISuggestionService(&fakeAIItemService{}, &fakeAICategoryService{}, &fakeRecommendationAgent{}, &fakeItemDraftExtractionAgent{}, &fakeDraftQuota{})

	_, err := svc.RecommendPackItems(context.Background(), request.RecommendPackItemsInput{
		UserID: bson.NewObjectID().Hex(),
	})
	if err == nil || !strings.Contains(err.Error(), "pack_name is required") {
		t.Fatalf("expected pack_name error, got %v", err)
	}
}

func TestAISuggestionWrapsItemListError(t *testing.T) {
	t.Parallel()

	svc := NewAISuggestionService(
		&fakeAIItemService{err: errors.New("db down")},
		&fakeAICategoryService{},
		&fakeRecommendationAgent{},
		&fakeItemDraftExtractionAgent{},
		&fakeDraftQuota{},
	)

	_, err := svc.RecommendPackItems(context.Background(), request.RecommendPackItemsInput{
		UserID:   bson.NewObjectID().Hex(),
		PackName: "日本出差",
	})
	if err == nil || !strings.Contains(err.Error(), "list items failed") {
		t.Fatalf("expected list items failure, got %v", err)
	}
}

func TestAISuggestionWrapsPlannerError(t *testing.T) {
	t.Parallel()

	categoryID := bson.NewObjectID()
	svc := NewAISuggestionService(
		&fakeAIItemService{items: []domain.Item{{ID: bson.NewObjectID(), CategoryID: categoryID, Name: "充电器"}}},
		&fakeAICategoryService{categories: []domain.Category{{ID: categoryID, Key: "electronics", Name: "电子设备"}}},
		&fakeRecommendationAgent{err: errors.New("llm down")},
		&fakeItemDraftExtractionAgent{},
		&fakeDraftQuota{},
	)

	_, err := svc.RecommendPackItems(context.Background(), request.RecommendPackItemsInput{
		UserID:   bson.NewObjectID().Hex(),
		PackName: "日本出差",
	})
	if err == nil || !strings.Contains(err.Error(), "recommend pack items failed") {
		t.Fatalf("expected planner failure, got %v", err)
	}
}

func TestAISuggestionGeneratesItemDrafts(t *testing.T) {
	t.Parallel()

	electronicsID := bson.NewObjectID()
	otherID := bson.NewObjectID()
	extractor := &fakeItemDraftExtractionAgent{
		drafts: []agent.ItemDraft{
			{Name: " 手机 ", CategoryKey: "electronics"},
			{Name: "手机", CategoryKey: "electronics"},
			{Name: "相机", CategoryKey: "unknown"},
			{Name: "", CategoryKey: "electronics"},
		},
	}
	svc := NewAISuggestionService(
		&fakeAIItemService{},
		&fakeAICategoryService{categories: []domain.Category{
			{ID: electronicsID, Key: "electronics", Name: "电子设备"},
			{ID: otherID, Key: "other", Name: "其他"},
		}},
		&fakeRecommendationAgent{},
		extractor,
		&fakeDraftQuota{},
	)

	drafts, err := svc.GenerateItemDrafts(context.Background(), request.GenerateItemDraftsInput{
		UserID: bson.NewObjectID().Hex(),
		Text:   "请帮我添加手机，手机，相机",
	})
	if err != nil {
		t.Fatalf("GenerateItemDrafts returned error: %v", err)
	}
	if len(drafts) != 2 {
		t.Fatalf("expected 2 drafts, got %+v", drafts)
	}
	if drafts[0].Name != "手机" || drafts[0].CategoryID != electronicsID.Hex() {
		t.Fatalf("unexpected first draft: %+v", drafts[0])
	}
	if drafts[1].Name != "相机" || drafts[1].CategoryID != otherID.Hex() || drafts[1].CategoryKey != "other" {
		t.Fatalf("expected unknown category to fallback to other, got %+v", drafts[1])
	}
	if !extractor.called || len(extractor.input.Categories) != 2 {
		t.Fatalf("expected extractor to receive categories, got %+v", extractor.input)
	}
}

func TestAISuggestionGenerateItemDraftsRequiresText(t *testing.T) {
	t.Parallel()

	svc := NewAISuggestionService(&fakeAIItemService{}, &fakeAICategoryService{}, &fakeRecommendationAgent{}, &fakeItemDraftExtractionAgent{}, &fakeDraftQuota{})

	_, err := svc.GenerateItemDrafts(context.Background(), request.GenerateItemDraftsInput{
		UserID: bson.NewObjectID().Hex(),
	})
	if err == nil || !strings.Contains(err.Error(), "text is required") {
		t.Fatalf("expected text required error, got %v", err)
	}
}

func TestAISuggestionGenerateItemDraftsWrapsExtractorError(t *testing.T) {
	t.Parallel()

	svc := NewAISuggestionService(
		&fakeAIItemService{},
		&fakeAICategoryService{categories: []domain.Category{{ID: bson.NewObjectID(), Key: "other", Name: "其他"}}},
		&fakeRecommendationAgent{},
		&fakeItemDraftExtractionAgent{err: errors.New("llm down")},
		&fakeDraftQuota{},
	)

	_, err := svc.GenerateItemDrafts(context.Background(), request.GenerateItemDraftsInput{
		UserID: bson.NewObjectID().Hex(),
		Text:   "请帮我添加手机",
	})
	if err == nil || !strings.Contains(err.Error(), "extract item drafts failed") {
		t.Fatalf("expected extractor failure, got %v", err)
	}
}

type fakeDraftQuota struct {
	used   int
	userID bson.ObjectID
	day    string
	err    error
}

func (q *fakeDraftQuota) TryConsume(_ context.Context, userID bson.ObjectID, day string, limit int) (bool, error) {
	q.userID, q.day = userID, day
	if q.used >= limit || q.err != nil {
		return false, q.err
	}
	q.used++
	return true, nil
}

// TestItemDraftDay verifies that the day changes at midnight in Beijing.
func TestItemDraftDay(t *testing.T) {
	midnight := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	if itemDraftDay(midnight.Add(-time.Nanosecond)) != "2026-12-31" || itemDraftDay(midnight) != "2027-01-01" {
		t.Fatal("wrong daily reset time")
	}
}

// TestItemDraftDailyLimit verifies that only valid attempts reach the extractor, up to three per day.
func TestItemDraftDailyLimit(t *testing.T) {
	ctx := context.Background()
	user := bson.NewObjectID()
	quota := &fakeDraftQuota{}
	extractor := &fakeItemDraftExtractionAgent{}
	categories := &fakeAICategoryService{categories: []domain.Category{{Key: "other"}}}
	svc := NewAISuggestionService(nil, categories, nil, extractor, quota)
	parse := func(text string) error {
		_, err := svc.GenerateItemDrafts(ctx, request.GenerateItemDraftsInput{UserID: user.Hex(), Text: text})
		return err
	}
	for _, text := range []string{" ", strings.Repeat("字", 501)} {
		if err := parse(text); err == nil || quota.used != 0 {
			t.Fatalf("invalid text consumed quota: %v", err)
		}
	}
	categories.err = errors.New("category query failed")
	if err := parse("手机"); err == nil || quota.used != 0 {
		t.Fatalf("category failure consumed quota: %v", err)
	}
	categories.err = nil
	quota.err = errors.New("database unavailable")
	if err := parse("手机"); !errors.Is(err, quota.err) || extractor.called {
		t.Fatalf("quota store failure should stop extraction: %v", err)
	}
	quota.err = nil
	extractor.err = errors.New("AI unavailable")
	if err := parse("手机"); !errors.Is(err, extractor.err) || quota.used != 1 {
		t.Fatalf("failed extraction must count once: %v", err)
	}
	extractor.err = nil
	for range 2 {
		if err := parse("手机"); err != nil {
			t.Fatal(err)
		}
	}
	extractor.called = false
	if err := parse("手机"); !errors.Is(err, ErrItemDraftDailyLimit) || extractor.called {
		t.Fatalf("fourth call should be blocked before extraction: %v", err)
	}
	if quota.userID != user || quota.day == "" || quota.used != 3 {
		t.Fatalf("unexpected reservation: %+v", quota)
	}
}

// TestDraftBudgets checks that deduplication precedes the two independent draft limits.
func TestDraftBudgets(t *testing.T) {
	t.Parallel()
	cats := map[string]domain.Category{"other": {Key: "other"}}
	var names []string
	var explicit, suggestions []agent.ItemDraft
	for i := range 51 {
		name := fmt.Sprintf("物品%02d", i)
		names = append(names, name)
		explicit = append(explicit, agent.ItemDraft{Name: name})
		suggestions = append(suggestions, agent.ItemDraft{Name: name, Suggested: true})
	}
	text := strings.Join(names, "、")
	for _, tc := range []struct {
		name, text string
		input      []agent.ItemDraft
		count      int
		first      string
	}{
		{"explicit", text, explicit, 50, names[0]},
		{"scene", "去旅行需要带什么", suggestions, 12, names[0]},
		{"limited", "去海边游泳，帮我准备5件最重要的东西，不要泳镜", suggestions, 5, names[0]},
		{"placeholder", "去海边游泳要带什么？已有泳镜，只推荐 5 件。", suggestions, 5, names[0]},
		{"chinese", "露营用什么？最多推荐三件。", suggestions, 3, names[0]},
		{"mixed", names[50] + "，再加旅行装备，总共列 5 件", append(suggestions[:20:20], explicit[50]), 5, names[50]},
		{"multi", "去滑雪需要什么？再帮我准备露营用品。总共列30件。", suggestions, 12, names[0]},
		{"additional quantity", names[0] + "，再推荐三件装备", append(explicit[:1:1], suggestions[1:4]...), 4, names[0]},
		{"unrelated numbers", "2个人出差3天，准备两件外套，还需要什么", suggestions, 12, names[0]},
		{"mislabelled", "帮我准备去滑雪的物品", explicit, 12, names[0]},
		{"long explicit with extras", text, append(explicit[:15:15], suggestions...), 15, names[0]},
		{"priority", names[50], append(suggestions[:20:20], explicit[50]), 12, names[50]},
		{"duplicates", names[0], append([]agent.ItemDraft{{Name: " "}, explicit[0], explicit[0]}, suggestions...), 12, names[0]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := normalizeItemDrafts(tc.input, cats, tc.text, itemDraftSuggestionLimit(tc.text))
			if len(out) != tc.count || out[0].Name != tc.first {
				t.Fatalf("expected %d drafts and %s first, got %+v", tc.count, tc.first, out)
			}
			seen := map[string]bool{}
			for _, draft := range out {
				if seen[draft.Name] || draft.Name == "" {
					t.Fatalf("duplicate or blank: %q", draft.Name)
				}
				seen[draft.Name] = true
			}
		})
	}
}

type draftChatFixture struct {
	response string
	sent     llm.ChatCompletionInput
}

func (f *draftChatFixture) CompleteChat(_ context.Context, input llm.ChatCompletionInput) (string, error) {
	f.sent = input
	return f.response, nil
}

// TestDraftResponses replays synthetic model JSON through the agent, quota and category mapping.
func TestDraftResponses(t *testing.T) {
	t.Parallel()
	cats := &fakeAICategoryService{}
	for _, key := range []string{"document", "medicine", "cosmetics", "clothing", "electronics", "other"} {
		cats.categories = append(cats.categories, domain.Category{ID: bson.NewObjectID(), Key: key, Name: key})
	}
	for _, tc := range []struct {
		text, response, want string
		limit                int
	}{
		{"帮我添加去西藏旅行需要的东西",
			`{"items":[],"suggestions":[{"name":"防晒霜","category_key":"cosmetics"},{"name":"防风外套","category_key":"clothing"},{"name":"身份证","category_key":"document"},{"name":" 防晒霜 ","category_key":"other"}]}`,
			"防晒霜[cosmetics]、防风外套[clothing]、身份证[document]", 12},
		{"去高原旅行要带什么",
			`{"items":[{"name":"常用药","category_key":"other"}],"suggestions":[{"name":"氧气瓶","category_key":"other"},{"name":"急救包","category_key":"medicine"},{"name":"防晒霜","category_key":"cosmetics"}]}`,
			"防晒霜[cosmetics]", 12},
		{"只添加氧气瓶和创可贴",
			`{"items":[{"name":"氧气瓶","category_key":"other"},{"name":"创可贴","category_key":"medicine"}],"suggestions":[]}`,
			"氧气瓶[other]、创可贴[medicine]", 12},
		{"帮我添加一些常用药",
			`{"items":[],"suggestions":[{"name":"感冒药","category_key":"medicine"},{"name":"消炎药","category_key":"medicine"},{"name":"止痛药","category_key":"medicine"}]}`,
			"感冒药[medicine]、消炎药[medicine]、止痛药[medicine]", 12},
		{"加相机，再补充拍日出的配件，总共列三件",
			`{"items":[{"name":"相机","category_key":"electronics"}],"suggestions":[{"name":"相机","category_key":"invalid"},{"name":"三脚架","category_key":"invalid"},{"name":"备用电池","category_key":"electronics"},{"name":"存储卡","category_key":"electronics"}]}`,
			"相机[electronics]、三脚架[other]、备用电池[electronics]", 3},
		{"帮我添加一些东西", `{"items":[],"suggestions":[]}`, "", 12},
	} {
		t.Run(tc.text, func(t *testing.T) {
			chat := &draftChatFixture{response: tc.response}
			quota := &fakeDraftQuota{}
			svc := NewAISuggestionService(nil, cats, nil, agent.NewChatItemDraftExtractionAgent(chat), quota)
			drafts, err := svc.GenerateItemDrafts(t.Context(), request.GenerateItemDraftsInput{UserID: bson.NewObjectID().Hex(), Text: tc.text})
			if err != nil {
				t.Fatal(err)
			}
			if quota.used != 1 || len(chat.sent.Messages) != 2 {
				t.Fatalf("unexpected quota usage or message count: %d, %d", quota.used, len(chat.sent.Messages))
			}
			var payload agent.ItemDraftExtractionInput
			if err := json.Unmarshal([]byte(chat.sent.Messages[1].Content), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Text != tc.text || payload.MaxItems != 50 || payload.MaxWithSuggestions != tc.limit || len(payload.Categories) != len(cats.categories) {
				t.Fatalf("incorrect prompt input: %+v", payload)
			}
			var names []string
			for _, draft := range drafts {
				names = append(names, draft.Name+"["+draft.CategoryKey+"]")
			}
			got := strings.Join(names, "、")
			t.Logf("%s | %d | %s", tc.text, len(drafts), got)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
