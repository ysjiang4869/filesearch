<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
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

const activeProviderID = ref('unified')
const selectedRoots = ref<string[]>([])
const queryText = ref('')
const lastSearchedQuery = ref('')
const regexMode = ref(false)
const caseSensitive = ref(false)
const filterValues = ref<Record<string, unknown>>({})
const optionValues = ref<Record<string, unknown>>({})
const sortBy = ref('relevance')
const sortOrder = ref<'asc' | 'desc'>('desc')
const limit = ref(200)

const scopeOpen = ref(false)
const showFilters = ref(false)
const showHistMenu = ref(false)
const showCacheModal = ref(false)
const showSettings = ref(false)
const previewHit = ref<SearchHit | null>(null)

const searching = ref(false)
const hasSearched = ref(false)
const hits = ref<SearchHit[]>([])
const selectedIdx = ref(0)
const sourceFilter = ref('all')
const stageMsg = ref('')
const progressText = ref('')
const doneMeta = ref<{ total: number; elapsedMS: number; truncated: boolean; cancelled: boolean } | null>(null)
const warnings = ref<string[]>([])
const errorMsg = ref('')

const searchFormEl = ref<HTMLElement | null>(null)
const searchInputEl = ref<HTMLInputElement | null>(null)
const histMenuWrapEl = ref<HTMLElement | null>(null)
const listEl = ref<HTMLElement | null>(null)

const toastMsg = ref('')
const toastVisible = ref(false)
let toastTimer: ReturnType<typeof setTimeout> | null = null

let abortCtrl: AbortController | null = null
let sortTimer: ReturnType<typeof setTimeout> | null = null

function showToast(msg: string) {
  toastMsg.value = msg
  toastVisible.value = true
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    toastVisible.value = false
  }, 1800)
}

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
  return caps.value.filters.filter((f) => allowed.has(f.id))
})

// `match_path` for filesystem is promoted inline into the search bar toggles.
const panelProviderOptions = computed(() =>
  (activeProvider.value?.option_schema || []).filter(
    (o) => !(activeProviderID.value === 'filesystem' && o.key === 'match_path'),
  ),
)

const unsupportedFilters = computed(() => {
  const supported = new Set(activeProvider.value?.filter_ids || [])
  return Object.keys(filterValues.value).filter((id) => !supported.has(id))
})

function removeUnsupportedFilters() {
  const next = { ...filterValues.value }
  for (const id of unsupportedFilters.value) delete next[id]
  filterValues.value = next
}

interface ActiveChip {
  key: string
  label: string
}

const activeFilterChips = computed<ActiveChip[]>(() => {
  const out: ActiveChip[] = []
  const filterMap = new Map((caps.value?.filters || []).map((f) => [f.id, f]))
  for (const [key, val] of Object.entries(filterValues.value)) {
    if (val === undefined || val === null || val === '') continue
    const f = filterMap.get(key)
    const name = f?.label || key
    if (key === 'size_range' && typeof val === 'object') {
      const r = val as { min?: number; max?: number }
      const minMB = r.min ? Math.round((r.min / (1024 * 1024)) * 100) / 100 : 0
      const maxMB = r.max ? Math.round((r.max / (1024 * 1024)) * 100) / 100 : '∞'
      out.push({ key, label: `大小 ${minMB}–${maxMB} MB` })
    } else if (key === 'date_range' && typeof val === 'object') {
      const r = val as { from?: string; to?: string }
      out.push({ key, label: `${r.from || '…'} → ${r.to || '…'}` })
    } else if (key === 'max_depth') {
      out.push({ key, label: `深度 ≤ ${val} 层` })
    } else if (key === 'doc_year' && typeof val === 'object') {
      const r = val as { min?: unknown; max?: unknown }
      out.push({ key, label: `文档年份 ${r.min || '…'}–${r.max || '…'}` })
    } else if (Array.isArray(val)) {
      if (!val.length) continue
      const optMap = new Map((f?.schema.options || []).map((o) => [String(o.value), o.label]))
      const labels = val.map((v) => optMap.get(String(v)) || String(v))
      out.push({ key, label: `${name}: ${labels.slice(0, 3).join(', ')}${labels.length > 3 ? ` +${labels.length - 3}` : ''}` })
    } else if (typeof val === 'object' && 'values' in (val as Record<string, unknown>)) {
      const mm = val as { values?: unknown[]; mode?: string }
      if (!mm.values?.length) continue
      out.push({ key, label: `${name}: ${mm.values.length} 项${mm.mode === 'all' ? '（同框）' : ''}` })
    } else if (typeof val === 'boolean') {
      if (val) out.push({ key, label: name })
    } else {
      out.push({ key, label: `${name}: ${String(val)}` })
    }
  }
  return out
})

