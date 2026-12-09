# FileSearch — Lightweight Pluggable NAS File Search

[中文](#核心特性) · **Go 1.24 + Vue 3 Single Binary · Zero Background Disk Churn · Pluggable Architecture**

`FileSearch` is a lightweight, self-hosted web search service for NAS and home servers (originally built as a low-overhead replacement for QNAP Qsirch). Idle resident memory is **~10–30 MB** with zero background filesystem watchers.

Detailed architecture notes are available in [DESIGN.md](DESIGN.md).

---

## 核心特性

- **零后台扫盘，极致轻量**：单容器 Go + Vue 3（`go:embed`）单二进制，空闲常驻内存仅 **~10–30 MB**，所有业务目录严格只读挂载（`:ro`），内置路径穿越与软链逃逸防护。
- **五种搜索模式（`SearchProvider` 插件）**：
  - **综合快搜 (`unified`)**：并发流式聚合文件名、QuMagie 与可选 `sist2` 索引，结果陆续显示并按路径去重融合；支持超时保留已命中结果与按来源切片。
  - **文件名快搜 (`filesystem`)**：6 worker 有界并发 BFS 遍历目录，跳过目录排序与无效 `lstat`，边扫边流式返回命中与进度。
  - **文档正文 / 按需 OCR (`doc_content`)**：两阶段漏斗（先初筛文件属性，再解析 `md/txt/pdf/docx/xlsx/pptx/epub/doc`），精准支持 1～2 字中文子串匹配并标出页码/行号；按需勾选 Tesseract OCR（`chi_sim+eng`），结果写入本地 SQLite WAL 懒缓存。
  - **sist2 索引搜索 (`sist2`)**：单容器内嵌托管 `sist2` SQLite 后端（无需 `docker.sock`），支持按目录分别配置 `不索引 / 仅文件名 (--fast) / 全文 / 全文+OCR`、独立排除子路径与内置定时增量更新。
  - **媒体 / QuMagie AI & OCR (`qumagie`)**：可选只读直连 QNAP Multimedia Console MariaDB socket（`s01`），直接复用现有人脸（支持多人物同框 `AND`）、AI 物体标签与图片 OCR。
- **一体化现代 UI 与全键盘操作**：
  - 集成搜索范围目录树弹窗、框内标签输入、文件大小快捷档位、深度步进器、结果预览抽屉（图片/PDF/视频/文本）与全套快捷键（`/` 聚焦、`↑`/`↓` 选择、`Space` 预览、`C` 复制路径、`Esc` 关闭）。
- **应用内「设置」中心（热生效）**：
  - 在网页内可视化开关/排序可搜索目录、编辑全局忽略目录、调整各插件运行参数，以及管理 `sist2` 索引策略、定时任务（每周 / 每天 / 5 段 Cron）与实时扫描日志。
- **插件化可扩展**：
  - `SearchProvider`、`FilterPlugin`、`ExtractorPlugin`、`ConfigurablePlugin` 均由注册表与 Schema 驱动，前端基于 `GET /api/capabilities` 与 `GET /api/settings` 自动渲染表单；支持 `/data/plugins/extractors/*.json` 免编译挂接外部脚本/HTTP 提取器（如 RapidOCR）。

---

## 快速开始（Docker Compose）

1. 编辑 [docker-compose.yml](docker-compose.yml)，把需要搜索的宿主机目录以只读方式挂载到 `/nas/<目录名>:ro`：
   ```yaml
   volumes:
     - ./data:/data
     - /your/nas/Documents:/nas/Documents:ro
     - /your/nas/Photos:/nas/Photos:ro
   ```
2. 构建并启动：
   ```sh
   docker compose up -d --build
   ```
3. 浏览器访问 `http://<your-host>:18450/`。
4. 点击右上角 **「设置」** 即可热配置启用的搜索目录、忽略规则、插件参数与 `sist2` 索引计划。

### 可选：启用内置 `sist2` 全文索引与定时调度

1. 下载官方静态二进制 [`sist2-x64-linux-static` (v4.2.3)](https://github.com/sist2app/sist2/releases/tag/v4.2.3) 并赋予可执行权限；
2. 在 `docker-compose.yml` 中取消注释 `FILESEARCH_SIST2_BIN`、`FILESEARCH_SIST2_INDEX_DIR`、`FILESEARCH_SIST2_URL` 以及 `/tools/sist2:ro`、`/index` 挂载并重启容器；
3. 打开网页 **「设置 → 插件设置与定时任务 → sist2 索引搜索」**，为各目录选择索引模式（推荐文档类选「全文索引」，影音/相册类选「仅文件名 `--fast`」），点击 **「立即增量更新全部」** 或开启定时计划。

---

## 本地开发与测试

需要 Go 1.24+ 与 Node.js 20+：

```sh
# 运行全部 Go 单元测试（含竞态检测）
go test -v -race ./...

# 构建前端静态资源（输出至 internal/webembed/dist）
cd web && npm ci && npm run build

# 编译并运行单二进制
cd .. && go build -o filesearch ./cmd/filesearch
FILESEARCH_NAS_ROOT=/path/to/test-dirs FILESEARCH_DATA_DIR=./tmp-data ./filesearch
```

前后端分离开发时，可先运行后端 `go run ./cmd/filesearch`，再运行 `cd web && npm run dev`（Vite 自动将 `/api` 代理至 `127.0.0.1:8080`）。

---

## 同步检索 API（适合脚本 / MCP 接入）

```sh
curl -s -X POST http://127.0.0.1:18450/api/search \
  -H 'Content-Type: application/json' \
  -d '{
    "provider": "doc_content",
    "roots": ["/Documents"],
    "query": "合同 -草稿",
    "filters": {"extensions": ["pdf", "docx"], "year": [2025]},
    "limit": 20
  }'
```

---

## 扩展开发

- **新增筛选条件**：在 `internal/filters/` 实现 `plugin.FilterPlugin`（可选实现 `plugin.QuMagieSQLFilter` 下推 SQL），在 `internal/filters/register.go` 注册并绑定到对应 Provider。
- **新增搜索数据源**：在 `internal/providers/<name>/` 实现 `plugin.SearchProvider`（可选实现 `plugin.ConfigurablePlugin` 自动长出设置卡片），在 `cmd/filesearch/main.go` 注册。
- **免编译外部提取器 / OCR**：在 `/data/plugins/extractors/` 放入 `.json` 描述文件（支持 `kind: "script"` 或 `kind: "http"`），或配置 `FILESEARCH_RAPIDOCR_URL`。

---

## License

[MIT](LICENSE)
