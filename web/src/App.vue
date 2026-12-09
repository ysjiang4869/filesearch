<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, formatBytes, searchStream } from './api'
import DirectoryPicker from './components/DirectoryPicker.vue'
import DynamicFilterForm from './components/DynamicFilterForm.vue'
import PreviewDrawer from './components/PreviewDrawer.vue'
import ResultCard from './components/ResultCard.vue'
import SettingsModal from './components/SettingsModal.vue'
import type {
  CacheStats,
  Capabilities,
  HistoryItem,
  Preset,
  RootInfo,
  SearchHit,
  SearchRequest,
} from './types'

const caps = ref<Capabilities | null>(null)
const roots = ref<RootInfo[]>([])
const presets = ref<Preset[]>([])
const history = ref<HistoryItem[]>([])
const cacheStats = ref<CacheStats | null>(null)

const activeProviderID = ref('filesystem')
const selectedRoots = ref<string[]>([])
const queryText = ref('')
const regexMode = ref(false)
const caseSensitive = ref(false)
const filterValues = ref<Record<string, unknown>>({})
const optionValues = ref<Record<string, unknown>>({})
const sortBy = ref('relevance')
const sortOrder = ref<'asc' | 'desc'>('desc')
const limit = ref(200)

const showFilters = ref(true)
const showSidebar = ref(false)
const showCacheModal = ref(false)
const showSettings = ref(false)
const previewHit = ref<SearchHit | null>(null)

const searching = ref(false)
const hits = ref<SearchHit[]>([])
const stageMsg = ref('')
const progressText = ref('')
const doneSummary = ref('')
const warnings = ref<string[]>([])
const errorMsg = ref('')
let abortCtrl: AbortController | null = null
let sortTimer: ReturnType<typeof setTimeout> | null = null

function sortHitsNow() {
  hits.value.sort((a, b) => {
    const key = sortBy.value
    const av = key === 'name' ? a.name : key === 'time' ? a.mtime : key === 'size' ? a.size : a.score
    const bv = key === 'name' ? b.name : key === 'time' ? b.mtime : key === 'size' ? b.size : b.score
    const cmp = typeof av === 'string' ? av.localeCompare(String(bv)) : Number(av) - Number(bv)
    return sortOrder.value === 'asc' ? cmp : -cmp
  })
}

function scheduleSort() {
  if (sortTimer !== null) return
  sortTimer = setTimeout(() => {
    sortTimer = null
    sortHitsNow()
  }, 40)
}

function clearSortTimer() {
  if (sortTimer !== null) {
    clearTimeout(sortTimer)
    sortTimer = null
  }
}

const activeProvider = computed(() =>
  caps.value?.providers.find((p) => p.id === activeProviderID.value),
)

const visibleFilters = computed(() => {
  if (!caps.value || !activeProvider.value) return []
  const allowed = new Set(activeProvider.value.filter_ids)
  return caps.value.filters.filter(
    (f) =>
      allowed.has(f.id),
  )
})

const unsupportedFilters = computed(() => {
 const supported = new Set(activeProvider.value?.filter_ids || [])
 return Object.keys(filterValues.value).filter(id => !supported.has(id))
})
function removeUnsupportedFilters() {
 const next = {...filterValues.value}
 for (const id of unsupportedFilters.value) delete next[id]
 filterValues.value = next
}
const activeFilterCount = computed(() => Object.keys(filterValues.value).length)

