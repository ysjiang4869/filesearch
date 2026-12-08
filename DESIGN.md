> **1.1 实现更新**：保留每个 Provider 一个 Tab；综合快搜流式聚合快速来源、限时并提示部分失败。新增独立 sist2 SQLite 适配器，索引 OCR 与按需 OCR 分离；筛选以 Provider 显式绑定为准，Options / Filters 共用表单。当前运行边界与接入方式以 [README.md](README.md) 为准；下文保留初版设计背景，旧版性能目标不是实测保证。

# FileSearch（Qsirch 轻量替代方案）设计文档

> **状态**：设计草案 v2（已强化插件化扩展架构，待评审）  
> **对应分支 / Worktree**：`feat/filesearch`（`../nas.worktrees/feat-filesearch`）  
> **服务目录**：`services/filesearch/`  
> **关联项目**：`services/fileflow/`（Qfiling 替代品；两者共同完成 Qsirch + Qfiling 退役）

---

## 1. 背景与目标

### 1.1 问题背景（基于 2026-12-08 NAS 实机审计）
- QNAP 原生 **Qsirch** 后台常驻占用 **~725–830 MB 内存**（OpenSearch JVM + `fs_listener` + 多个 Python 进程）与 **15 GB SSD 索引空间**。
- 启用全天候索引与图片 OCR/颜色提取后，导致 NVMe SSD 长期处于 **~20.3 TB/天（~235 MB/s）** 的异常高读取负载，温度升至 58°C；切换至夜间排程后读速立刻回落至 ~2.3 MB/s。
- 与此同时，NAS 上的 **QuMagie + Multimedia Console**（MariaDB 10，`s01` 库）已独立维护完整的相册 AI 资产，并不依赖 Qsirch：
  - 人脸识别：`mediaFaceTable` **26,561 条**（图片 25,398 + 视频 1,163）
  - AI 物体/场景标签：`pictureImgClassMapping` **30,542 条**（420 类中文标签）
  - 图片文字 OCR：`pictureOcr` **222,562 条**（含文本与坐标）
  - 颜色索引：`pictureColorMapping` **39,469 条**

### 1.2 用户使用画像与核心诉求
- **搜索频率**：极低，**每月 ≤ 1 次**。
- **搜索范围**：目录组织细致，绝大多数为 **指定目录检索**。
- **核心诉求**：
  1. 主力为 **文件名搜索**，支持复杂组合筛选；
  2. 极少数场景需要 **文档正文全文检索**（`md`、`txt`、`pdf`、`doc/docx`、`xls/xlsx`、`pptx`、`epub` 等）与 **偶尔 OCR**；
  3. 中文 **1～2 字关键词必须精准命中不漏搜**（实时正文模式按子串匹配；索引模式单独声明分词语义）；
  4. 期望有 **轻量常驻 Web 界面**（非纯命令行），并能直接复用 QuMagie 现成的拍摄年份、人物、AI 物体与图片 OCR；
  5. **架构高度可扩展**：后续新增搜索能力（新数据源/新文档格式/新 OCR 引擎/语义服务等）或新增筛选条件（如 EXIF 焦段、PDF 页数、视频时长、自定义元数据等）时，**做到“加一个插件文件即可生效”，不牵一发动全身、不需要到处改核心代码与前端表单**。

### 1.3 设计目标与非目标
- **设计目标**
  - **零后台扫盘**：无 `fs_listener`、无定时全盘爬虫、无预建全盘索引空间占用。
  - **极致轻量**：采用 **Go 1.24 + Vue 3 单二进制（`go:embed`）单容器**，空闲常驻内存 **15–30 MB**，重启无内存洪峰。
  - **插件化易拓展**：核心引擎面向接口与注册表编程，前端由 `/api/capabilities` 下发的 Schema 动态渲染模式 Tab 与筛选表单，扩展新能力/新条件零侵入。
  - **只读安全**：所有业务共享目录和 QuMagie 数据库均以 **只读** 方式接入，绝不修改原盘任何文件。
  - **生态友好**：同步 JSON API 便于后续接入 `nas-mcp-server`，Web 入口可直接挂入 `Homepage`。
- **明确非目标**
  - 不修改/注入 QTS File Station 原生 CGI/JS（QTS 根分区为 ramdisk 重启清空，且依赖私有协议，维护脆弱）。停用 Qsirch 后，File Station 原生目录文件名搜索仍可用，与 FileSearch 互补。
  - 不内置重型向量数据库或常驻 CLIP 模型（但架构上预留 `SearchProvider` 扩展口，未来如想对接外部语义搜图微服务可零改造接入）。
  - 不承担文件自动归档/移动任务（由姊妹项目 `fileflow` 负责）。

---

## 2. 总体架构：微内核 + 插件注册表 + 两阶段漏斗

为避免“加一个新条件要连改 API Struct、查询引擎、SQL、前端表单、预设序列化”的紧耦合问题，系统采用 **微内核（Query Coordinator）+ 四类插件注册表 + Schema 驱动前端** 的架构：

