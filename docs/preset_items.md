# 常用物品维护

后端根目录的 `preset_items.json` 维护扁平的 `items` 数组。每条配置包含四个字段。

| 字段 | 约定 |
| --- | --- |
| `key` | 稳定、全局唯一，由小写字母、数字和下划线组成。改名时保留原 key |
| `name` | 展示名称，不能为空 |
| `category_key` | 引用 `category.json` 中的系统分类 |
| `icon_object_key` | `item_icons/{category_key}/{key}.webp`，不含域名、前导斜杠和签名 |

先向应用使用的 OSS Bucket 上传 WebP 文件。已有个人物品会一直引用导入时的路径，移动分类或替换路径时请保留旧文件。Seed 只校验路径格式，不上传文件，也不检查远端文件是否存在。

## 写入数据库

后端每次启动时都会校验 `category.json` 和 `preset_items.json`，初始化索引和系统分类，再根据分类 ID 和 JSON 数组顺序同步常用物品。同步成功后输出 `Seeded N preset items` 并启动 HTTP 服务。文件缺失、配置无效或写入失败会中止启动。

服务依次在工作目录、工作目录的上级、可执行文件目录和可执行文件目录的上级查找 `preset_items.json`。从仓库根目录或 `cmd/` 启动均可。可通过 `PICPAC_PRESET_CONFIG` 指定文件，指定后只读取该路径。容器镜像已包含默认文件。

MongoDB 需要支持事务。服务在一次事务内按 `key` 更新或新增 `preset_items` 记录，重复执行保留原有 ID。未列在 JSON 中的旧记录仍会展示。启动同步不会向个人物品集合 `items` 写入模板。

如需只同步数据而不启动 HTTP 服务，可在后端根目录执行以下命令。运行前确认 `PICPAC_CONFIG` 指向目标环境。

```sh
go run ./cmd seed preset-items
```

编译后可使用 `./picpac seed preset-items`，容器内使用 `/app/picpac seed preset-items`。

`items` 中只给导入的个人物品记录来源 key 和共享图标路径。用户 ID 与来源 key 的部分唯一索引只覆盖未删除的导入副本，保证重试不会覆盖个人修改。删除个人副本后允许再次导入。

## 集成测试

设置 `PICPAC_TEST_MONGO_URI` 指向可丢弃的测试副本集，再运行 `go test -count=1 ./internal/repository/mongodb -run TestPresetTransactions`。测试在随机命名的独立数据库中运行，不读取应用配置。未设置时自动跳过。
