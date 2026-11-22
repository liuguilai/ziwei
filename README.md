# 星叙 Ziwei AI

你的紫微命盘，读得懂、问得下去、一起聊得起来。

界面默认繁体中文，可以切换简体。这是传统文化叙事，不是科学预测。程序不判断疾病、寿命、生育、投资收益或注定的感情。模型不计算星曜。

## 这是什么

一个 Go 进程提供 HTTP API、会话、权益、持久任务、PDF 和静态前端。数据库是同一个 SQLite 文件：关系表、FTS5 与 sqlite-vec 的 vec0。没有第二个常驻 worker，没有 Postgres、Redis 或独立的前端服务。Node 只用于构建前端、打包排盘引擎和生成金标。

支付、模型和邮件都是接口。默认实现是本地桩，不会连接真实的 Stripe、模型或邮箱账户，也不会扣款。

## 本地运行

需要 Go 1.26（`go.mod` 会通过工具链自动下载）和 Node.js 22。

```bash
cp .env.example .env   # 开发环境不设置也能起，密钥有开发默认值
cd web && npm install && npm run build && cd ..
go run ./cmd/xingxu
```

浏览器打开 http://127.0.0.1:8080 。可以注册、填写出生资料、看服务器重算的命盘、使用三次免费轻问、用「模拟支付成功」走完 US$14.90 探索包状态机、排队生成六章文稿，并在有权益时导出 PDF。短请求在长任务进行时仍然可以访问 `/api/health`。

开发环境默认不强制验证电邮。验证信和付款信写在日志里，也可在开发环境查看 `GET /api/dev/mailbox`。

## 测试

```bash
go test ./...
```

覆盖：

- 冻结排盘包在 goja 与 Node 金标之间逐条一致。
- 真太阳时移植与上游公式一致，并覆盖晚子时、经度跨时辰、纽约夏令时空档、纽约回拨歧义，以及 1988 年中国夏令时表和 IANA 不一致时不重复扣时。
- 权益的 reserve / consume / release 并发：余额不为负，深共读一轮只扣 1 次且最多两轮。
- 任务租约过期后 fencing 拒绝旧的完成回写。
- gopdf 能嵌入字体并写出繁体、简体样张。
- 一条 HTTP 流程：注册、起盘、桩支付、报告任务、PDF。

重新生成金标（需要 Node）：

```bash
make engine
```

## 备份

```bash
sh scripts/backup/backup.sh
# 或
go run ./cmd/xingxu backup --data data --out data/backups/manual
```

脚本用 `VACUUM INTO` 做一致快照，并按数据库里的对象清单复制私有文件。设置 `XINGXU_BACKUP_RECIPIENT` 为 age 公钥时会加密快照。这不是常驻的 Litestream。本地演练只能证明快照能被打开，不能把「RPO 24 小时、RTO 4 小时」写成已经达成的能力。

## 环境变量

见 `.env.example`。生产环境必须设置 `XINGXU_SESSION_KEY`、`XINGXU_BIRTH_HMAC_KEY` 和 `XINGXU_PAYMENT_WEBHOOK_SECRET`，每项至少 16 个字符。出生键使用 HMAC，不用裸 SHA。

`XINGXU_PAYMENT_PROVIDER` 和 `XINGXU_MODEL_PROVIDER` 不是 `stub` 时，程序仍拒绝发起真实扣款或真实模型请求。

## 排盘

时区、夏令时和真太阳时在 Go 里做一次。宫位和星曜只调用冻结的上游 `generateChart`。时辰索引是 0–11，不是 0–23 的钟点。结账和解释只接受服务器重算，预览响应标记为非权威。

上游算法冻结自 https://github.com/Renhuai123/ziwei-doushu 提交 `39c0abd3b8dac609975dddfadd4d4e1d3a978deb`，代码 MIT。依赖 `iztro@2.5.8` 与 `lunar-javascript@1.7.7`。说明见 `engine/vendor/ziwei-doushu/ATTRIBUTION.md`。

没有纳入上游 CC BY-NC-SA 的 docs 原话，也没有装入 v4 语料。上游 `STAR_DB` 是空对象，这里不把它当成知识库。检索用的是本仓库原创、许可标记为可用的短文。

## 权益

主 SKU `explore_v1_usd1490`，一次 US$14.90。付款后 720 小时内有 8 次深问和 4 次轻量周读。周键由服务器按 UTC 生成。一次合理出生修正，比较盘最多 2 个候选，修正不重置配额。窗结束后已购文稿仍可阅读和导出。退款会冻结新作业、释放未消费预留，并关闭付费云端阅读。

P0 薄共读：独立同意、3 个免费点、深共读从买方深问池按 1 次扣减，最多两轮。撤回只增加 epoch。

创作者分成按退款后净额的 25% 记录，半分入分，人工导出，不自动打款。推荐奖励默认关闭。

## 明确没做

订阅、新的年度付费卷、完整英文产品、TTS、课程、真人市场、API 售卖、电商、三人盘。也没有部署到生产主机。

## PoC 门槛（2026-11-22 在本仓库实测）

| 门槛 | 结果 |
| --- | --- |
| goja 与 Node 金标 | 通过。6 张盘逐字节一致，含立春清晨、晚子时排盘日、闰月口径和辛年魁钺。没有启用 Go 移植退路，因此没有第二套排盘实现。 |
| 真太阳时与时区折缝 | 通过。Go 移植对照冻结的 `true-solar-time.ts`。纽约 2024-03-10 02:30 拒绝。2024-11-03 01:30 必须选择 earlier/later，且不会再减一小时。1988-04-12 上海：主流表算夏令时、IANA 仍是标准时，只提示，不叠加。1988-04-18 只记录 IANA 的 +540 一次。 |
| sqlite-vec 与 WAL 同事务 | 通过。`modernc.org/sqlite v1.62.0` 上，关系行与 vec0 一起提交、一起回滚。进程启动探针本次结果是 `atomic`。探针失败时会改走先写关系行、再补向量的 deferred 模式，检索只使用 `embedding_status=ready` 且 `license_ok=1` 的行。 |
| FTS5 trigram | 通过。迁移能建表。三个及以上汉字可以命中。一两个字是 trigram 分词器的下限，不是驱动故障，短查询退回已许可集合。 |
| 中文 PDF | 部分通过。繁体和简体样句可以嵌入字体并写出 PDF。字体是 Noto Sans CJK 的 U+4E00–U+9FFF 子集转成的 TTF，因为 gopdf 不吃原来的 CFF/OTF。没有做逐字视觉校对，扩展区汉字可能缺字。 |
| 权益并发与任务租约 | 通过。 |
| 备份恢复 | 部分通过。本机 `VACUUM INTO` 快照可以打开并读到迁移版本。没有在另一台机器上演练，也没有把 RPO/RTO 当成已达成指标。 |
| 支付资格 | 未做。没有商户账户，不能把任何支付品牌写成已上线。 |

## 目录

- `cmd/xingxu` 唯一进程，也包含 `backup` 子命令
- `internal/` API、权益、任务、排盘池、PDF
- `engine/` 冻结的上游算法与打包入口
- `web/` Vite + React + TypeScript
- `internal/httpx/seo/` 18 篇构建期静态导读
- `migrations` 实际位于 `internal/db/migrations`