```mermaid
flowchart TD
    UI["Vue 3 单页应用 (embed in Go)\nSchema 驱动动态表单 + 通用结果卡片"] -->|HTTP / SSE| API["HTTP API 层\n(/api/capabilities, /api/search/stream)"]
    MCP["nas-mcp-server / 脚本 (可选)"] -->|HTTP JSON| API

    API --> Coord["查询编排微内核 (Coordinator)\nDSL解析 / PathMapper安全校验 / 管道调度 / 去重归并 / Context取消"]

    Coord --> Reg["插件注册表 (Registry)"]

    subgraph Plugins["四类可扩展插件体系"]
        direction LR
        P1["SearchProvider 插件\n(filesystem / doc_content / qumagie / unified / 未来扩展)"]
        P2["FilterPlugin 条件插件\n(ext / mtime / size / doc_year / faces / objects / 未来扩展)"]
        P3["ExtractorPlugin 提取插件\n(text / pdf / office / doc / ocr / 外部脚本·HTTP)"]
        P4["EnricherPlugin 增强插件\n(高亮片段 / 徽章 / 路径格式化 / 预览能力)"]
    end

    Reg --- Plugins

    P1 <-->|只读挂载| NAS["NAS 共享目录 (/nas/*:ro)"]
    P1 <-->|Unix Socket 只读| QM["QuMagie MariaDB s01"]
    P3 <-->|按需懒缓存| DB["SQLite WAL (/data/cache.db)\n缓存 / 预设 / 历史"]
```

### 架构设计原则（克制扩展，避免过度设计）
- **对变化点抽象**：搜索数据源（`SearchProvider`）、筛选条件（`FilterPlugin`）、内容提取与 OCR（`ExtractorPlugin`）、结果展示增强（`EnricherPlugin`）四处高度易变，全部走插件注册表 + Schema 驱动。
- **对稳定点直白**：路径安全映射（`PathMapper`）、查询词语法 AST（`query`）、SSE 流式推送与 `context.Context` 取消、SQLite WAL 懒缓存保持清晰简洁，不做多余抽象层。

---

## 3. 插件化可扩展架构设计（核心）

### 3.1 四类核心插件接口

#### ① `SearchProvider`（搜索能力 / 数据源插件）
代表一种独立的搜索模式或数据源，每个实现位于 `internal/providers/<id>/` 下独立成包，通过 `Register()` 自注册：

```go
type ProviderHealth struct {
    Available bool   `json:"available"`
    Message   string `json:"message,omitempty"`
}

type SearchProvider interface {
    ID() string                     // 如 "filesystem", "doc_content", "qumagie", "unified"
    Name() string                   // 如 "文件名快搜", "文档正文", "媒体与图片 OCR"
    Description() string
    Order() int                     // 前端 Tab 展示顺序
    HealthCheck(ctx context.Context) ProviderHealth

    // 声明本数据源适用的条件 ID、排序选项与专属运行参数 Schema
    SupportedFilterIDs() []string
    SupportedSorts() []SortOption
    OptionSchema() []FieldSchema    // 如 doc_content 专属开关：enable_ocr, max_candidates

    // 执行搜索，通过 emit 流式输出 stage / progress / hit 事件
    Execute(ctx context.Context, req *CompiledQuery, emit EventEmitter) error
}
```

- **扩展收益**：未来想接入新的搜索能力（如「Calibre 电子书检索」「Obsidian/Fast-Note 笔记检索」「外部 HTTP 语义搜图微服务」），只需新增 `internal/providers/xxx/` 实现上述接口并注册，**编排器、API、SSE、历史/预设与前端模式 Tab 均零改动**。
- **优雅降级**：启动及查询前检查 `HealthCheck`，若 QuMagie `s01` socket 未挂载或外部服务宕机，前端自动提示该 Tab 不可用，完全不影响其它搜索能力。

#### ② `FilterPlugin`（筛选条件插件）—— 条件自由拓展的核心
不再把筛选条件硬编码为 `FileFilters` / `MediaFilters` 等僵化结构体，而是统一收口为可扩展的 `filters: map[string]any`：

```go
type FilterStage string
const (
    StagePreScan     FilterStage = "pre_scan"     // 目录遍历前裁剪（如排除目录、递归深度）
    StageCandidate   FilterStage = "candidate"    // 拿到文件元信息即可过滤（后缀、mtime、大小）
    StagePostExtract FilterStage = "post_extract" // 提取正文/元数据后过滤（文档内部年份、PDF页数）
    StagePushdown    FilterStage = "pushdown"     // 下推到数据源底层（如 QuMagie SQL WHERE）
)

type FilterPlugin interface {
    ID() string                      // 如 "extensions", "year_range", "size_range", "qumagie_faces"
    Label() string                   // 前端展示名，如 "人物筛选"
    Group() string                   // 面板分组："basic" | "file" | "content" | "media" | "custom"
    Order() int
    Stages() []FilterStage
    ApplicableProviders() []string   // 适用的 Provider ID 列表（支持 "*" 表示通用）

    // 声明前端渲染方式与参数校验规则
    Schema() FieldSchema             // widget: "chips"|"multi_select"|"date_range"|"size_range"|"toggle"|"text"|"number_range"
    HasDynamicOptions() bool         // 是否需要调用 DynamicOptions 动态拉取下拉项
    DynamicOptions(ctx context.Context) ([]OptionItem, error)

    // 校验并解析前端传入的原始值，返回强类型值
    Parse(raw any) (parsed any, err error)

    // 通用内存过滤实现（用于非下推场景的兜底匹配）
    Match(ctx context.Context, item *Candidate, parsed any) (bool, error)
}
```