function removeFilterChip(key: string) {
  const next = { ...filterValues.value }
  delete next[key]
  filterValues.value = next
}

// Source slicing chips for multi-source results (unified mode)
function hitSourceCategory(hit: SearchHit): 'filename' | 'content' | 'media' {
  if (hit.sources.some((s) => s === 'content' || s === 'ondemand_ocr' || s === 'sist2' || s === 'qumagie_ocr')) {
    return 'content'
  }
  if (hit.sources.some((s) => s.startsWith('qumagie'))) {
    return 'media'
  }
  return 'filename'
}

const sourceCounts = computed(() => {
  let filename = 0
  let content = 0
  let media = 0
  for (const h of hits.value) {
    const hasFile = h.sources.includes('filename')
    const hasContent = h.sources.some((s) => s === 'content' || s === 'ondemand_ocr' || s === 'sist2' || s === 'qumagie_ocr')
    const hasMedia = h.sources.some((s) => s.startsWith('qumagie'))
    if (hasFile) filename++
    if (hasContent) content++
    if (hasMedia) media++
  }
  return { all: hits.value.length, filename, content, media }
})

const showSourceSlices = computed(() => {
  if (activeProviderID.value !== 'unified' || !hits.value.length) return false
  const nonZero = [sourceCounts.value.filename, sourceCounts.value.content, sourceCounts.value.media].filter((n) => n > 0).length
  return nonZero >= 2
})

const visibleHits = computed(() => {
  if (sourceFilter.value === 'all') return hits.value
  return hits.value.filter((h) => {
    if (sourceFilter.value === 'filename') return h.sources.includes('filename')
    if (sourceFilter.value === 'content') {
      return h.sources.some((s) => s === 'content' || s === 'ondemand_ocr' || s === 'sist2' || s === 'qumagie_ocr')
    }
    if (sourceFilter.value === 'media') return h.sources.some((s) => s.startsWith('qumagie'))
    return hitSourceCategory(h) === sourceFilter.value
  })
})

function handleDocumentClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return
  if (scopeOpen.value && searchFormEl.value && !searchFormEl.value.contains(target)) {
    scopeOpen.value = false
  }
  if (showHistMenu.value && histMenuWrapEl.value && !histMenuWrapEl.value.contains(target)) {
    showHistMenu.value = false
  }
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (previewHit.value) {
      previewHit.value = null
      return
    }
    if (showSettings.value) {
      showSettings.value = false
      return
    }
    if (showCacheModal.value) {
      showCacheModal.value = false
      return
    }
    if (scopeOpen.value) {
      scopeOpen.value = false
      return
    }
    if (showHistMenu.value) {
      showHistMenu.value = false
      return
    }
    return
  }

  if (showSettings.value || showCacheModal.value) return

  const activeEl = document.activeElement as HTMLElement | null
  const typing = activeEl ? /INPUT|SELECT|TEXTAREA/.test(activeEl.tagName) : false
  if (typing) {
    if (e.key === 'ArrowDown' && activeEl === searchInputEl.value && visibleHits.value.length) {
      e.preventDefault()
      searchInputEl.value?.blur()
      selectedIdx.value = 0
      scrollSelectedIntoView()
    }
    return
  }

  if (e.key === '/') {
    e.preventDefault()
    searchInputEl.value?.focus()
    searchInputEl.value?.select()
    return
  }

  const list = visibleHits.value
  if (!list.length) return

  if (e.key === 'ArrowDown' || e.key === 'j') {
    e.preventDefault()
    selectedIdx.value = Math.min(list.length - 1, selectedIdx.value + 1)
    scrollSelectedIntoView()
  } else if (e.key === 'ArrowUp' || e.key === 'k') {
    e.preventDefault()
    selectedIdx.value = Math.max(0, selectedIdx.value - 1)
    scrollSelectedIntoView()
  } else if (e.key === ' ' || e.key === 'Enter') {
    const cur = list[selectedIdx.value]
    if (cur) {
      e.preventDefault()
      previewHit.value = previewHit.value?.rel_path === cur.rel_path ? null : cur
    }
  } else if (e.key === 'c' || e.key === 'C') {
    const cur = list[selectedIdx.value]
    if (cur) {
      navigator.clipboard?.writeText(cur.rel_path).then(() => showToast('已复制路径')).catch(() => {})
    }
  }
}

