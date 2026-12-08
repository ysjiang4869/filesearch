<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import { api } from '../api'
import type { FieldSchema, FilterCapability, OptionItem } from '../types'

const props = defineProps<{
  filters: FilterCapability[]
  providerOptions: FieldSchema[]
  filterValues: Record<string, unknown>
  optionValues: Record<string, unknown>
}>()

const emit = defineEmits<{
  'update:filterValues': [val: Record<string, unknown>]
  'update:optionValues': [val: Record<string, unknown>]
}>()

const dynamicOptions = reactive<Record<string, OptionItem[]>>({})
const loadingOptions = reactive<Record<string, boolean>>({})
const optionErrors = reactive<Record<string, string>>({})
const tagDrafts = reactive<Record<string, string>>({})
const selectSearch = reactive<Record<string, string>>({})

// Auto-fetch dynamic options when visible filters change.
watch(
  () => props.filters.map((f) => f.id).join(','),
  () => {
    for (const f of props.filters) {
      if (f.has_dynamic_options && !dynamicOptions[f.id] && !loadingOptions[f.id]) {
        fetchDynamic(f.id)
      }
    }
  },
  { immediate: true },
)

async function fetchDynamic(id: string) {
  loadingOptions[id] = true
  optionErrors[id] = ''
  try {
    const res = await api.filterOptions(id)
    dynamicOptions[id] = res.options || []
  } catch (err) {
    optionErrors[id] = err instanceof Error ? err.message : '加载选项失败'
    dynamicOptions[id] = []
  } finally {
    loadingOptions[id] = false
  }
}

function getOptions(f: FilterCapability): OptionItem[] {
  const base = f.has_dynamic_options ? dynamicOptions[f.id] || [] : f.schema.options || []
  const kw = (selectSearch[f.id] || '').trim().toLowerCase()
  if (!kw) return base
  return base.filter((o) => o.label.toLowerCase().includes(kw))
}

function setFilter(key: string, val: unknown) {
  const next = { ...props.filterValues }
  if (
    val === undefined ||
    val === null ||
    val === '' ||
    (Array.isArray(val) && val.length === 0) ||
    (typeof val === 'object' && !Array.isArray(val) && Object.keys(val as object).length === 0)
  ) {
    delete next[key]
  } else {
    next[key] = val
  }
  emit('update:filterValues', next)
}

function setOption(key: string, val: unknown) {
  const next = { ...props.optionValues, [key]: val }
  emit('update:optionValues', next)
}

function toggleChip(key: string, val: string | number) {
  const cur = Array.isArray(props.filterValues[key]) ? [...(props.filterValues[key] as (string | number)[])] : []
  const idx = cur.indexOf(val)
  if (idx >= 0) cur.splice(idx, 1)
  else cur.push(val)
  setFilter(key, cur)
}

function isChipActive(key: string, val: string | number): boolean {
  const cur = props.filterValues[key]
  return Array.isArray(cur) && cur.includes(val)
}

function addTag(key: string) {
  const raw = (tagDrafts[key] || '').trim()
  if (!raw) return
  const parts = raw.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean)
  const cur = Array.isArray(props.filterValues[key]) ? [...(props.filterValues[key] as string[])] : []
  for (const p of parts) {
    if (!cur.includes(p)) cur.push(p)
  }
  tagDrafts[key] = ''
  setFilter(key, cur)
}

function removeTag(key: string, val: string) {
  const cur = Array.isArray(props.filterValues[key]) ? (props.filterValues[key] as string[]) : []
  setFilter(
    key,
    cur.filter((x) => x !== val),
  )
}

function getMultiMode(key: string): { values: (string | number)[]; mode: string } {
  const cur = props.filterValues[key] as { values?: (string | number)[]; mode?: string } | undefined
  return {
    values: Array.isArray(cur?.values) ? cur!.values : [],
    mode: cur?.mode || 'any',
  }
}