onMounted(async () => {
  try {
    const [c, r, p, h, cs] = await Promise.all([
      api.capabilities(),
      api.roots(),
      api.presets(),
      api.history(),
      api.cacheStats(),
    ])
    caps.value = c
    roots.value = r.roots || []
    presets.value = p.presets || []
    history.value = h.history || []
    cacheStats.value = cs
    // Default to filesystem if available, otherwise first available provider.
    const fs = c.providers.find((x) => x.id === 'filesystem' && x.health.available)
    const first = fs || c.providers.find((x) => x.health.available) || c.providers[0]
    if (first) {
      selectProvider(first.id)
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '初始化失败'
  }
})

function selectProvider(id: string) {
  activeProviderID.value = id
  const p = caps.value?.providers.find((x) => x.id === id)
  if (p) {
    if (!p.query.regex) regexMode.value = false
    if (!p.query.case_sensitive) caseSensitive.value = false
    if (p.sorts.length && !p.sorts.some((s) => s.value === sortBy.value)) {
      sortBy.value = p.sorts[0].value
    }
    const nextOpts: Record<string, unknown> = {}
    for (const sch of p.option_schema || []) {
      if (sch.default_value !== undefined) nextOpts[sch.key] = sch.default_value
    }
    optionValues.value = nextOpts
  }
}

function buildRequest(): SearchRequest {
  return {
    provider: activeProviderID.value,
    roots: selectedRoots.value,
    query: queryText.value,
    regex: regexMode.value,
    case_sensitive: caseSensitive.value,
    filters: filterValues.value,
    options: optionValues.value,
    sort_by: sortBy.value,
    sort_order: sortOrder.value,
    limit: limit.value,
  }
}

async function runSearch() {
  if (unsupportedFilters.value.length) { errorMsg.value='请先移除当前模式不支持的已选筛选条件'; return }
  if (searching.value) {
    stopSearch()
    return
  }
  hits.value = []
  warnings.value = []
  errorMsg.value = ''
  doneSummary.value = ''
  progressText.value = ''
  stageMsg.value = '正在启动搜索...'
  searching.value = true
  abortCtrl = new AbortController()

  try {
    await searchStream(
      buildRequest(),
      {
        onStage(data) {
          if (data.message) stageMsg.value = String(data.message)
          else if (typeof data.scanned_files === 'number') {
            stageMsg.value = `已扫描 ${data.scanned_files} 个文件，候选 ${data.candidates ?? 0} 个`
          }
          if (data.warning) warnings.value.push(String(data.warning))
        },
        onProgress(data) {
          const proc = Number(data.processed || 0)
          const total = Number(data.total || 0)
          const ch = Number(data.cache_hits || 0)
          const ocr = Number(data.ocr_runs || 0)
          progressText.value = `精查进度 ${proc}/${total}（缓存命中 ${ch}${ocr ? `，本次 OCR ${ocr}` : ''}）`
        },
        onHit(hit) {
          const idx = hits.value.findIndex(h => h.rel_path === hit.rel_path)
          if (idx >= 0) hits.value[idx] = hit
          else hits.value.push(hit)
          scheduleSort()
        },
        onSnapshot(finalHits) {
          clearSortTimer()
          hits.value = Array.isArray(finalHits) ? finalHits : []
        },
        onDone(data) {
          clearSortTimer()
          const ms = Number(data.elapsed_ms || 0)
          const total = Number(data.total_hits ?? hits.value.length)
          const trunc = data.truncated ? '（已截断至上限）' : ''
          const cancelTag = data.cancelled ? '（已手动中止）' : ''
          doneSummary.value = `共命中 ${total} 条${trunc}${cancelTag} · 耗时 ${ms} ms`
          stageMsg.value = ''
          if (Array.isArray(data.warnings)) {
            for (const w of data.warnings) {
              if (!warnings.value.includes(String(w))) warnings.value.push(String(w))
            }
          }
        },
        onError(msg) {
          errorMsg.value = msg
        },
      },
      abortCtrl.signal,
    )
  } catch (err) {
    if ((err as Error).name !== 'AbortError') {
      errorMsg.value = err instanceof Error ? err.message : '搜索出错'
    } else {
      doneSummary.value = `已停止 · 当前已收集 ${hits.value.length} 条`
    }
  } finally {
    clearSortTimer()
    searching.value = false
    abortCtrl = null
    refreshMeta()
  }
}

function stopSearch() {
  clearSortTimer()
  abortCtrl?.abort()
}

async function refreshMeta() {
  try {
    const [h, cs] = await Promise.all([api.history(), api.cacheStats()])
    history.value = h.history || []
    cacheStats.value = cs
  } catch {
    // ignore
  }
}

async function refreshCapabilitiesAndRoots() {
  try {
    const [c, r] = await Promise.all([api.capabilities(), api.roots()])
    caps.value = c
    roots.value = r.roots || []
    const validPrefixes = new Set(roots.value.map((x) => x.logical_path))
    selectedRoots.value = selectedRoots.value.filter((p) => {
      const top = '/' + p.replace(/^\/+/, '').split('/')[0]
      return validPrefixes.has(top)
    })
  } catch {
    // ignore
  }
}

function resetFilters() {
  filterValues.value = {}
}

async function saveCurrentPreset() {
  const name = window.prompt('输入预设名称（如：Documents 文档搜索 / 今年家庭照片）：')
  if (!name?.trim()) return
  try {
    await api.savePreset({
      name: name.trim(),
      description: `${activeProvider.value?.name || activeProviderID.value}`,
      query: buildRequest(),
    })
    const res = await api.presets()
    presets.value = res.presets || []
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '保存预设失败'
  }
}

function applyRequest(req: SearchRequest) {
  selectProvider(req.provider || 'filesystem')
  selectedRoots.value = req.roots || []
  queryText.value = req.query || ''
  regexMode.value = Boolean(activeProvider.value?.query.regex && req.regex)
  caseSensitive.value = Boolean(activeProvider.value?.query.case_sensitive && req.case_sensitive)
  filterValues.value = { ...(req.filters || {}) }
  optionValues.value = { ...(req.options || {}) }
  if (req.sort_by) sortBy.value = req.sort_by
  if (req.sort_order) sortOrder.value = req.sort_order
  if (req.limit) limit.value = req.limit
  showSidebar.value = false
}

async function deletePreset(id: string) {
  await api.deletePreset(id)
  presets.value = presets.value.filter((p) => p.id !== id)
}

async function clearHistory() {
  await api.clearHistory()
  history.value = []
}

async function clearCache() {
  await api.clearCache()
  cacheStats.value = await api.cacheStats()
}
</script>

<template>
  <div class="app-shell">
    <header class="topbar">
      <div class="brand">
        <span class="brand-logo">🔎</span>
        <div>
          <div class="brand-name">FileSearch</div>
          <div class="brand-sub">快速聚合 · 按需深搜 · 插件扩展</div>
        </div>
      </div>

      <nav v-if="caps" class="provider-tabs">
        <button
          v-for="p in caps.providers"
          :key="p.id"
          type="button"
          class="tab-btn"
          :class="{ active: activeProviderID === p.id, disabled: !p.health.available }"
          :disabled="searching || !p.health.available"
          :title="p.health.available ? p.description : `不可用：${p.health.message}`"
          @click="selectProvider(p.id)"
        >
          <span>{{ p.name }}</span>
          <span v-if="!p.health.available" class="tab-dot-off" title="数据源未就绪"></span>
        </button>
      </nav>

      <div class="top-actions">
        <button type="button" class="btn btn-secondary btn-sm" @click="showSettings = true">
          ⚙️ 设置
        </button>
        <button type="button" class="btn btn-secondary btn-sm" @click="showSidebar = !showSidebar">
          ⭐ 预设与历史
        </button>
        <button type="button" class="btn btn-secondary btn-sm" @click="showCacheModal = !showCacheModal">
          💾 缓存 {{ cacheStats ? formatBytes(cacheStats.total_bytes) : '' }}
        </button>
      </div>
    </header>

    <main class="main-wrap">
      <!-- Search Controls Card -->
      <section class="search-card">
        <DirectoryPicker v-model="selectedRoots" :roots="roots" />

        <form class="search-row" @submit.prevent="runSearch">
          <input
            v-model="queryText"
            type="text"
            class="input search-input"
            :placeholder="activeProvider?.query.hint || '输入关键词'"
          />
          <label v-if="activeProvider?.query.regex" class="inline-check" title="使用正则表达式匹配">
            <input v-model="regexMode" type="checkbox" /> 正则
          </label>
          <label v-if="activeProvider?.query.case_sensitive" class="inline-check" title="区分英文大小写">
            <input v-model="caseSensitive" type="checkbox" /> 区分大小写
          </label>
          <button
            type="submit"
            class="btn"
            :class="searching ? 'btn-danger' : 'btn-primary'"
          >
            {{ searching ? '⏹ 停止' : '搜索' }}
          </button>
        </form>

        <div v-if="activeProvider?.health.message" class="hint-text">{{ activeProvider.health.message }}</div>
        <div v-if="unsupportedFilters.length" class="warn-banner">
          当前模式不支持已选条件：{{ unsupportedFilters.map(id => caps?.filters.find(f => f.id === id)?.label || id).join('、') }}。
          <button type="button" class="link-btn" @click="removeUnsupportedFilters">移除不适用条件</button>
        </div>
        <div class="toolbar-row">
          <div class="toolbar-left">
            <button type="button" class="link-btn" @click="showFilters = !showFilters">
              {{ showFilters ? '收起高级筛选 ▲' : '展开高级筛选 ▼' }}
              <span v-if="activeFilterCount" class="count-pill">{{ activeFilterCount }}</span>
            </button>
            <button v-if="activeFilterCount" type="button" class="link-btn" @click="resetFilters">
              重置条件
            </button>
            <button type="button" class="link-btn" @click="saveCurrentPreset">保存为预设</button>
            <span v-if="activeProvider" class="provider-desc">{{ activeProvider.description }}</span>
          </div>

          <div class="toolbar-right">
            <label class="sort-label">
              排序
              <select v-model="sortBy" class="input input-xs">
                <option v-for="s in activeProvider?.sorts || []" :key="s.value" :value="s.value">
                  {{ s.label }}
                </option>
              </select>
            </label>
            <select v-model="sortOrder" class="input input-xs">
              <option value="desc">降序</option>
              <option value="asc">升序</option>
            </select>
            <label class="sort-label">
              上限
              <input v-model.number="limit" type="number" min="10" max="1000" class="input input-xs w-limit" />
            </label>
          </div>
        </div>

        <DynamicFilterForm
          v-if="showFilters && activeProvider"
          :filters="visibleFilters"
          :provider-options="activeProvider.option_schema || []"
          :filter-values="filterValues"
          :option-values="optionValues"
          @update:filter-values="filterValues = $event"
          @update:option-values="optionValues = $event"
        />
      </section>

      <!-- Live Status & Warnings -->
      <section v-if="searching || doneSummary || errorMsg || warnings.length" class="status-strip">
        <div v-if="searching" class="status-live">
          <span class="spinner"></span>
          <span>{{ stageMsg }}</span>
          <span v-if="progressText" class="status-sub">{{ progressText }}</span>
        </div>
        <div v-else-if="doneSummary" class="status-done">{{ doneSummary }}</div>
        <div v-if="errorMsg" class="err-banner">{{ errorMsg }}</div>
        <div v-for="(w, idx) in warnings" :key="idx" class="warn-banner">⚠️ {{ w }}</div>
      </section>

      <!-- Results List -->
      <section class="results-list">
        <ResultCard
          v-for="hit in hits"
          :key="hit.id"
          :hit="hit"
          @preview="previewHit = $event"
        />
        <div v-if="!searching && doneSummary && !hits.length" class="empty-state">
          没有找到符合条件的文件。可以尝试放宽目录、年份或关键词条件。
        </div>
      </section>
    </main>

    <!-- Presets & History Drawer -->
    <div v-if="showSidebar" class="drawer-mask" @click.self="showSidebar = false">
      <aside class="drawer drawer-narrow">
        <header class="drawer-head">
          <h3 class="drawer-title">预设与搜索历史</h3>
          <button type="button" class="btn btn-secondary btn-sm" @click="showSidebar = false">关闭</button>
        </header>
        <div class="drawer-body">
          <div class="group-title">常用筛选预设 ({{ presets.length }})</div>
          <div v-if="!presets.length" class="hint-text mb-2">暂无预设，在主界面配好条件后点击「保存为预设」。</div>
          <div v-for="p in presets" :key="p.id" class="saved-row">
            <button type="button" class="saved-main" @click="applyRequest(p.query)">
              <div class="saved-name">{{ p.name }}</div>
              <div class="saved-sub">{{ p.description }} · {{ p.query.roots?.join(', ') || '全部目录' }}</div>
            </button>
            <button type="button" class="link-btn danger-link" @click="deletePreset(p.id)">删除</button>
          </div>

          <div class="group-title mt-3 flex-between">
            <span>最近搜索 ({{ history.length }})</span>
            <button v-if="history.length" type="button" class="link-btn" @click="clearHistory">清空</button>
          </div>
          <div v-for="h in history" :key="h.id" class="saved-row">
            <button type="button" class="saved-main" @click="applyRequest(h.query)">
              <div class="saved-name">{{ h.query_text || '(纯条件筛选)' }}</div>
              <div class="saved-sub">{{ h.provider_id }} · 命中 {{ h.result_count }} 条 · {{ h.elapsed_ms }} ms</div>
            </button>
          </div>
        </div>
      </aside>
    </div>

    <!-- Cache & Capabilities Status Modal -->
    <div v-if="showCacheModal" class="drawer-mask" @click.self="showCacheModal = false">
      <aside class="drawer drawer-narrow">
        <header class="drawer-head">
          <h3 class="drawer-title">系统状态与懒缓存</h3>
          <button type="button" class="btn btn-secondary btn-sm" @click="showCacheModal = false">关闭</button>
        </header>
        <div class="drawer-body">
          <div class="group-title">按需文本 / OCR 懒缓存（SQLite WAL）</div>
          <div v-if="cacheStats" class="meta-grid mb-2">
            <dt>文档缓存条数</dt><dd>{{ cacheStats.doc_entries }}</dd>
            <dt>OCR 缓存条数</dt><dd>{{ cacheStats.ocr_entries }}</dd>
            <dt>缓存占用</dt><dd>{{ formatBytes(cacheStats.total_bytes) }} / {{ formatBytes(cacheStats.max_bytes) }}</dd>
          </div>
          <button type="button" class="btn btn-danger btn-sm" @click="clearCache">清空全部文本/OCR 懒缓存</button>

          <div class="group-title mt-3">已注册提取器插件</div>
          <div v-for="e in caps?.extractors || []" :key="e.id" class="ext-row">
            <span>{{ e.name }}</span>
            <span class="badge" :class="e.available ? 'badge-ok' : 'badge-off'">
              {{ e.available ? '就绪' : '未安装' }}
            </span>
          </div>
        </div>
      </aside>
    </div>

    <PreviewDrawer :hit="previewHit" @close="previewHit = null" />
    <SettingsModal :open="showSettings" @close="showSettings = false" @updated="refreshCapabilitiesAndRoots" />
  </div>
</template>
