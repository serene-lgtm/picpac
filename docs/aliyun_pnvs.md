# 阿里云号码认证原子能力

`config.AliyunPNVSConfig` 和 `service.PhoneVerificationService` 的生产实现为
`service.AliyunPhoneVerificationService`，已装配到发送验证码、手机号登录和已登录用户重置密码接口。
重置密码原样复用发送能力及同一方案，验证码不区分登录与重置用途。

## 调用方式

由调用方构造配置并传给 `service.NewAliyunPhoneVerificationService`，构造失败返回错误。
`AccessKeyID`、`AccessKeySecret`、`SignName`、`TemplateCode` 必填；`SecurityToken` 用于
STS 临时凭证，`SchemeName` 可选且最长 20 个字符。应用从 `config.json` 的
`auth.phone_code` 读取 `access_key_id`、`access_key_secret`、`security_token`、
`scheme_name`、`sign_name`、`template_code`、`request_timeout_seconds`、
`valid_time_seconds`、`interval_seconds` 和 `duplicate_policy`，生产配置缺失时启动失败。
运行参数默认分别为请求超时 10 秒、验证码有效期 300 秒、发送间隔 60 秒和覆盖旧验证码；
`duplicate_policy` 只允许 `1`（覆盖）或 `2`（保留）。

顶层 `env` 必须为 `dev` 或 `prod`，修改后重启应用生效：

- `dev`：不创建 PNVS 服务，不要求 PNVS 凭证。发送默认跳过限流，可显式启用模拟扣额。登录校验
  `auth.phone_code.dev_fixed_code`，默认值为 `123456`，无需先发送。用户创建和 token 签发保持原流程。
- `prod`：发送前先扣减额度，核验在独立的手机号额度内调用 PNVS。MongoDB 不存验证码内容。

应用和 PNVS 共用 `auth.phone_code.interval_seconds`。验证码有效期、重复发送覆盖和核验由 PNVS 管理。SDK 重试和供应商自动替换签名重试均关闭。

### 发送额度与部署

- `auth.sms_rate_limit.enabled` 在 prod 默认开启，在 dev 默认关闭。开启时使用支持事务的 MongoDB 副本集或分片集群。开发测试应使用独立数据库。
- 上线前将独立的随机密钥 `SMS_PHONE_HASH_SECRET` 注入生产配置渲染环境，对应 `auth.sms_rate_limit.phone_hash_secret`。直接使用服务器配置时须写入同一字段。至少 32 字节，不与 JWT 密钥复用。各副本与每次部署须保持一致，直接轮换会改变手机号计数键。不得提交密钥。
- 默认 `phone_daily_limit=5`、`global_daily_limit=150`、`global_monthly_limit=600`。按北京时间自然日、自然月惰性重置。启用时缺少有效密钥或额度配置非法会阻止服务启动。
- `sms_phone_quotas` 使用标准化号码的 HMAC-SHA256 十六进制值作为 `_id`，保存 `day`、`cnt` 和 UTC 时间 `lst`。`sms_global_quotas` 使用 `_id="sms"`，保存 `day`、`dcnt`、`mon`、`mcnt`。仅需默认唯一索引。
- 按发送尝试扣额，无退款。事务提交和外部发送之间的进程故障也可能消耗额度。全站月额度达到 80%、90%、100% 时记录 `sms_quota_warning`，计数不等于运营商账单。

`SchemeName` 留空时，请求会省略该参数以使用默认方案；显式传空字符串可能触发
`lc.ASSERT_ERROR`（`header.schemeName` 非空断言失败）。

- `SendCode(ctx, phone) error`：调用 `SendSmsVerifyCode`，由阿里云生成 6 位数字验证码；
  有效期、发送间隔和重复发送策略使用配置值，短信模板中的分钟数根据有效期自动换算，
  不返回验证码明文。
- `VerifyCode(ctx, phone, code) (bool, error)`：调用 `CheckSmsVerifyCode`；仅 `PASS`
  返回 `true, nil`，`UNKNOWN` 返回 `false, nil`；调用失败或响应异常返回错误。