async function scrollSelectedIntoView() {
  await nextTick()
  const el = listEl.value?.querySelector('.item.sel')
  el?.scrollIntoView({ block: 'nearest' })
}

onMounted(async () => {
  document.addEventListener('click', handleDocumentClick)
  document.addEventListener('keydown', handleKeydown)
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
    const preferred =
      c.providers.find((x) => x.id === 'unified' && x.health.available) ||
      c.providers.find((x) => x.id === 'filesystem' && x.health.available) ||
      c.providers.find((x) => x.health.available) ||
      c.providers[0]
    if (preferred) {
      selectProvider(preferred.id)
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '初始化失败'
  }
})

onUnmounted(() => {
  document.removeEventListener('click', handleDocumentClick)
  document.removeEventListener('keydown', handleKeydown)
  clearSortTimer()
  if (toastTimer) clearTimeout(toastTimer)
})

function selectProvider(id: string) {
  activeProviderID.value = id
  sourceFilter.value = 'all'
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

function toggleMatchPath() {
  optionValues.value = {
    ...optionValues.value,
    match_path: !optionValues.value.match_path,
  }
}

function toggleSortOrder() {
  sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  if (hits.value.length) sortHitsNow()
}

function focusSearchInput() {
  searchInputEl.value?.focus()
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
  if (searching.value) {
    stopSearch()
    return
  }
  if (unsupportedFilters.value.length) {
    errorMsg.value = '请先移除当前模式不支持的已选筛选条件'
    return
  }
  scopeOpen.value = false
  showHistMenu.value = false
  hasSearched.value = true
  lastSearchedQuery.value = queryText.value
  hits.value = []
  selectedIdx.value = 0
  sourceFilter.value = 'all'
  warnings.value = []
  errorMsg.value = ''
  doneMeta.value = null
  progressText.value = ''
  stageMsg.value = '正在启动搜索…'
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
          const idx = hits.value.findIndex((h) => h.rel_path === hit.rel_path)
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
          doneMeta.value = {
            total: Number(data.total_hits ?? hits.value.length),
            elapsedMS: Number(data.elapsed_ms || 0),
            truncated: Boolean(data.truncated),
            cancelled: Boolean(data.cancelled),
          }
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
      doneMeta.value = {
        total: hits.value.length,
        elapsedMS: 0,
        truncated: false,
        cancelled: true,
      }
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
  showToast('已重置筛选条件')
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
    showToast(`已保存预设「${name.trim()}」`)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '保存预设失败'
  }
}

function applyRequest(req: SearchRequest, label?: string) {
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
  showHistMenu.value = false
  if (label) showToast(`已载入：${label}`)
}

async function deletePreset(id: string) {
  await api.deletePreset(id)
  presets.value = presets.value.filter((p) => p.id !== id)
  showToast('已删除预设')
}

async function clearHistory() {
  await api.clearHistory()
  history.value = []
  showToast('已清空搜索历史')
}

async function clearCache() {
  await api.clearCache()
  cacheStats.value = await api.cacheStats()
  showToast('文本 / OCR 懒缓存已清理')
}