**高性能与通用性兼得：下推（Pushdown）+ 回退（Fallback）双轨机制**
- **下推优化**：`FilterPlugin` 可选实现数据源专属下推接口，例如：
  ```go
  // QuMagieSQLFilter 可选接口：将条件编译为安全的参数化 SQL 片段
  type QuMagieSQLFilter interface {
      BuildSQL(parsed any, mediaType string) (whereSQL string, args []any, joinNeeds []string, err error)
  }
  ```
  当 `qumagie` Provider 执行查询时，实现 `QuMagieSQLFilter` 的条件直接下推到 MariaDB `WHERE` 走索引（毫秒级）；未实现下推的通用条件（例如后来新加的一个“文件名正则”或“自定义属性”条件）则自动进入内存 `Match()` 过滤阶段，**绝不会在任何模式下静默失效**。

**具体看看“以后新增一个条件”有多轻松**（以新增「PDF 页数范围筛选」为例）：
1. 在 `internal/filters/pdf_pages.go` 新增 1 个文件，实现 `FilterPlugin`（`ID="pdf_pages"`, `Stage=StagePostExtract`, `ApplicableProviders=["doc_content"]`, `Widget="number_range"`）；
2. 在 `internal/filters/register.go` 登记（或 `init()` 自动注册）；
3. **完成**！`/api/capabilities` 自动下发该条件定义，Vue 3 前端自动在“文档正文”筛选区渲染数值区间输入框，搜索请求自动透传 `filters.pdf_pages`，Preset 预设和历史记录天然兼容，核心引擎一行不改。

#### ③ `ExtractorPlugin`（内容与元数据提取插件）
负责将不同格式文件转化为统一的 `ExtractedDoc`（文本 + 分页偏移 + 元数据如文档年份/页数/作者），与具体数据源解耦：

```go
type ExtractedDoc struct {
    Text        string         // 正文文本（按页以 \f 分隔）
    PageCount   int
    DocYear     *int           // 文档内部创建/修改年份（可选）
    Metadata    map[string]any // 可扩展元数据（如作者、标题、分辨率等）
    Engine      string         // 实际使用的提取引擎标识（用于懒缓存键）
    ExtractKind string         // "text" | "ocr" | "meta"
}

type ExtractorPlugin interface {
    ID() string
    Priority() int             // 同扩展名多个提取器按优先级尝试（如先文本提取，无文本再走 OCR）
    CanHandle(ext string, opts ExtractOptions) bool
    Extract(ctx context.Context, absPath string, opts ExtractOptions) (*ExtractedDoc, error)
}
```

- **两层提取扩展能力**（与 `fileflow` 一致的双层思路）：
  1. **内置 Go / 容器工具提取器（主力）**：
     - `plain_text`（Go 原生流式读取 `.md`/`.txt`/`.json`/`.yaml`/代码等）
     - `pdf_text`（`pdftotext` / `rga`）
     - `office_xml`（Go `archive/zip` 或 `rga` 解析 `.docx`/`.xlsx`/`.pptx`/`.epub`）
     - `legacy_doc`（`antiword`/`catdoc` 兼容旧 `.doc`）
     - `ocr_tesseract`（按需触发 `tesseract chi_sim+eng`，仅在开启 OCR 且无文本层时执行）
  2. **外部热插拔提取器 / OCR 适配口（免重编译）**：
     - **HTTP 适配器（`http_ocr` / `http_extractor`）**：通过环境变量或配置文件指向独立容器/服务（例如未来想接入 **RapidOCR / PaddleOCR ONNX 服务**、**Tika** 或 **OFD 电子发票解析服务**），主容器镜像保持紧凑；
     - **本地脚本插件目录（`/data/plugins/extractors/*.json` + 可执行脚本）**：声明处理的扩展名与命令，经 `stdin/stdout` JSON 协议交换提取文本与元数据，实现免重编译热扩展。

#### ④ `EnricherPlugin` & 统一可扩展 `SearchHit` 模型
所有 Provider 返回统一的结果结构，避免每加一个新数据源就改前端卡片代码：

```json
{
  "id": "sha1(rel_path)",
  "rel_path": "/Photos/2025/IMG_1024.HEIC",
  "name": "IMG_1024.HEIC",
  "dir": "/Photos/2025",
  "ext": "heic",
  "size": 2451200,
  "mtime": 1761290400,
  "display_time": "2025-10-24",
  "display_time_label": "拍摄时间",
  "sources": ["qumagie_ocr", "filename"],
  "score": 95.0,
  "preview_kind": "image",
  "badges": [
    {"type": "face", "label": "Alice"},
    {"type": "object", "label": "截屏"}
  ],
  "snippets": [
    {"source": "qumagie_ocr", "location": "图片文字", "text": "...示例咖啡 臻选店...", "highlights": [[3, 7]]}
  ],
  "metadata": {
    "camera": "Apple iPhone 15 Pro",
    "resolution": "4032x3024",
    "taken_date": "2025-10-24"
  }
}
```