function toggleMultiModeItem(key: string, val: string | number) {
  const cur = getMultiMode(key)
  const list = [...cur.values]
  const idx = list.indexOf(val)
  if (idx >= 0) list.splice(idx, 1)
  else list.push(val)
  if (!list.length) {
    setFilter(key, undefined)
  } else {
    setFilter(key, { values: list, mode: cur.mode })
  }
}

function setMultiMode(key: string, mode: string) {
  const cur = getMultiMode(key)
  if (cur.values.length) {
    setFilter(key, { values: cur.values, mode })
  }
}

function updateRangeField(key: string, field: string, rawVal: string, multiplier = 1) {
  const cur = { ...((props.filterValues[key] as Record<string, unknown>) || {}) }
  const trimmed = rawVal.trim()
  if (!trimmed) {
    delete cur[field]
  } else if (multiplier > 1) {
    const n = Number(trimmed)
    if (!Number.isNaN(n) && n >= 0) cur[field] = Math.round(n * multiplier)
  } else {
    cur[field] = trimmed
  }
  setFilter(key, cur)
}

function getSizeMB(key: string, field: 'min' | 'max'): string {
  const cur = props.filterValues[key] as Record<string, number> | undefined
  const v = cur?.[field]
  if (!v) return ''
  return String(Math.round((v / (1024 * 1024)) * 100) / 100)
}

const groupedFilters = computed(() => {
  const groups: { id: string; label: string; items: FilterCapability[] }[] = []
  const labels: Record<string, string> = {
    media: '媒体与 AI 条件',
    content: '文档正文条件',
    file: '文件属性条件',
    custom: '扩展条件',
  }
  const order = ['media', 'content', 'file', 'custom']
  for (const g of order) {
    const items = props.filters.filter((f) => f.group === g)
    if (items.length) groups.push({ id: g, label: labels[g] || g, items })
  }
  // Catch any custom group names introduced by future plugins.
  for (const f of props.filters) {
    if (!order.includes(f.group)) {
      let existing = groups.find((x) => x.id === f.group)
      if (!existing) {
        existing = { id: f.group, label: f.group, items: [] }
        groups.push(existing)
      }
      existing.items.push(f)
    }
  }
  return groups
})
</script>

