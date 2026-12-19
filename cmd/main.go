package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pack_mate/internal/config"
	mongodb "pack_mate/internal/repository/mongodb"
	"pack_mate/internal/service"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func main() {
	seedOnly := len(os.Args) == 3 && os.Args[1] == "seed" && os.Args[2] == "preset-items"
	if len(os.Args) > 1 && !seedOnly {
		fmt.Fprintln(os.Stderr, "usage: picpac [seed preset-items]")
		os.Exit(2)
	}
	appCfg, err := loadConfig()
	if err != nil {
		panic(err)
	}
	categorySeeds, err := loadCategorySeeds()
	if err != nil {
		panic(err)
	}
	presets, err := loadPresetSeeds()
	if err != nil {
		panic(err)
	}

	mongoConn, err := mongodb.New(appCfg.Mongo)
	if err != nil {
		panic(err)
	}
	defer func() {
		_ = mongoConn.Close(context.Background())
	}()
	if err := seedCatalog(context.Background(), mongoConn.Database, categorySeeds.Categories, presets); err != nil {
		panic(err)
	}
	fmt.Printf("Seeded %d preset items\n", len(presets))
	if seedOnly {
		return
	}

	bucket, err := newOSSBucket(appCfg)
	if err != nil {
		panic(err)
	}

	port := strings.TrimSpace(appCfg.Server.Port)
	if port == "" {
		port = "8080"
	}

	router, err := newRouter(appCfg, bucket, mongoConn.Database)
	if err != nil {
		panic(err)
	}

	if err := router.Run(":" + port); err != nil {
		panic(err)
	}
}

func seedCatalog(ctx context.Context, db *mongo.Database, categories []config.CategorySeedConfig, presets []config.PresetSeed) error {
	if err := mongodb.SeedCategories(ctx, db, categories); err != nil {
		return fmt.Errorf("seed categories: %w", err)
	}
	svc := service.NewPresetService(
		mongodb.NewPresetRepository(db),
		service.NewCategoryService(mongodb.NewCategoryRepository(db)),
	)
	if err := svc.Seed(ctx, presets); err != nil {
		return fmt.Errorf("seed preset items: %w", err)
	}
	return nil
}

func loadConfig() (*config.Configuration, error) {
	return loadFromPaths(config.Load, configPaths("config.json", os.Getenv("PICPAC_CONFIG")))
}

func loadCategorySeeds() (*config.CategorySeedFile, error) {
	return loadFromPaths(config.LoadCategorySeeds, configPaths("category.json", os.Getenv("PICPAC_CATEGORY_CONFIG")))
}

func loadPresetSeeds() ([]config.PresetSeed, error) {
	if path := strings.TrimSpace(os.Getenv("PICPAC_PRESET_CONFIG")); path != "" {
		return loadFromPaths(config.LoadPresetSeeds, []string{path})
	}
	return loadFromPaths(config.LoadPresetSeeds, configPaths("preset_items.json", ""))
}

func configPaths(name, override string) []string {
	var paths []string
	if path := strings.TrimSpace(override); path != "" {
		paths = append(paths, path)
	}
	paths = append(paths, name, filepath.Join("..", name))
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		paths = append(paths, filepath.Join(dir, name), filepath.Join(dir, "..", name))
	}
	return paths
}

func loadFromPaths[T any](load func(string) (T, error), paths []string) (T, error) {
	var zero T
	var lastErr error
	for _, path := range paths {
		value, err := load(filepath.Clean(path))
		if err == nil {
			return value, nil
		}
		lastErr = fmt.Errorf("load %s: %w", path, err)
		if !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	return zero, lastErr
}

func newOSSBucket(cfg *config.Configuration) (*oss.Bucket, error) {
	endpoint := strings.TrimSpace(cfg.OSS.Endpoint)
	bucketName := strings.TrimSpace(cfg.OSS.BucketName)
	accessKeyID := strings.TrimSpace(cfg.OSS.AccessKeyID)
	accessKeySecret := strings.TrimSpace(cfg.OSS.AccessKeySecret)
	publicBaseURL := strings.TrimRight(strings.TrimSpace(cfg.OSS.PublicBaseURL), "/")

	switch {
	case endpoint == "":
		return nil, errors.New("missing OSS_ENDPOINT")
	case bucketName == "":
		return nil, errors.New("missing OSS_BUCKET_NAME")
	case accessKeyID == "":
		return nil, errors.New("missing OSS_ACCESS_KEY_ID")
	case accessKeySecret == "":
		return nil, errors.New("missing OSS_ACCESS_KEY_SECRET")
	case publicBaseURL == "":
		return nil, errors.New("missing OSS_PUBLIC_BASE_URL")
	}

	client, err := oss.New(endpoint, accessKeyID, accessKeySecret)
	if err != nil {
		return nil, fmt.Errorf("create OSS client: %w", err)
	}

	bucket, err := client.Bucket(bucketName)
	if err != nil {
		return nil, fmt.Errorf("create OSS bucket: %w", err)
	}

	return bucket, nil
}