- 前端结果卡片**完全基于 `sources`、`badges`、`snippets`、`metadata`、`preview_kind` 通用渲染**。任何新 Provider 或新条件产生的标签和元数据，都自动呈现在卡片与预览抽屉里。
- 综合模式（`unified`）并发扇出多个 Provider 后，按 `rel_path` 归并结果：自动合并 `sources`、`badges`、`snippets`，同一文件只展示一条融合卡片。

---

## 4. 两阶段漏斗与内建能力矩阵

### 4.1 首批内置 `SearchProvider`
1. **`filesystem`（文件名快搜，默认）**：Go 并发遍历选中目录，支持所有文件级 `FilterPlugin`，毫秒级响应。
2. **`doc_content`（文档正文，两阶段漏斗）**：
   - **阶段一**：复用 `filesystem` 扫描与 `StageCandidate` 条件，将候选文件数迅速压小；
   - **阶段二**：按候选集并发调度 `ExtractorRegistry`（优先读 SQLite 懒缓存 → 否则提取文本 → 可选触发按需 OCR 并回写懒缓存）→ 执行查询 AST 匹配与 `StagePostExtract` 条件（如文档内部年份）→ SSE 实时流式返回命中与高亮片段。
3. **`qumagie`（媒体与图片 OCR）**：只读直连 `/tmp/mariadb10_mmc.sock`（`s01` 库），利用 `QuMagieSQLFilter` 下推目录前缀、拍摄日期、人物（OR / 同框 AND）、420 类 AI 物体、22 万条 `pictureOcr` 文字、相机型号与收藏状态，毫秒级返回。
4. **`unified`（综合快搜）**：并发执行 `filesystem` + `qumagie`，按 `rel_path` 归并去重，适合“只记得关键词，不确定在文件名还是图片 OCR 里”的场景，亚秒级返回。

### 4.2 统一查询词语法（`internal/query`）
所有数据源共享同一套查询词解析器（AST）：
- **多词 AND**（空格分隔）：`体检 2025`
- **OR 逻辑**：`合同 | 协议` 或 `合同 OR 协议`
- **排除词**：`发票 -作废 -草稿`
- **精确短语**：`"示例咖啡 臻选店"`
- **正则开关 & 大小写敏感开关**
- **中文召回保障**：正文和 OCR 均基于提取文本/数据库原文直接匹配，**1～2 字中文词 100% 精准召回**，无 FTS5 分词盲区。

### 4.3 首批内置 `FilterPlugin` 清单

| 条件 ID | 展示名 | 分组 | 适用 Provider | 控件类型 | 下推/执行阶段 |
|---|---|---|---|---|---|
| `categories` | 文件类型分组 | `file` | `filesystem`, `doc_content` | `chips` | `candidate` |
| `extensions` | 自定义后缀 | `file` | `filesystem`, `doc_content`, `qumagie` | `tags` | `candidate` / `pushdown` |
| `year` | 快速年份 | `file` | `*` | `chips` | `candidate` / `pushdown`（媒体走拍摄年） |
| `date_range` | 日期区间 | `file` | `*` | `date_range` | `candidate` / `pushdown` |
| `size_range` | 文件大小 | `file` | `*` | `size_range` | `candidate` / `pushdown` |
| `exclude_dirs` | 排除子目录 | `file` | `filesystem`, `doc_content` | `tags` | `pre_scan` |
| `max_depth` | 目录层级深度 | `file` | `filesystem`, `doc_content` | `number` | `pre_scan` |
| `doc_year` | 文档内部年份 | `content` | `doc_content` | `number_range` | `post_extract`（走懒缓存） |
| `media_types` | 媒体类型（图/视频） | `media` | `qumagie` | `chips` | `pushdown` |
| `qumagie_faces` | 人物（支持任一/同框） | `media` | `qumagie` | `multi_select_mode` | `pushdown`（动态拉取） |
| `qumagie_objects` | AI 物体/场景标签 | `media` | `qumagie` | `multi_select` | `pushdown`（动态拉取 420 类） |
| `qumagie_camera` | 相机/设备型号 | `media` | `qumagie` | `select` | `pushdown`（动态拉取） |
| `qumagie_favorite` | 仅看收藏 | `media` | `qumagie` | `toggle` | `pushdown` |
| `qumagie_ocr_only` | 仅搜图片 OCR 文字 | `media` | `qumagie` | `toggle` | `pushdown` |

---

## 5. 技术选型与资源预算

与 `services/fileflow` 保持技术栈完全一致：

