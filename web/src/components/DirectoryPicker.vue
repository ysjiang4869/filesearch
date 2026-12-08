<script setup lang="ts">
import { reactive, ref } from 'vue'
import { api } from '../api'
import type { RootInfo, TreeNode } from '../types'

const props = defineProps<{
  roots: RootInfo[]
  modelValue: string[]
}>()

const emit = defineEmits<{
  'update:modelValue': [val: string[]]
}>()

const open = ref(false)
const expanded = reactive<Record<string, boolean>>({})
const childrenMap = reactive<Record<string, TreeNode[]>>({})
const loadingMap = reactive<Record<string, boolean>>({})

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

function flattenedNodes(): FlatRow[] {
  const out: FlatRow[] = []
  const visit = (nodes: TreeNode[], depth: number) => {
    for (const n of nodes) {
      out.push({
        path: n.logical_path,
        name: n.name,
        depth,
        hasChildren: n.has_children,
      })
      if (expanded[n.logical_path] && childrenMap[n.logical_path]) {
        visit(childrenMap[n.logical_path], depth + 1)
      }
    }
  }
  for (const r of props.roots) {
    out.push({
      path: r.logical_path,
      name: r.label,
      depth: 0,
      hasChildren: true,
    })
    if (expanded[r.logical_path] && childrenMap[r.logical_path]) {
      visit(childrenMap[r.logical_path], 1)
    }
  }
  return out
}
</script>

<template>
  <div class="dir-picker">
    <div class="dir-bar">
      <button type="button" class="btn btn-secondary btn-sm" @click="open = !open">
        📁 选择目录 ({{ modelValue.length ? `${modelValue.length} 个` : '全部共享' }})
      </button>
      <div class="dir-chips">
        <span v-if="!modelValue.length" class="hint-text">当前范围：全部已挂载共享目录（建议选定细分目录以提速）</span>
        <span v-for="p in modelValue" :key="p" class="chip chip-active">
          {{ p }}
          <button type="button" class="chip-x" @click="removePath(p)">×</button>
        </span>
        <button v-if="modelValue.length" type="button" class="link-btn" @click="clearAll">清空</button>
      </div>
    </div>

    <div v-if="open" class="dir-popover">
      <div class="dir-popover-head">
        <span>勾选一个或多个目录（点击 ▶ 展开子目录）</span>
        <button type="button" class="link-btn" @click="open = false">收起</button>
      </div>
      <div class="dir-tree">
        <div
          v-for="row in flattenedNodes()"
          :key="row.path"
          class="tree-row"
          :style="{ paddingLeft: `${row.depth * 18 + 8}px` }"
        >
          <button
            v-if="row.hasChildren"
            type="button"
            class="tree-arrow"
            @click="toggleExpand(row.path)"
          >
            {{ loadingMap[row.path] ? '…' : expanded[row.path] ? '▼' : '▶' }}
          </button>
          <span v-else class="tree-arrow-spacer"></span>
          <label class="tree-label">
            <input type="checkbox" :checked="isSelected(row.path)" @change="toggleSelect(row.path)" />
            <span class="tree-name">{{ row.name }}</span>
            <span v-if="row.depth === 0" class="tree-path">{{ row.path }}</span>
          </label>
        </div>
        <div v-if="!roots.length" class="empty-mini">暂无已挂载共享目录</div>
      </div>
    </div>
  </div>
</template>
