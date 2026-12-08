# FileSearch — Qsirch 轻量插件化替代服务

零后台扫盘、空闲仅占 **~15–30 MB 内存** 的 NAS 按需搜索 Web 服务（Go + Vue 3 单二进制），用于替代重型 Qsirch。

详细架构与设计见 [DESIGN.md](DESIGN.md)。

## 核心特性

- **零后台 IO 与零预建索引**：无 `fs_listener`、无定时爬虫，只在搜索时按需扫描指定目录。
- **四大内置搜索模式（`SearchProvider`）**：
  - `unified`（综合快搜）：并发检索文件名 + QuMagie 图片 OCR / AI 标签并自动按路径去重合并。
  - `filesystem`（文件名快搜）：Go 并发遍历指定目录，毫秒级多条件筛选。
  - `doc_content`（文档正文 / 按需 OCR）：两阶段漏斗（先初筛文件属性，再解析 `md/txt/pdf/docx/xlsx/pptx/epub/doc`），**中文 1～2 字 100% 召回**并标出页码/行号；支持手动勾选按需 Tesseract OCR（`chi_sim+eng`），结果写入本地 SQLite WAL 懒缓存，二次搜索秒出。
  - `qumagie`（媒体 / QuMagie AI & OCR）：只读直连 `/tmp/mariadb10_mmc.sock`（`s01` 库），直接复用 QuMagie 现成的人脸（含同框 `AND`）、420 类 AI 物体、22 万+图片 OCR、拍摄年份与设备信息。
- **插件化可扩展架构**：
  - 前端通过 `GET /api/capabilities` 动态渲染模式 Tab 与筛选表单；
  - 新增筛选条件只需在 `internal/filters/` 加 1 个文件并注册，核心引擎、API、预设与前端零改动；
  - 支持通过 `/data/plugins/extractors/*.json` 挂接外部脚本/HTTP 提取器（或配置 `FILESEARCH_RAPIDOCR_URL` 接入独立 RapidOCR 服务）免编译热扩展。
- **只读安全**：所有共享目录与 QuMagie socket 均为 `:ro` 挂载，内置防路径穿越与软链逃逸校验。

## NAS 构建与部署（已纳入 Container Station）

> 遵循仓库规范：Compose 置于 `/share/CACHEDEV1_DATA/.qpkg/container-station/data/application/filesearch/docker-compose.yml`（项目名 `filesearch`），由 Container Station 统一管理；`restart: "no"` 交由 `/share/Public/nas-ops/boot/nas-staged-boot.sh` 错峰启动；持久化目录位于 `/share/Public/container/filesearch/data`。

1. 同步源码并构建 `filesearch:1.0.0` 镜像：
   ```sh
   ssh nas 'mkdir -p /share/Public/container/filesearch/data/plugins/extractors /share/Public/container/filesearch/src'
   rsync -av --exclude node_modules --exclude .git ./ nas:/share/Public/container/filesearch/src/
   ssh nas 'cd /share/Public/container/filesearch/src && \
     DOCKER_CONFIG=/share/homes/nasuser/.docker /share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker build -t filesearch:1.0.0 .'
   ```
2. 写入 Container Station Compose 并启动容器：
   ```sh
   ssh nas 'mkdir -p -m 700 /share/CACHEDEV1_DATA/.qpkg/container-station/data/application/filesearch'
   scp docker-compose.yml nas:/share/CACHEDEV1_DATA/.qpkg/container-station/data/application/filesearch/docker-compose.yml
   ssh nas 'cd /share/CACHEDEV1_DATA/.qpkg/container-station/data/application/filesearch && \
     DOCKER_CONFIG=/share/homes/nasuser/.docker /share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker compose -p filesearch up -d'
   ```
3. 验证健康状态与错峰启动纳管：
   ```sh
   curl -s http://192.168.1.100:18450/api/health
   ssh nas '/share/Public/nas-ops/boot/nas-staged-boot.sh --list | grep filesearch'
   ```
4. 浏览器访问：`http://192.168.1.100:18450/`。

## 同步 API（便于接入 `nas-mcp-server`）

```sh
curl -s -X POST http://192.168.1.100:18450/api/search \
  -H 'Content-Type: application/json' \
  -d '{
    "provider": "doc_content",
    "roots": ["/Documents"],
    "query": "合同 -草稿",
    "filters": {"extensions": ["pdf", "docx"], "year": [2025]},
    "limit": 20
  }'
```

## 扩展开发指南

- **新增筛选条件**：在 `internal/filters/` 新建 `<name>.go` 实现 `plugin.FilterPlugin`（若需下推 QuMagie SQL，额外实现 `plugin.QuMagieSQLFilter`），在 `internal/filters/register.go` 注册即可。
- **新增搜索数据源**：在 `internal/providers/<name>/` 实现 `plugin.SearchProvider`，在 `cmd/filesearch/main.go` 注册即可。
- **免编译挂载外部提取器 / OCR**：在 `/share/Public/container/filesearch/data/plugins/extractors/` 放入 `.json` 描述文件（支持 `kind: "script"` 或 `kind: "http"`），重启容器自动加载。