function formatElapsed(ms: number): string {
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)} s`
  return `${ms} ms`
}
</script>

<template>
  <header class="top">
    <div class="top-in">
      <div class="brand">
        <div class="logo">
          <svg class="ic" viewBox="0 0 24 24">
            <circle cx="11" cy="11" r="6" />
            <path d="m20 20-4.5-4.5" />
          </svg>
        </div>
        FileSearch <small>NAS</small>
      </div>

      <div ref="histMenuWrapEl" class="top-actions">
        <button
          type="button"
          class="ghost"
          aria-haspopup="true"
          :aria-expanded="showHistMenu"
          @click="showHistMenu = !showHistMenu"
        >
          <svg class="ic" viewBox="0 0 24 24">
            <path d="M3 12a9 9 0 1 0 3-6.7L3 8" />
            <path d="M3 3v5h5" />
            <path d="M12 7v5l3 2" />
          </svg>
          预设与历史
        </button>

        <button type="button" class="ghost cache" title="查看或清理懒缓存" @click="showCacheModal = true">
          <svg class="ic" viewBox="0 0 24 24">
            <ellipse cx="12" cy="5" rx="8" ry="3" />
            <path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5" />
            <path d="M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3" />
          </svg>
          <span>{{ cacheStats ? formatBytes(cacheStats.total_bytes) : '0 B' }}</span>
        </button>

        <button type="button" class="ghost" @click="showSettings = true">
          <svg class="ic" viewBox="0 0 24 24">
            <circle cx="12" cy="12" r="3" />
            <path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z" />
          </svg>
          设置
        </button>

        <!-- Quick Presets & History Popover Menu -->
        <div v-if="showHistMenu" class="menu" role="menu">
          <div class="menu-head">
            <h4>预设 ({{ presets.length }})</h4>
          </div>
          <div v-if="!presets.length" class="menu-empty">暂无预设，在筛选面板可「保存为预设」</div>
          <div v-for="p in presets" :key="p.id" class="menu-row">
            <button type="button" class="menu-item" role="menuitem" @click="applyRequest(p.query, p.name)">
              <svg class="ic ic-sm" viewBox="0 0 24 24">
                <path d="m12 3 2.8 5.7 6.2.9-4.5 4.4 1 6.2L12 17.3 6.5 20.2l1-6.2L3 9.6l6.2-.9z" />
              </svg>
              <span class="menu-item-title">{{ p.name }}</span>
              <span class="menu-item-meta">{{ p.description }}</span>
            </button>
            <button type="button" class="icon-btn" aria-label="删除预设" @click.stop="deletePreset(p.id)">
              <svg class="ic ic-xs" viewBox="0 0 24 24"><path d="M18 6 6 18M6 6l12 12" /></svg>
            </button>
          </div>

          <div class="menu-head mt-2">
            <h4>最近搜索 ({{ history.length }})</h4>
            <button v-if="history.length" type="button" class="link" style="font-size: 11px; padding: 1px 4px" @click="clearHistory">清空</button>
          </div>
          <div v-if="!history.length" class="menu-empty">暂无搜索记录</div>
          <div v-for="h in history.slice(0, 12)" :key="h.id" class="menu-row">
            <button
              type="button"
              class="menu-item"
              role="menuitem"
              @click="applyRequest(h.query, h.query_text || '条件筛选')"
            >
              <span class="menu-item-title">{{ h.query_text || '(纯条件筛选)' }}</span>
              <span class="menu-item-meta">{{ h.provider_id }} · {{ h.result_count }} 条</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </header>

  <main class="main-wrap">
    <!-- Mode Tabs -->
    <div v-if="caps" class="modes" role="tablist" aria-label="搜索模式">
      <button
        v-for="p in caps.providers"
        :key="p.id"
        type="button"
        class="mode"
        role="tab"
        :aria-selected="activeProviderID === p.id"
        :class="{ disabled: !p.health.available }"
        :disabled="searching || !p.health.available"
        :title="p.health.available ? p.description : `不可用：${p.health.message}`"
        @click="selectProvider(p.id)"
      >
        <span>{{ p.name }}</span>
        <span v-if="!p.health.available" class="tab-dot-off" title="数据源未就绪"></span>
      </button>
    </div>

    <div class="mode-desc-row">
      <p class="mode-desc">{{ activeProvider?.description }}</p>
      <span v-if="activeProvider?.health.message" class="mode-health" :title="activeProvider.health.message">
        {{ activeProvider.health.message }}
      </span>
    </div>

    <!-- Unified Hero Search Bar -->
    <form ref="searchFormEl" class="search" role="search" @submit.prevent="runSearch">
      <DirectoryPicker
        v-model="selectedRoots"
        v-model:open="scopeOpen"
        :roots="roots"
        @done="focusSearchInput"
      />

      <label for="search-q" class="sr">关键词</label>
      <input
        id="search-q"
        ref="searchInputEl"
        v-model="queryText"
        type="text"
        class="q"
        autocomplete="off"
        :placeholder="activeProvider?.query.hint || '输入关键词…'"
      />

      <div class="toggles">
        <button
          v-if="activeProvider?.query.regex"
          type="button"
          class="tg"
          :aria-pressed="regexMode"
          title="正则表达式"
          @click="regexMode = !regexMode"
        >
          .*
        </button>
        <button
          v-if="activeProvider?.query.case_sensitive"
          type="button"
          class="tg"
          :aria-pressed="caseSensitive"
          title="区分大小写"
          @click="caseSensitive = !caseSensitive"
        >
          Aa
        </button>
        <button
          v-if="activeProviderID === 'filesystem'"
          type="button"
          class="tg"
          :aria-pressed="Boolean(optionValues.match_path)"
          title="同时匹配完整路径（关键词也会匹配所在子目录名）"
          @click="toggleMatchPath"
        >
          路径
        </button>
      </div>

      <button type="submit" class="go" :class="{ stop: searching }">
        <template v-if="searching">停止</template>
        <template v-else>搜索 <kbd>↵</kbd></template>
      </button>
    </form>

    <!-- Unsupported Filters Banner -->
    <div v-if="unsupportedFilters.length" class="warn-banner mt-2">
      <span>
        当前模式不支持已选条件：{{ unsupportedFilters.map((id) => caps?.filters.find((f) => f.id === id)?.label || id).join('、') }}
      </span>
      <button type="button" class="link" @click="removeUnsupportedFilters">一键移除</button>
    </div>

    <!-- Toolbar: Filter Trigger + Active Filter Chips + Sort -->
    <div class="toolbar">
      <button
        type="button"
        class="btn filters-btn"
        :aria-expanded="showFilters"
        @click="showFilters = !showFilters"
      >
        <svg class="ic" viewBox="0 0 24 24"><path d="M4 6h16M7 12h10M10 18h4" /></svg>
        筛选
        <span v-if="activeFilterChips.length" class="count">{{ activeFilterChips.length }}</span>
      </button>

      <div class="active-filters">
        <span v-for="chip in activeFilterChips" :key="chip.key" class="chip on">
          {{ chip.label }}
          <button type="button" class="x" aria-label="移除筛选" @click="removeFilterChip(chip.key)">×</button>
        </span>
      </div>

      <div class="sort">
        <label for="sortSel">排序</label>
        <select id="sortSel" v-model="sortBy" @change="hits.length && sortHitsNow()">
          <option v-for="s in activeProvider?.sorts || []" :key="s.value" :value="s.value">
            {{ s.label }}
          </option>
        </select>

        <button type="button" class="order" aria-label="切换升降序" @click="toggleSortOrder">
          <svg class="ic ic-sm" viewBox="0 0 24 24">
            <path v-if="sortOrder === 'desc'" d="M12 5v14M6 13l6 6 6-6" />
            <path v-else d="M12 19V5M6 11l6-6 6 6" />
          </svg>
          <span>{{ sortOrder === 'desc' ? '降序' : '升序' }}</span>
        </button>

        <label for="limInput">上限</label>
        <input id="limInput" v-model.number="limit" type="number" min="10" max="1000" class="w-limit" />
      </div>
    </div>

    <!-- Collapsible Filter Panel -->
    <section v-if="showFilters && activeProvider" class="panel" aria-label="高级筛选">
      <DynamicFilterForm
        :filters="visibleFilters"
        :provider-options="panelProviderOptions"
        :filter-values="filterValues"
        :option-values="optionValues"
        @update:filter-values="filterValues = $event"
        @update:option-values="optionValues = $event"
      />
      <div class="panel-foot" style="border-top: 1px solid var(--line)">
        <span class="hint">当前模式：{{ activeProvider.name }}</span>
        <span class="row">
          <button v-if="activeFilterChips.length" type="button" class="link" @click="resetFilters">重置筛选</button>
          <button type="button" class="btn btn-sm" @click="saveCurrentPreset">
            <svg class="ic ic-sm" viewBox="0 0 24 24">
              <path d="m12 3 2.8 5.7 6.2.9-4.5 4.4 1 6.2L12 17.3 6.5 20.2l1-6.2L3 9.6l6.2-.9z" />
            </svg>
            保存为预设
          </button>
        </span>
      </div>
    </section>

    <!-- Live Status & Warnings -->
    <section v-if="searching || errorMsg || warnings.length" class="status-strip">
      <div v-if="searching" class="status-live">
        <span class="spinner"></span>
        <span>{{ stageMsg }}</span>
        <span v-if="progressText" class="status-sub">{{ progressText }}</span>
      </div>
      <div v-if="errorMsg" class="err-banner">{{ errorMsg }}</div>
      <div v-for="(w, idx) in warnings" :key="idx" class="warn-banner">{{ w }}</div>
    </section>

    <!-- Results Header & Unified List -->
    <template v-if="hasSearched || hits.length">
      <div class="res-head">
        <strong>{{ visibleHits.length }} 条结果</strong>
        <span v-if="doneMeta" class="meta">
          <template v-if="doneMeta.elapsedMS > 0">耗时 {{ formatElapsed(doneMeta.elapsedMS) }} · </template>
          范围 {{ selectedRoots.length ? `${selectedRoots.length} 个目录` : '全部共享目录' }}
          <template v-if="doneMeta.truncated"> · 已截断至上限</template>
          <template v-if="doneMeta.cancelled"> · 已手动中止</template>
        </span>
        <span v-else-if="searching" class="meta">实时接收命中…</span>

        <div v-if="showSourceSlices" class="src-filter">
          <button
            type="button"
            class="chip"
            :class="{ on: sourceFilter === 'all' }"
            @click="sourceFilter = 'all'; selectedIdx = 0"
          >
            全部 {{ sourceCounts.all }}
          </button>
          <button
            v-if="sourceCounts.filename"
            type="button"
            class="chip"
            :class="{ on: sourceFilter === 'filename' }"
            @click="sourceFilter = 'filename'; selectedIdx = 0"
          >
            文件名 {{ sourceCounts.filename }}
          </button>
          <button
            v-if="sourceCounts.content"
            type="button"
            class="chip"
            :class="{ on: sourceFilter === 'content' }"
            @click="sourceFilter = 'content'; selectedIdx = 0"
          >
            正文 / 索引 {{ sourceCounts.content }}
          </button>
          <button
            v-if="sourceCounts.media"
            type="button"
            class="chip"
            :class="{ on: sourceFilter === 'media' }"
            @click="sourceFilter = 'media'; selectedIdx = 0"
          >
            媒体 {{ sourceCounts.media }}
          </button>
        </div>
      </div>

      <div ref="listEl" class="list" role="listbox" aria-label="搜索结果">
        <ResultCard
          v-for="(hit, idx) in visibleHits"
          :key="hit.id"
          :hit="hit"
          :selected="idx === selectedIdx"
          :query-text="lastSearchedQuery"
          @select="selectedIdx = idx"
          @preview="previewHit = $event"
          @toast="showToast"
        />
        <div v-if="!searching && !visibleHits.length" class="empty">
          没有找到符合条件的文件，试试放宽目录、年份或关键词条件。
        </div>
      </div>

      <div v-if="visibleHits.length" class="kb-hint">
        <span><kbd>/</kbd> 聚焦搜索</span>
        <span><kbd>↑</kbd><kbd>↓</kbd> 选择</span>
        <span><kbd>Space</kbd> 预览</span>
        <span><kbd>C</kbd> 复制路径</span>
        <span><kbd>Esc</kbd> 关闭</span>
      </div>
    </template>
  </main>

  <!-- Cache & Extractors Drawer -->
  <template v-if="showCacheModal">
    <div class="scrim" @click="showCacheModal = false"></div>
    <aside class="drawer drawer-narrow" role="dialog" aria-label="系统状态与懒缓存">
      <div class="d-head">
        <h3>系统状态与懒缓存</h3>
        <button type="button" class="icon-btn" aria-label="关闭" @click="showCacheModal = false">
          <svg class="ic" viewBox="0 0 24 24"><path d="M18 6 6 18M6 6l12 12" /></svg>
        </button>
      </div>
      <div class="d-body">
        <div class="group-title">按需文本 / OCR 懒缓存（SQLite WAL）</div>
        <dl v-if="cacheStats" class="meta-dl mb-3" style="margin-top: 8px">
          <dt>文档缓存</dt>
          <dd>{{ cacheStats.doc_entries }} 条</dd>
          <dt>OCR 缓存</dt>
          <dd>{{ cacheStats.ocr_entries }} 条</dd>
          <dt>缓存占用</dt>
          <dd class="mono">{{ formatBytes(cacheStats.total_bytes) }} / {{ formatBytes(cacheStats.max_bytes) }}</dd>
        </dl>
        <button type="button" class="btn danger btn-sm" @click="clearCache">清空全部文本 / OCR 懒缓存</button>

        <div class="group-title mt-3">已注册提取器插件</div>
        <div v-for="e in caps?.extractors || []" :key="e.id" class="ext-row">
          <span>{{ e.name }}</span>
          <span class="badge" :class="e.available ? 'ok' : 'off'">
            {{ e.available ? '就绪' : '未安装' }}
          </span>
        </div>
      </div>
    </aside>
  </template>

  <PreviewDrawer :hit="previewHit" @close="previewHit = null" @toast="showToast" />
  <SettingsModal :open="showSettings" @close="showSettings = false" @updated="refreshCapabilitiesAndRoots" />

  <div class="toast" :class="{ show: toastVisible }" role="status">{{ toastMsg }}</div>
</template>