手机号支持国内 11 位号码和 `+86` 前缀；验证码为 6 位 ASCII 数字。
模板需使用 `code`、`min` 变量，发送参数为 `{"code":"##code##","min":"5"}`。
签名和模板需在号码认证控制台开通并匹配。配置按服务实例保存，发送与核验使用相同方案。

使用官方 Go SDK `github.com/alibabacloud-go/dypnsapi-20170525/v3 v3.0.0`，
通过 HTTPS POST 调用 `dypnsapi.aliyuncs.com`，API 版本为 `2017-05-25`。
请求序列化、ACS3-HMAC-SHA256 签名和响应解析由 SDK 处理。
通过 SDK 的自定义 HTTP 客户端传递 context，客户端超时由配置控制且默认 10 秒，
不自动重试 HTTP 请求。
每次调用创建独立的 SDK 客户端以隔离 context，底层 HTTP 连接池共享。
错误向上传递，不在原子能力内记录日志。SDK 错误的文本可能包含完整请求 URL，
对外错误字符串不包含该文本，原始错误通过 `Unwrap` 保留，调用方不要直接记录原始错误。

认证流程使用 `PhoneVerificationService` 发送及核验，不再装配 `FakeSMSService`。
账号处理和 token 签发仍由业务层负责。

## 验证码核验额度

`auth.sms_verification_rate_limit` 独立于发送限流。默认配置如下。

| 配置项 | 默认值 | 含义 |
|---|---|---|
| `enabled` | prod 开启，dev 关闭 | dev 显式开启后使用固定码走完整限流流程，无需发送短信 |
| `max_failed_attempts` | 5 | 同一手机号的失败和预占合计上限 |
| `window_seconds` | 300 | 每条失败记录保留的秒数 |
| `reservation_timeout_seconds` | 30 | 单次核验预占的最大秒数，必须大于供应商超时加两次数据库操作的时间预算（共 6 秒） |

- 只要发送或核验任一限流开启，就必须配置同一个 `auth.sms_rate_limit.phone_hash_secret`。生产环境使用原有 `SMS_PHONE_HASH_SECRET`，不需要新密钥。所有副本保持配置一致。
- 登录、新用户注册和重置密码在同一个核验入口按手机号处理。重发、切换接口和设备均不清零。普通密码登录不经过该入口。
- MongoDB 集合 `sms_verification_quotas` 以标准化手机号的 HMAC-SHA256 为 `_id`。`fat` 保存失败时间数组，`pd` 保存预占数组，其中 `rid` 为 BSON ObjectID，`exp` 为到期时间。无明文手机号或验证码。
- 每次申请都使用数据库时间过滤失效记录，在单文档原子更新中判断容量并预占。名额用完返回 `429` 和 `Retry-After`。核验在数据库操作外执行，按仍有效的预占 ID 提交一次结果。`PASS` 清空已有失败，`UNKNOWN` 追加失败，服务异常仅释放当前名额。其他并发请求的有效预占保留。
- 存储不可用、无法确认提交或核验结果迟到时返回 `503`，不继续登录或重置密码。进程退出或写入失败可能导致一次失败未能记入窗口，残留预占按自身到期时间释放。
- 启动时为顶层 `exp` 创建 TTL 索引，清理时间为最后一个名额的到期时间。记录全部释放后可立即清理。判断是否限流无须等待 TTL 后台任务。
- 使用本地测试副本集设置 `PICPAC_TEST_MONGO_URI` 后执行 `go test -count=1 ./cmd ./internal/repository/mongodb -run 'Test(SMSVerification|Verification)'`，使用隔离的临时库和开发固定码，不发送真实短信。

## 官方依据

- [发送验证码](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-sendsmsverifycode)
- [核验验证码](https://help.aliyun.com/zh/pnvs/developer-reference/api-dypnsapi-2017-05-25-checksmsverifycode)
- [官方 SDK 源码](https://github.com/alibabacloud-go/dypnsapi-20170525/tree/v3.0.0)

测试使用本地模拟 HTTP Transport，不发送真实短信。