| 层级 | 选型 | 理由 |
|---|---|---|
| **后端** | Go 1.24 + `net/http`（或 `chi`） | 空闲常驻 ~15–25 MB；接口/注册表类型安全；`context` 精准取消底层子进程 |
| **前端** | Vue 3 + TypeScript + Vite（`go:embed`） | 单二进制托管；基于 `/api/capabilities` 渲染动态表单，组件复用度高 |
| **缓存与状态库** | SQLite WAL（`modernc.org/sqlite` 纯 Go 免 CGO） | 单文件零依赖，存储按需提取/OCR 懒缓存、筛选预设与搜索历史 |
| **QuMagie 连接** | `go-sql-driver/mysql`（Unix Socket 只读） | 原生支持 `/tmp/mariadb10_mmc.sock`，`MaxOpenConns=4` |
| **文档提取工具链** | `rga` / `rg` + `poppler-utils`（`pdftotext`/`pdftoppm`）+ Go Office XML + `catdoc` | 按需拉起、用完即退、不常驻内存 |
| **按需 OCR** | 默认内置 `tesseract-ocr`（`chi_sim+eng`）；通过 `ExtractorPlugin` + HTTP/脚本适配器无缝对接 RapidOCR | 默认镜像紧凑（~150–200 MB）；未来升级高精度中文 OCR 零侵入 |

### 资源预算
- **空闲常驻内存**：**~15–30 MB**（相比 Qsirch ~800 MB 降低 95%+）
- **搜索峰值保护**：`mem_limit: 512m`、`memswap_limit: 768m`、`cpus: 1.5`；文档/OCR worker 并发度默认限 2，保护 Celeron N5105 4 核 CPU。
- **候选集护栏**：`doc_content` 默认单次精查上限 `max_candidates=2000`（开启按需 OCR 时默认 `max_ocr_files=100`、单 PDF 最多 30 页），超限时通过 SSE 提示用户缩小筛选条件或显式调高上限。

---

## 6. NAS 实机路径映射与安全模型

### 6.1 实机共享目录映射（2026-12-08 核实）
实机 `/share` 存在多条指向不同存储池的软链，特别注意 **`/share/Library -> CACHEDEV2_DATA/Public`**，而 **`/share/Public -> CACHEDEV1_DATA/Public`**：

| 逻辑根目录（Web / API 展示） | NAS 宿主机路径 | 实际物理卷 | 容器内只读挂载 | QuMagie `dirTable.cFullPath` 对齐 |
|---|---|---|---|---|
| `/Documents` | `/share/Documents` | `CACHEDEV1_DATA/Documents` | `/nas/Documents:ro` | `Documents/...`（1,391 目录） |
| `/homes` | `/share/homes` | `CACHEDEV1_DATA/homes` | `/nas/homes:ro` | `homes/...`（813 目录） |
| `/Photos` | `/share/Photos` | `CACHEDEV2_DATA/Photos` | `/nas/Photos:ro` | `Photos/...`（365 目录） |
| `/Multimedia` | `/share/Multimedia` | `CACHEDEV1_DATA/Multimedia` | `/nas/Multimedia:ro` | `Multimedia/...`（5 目录） |
| `/Library` | `/share/Library` | `CACHEDEV2_DATA/Public` | `/nas/Library:ro` | — |
| `/Family` | `/share/Family` | `CACHEDEV1_DATA/Family` | `/nas/Family:ro` | — |
| `/PC` | `/share/PC` | `CACHEDEV1_DATA/PC` | `/nas/PC:ro` | — |
| `/Public` | `/share/Public` | `CACHEDEV1_DATA/Public` | `/nas/Public:ro` | — |
| `/Media` | `/share/Media` | `CACHEDEV2_DATA/Media` | `/nas/Media:ro` | — |
| `/Backup` | `/share/Backup` | `CACHEDEV2_DATA/Backup` | `/nas/Backup:ro` | — |
| `/Download` | `/share/Download` | `CACHEDEV1_DATA/Download` | `/nas/Download:ro` | — |

- **共享目录白名单可配置**：通过 `/data/config/roots.json`（或环境变量）控制挂载与展示哪些共享目录，天然隔离 `.qpkg`、`.system`、`Container`、`QVREliteSys`。
- **默认忽略目录**：`@Recycle`、`.@__thumb`、`.@__desc`、`.@upload_cache`、`.streams`、`.qsync`、`.qsync_sn`、`.DS_Store`、`.AppleDouble`、`.git`、`node_modules`。

### 6.2 PathMapper 与安全边界
- **双向映射**：逻辑路径 `/Photos/2026/a.jpg` ↔ 容器路径 `/nas/Photos/2026/a.jpg` ↔ QuMagie `cFullPath + cFileName`。
- **防路径穿越**：所有路径入参经 `PathMapper.Resolve()` 执行 `filepath.Clean` + 白名单根目录前缀校验 + `filepath.EvalSymlinks` 防软链逃逸。
- **鉴权**：与 `fileflow` 一致，默认局域网免登录（`192.168.1.100:18450`）；预留可选 `FILESEARCH_AUTH_TOKEN` 环境变量以便公网暴露时一键启用鉴权。

---

