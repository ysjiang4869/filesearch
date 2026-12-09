<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import { api } from '../api'
import type { FieldSchema, FilterCapability, OptionItem } from '../types'

const props = defineProps<{
  flat?: boolean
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

const sizePresets: { label: string; min: number | null; max: number | null }[] = [
  { label: '< 1 MB', min: null, max: 1 },
  { label: '1–100 MB', min: 1, max: 100 },
  { label: '> 1 GB', min: 1024, max: null },
]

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

function commitTagDraft(key: string) {
  const raw = (tagDrafts[key] || '').trim()
  if (!raw) return
  const parts = raw
    .split(/[,，\s]+/)
    .map((s) => (key === 'extensions' ? s.trim().replace(/^\./, '') : s.trim()))
    .filter(Boolean)
  const cur = Array.isArray(props.filterValues[key]) ? [...(props.filterValues[key] as string[])] : []
  for (const p of parts) {
    if (!cur.includes(p)) cur.push(p)
  }
  tagDrafts[key] = ''
  setFilter(key, cur)
}

function onTagKeydown(e: KeyboardEvent, key: string) {
  if (e.isComposing || e.keyCode === 229) return
  if ((e.key === 'Enter' || e.key === ',' || e.key === '，') && (tagDrafts[key] || '').trim()) {
    e.preventDefault()
    commitTagDraft(key)
  } else if (e.key === 'Backspace' && !(tagDrafts[key] || '')) {
    const cur = Array.isArray(props.filterValues[key]) ? [...(props.filterValues[key] as string[])] : []
    if (cur.length) {
      cur.pop()
      setFilter(key, cur)
    }
  }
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

function applySizePreset(key: string, minMB: number | null, maxMB: number | null) {
  const next: Record<string, number> = {}
  if (minMB !== null) next.min = Math.round(minMB * 1024 * 1024)
  if (maxMB !== null) next.max = Math.round(maxMB * 1024 * 1024)
  setFilter(key, next)
}

function isSizePresetActive(key: string, minMB: number | null, maxMB: number | null): boolean {
  const cur = props.filterValues[key] as Record<string, number> | undefined
  if (!cur) return false
  const curMin = cur.min ? Math.round((cur.min / (1024 * 1024)) * 100) / 100 : null
  const curMax = cur.max ? Math.round((cur.max / (1024 * 1024)) * 100) / 100 : null
  return curMin === minMB && curMax === maxMB
}

function getSizeMB(key: string, field: 'min' | 'max'): string {
  const cur = props.filterValues[key] as Record<string, number> | undefined
  const v = cur?.[field]
  if (!v) return ''
  return String(Math.round((v / (1024 * 1024)) * 100) / 100)
}

function stepDepth(key: string, delta: number, max = 20) {
  const cur = Number(props.filterValues[key] || 0)
  const next = Math.max(0, Math.min(max, cur + delta))
  setFilter(key, next > 0 ? next : undefined)
}

const orderedFilters = computed(() => {
  const order = ['media', 'content', 'file', 'custom']
  return [...props.filters].sort((a, b) => {
    const ga = order.indexOf(a.group)
    const gb = order.indexOf(b.group)
    if (ga !== gb) return (ga === -1 ? 99 : ga) - (gb === -1 ? 99 : gb)
    return a.order - b.order
  })
})
</script>

<template>
  <div class="panel-grid">
    <!-- Provider-specific options rendered seamlessly using the same grid cells -->
    <template v-if="providerOptions.length">
      <div
        v-for="opt in providerOptions"
        :key="`opt-${opt.key}`"
        class="grp"
        :class="{ wide: providerOptions.length === 1 && !orderedFilters.length }"
      >
        <h3>{{ opt.label }}</h3>
        <p v-if="opt.description">{{ opt.description }}</p>

        <label v-if="opt.widget === 'toggle'" class="toggle-row">
          <input
            type="checkbox"
            :checked="Boolean(optionValues[opt.key])"
            @change="emit('update:optionValues', { ...optionValues, [opt.key]: ($event.target as HTMLInputElement).checked })"
          />
          <span>{{ opt.label }}</span>
        </label>

        <select
          v-else-if="opt.widget === 'select'"
          class="field full"
          :value="optionValues[opt.key] ?? ''"
          @change="emit('update:optionValues', { ...optionValues, [opt.key]: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">{{ opt.placeholder || '全部' }}</option>
          <option v-for="item in opt.options || []" :key="String(item.value)" :value="item.value">
            {{ item.label }}
          </option>
        </select>

        <input
          v-else-if="opt.widget === 'number'"
          type="number"
          class="field num"
          :min="opt.min"
          :max="opt.max"
          :value="optionValues[opt.key] ?? opt.default_value ?? ''"
          @input="emit('update:optionValues', { ...optionValues, [opt.key]: ($event.target as HTMLInputElement).value ? Number(($event.target as HTMLInputElement).value) : undefined })"
        />

        <input
          v-else
          type="text"
          class="field full"
          :placeholder="opt.placeholder"
          :value="optionValues[opt.key] ?? ''"
          @input="emit('update:optionValues', { ...optionValues, [opt.key]: ($event.target as HTMLInputElement).value })"
        />
      </div>
    </template>

    <!-- Schema-driven FilterPlugins -->
    <div
      v-for="f in orderedFilters"
      :key="f.id"
      class="grp"
      :class="{ wide: f.schema.widget === 'multi_select' || f.schema.widget === 'multi_select_mode' }"
    >
      <h3>{{ f.label }}</h3>
      <p v-if="f.schema.description">{{ f.schema.description }}</p>

      <!-- chips -->
      <div v-if="f.schema.widget === 'chips'" class="row">
        <button
          v-for="opt in getOptions(f)"
          :key="String(opt.value)"
          type="button"
          class="chip"
          :class="{ on: isChipActive(f.id, opt.value) }"
          :aria-pressed="isChipActive(f.id, opt.value)"
          @click="toggleChip(f.id, opt.value)"
        >
          {{ opt.label }}
        </button>
      </div>

      <!-- inline tag-in box -->
      <div v-else-if="f.schema.widget === 'tags'" class="tag-in">
        <span
          v-for="t in (Array.isArray(filterValues[f.id]) ? (filterValues[f.id] as string[]) : [])"
          :key="t"
          class="chip on"
        >
          {{ t }}
          <button type="button" class="x" :aria-label="`移除 ${t}`" @click.stop="removeTag(f.id, t)">×</button>
        </span>
        <input
          v-model="tagDrafts[f.id]"
          type="text"
          :placeholder="f.schema.placeholder || '输入后按回车或逗号添加'"
          @keydown="onTagKeydown($event, f.id)"
          @blur="commitTagDraft(f.id)"
        />
      </div>

      <!-- date_range -->
      <div v-else-if="f.schema.widget === 'date_range'" class="row">
        <input
          type="date"
          class="field"
          aria-label="开始日期"
          :value="(filterValues[f.id] as Record<string, string>)?.from || ''"
          @input="updateRangeField(f.id, 'from', ($event.target as HTMLInputElement).value)"
        />
        <span class="sep">至</span>
        <input
          type="date"
          class="field"
          aria-label="结束日期"
          :value="(filterValues[f.id] as Record<string, string>)?.to || ''"
          @input="updateRangeField(f.id, 'to', ($event.target as HTMLInputElement).value)"
        />
      </div>

      <!-- size_range (MB) with quick presets -->
      <div v-else-if="f.schema.widget === 'size_range'">
        <div class="row mb-1">
          <button
            v-for="sp in sizePresets"
            :key="sp.label"
            type="button"
            class="chip"
            :class="{ on: isSizePresetActive(f.id, sp.min, sp.max) }"
            @click="applySizePreset(f.id, sp.min, sp.max)"
          >
            {{ sp.label }}
          </button>
        </div>
        <div class="row">
          <input
            type="number"
            min="0"
            step="0.1"
            class="field num"
            placeholder="最小"
            aria-label="最小 MB"
            :value="getSizeMB(f.id, 'min')"
            @input="updateRangeField(f.id, 'min', ($event.target as HTMLInputElement).value, 1024 * 1024)"
          />
          <span class="sep">–</span>
          <input
            type="number"
            min="0"
            step="0.1"
            class="field num"
            placeholder="最大"
            aria-label="最大 MB"
            :value="getSizeMB(f.id, 'max')"
            @input="updateRangeField(f.id, 'max', ($event.target as HTMLInputElement).value, 1024 * 1024)"
          />
          <span class="sep">MB</span>
        </div>
      </div>

      <!-- number_range -->
      <div v-else-if="f.schema.widget === 'number_range'" class="row">
        <input
          type="number"
          class="field num"
          :min="f.schema.min"
          :max="f.schema.max"
          placeholder="起始"
          :value="(filterValues[f.id] as Record<string, unknown>)?.min ?? ''"
          @input="updateRangeField(f.id, 'min', ($event.target as HTMLInputElement).value)"
        />
        <span class="sep">–</span>
        <input
          type="number"
          class="field num"
          :min="f.schema.min"
          :max="f.schema.max"
          placeholder="结束"
          :value="(filterValues[f.id] as Record<string, unknown>)?.max ?? ''"
          @input="updateRangeField(f.id, 'max', ($event.target as HTMLInputElement).value)"
        />
      </div>

      <!-- max_depth stepper -->
      <div v-else-if="f.schema.widget === 'number' && f.id === 'max_depth'" class="stepper">
        <button type="button" aria-label="减少深度" @click="stepDepth(f.id, -1, f.schema.max || 20)">−</button>
        <output>{{ Number(filterValues[f.id] || 0) > 0 ? `${filterValues[f.id]} 层` : '不限' }}</output>
        <button type="button" aria-label="增加深度" @click="stepDepth(f.id, 1, f.schema.max || 20)">+</button>
      </div>

      <!-- generic number -->
      <input
        v-else-if="f.schema.widget === 'number'"
        type="number"
        class="field num"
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
          @change="setFilter(f.id, props.flat ? ($event.target as HTMLInputElement).checked : (($event.target as HTMLInputElement).checked || undefined))"
        />
        <span>{{ f.label }}</span>
      </label>

      <!-- select -->
      <select
        v-else-if="f.schema.widget === 'select'"
        class="field full"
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
            class="field"
            placeholder="筛选选项…"
          />
          <div v-if="f.schema.modes?.length" class="mode-switch">
            <button
              v-for="m in f.schema.modes"
              :key="String(m.value)"
              type="button"
              class="chip chip-xs"
              :class="{ on: getMultiMode(f.id).mode === String(m.value) }"
              @click="setMultiMode(f.id, String(m.value))"
            >
              {{ m.label }}
            </button>
          </div>
        </div>
        <div v-if="loadingOptions[f.id]" class="hint-text">正在加载选项…</div>
        <div v-else-if="optionErrors[f.id]" class="err-text">{{ optionErrors[f.id] }}</div>
        <div v-else class="chip-scroll">
          <button
            v-for="opt in getOptions(f).slice(0, 60)"
            :key="String(opt.value)"
            type="button"
            class="chip"
            :class="{ on: getMultiMode(f.id).values.includes(opt.value) }"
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
            class="field"
            placeholder="搜索标签（如 截屏、名片、动物）…"
          />
        </div>
        <div v-if="loadingOptions[f.id]" class="hint-text">正在加载选项…</div>
        <div v-else-if="optionErrors[f.id]" class="err-text">{{ optionErrors[f.id] }}</div>
        <div v-else class="chip-scroll">
          <button
            v-for="opt in getOptions(f).slice(0, 80)"
            :key="String(opt.value)"
            type="button"
            class="chip"
            :class="{ on: isChipActive(f.id, opt.value) }"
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
        class="field full"
        :placeholder="f.schema.placeholder"
        :value="filterValues[f.id] ?? ''"
        @input="setFilter(f.id, ($event.target as HTMLInputElement).value)"
      />
    </div>
  </div>
</template>
