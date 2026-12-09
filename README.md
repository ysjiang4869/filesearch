# FileSearch — Qsirch 轻量插件化替代服务

支持快速聚合、按需深搜和可选 sist2 索引的 NAS 文件搜索 Web 服务（Go + Vue 3 单二进制），用于替代重型 Qsirch。

详细架构与设计见 [DESIGN.md](DESIGN.md)。

## 核心特性

- **可控扫描**：文件名 / 按需正文仅在查询时扫描；sist2 使用指定目录的已有索引，扫描和 OCR 单独手动执行，当前没有自动定时任务。
- **五个搜索模式（`SearchProvider`）**：
  - `unified`（综合快搜）：并发检索文件名 + QuMagie，可选加入 sist2；结果陆续显示，结束时统一去重、排序和截断。每个来源限时 15 秒，超时保留已命中的部分结果并提示，失败 / 不支持本次条件会明确提示，不触发现场 OCR 或索引更新。
  - `filesystem`（文件名快搜）：Go 有界并发（6 worker）BFS 遍历指定目录，跳过目录排序与无效 `lstat`，边扫边流式返回命中并推扫描进度，结束时统一排序截断。
  - `doc_content`（文档正文 / 按需 OCR）：两阶段漏斗（先初筛文件属性，再解析 `md/txt/pdf/docx/xlsx/pptx/epub/doc`），支持中文短词子串匹配并标出页码/行号；支持手动勾选按需 Tesseract OCR（`chi_sim+eng`），结果写入本地 SQLite WAL 懒缓存，重复查询可以省去部分提取成本，但仍需扫描目录并逐篇匹配。
  - `sist2`（sist2 索引搜索）：通过 sist2 4.2.3 的 SQLite HTTP API 查询预建正文 / OCR 索引；支持目录、文件类型、大小、修改年份 / 日期、排除目录和深度筛选。中文短词取决于引擎分词；不支持正则和大小写敏感，页面不会显示这些开关。
  - `qumagie`（媒体 / QuMagie AI & OCR）：只读直连 `/tmp/mariadb10_mmc.sock`（`s01` 库），直接复用 QuMagie 现成的人脸（含同框 `AND`）、420 类 AI 物体、22 万+图片 OCR、拍摄年份与设备信息。
- **插件化可扩展架构**：
  - 前端通过 `GET /api/capabilities` 动态渲染模式 Tab 与筛选表单；
  - 筛选和 Provider 选项共用 Schema 表单，支持既有控件时无需修改页面；Provider 必须显式声明支持的筛选，不能只显示控件却不执行；
  - 支持通过 `/data/plugins/extractors/*.json` 挂接外部脚本/HTTP 提取器（或配置 `FILESEARCH_RAPIDOCR_URL` 接入独立 RapidOCR 服务）免编译、重启后加载。
- **只读安全**：所有共享目录与 QuMagie socket 均为 `:ro` 挂载，内置防路径穿越与软链逃逸校验。

## NAS 构建与部署（已纳入 Container Station）

> 遵循仓库规范：Compose 置于 `/share/CACHEDEV1_DATA/.qpkg/container-station/data/application/filesearch/docker-compose.yml`（项目名 `filesearch`），由 Container Station 统一管理；`restart: "no"` 交由 `/share/Public/nas-ops/boot/nas-staged-boot.sh` 错峰启动；持久化目录位于 `/share/Public/container/filesearch/data`。

1. 同步源码并构建 `filesearch:1.1.0` 镜像：
   ```sh
   ssh nas 'mkdir -p /share/Public/container/filesearch/data/plugins/extractors /share/Public/container/filesearch/src'
   rsync -av --exclude node_modules --exclude .git ./ nas:/share/Public/container/filesearch/src/
   ssh nas 'cd /share/Public/container/filesearch/src && \
     DOCKER_CONFIG=/share/homes/nasuser/.docker /share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker build -t filesearch:1.1.0 .'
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

## sist2 接入与当前索引范围

- 当前 NAS 已为 10 个业务共享目录（排除 `Backup`）建立分策略索引：
  - **全文索引**（无缩略图、跳过压缩包、不开重型 OCR）：`Documents`、`Library`、`homes`、`Family`、`PC`、`Public`（排除 `/Public/container`）；
  - **文件名快索引（`--fast`）**：`Photos`、`Media`、`Download`、`Multimedia`。
- 使用 [index-shares.sh](index-shares.sh) 手动增量更新全部或指定共享目录的索引，重建 `search.sist2` 并重启 `filesearch-sist2`。OCR 为扫描参数（`--ocr`），搜索页不提供“立即 OCR”开关。
- sist2 服务复用 filesearch 运行镜像，官方静态二进制单独只读挂载；并非在 filesearch 请求中启动 OCR。
- 二进制固定版本：`https://github.com/sist2app/sist2/releases/download/v4.2.3/sist2-x64-linux-static`。
  SHA-256：`fb3db26df69965e2ce4c00db925b2708e245df04c56d930d6b93d3871076bcea`，保存到 `/share/Public/container/filesearch/sist2-4.2.3` 并赋可执行权限；它与源码构建出的 `filesearch:1.1.0` 镜像、已有索引共同组成 Compose 启动前提。