## 7. 数据层与懒缓存设计

### 7.1 QuMagie `s01` 只读联查（已实机核实 Schema）
通过 `/tmp/mariadb10_mmc.sock` 只读连接 `s01`：
- 核心表：`dirTable`、`pictureTable`、`videoTable`、`faceGroupTable`、`mediaFaceTable`（`MediaType=1` 图片 / `2` 视频）、`pictureImgClass`、`pictureImgClassMapping`、`pictureOcr`（索引：`PRIMARY(Id)`、`idx_Pic(iPictureId)`）。
- 关键查询策略：
  - 目录前缀 `d.cFullPath LIKE 'Photos/2025/%'` 与 `YearMonthDay` 优先过滤；
  - 多人物同框（`AND`）走 `GROUP BY MediaId HAVING COUNT(DISTINCT GroupId) = N`；
  - `pictureOcr` 单图多行文本按 `iPictureId` 聚合后支持多词 `AND` / 排除词匹配并高亮命中片段；
  - 未启用仅图片专属条件（物体/OCR）时，联合 `videoTable` 一并检索视频与视频人脸。

### 7.2 本地 SQLite WAL Schema（`/data/cache.db`）

```sql
-- 1. 按需提取/OCR 懒缓存（绝不后台主动写入，仅在用户触发正文/OCR搜索时填充）
CREATE TABLE IF NOT EXISTS doc_cache (
    rel_path      TEXT NOT NULL,
    file_size     INTEGER NOT NULL,
    mtime_ns      INTEGER NOT NULL,
    extract_kind  TEXT NOT NULL,      -- 'text' | 'ocr' | 'meta'
    engine        TEXT NOT NULL,      -- 提取器 ID + 版本标识
    doc_year      INTEGER,
    page_count    INTEGER NOT NULL DEFAULT 0,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    content_text  TEXT NOT NULL,
    byte_len      INTEGER NOT NULL,
    created_at    INTEGER NOT NULL,
    last_hit_at   INTEGER NOT NULL,
    PRIMARY KEY (rel_path, extract_kind, engine)
);
CREATE INDEX IF NOT EXISTS idx_doc_cache_lru ON doc_cache(last_hit_at);

-- 2. 筛选预设（完全透传通用 SearchRequest JSON，新条件天然兼容无需改表）
CREATE TABLE IF NOT EXISTS search_presets (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    query_json  TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- 3. 最近搜索历史（默认保留 50 条）
CREATE TABLE IF NOT EXISTS search_history (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id  TEXT NOT NULL,
    query_text   TEXT NOT NULL,
    query_json   TEXT NOT NULL,
    result_count INTEGER NOT NULL DEFAULT 0,
    elapsed_ms   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);
```

- 读取缓存校验 `(file_size, mtime_ns)`，变更自动重算；总大小超 `CACHE_MAX_MB`（默认 200 MB）按 `last_hit_at` LRU 淘汰；支持前端一键清空。

---

## 8. API 与能力自省协议

### 8.1 接口清单

| 方法与路径 | 用途 | 说明 |
|---|---|---|
| `GET /api/health` | 健康检查 | 版本、根目录挂载状态、各 Provider 健康状态、外部工具链状态 |
| `GET /api/capabilities` | **能力自省（核心）** | 返回所有已注册 `providers`、`filters`（含控件 Schema）、`extractors`，驱动前端动态渲染 |
| `GET /api/filters/{id}/options` | 条件动态选项 | 拉取需要实时查库的筛选选项（如 QuMagie 人物、420 类物体、相机型号），带短 TTL 缓存 |
| `GET /api/roots` | 共享根目录列表 | 返回已挂载白名单根目录 |
| `GET /api/tree?path=/Documents` | 懒加载子目录树 | 仅列直接子目录（过滤忽略项），毫秒级 |
| `POST /api/search/stream` | **SSE 流式搜索（Web 主力）** | 推送 `stage` / `progress` / `hit` / `done` / `error`；客户端断开即 cancel `context` 终止子进程 |
| `POST /api/search` | 同步搜索（JSON） | 带 `limit` 与 `timeout_sec`，供脚本与 `nas-mcp-server` 直接调用 |
| `GET /api/files/preview?path=...` | 只读在线预览 | 支持图片（可选缩略图缩放）、PDF、Markdown/纯文本 |
| `GET /api/files/download?path=...` | 只读文件下载 | 支持 `Range` 断点续传 |
| `GET/POST/DELETE /api/presets` | 预设管理 | 保存/复用复杂组合筛选 |
| `GET/DELETE /api/history` | 历史记录 | 查看与清空 |
| `GET/DELETE /api/cache` | 懒缓存管理 | 查看占用统计与一键清空 |

### 8.2 可扩展通用请求体（`SearchRequest`）

所有模式与筛选条件全部走统一契约，新增能力/条件不改协议结构：