<template>
  <div class="filter-panel">
    <!-- Provider-specific runtime options (e.g. enable_ocr, match_path) -->
    <div v-if="providerOptions.length" class="filter-group">
      <div class="group-title">模式选项</div>
      <div class="filter-grid">
        <div v-for="opt in providerOptions" :key="opt.key" class="filter-item">
          <template v-if="opt.widget === 'toggle'">
            <label class="toggle-row">
              <input
                type="checkbox"
                :checked="Boolean(optionValues[opt.key] ?? opt.default_value)"
                @change="setOption(opt.key, ($event.target as HTMLInputElement).checked)"
              />
              <span>{{ opt.label }}</span>
            </label>
            <div v-if="opt.description" class="field-desc">{{ opt.description }}</div>
          </template>
          <template v-else-if="opt.widget === 'number'">
            <label class="field-label">{{ opt.label }}</label>
            <input
              type="number"
              class="input input-sm"
              :min="opt.min"
              :max="opt.max"
              :value="optionValues[opt.key] ?? opt.default_value ?? ''"
              @input="setOption(opt.key, Number(($event.target as HTMLInputElement).value))"
            />
            <div v-if="opt.description" class="field-desc">{{ opt.description }}</div>
          </template>
        </div>
      </div>
    </div>

    <!-- Schema-driven dynamic FilterPlugins -->
    <div v-for="grp in groupedFilters" :key="grp.id" class="filter-group">
      <div class="group-title">{{ grp.label }}</div>
      <div class="filter-grid">
        <div v-for="f in grp.items" :key="f.id" class="filter-item" :class="{ 'filter-item-wide': f.schema.widget === 'multi_select' || f.schema.widget === 'multi_select_mode' }">
          <div class="field-head">
            <label class="field-label">{{ f.label }}</label>
            <span v-if="f.schema.description" class="field-desc-inline">{{ f.schema.description }}</span>
          </div>

          <!-- chips -->
          <div v-if="f.schema.widget === 'chips'" class="chip-list">
            <button
              v-for="opt in getOptions(f)"
              :key="String(opt.value)"
              type="button"
              class="chip"
              :class="{ 'chip-active': isChipActive(f.id, opt.value) }"
              @click="toggleChip(f.id, opt.value)"
            >
              {{ opt.label }}
            </button>
          </div>

          <!-- tags -->
          <div v-else-if="f.schema.widget === 'tags'" class="tag-widget">
            <div class="tag-input-row">
              <input
                v-model="tagDrafts[f.id]"
                type="text"
                class="input input-sm"
                :placeholder="f.schema.placeholder || '输入后回车添加'"
                @keydown.enter.prevent="addTag(f.id)"
              />
              <button type="button" class="btn btn-secondary btn-sm" @click="addTag(f.id)">添加</button>
            </div>
            <div v-if="Array.isArray(filterValues[f.id]) && (filterValues[f.id] as string[]).length" class="chip-list mt-1">
              <span v-for="t in (filterValues[f.id] as string[])" :key="t" class="chip chip-active">
                {{ t }}
                <button type="button" class="chip-x" @click="removeTag(f.id, t)">×</button>
              </span>
            </div>
          </div>

          <!-- date_range -->
          <div v-else-if="f.schema.widget === 'date_range'" class="range-row">
            <input
              type="date"
              class="input input-sm"
              :value="(filterValues[f.id] as Record<string, string>)?.from || ''"
              @input="updateRangeField(f.id, 'from', ($event.target as HTMLInputElement).value)"
            />
            <span class="range-sep">至</span>
            <input
              type="date"
              class="input input-sm"
              :value="(filterValues[f.id] as Record<string, string>)?.to || ''"
              @input="updateRangeField(f.id, 'to', ($event.target as HTMLInputElement).value)"
            />
          </div>

          <!-- size_range (MB) -->
          <div v-else-if="f.schema.widget === 'size_range'" class="range-row">
            <input
              type="number"
              min="0"
              step="0.1"
              class="input input-sm"
              placeholder="最小 (MB)"
              :value="getSizeMB(f.id, 'min')"
              @input="updateRangeField(f.id, 'min', ($event.target as HTMLInputElement).value, 1024 * 1024)"
            />
            <span class="range-sep">~</span>
            <input
              type="number"
              min="0"
              step="0.1"
              class="input input-sm"
              placeholder="最大 (MB)"
              :value="getSizeMB(f.id, 'max')"
              @input="updateRangeField(f.id, 'max', ($event.target as HTMLInputElement).value, 1024 * 1024)"
            />
          </div>

          <!-- number_range -->
          <div v-else-if="f.schema.widget === 'number_range'" class="range-row">
            <input
              type="number"
              class="input input-sm"
              :min="f.schema.min"
              :max="f.schema.max"
              placeholder="起始"
              :value="(filterValues[f.id] as Record<string, unknown>)?.min ?? ''"
              @input="updateRangeField(f.id, 'min', ($event.target as HTMLInputElement).value)"
            />
            <span class="range-sep">~</span>
            <input
              type="number"
              class="input input-sm"
              :min="f.schema.min"
              :max="f.schema.max"
              placeholder="结束"
              :value="(filterValues[f.id] as Record<string, unknown>)?.max ?? ''"
              @input="updateRangeField(f.id, 'max', ($event.target as HTMLInputElement).value)"
            />
          </div>

          <!-- number -->
          <input
            v-else-if="f.schema.widget === 'number'"
            type="number"
            class="input input-sm"
            :min="f.schema.min"
            :max="f.schema.max"
            :placeholder="f.schema.placeholder"
            :value="filterValues[f.id] ?? ''"
            @input="setFilter(f.id, ($event.target as HTMLInputElement).value ? Number(($event.target as HTMLInputElement).value) : undefined)"
          />

          <!-- toggle -->
          <label v-else-if="f.schema.widget === 'toggle'" class="toggle-row">
            <input
              type="checkbox"
              :checked="Boolean(filterValues[f.id])"
              @change="setFilter(f.id, ($event.target as HTMLInputElement).checked || undefined)"
            />
            <span>{{ f.label }}</span>
          </label>

          <!-- select -->
          <select
            v-else-if="f.schema.widget === 'select'"
            class="input input-sm"
            :value="filterValues[f.id] ?? ''"
            @change="setFilter(f.id, ($event.target as HTMLSelectElement).value || undefined)"
          >
            <option value="">{{ f.schema.placeholder || '全部' }}</option>
            <option v-for="opt in getOptions(f)" :key="String(opt.value)" :value="opt.value">
              {{ opt.label }}<template v-if="opt.count"> ({{ opt.count }})</template>
            </option>
          </select>

          <!-- multi_select_mode (e.g. QuMagie Faces OR/AND) -->
          <div v-else-if="f.schema.widget === 'multi_select_mode'" class="multi-box">
            <div class="multi-toolbar">
              <input
                v-model="selectSearch[f.id]"
                type="text"
                class="input input-xs"
                placeholder="筛选选项..."
              />
              <div v-if="f.schema.modes?.length" class="mode-switch">
                <button
                  v-for="m in f.schema.modes"
                  :key="String(m.value)"
                  type="button"
                  class="chip chip-xs"
                  :class="{ 'chip-active': getMultiMode(f.id).mode === String(m.value) }"
                  @click="setMultiMode(f.id, String(m.value))"
                >
                  {{ m.label }}
                </button>
              </div>
            </div>
            <div v-if="loadingOptions[f.id]" class="hint-text">正在加载选项...</div>
            <div v-else-if="optionErrors[f.id]" class="err-text">{{ optionErrors[f.id] }}</div>
            <div v-else class="chip-scroll">
              <button
                v-for="opt in getOptions(f).slice(0, 60)"
                :key="String(opt.value)"
                type="button"
                class="chip"
                :class="{ 'chip-active': getMultiMode(f.id).values.includes(opt.value) }"
                @click="toggleMultiModeItem(f.id, opt.value)"
              >
                {{ opt.label }}<span v-if="opt.count" class="chip-count">{{ opt.count }}</span>
              </button>
            </div>
          </div>

          <!-- multi_select (e.g. 420 AI object tags) -->
          <div v-else-if="f.schema.widget === 'multi_select'" class="multi-box">
            <div class="multi-toolbar">
              <input
                v-model="selectSearch[f.id]"
                type="text"
                class="input input-xs"
                placeholder="搜索标签（如 截屏、名片、动物）..."
              />
            </div>
            <div v-if="loadingOptions[f.id]" class="hint-text">正在加载选项...</div>
            <div v-else-if="optionErrors[f.id]" class="err-text">{{ optionErrors[f.id] }}</div>
            <div v-else class="chip-scroll">
              <button
                v-for="opt in getOptions(f).slice(0, 80)"
                :key="String(opt.value)"
                type="button"
                class="chip"
                :class="{ 'chip-active': isChipActive(f.id, opt.value) }"
                @click="toggleChip(f.id, opt.value)"
              >
                {{ opt.label }}<span v-if="opt.count" class="chip-count">{{ opt.count }}</span>
              </button>
            </div>
          </div>

          <!-- fallback text -->
          <input
            v-else
            type="text"
            class="input input-sm"
            :placeholder="f.schema.placeholder"
            :value="filterValues[f.id] ?? ''"
            @input="setFilter(f.id, ($event.target as HTMLInputElement).value)"
          />
        </div>
      </div>
    </div>
  </div>
</template>
