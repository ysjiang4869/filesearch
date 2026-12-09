<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { api } from '../api'
import type { RootInfo, TreeNode } from '../types'

const props = defineProps<{
  roots: RootInfo[]
  modelValue: string[]
  open: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [val: string[]]
  'update:open': [val: boolean]
  done: []
}>()

const treeFilter = ref('')
const filterInputEl = ref<HTMLInputElement | null>(null)
const expanded = reactive<Record<string, boolean>>({})
const childrenMap = reactive<Record<string, TreeNode[]>>({})
const loadingMap = reactive<Record<string, boolean>>({})

const scopeLabel = computed(() => {
  const arr = props.modelValue
  if (!arr.length) return '全部目录'
  if (arr.length === 1) return arr[0]
  return `${arr[0]} 等 ${arr.length} 个`
})

watch(
  () => props.open,
  async (val) => {
    if (val) {
      await nextTick()
      filterInputEl.value?.focus()
    }
  },
)

function toggleOpen() {
  emit('update:open', !props.open)
}

function closeAndDone() {
  emit('update:open', false)
  emit('done')
}

function isSelected(path: string): boolean {
  return props.modelValue.includes(path)
}

function toggleSelect(path: string) {
  const cur = new Set(props.modelValue)
  if (cur.has(path)) {
    cur.delete(path)
  } else {
    cur.add(path)
  }
  emit('update:modelValue', Array.from(cur))
}

function removePath(path: string) {
  emit(
    'update:modelValue',
    props.modelValue.filter((p) => p !== path),
  )
}

function clearAll() {
  emit('update:modelValue', [])
}

async function toggleExpand(path: string) {
  if (expanded[path]) {
    expanded[path] = false
    return
  }
  expanded[path] = true
  if (!childrenMap[path]) {
    loadingMap[path] = true
    try {
      const res = await api.tree(path)
      childrenMap[path] = res.nodes || []
    } catch {
      childrenMap[path] = []
    } finally {
      loadingMap[path] = false
    }
  }
}

interface FlatRow {
  path: string
  name: string
  depth: number
  hasChildren: boolean
}

const flattenedNodes = computed<FlatRow[]>(() => {
  const kw = treeFilter.value.trim().toLowerCase()
  const out: FlatRow[] = []
  const visit = (nodes: TreeNode[], depth: number) => {
    for (const n of nodes) {
      const match = !kw || n.name.toLowerCase().includes(kw) || n.logical_path.toLowerCase().includes(kw)
      const kids = childrenMap[n.logical_path]
      const isOpen = expanded[n.logical_path] || (Boolean(kw) && Boolean(kids?.length))
      if (match) {
        out.push({
          path: n.logical_path,
          name: n.name,
          depth,
          hasChildren: n.has_children,
        })
      }
      if (isOpen && kids) {
        visit(kids, depth + 1)
      }
    }
  }
  for (const r of props.roots) {
    const match = !kw || r.label.toLowerCase().includes(kw) || r.logical_path.toLowerCase().includes(kw)
    const kids = childrenMap[r.logical_path]
    const isOpen = expanded[r.logical_path] || (Boolean(kw) && Boolean(kids?.length))
    if (match) {
      out.push({
        path: r.logical_path,
        name: r.label,
        depth: 0,
        hasChildren: true,
      })
    }
    if (isOpen && kids) {
      visit(kids, 1)
    }
  }
  return out
})
</script>

<template>
  <button
    type="button"
    class="scope-btn"
    aria-haspopup="dialog"
    :aria-expanded="open"
    @click="toggleOpen"
  >
    <svg class="ic" viewBox="0 0 24 24">
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
    </svg>
    <span class="lbl">
      <span>搜索范围</span>
      <span :title="modelValue.join(', ') || '全部目录'">{{ scopeLabel }}</span>
    </span>
    <svg class="ic ic-sm" viewBox="0 0 24 24">
      <path d="m6 9 6 6 6-6" />
    </svg>
  </button>

  <div v-if="open" class="pop" role="dialog" aria-label="选择搜索目录">
    <div class="pop-head">
      <input
        ref="filterInputEl"
        v-model="treeFilter"
        type="text"
        class="filter-in"
        placeholder="筛选目录…"
      />
      <div class="sel-chips">
        <span v-if="!modelValue.length" class="hint-text">未选择 = 搜索全部共享目录</span>
        <span v-for="p in modelValue" :key="p" class="chip on">
          {{ p }}
          <button type="button" class="x" :aria-label="`移除 ${p}`" @click="removePath(p)">×</button>
        </span>
      </div>
    </div>

    <div class="tree">
      <div
        v-for="row in flattenedNodes"
        :key="row.path"
        class="node"
        :style="{ paddingLeft: `${8 + row.depth * 20}px` }"
      >
        <button
          v-if="row.hasChildren"
          type="button"
          class="caret"
          :class="{ open: expanded[row.path] }"
          :aria-label="`展开 ${row.name}`"
          @click="toggleExpand(row.path)"
        >
          <span v-if="loadingMap[row.path]" class="tiny-text">…</span>
          <svg v-else class="ic ic-sm" viewBox="0 0 24 24"><path d="m9 6 6 6-6 6" /></svg>
        </button>
        <span v-else class="caret-spacer"></span>
        <label>
          <input type="checkbox" :checked="isSelected(row.path)" @change="toggleSelect(row.path)" />
          <span>{{ row.name }}</span>
          <span class="p">{{ row.path }}</span>
        </label>
      </div>
      <div v-if="!flattenedNodes.length" class="empty">没有匹配的目录</div>
    </div>

    <div class="pop-foot">
      <span>点击箭头展开子目录，可多选</span>
      <span class="row">
        <button type="button" class="link" @click="clearAll">清空</button>
        <button type="button" class="btn primary btn-sm" @click="closeAndDone">完成</button>
      </span>
    </div>
  </div>
</template>