```json
{
  "provider": "doc_content",
  "roots": ["/Documents/工作文档", "/Library/资料"],
  "query": "合同 -草稿",
  "regex": false,
  "case_sensitive": false,
  "filters": {
    "categories": ["document"],
    "extensions": ["pdf", "docx", "md"],
    "year": 2025,
    "size_range": {"min": 0, "max": 52428800},
    "exclude_dirs": ["归档旧版"]
  },
  "options": {
    "enable_ocr": false,
    "ocr_max_pages": 30,
    "max_candidates": 2000
  },
  "sort_by": "relevance",
  "sort_order": "desc",
  "limit": 200
}
```

### 8.3 SSE 事件流
- `event: stage`：`{"stage":"funnel_done","scanned_files":1420,"candidates":68}`
- `event: progress`：`{"processed":24,"total":68,"current_file":"/Documents/2025合同.pdf","cache_hits":18}`
- `event: hit`：单条标准 `SearchHit`（见 3.1 节）
- `event: done`：`{"total_hits":12,"truncated":false,"elapsed_ms":1340,"warnings":[]}`
- `event: error`：错误或护栏提示

---

## 9. 前端动态渲染与交互设计（Vue 3）

前端设计的核心目标是 **“后端新增插件，前端自动长出对应入口和控件”**：

1. **动态模式 Tab**：启动时拉取 `GET /api/capabilities`，按 `providers` 列表自动渲染顶部模式 Tab（显示健康状态徽标，不健康时置灰并展示原因）。
2. **Schema 驱动的动态筛选面板（`DynamicFilterForm.vue`）**：
   - 根据当前选中的 `provider`，筛选出 `applicable_providers` 匹配的 `FilterPlugin` 列表并按 `group` 分组渲染；
   - 内置一套通用基础控件库（`chips`、`tags`、`select`、`multi_select`、`multi_select_mode`、`date_range`、`size_range`、`number_range`、`toggle`）；
   - 凡 `has_dynamic_options: true` 的条件（如人物、AI 物体、相机），展开时懒加载 `/api/filters/{id}/options`；
   - Provider 自身的 `option_schema`（如 `enable_ocr`、`max_candidates`）同样用这套控件渲染，无需为每个模式单独写表单页面。
3. **目录选择器与主搜索栏**：
   - 支持多选共享目录或按目录树精确定位子目录，顶部胶囊展示已选范围；
   - 搜索框支持语法提示与正则/大小写开关；执行期间按钮切换为「停止」（调用 `AbortController` 立即中止后端扫描与子进程）。
4. **通用结果卡片与预览抽屉**：
   - 统一消费 `SearchHit`（路径、大小、时间、`sources` 徽章、`badges` 标签、高亮 `snippets`），支持在线预览（图片/PDF/Markdown/纯文本）、下载、一键复制 NAS 路径或 `smb://192.168.1.100/...` 路径；
   - 侧边支持保存/切换「常用筛选预设」与回填「最近搜索」。

---

## 10. 工程目录结构

位于 `services/filesearch/`：

```text
services/filesearch/
├── DESIGN.md                      # 本设计文档
├── README.md                      # 部署、运维与插件开发指南（实现阶段补充）
├── Dockerfile                     # 多阶段构建：Node -> Go 单二进制 -> Debian slim(rga/poppler/tesseract/catdoc)
├── docker-compose.yml             # NAS 部署配置（restart=no, 只读挂载共享目录与 s01 socket）
├── go.mod
├── go.sum
├── cmd/
│   └── filesearch/
│       └── main.go                # 依赖装配、插件注册、优雅退出
├── internal/
│   ├── config/                    # 环境变量、roots.json 与外部插件配置
│   ├── pathmap/                   # 双向路径映射、白名单与防穿越校验
│   ├── query/                     # 查询语法 AST（AND/OR/NOT/短语/正则）与高亮生成器
│   ├── plugin/                    # 核心抽象：SearchProvider / FilterPlugin / ExtractorPlugin / FieldSchema / SearchHit
│   ├── registry/                  # 插件注册表与 /api/capabilities 汇总
│   ├── filters/                   # 独立条件插件（每条件一文件：ext.go, date.go, size.go, doc_year.go, qm_faces.go, qm_objects.go ...）
│   ├── extractors/                # 独立提取器（plain_text.go, pdf_text.go, office_xml.go, legacy_doc.go, ocr_tesseract.go, external.go）
│   ├── providers/                 # 独立搜索能力提供者
│   │   ├── filesystem/            # 文件名与目录树扫描
│   │   ├── doccontent/            # 两阶段漏斗 + ExtractorRegistry + 懒缓存
│   │   ├── qumagie/               # MariaDB s01 只读联查 + SQL 下推引擎
│   │   └── unified/               # 多 Provider 并发扇出与按路径去重归并
│   ├── cache/                     # SQLite WAL（doc_cache / search_presets / search_history）
│   ├── coordinator/               # 查询编排微内核、条件校验、并发限流、SSE 发射器
│   └── api/                       # HTTP/SSE 路由、预览/下载接口、embed SPA 托管
└── web/                           # Vue 3 + TypeScript + Vite
    ├── package.json
    ├── vite.config.ts
    └── src/
        ├── components/
        │   ├── DynamicFilterForm.vue   # Schema 驱动动态条件渲染器
        │   ├── FilterWidgets/          # 通用基础控件集
        │   ├── DirectoryPicker.vue     # 懒加载目录树选择器
        │   ├── ResultCard.vue          # 通用 SearchHit 渲染卡片
        │   └── PreviewDrawer.vue       # 图片/PDF/文本预览抽屉
        └── ...
```