- 当前 Compose 的 sist2 仅监听 NAS 回环地址 `127.0.0.1:18451`，filesearch 通过应用网络 `http://sist2:4090` 查询。
- 配置 `FILESEARCH_SIST2_URL` 开启连接；`FILESEARCH_SIST2_INDEXES` 指向索引映射 JSON。默认只建立独立 Tab，`FILESEARCH_SIST2_QUICK=true` 才参与综合快搜；当前示例已验证查询延迟并启用。
- 索引根目录与 filesearch 挂载路径一致时可自动映射；否则在 `/data/config/sist2-indexes.json` 配置：
  ```json
  [{"id":194154069,"name":"接入验证示例（3 个文件，非业务索引）","logical_root":"/Public/container/filesearch/demo"}]
  ```
  `id` 来自 sist2 的 `/i`，并非其他实例可复用的固定值。变更映射后重启 filesearch。
- 用 [index-demo.sh](index-demo.sh) 手动增量更新当前示例索引；业务索引应先确定目录，并同步其只读挂载、索引文件和映射。OCR 为扫描参数，搜索页不提供“立即 OCR”开关。
- 实测 sist2 4.2.3 对图片 OCR 需要保留图片解析路径，示例扫描使用 `--thumbnail-count 1 --thumbnail-size 256`，以及 `TESSDATA_PREFIX=/usr/share/tesseract-ocr/5/tessdata`；关闭缩略图时本次样例没有生成 OCR 文本。
- sist2 搜索语义为词项 / 短语匹配，和实时正文的子串匹配不同。不要承诺中文单字、两字词和英文片段与实时模式完全等价；需要精查未命中内容时使用正文 / 按需 OCR Tab。
- 目前只支持 SQLite 后端。筛选会尽量下推，其他元数据筛选逐页补充执行，绝不只筛选首页；候选上限 20000，达到时明确提示结果不完整。
- 索引内容是最近扫描时的快照；文件新增 / 正文改变需要更新索引。索引管理仍使用 sist2 CLI，当前页面展示索引范围与连接状态，尚未内嵌任务管理器。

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
- **新增搜索数据源**：在 `internal/providers/<name>/` 实现 `plugin.SearchProvider`，在 `cmd/filesearch/main.go` 注册，并明确声明支持的查询、筛选、排序和选项即可。
- **免编译挂载外部提取器 / OCR**：在 `/share/Public/container/filesearch/data/plugins/extractors/` 放入 `.json` 描述文件（支持 `kind: "script"` 或 `kind: "http"`），重启容器自动加载。


## 插件开发约定（1.1）

1. `SupportedFilterIDs()` 是前后端共同使用的权威筛选绑定；`ApplicableProviders()` 只保留为旧元数据，不再绕过 Provider 绑定。未知 / 不支持的请求条件返回明确错误，旧预设也遵循此规则。
2. Provider 可实现 `QueryCapabilityProvider` 声明正则、大小写和输入提示；旧 Provider 默认保留现有查询语义。
3. `OptionSchema()` 与 Filter 的 `Schema()` 共用 `DynamicFilterForm`，既有下拉、多选、开关、数字、范围、标签等控件可直接复用。新增控件种类仍需扩展通用渲染器。
4. 新元数据 Filter 实现 `Parse` / `StageCandidate` / `Match` 并注册后，可用 `plugin.WithFilters(provider, "custom_filter")` 在装配处绑定，无需改 Provider 的白名单或页面。Provider 仍必须调用通用候选筛选执行器；sist2 会拒绝没有候选回退的条件，不会静默跳过。
5. sist2 把原生支持的大小、日期、目录条件转换为 HTTP 参数，其余条件按页取数后调用通用 `MatchStage`；新引擎的查询转换和下推仍由适配器实现。
6. 结果的 `source_labels`、摘要和元数据由插件提供，无需在结果卡片里新增 Provider 名称分支。
7. SSE `hit` 是按路径新增 / 更新，`snapshot` 是最终排序 / 条数上限后的完整列表；客户端需处理这两种事件。同步 API 自动合并它们，返回最终去重结果。

本次 NAS 更新使用已经存在的 1.0.0 运行镜像替换可执行文件构建 1.1.0，避免重新下载运行依赖；后续全量构建仍使用仓库 Dockerfile。回退前先备份当前索引映射，用保存的 `release-1.1.0/docker-compose.before.yml` 恢复 Compose 并启动 filesearch，原 1.0.0 镜像与数据均保留。