---

## 11. NAS 部署、运维规范与 Qsirch 退役路径

严格遵守仓库 [AGENTS.md](../../AGENTS.md) 约定：

1. **持久化目录**：`/share/Public/container/filesearch/`
   - `data/cache.db`（SQLite 懒缓存、预设、历史）
   - `config/roots.json`（共享目录白名单与忽略规则）
   - `plugins/extractors/`（可选，外部免编译扩展脚本目录）
2. **网络与端口**：
   - 绑定局域网端口：`192.168.1.100:18450:8080`（延续 `18410` linkding / `18420` fast-note-sync / `18430` home-inventory / `18440` fileflow 号段）；
   - 按需挂入 Nginx Proxy Manager 与 `Homepage` 导航页。
3. **容器运行规范**：
   - `restart: "no"` —— 由 `/share/Public/nas-ops/boot/nas-staged-boot.sh` 自动发现纳入错峰启动；
   - 构建与运行均指定 `DOCKER_CONFIG=/share/homes/nasuser/.docker /share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker`；
   - 资源上限：`mem_limit: 512m`、`memswap_limit: 768m`、`cpus: 1.5`、`logging` 轮转（`max-size: 5m`, `max-file: 3`）、`com.centurylinklabs.watchtower.enable: "false"`；
   - 业务共享目录与 `/tmp/mariadb10_mmc.sock` 全部以 `:ro` 只读挂载。
4. **文档同步与复查**：
   - 上线后同步更新 `docs/NAS_RECHECK.md`、`services/README.md` 与 `README.md`。
5. **Qsirch 彻底退役检查清单**（与 `fileflow` 协同）：
   - [ ] `fileflow` 接管并验证全部 3 个相册归档任务；
   - [ ] `filesearch` 在 NAS 实机通过文件名、文档正文、QuMagie 媒体/OCR、按需 OCR 验收；
   - [ ] 在 App Center 停用（观察 1–2 周后再卸载）**Qfiling** 与 **Qsirch**；
   - [ ] 核实 QuMagie 相册 AI 正常、File Station 原生目录文件名搜索正常、NVMe 读盘回落、释放 ~15 GB SSD 与 ~800 MB 内存。

---

## 12. 分阶段实施路线与验收标准

| 阶段 | 范围 | 验收标准 |
|---|---|---|
| **Phase 1：插件微内核 + 文件名快搜（MVP）** | `plugin`/`registry`/`coordinator` 核心框架、`/api/capabilities`、`PathMapper`、`filesystem` Provider、通用文件级 `FilterPlugin`、Vue 3 动态筛选表单 + 目录选择器 + 在线预览下载、Docker 部署 | 单元测试通过；新增 1 个测试 `FilterPlugin` 无需改前端与编排器即可生效；NAS 空闲内存 ≤ 30 MB |
| **Phase 2：文档正文漏斗与提取器插件** | `ExtractorPlugin` 注册表（`plain_text`/`pdf_text`/`office_xml`/`legacy_doc`）、`doc_content` 两阶段漏斗、`doc_year` 后置条件、SQLite 懒缓存、SSE 流式进度与取消 | 含中文 `md/pdf/docx/xlsx` 目录 1～2 字词 100% 命中并标页码/行号；点击停止立即终止子进程 |
| **Phase 3：QuMagie `s01` 媒体与综合模式** | `qumagie` Provider + `QuMagieSQLFilter` 下推（人物 OR/同框 AND、420 类物体、22 万条图片 OCR、相机/收藏）、`unified` 并发去重归并 | 实机毫秒级查出人物、AI 物体与 `pictureOcr` 文本，综合模式同一文件自动合并展示 |
| **Phase 4：按需 OCR、外部扩展口与收尾** | `ocr_tesseract` 插件 + 外部 HTTP/脚本 `ExternalExtractor` 适配口（便于后续接 RapidOCR / OFD）、预设与历史、同步 API 供 `nas-mcp-server` 接入、更新 `NAS_RECHECK.md` | 扫描版 PDF 首次按需 OCR 成功、二次命中缓存秒出；空闲期间 0 磁盘读写 |

---

## 13. 编码前待确认项

1. **项目与端口**：`services/filesearch/`，局域网端口 `192.168.1.100:18450`，是否确认？
2. **默认只读挂载的共享目录**：第 6.1 节列出的 11 个共享目录是否需要裁剪（如默认排除 `Media` 或 `Backup`）？
3. **默认内置 OCR**：第一版内置轻量 `Tesseract (chi_sim+eng)` + 预留 HTTP/脚本扩展口对接 RapidOCR，是否确认？
4. **交付节奏**：一次性按 Phase 1–4 完整实现，还是先交付 Phase 1–3 上机验证再补 Phase 4？
