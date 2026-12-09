<script setup lang="ts">
import { computed } from 'vue'
import { api, formatBytes } from '../api'
import type { SearchHit, Snippet } from '../types'

const props = defineProps<{
  hit: SearchHit
  selected?: boolean
  queryText?: string
}>()

const emit = defineEmits<{
  select: []
  preview: [hit: SearchHit]
  toast: [msg: string]
}>()

const sourceLabel: Record<string, string> = {
  filename: '文件名',
  content: '正文',
  ondemand_ocr: '按需 OCR',
  sist2: 'sist2 索引',
  qumagie_ocr: '图片 OCR',
  qumagie_ai: 'QuMagie AI',
  qumagie_meta: '媒体',
  qumagie_video: '视频',
}

function isContentSource(s: string): boolean {
  return s === 'content' || s === 'ondemand_ocr' || s === 'sist2' || s === 'qumagie_ocr'
}

const extBadge = computed(() => {
  const e = (props.hit.ext || props.hit.name.split('.').pop() || 'FILE').replace(/^\./, '')
  return e.slice(0, 4).toUpperCase()
})

interface TextSegment {
  text: string
  mark: boolean
}

function splitHighlights(snip: Snippet): TextSegment[] {
  const runes = Array.from(snip.text)
  const spans = snip.highlights || []
  if (!spans.length) return [{ text: snip.text, mark: false }]
  const out: TextSegment[] = []
  let pos = 0
  for (const [s, e] of spans) {
    if (s > pos) out.push({ text: runes.slice(pos, s).join(''), mark: false })
    if (e > s) out.push({ text: runes.slice(s, e).join(''), mark: true })
    pos = Math.max(pos, e)
  }
  if (pos < runes.length) out.push({ text: runes.slice(pos).join(''), mark: false })
  return out
}

const nameSegments = computed<TextSegment[]>(() => {
  const fnSnip = props.hit.snippets?.find((s) => s.source === 'filename' && s.text === props.hit.name && s.highlights?.length)
  if (fnSnip) {
    return splitHighlights(fnSnip)
  }
  const q = (props.queryText || '').trim()
  if (!q || q.includes('|') || q.includes('"')) {
    return [{ text: props.hit.name, mark: false }]
  }
  const terms = q
    .split(/\s+/)
    .filter((t) => t && !t.startsWith('-') && t !== 'OR')
    .sort((a, b) => b.length - a.length)
  if (!terms.length) return [{ text: props.hit.name, mark: false }]

  const lower = props.hit.name.toLowerCase()
  const ranges: [number, number][] = []
  for (const term of terms) {
    const tl = term.toLowerCase()
    let offset = 0
    while (offset < lower.length) {
      const idx = lower.indexOf(tl, offset)
      if (idx < 0) break
      ranges.push([idx, idx + tl.length])
      offset = idx + tl.length
    }
  }
  if (!ranges.length) return [{ text: props.hit.name, mark: false }]
  ranges.sort((a, b) => a[0] - b[0])
  const merged: [number, number][] = [ranges[0]]
  for (const r of ranges.slice(1)) {
    const last = merged[merged.length - 1]
    if (r[0] <= last[1]) last[1] = Math.max(last[1], r[1])
    else merged.push(r)
  }
  const out: TextSegment[] = []
  let pos = 0
  for (const [s, e] of merged) {
    if (s > pos) out.push({ text: props.hit.name.slice(pos, s), mark: false })
    out.push({ text: props.hit.name.slice(s, e), mark: true })
    pos = e
  }
  if (pos < props.hit.name.length) out.push({ text: props.hit.name.slice(pos), mark: false })
  return out
})

const contentSnippets = computed(() =>
  (props.hit.snippets || []).filter((s) => !(s.source === 'filename' && s.text === props.hit.name)),
)

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text)
    emit('toast', `已复制${label}`)
  } catch {
    emit('toast', '复制失败（浏览器限制剪贴板）')
  }
}
</script>

<template>
  <div
    class="item"
    :class="{ sel: selected }"
    role="option"
    :aria-selected="Boolean(selected)"
    tabindex="-1"
    @click="emit('select')"
    @dblclick="emit('preview', hit)"
  >
    <div class="ext" :class="`kind-${hit.preview_kind}`">{{ extBadge }}</div>

    <div style="min-width: 0">
      <div class="name">
        <button type="button" class="name-btn" @click.stop="emit('select'); emit('preview', hit)">
          <template v-for="(seg, idx) in nameSegments" :key="idx">
            <mark v-if="seg.mark">{{ seg.text }}</mark>
            <template v-else>{{ seg.text }}</template>
          </template>
        </button>

        <span
          v-for="s in hit.sources"
          :key="s"
          class="badge"
          :class="{ content: isContentSource(s) }"
        >
          {{ hit.source_labels?.[s] || sourceLabel[s] || s }}
        </span>

        <span
          v-for="(b, i) in (hit.badges || []).filter((x) => x.type !== 'source')"
          :key="i"
          class="badge"
        >
          {{ b.label }}
        </span>
      </div>

      <div class="sub">
        <span class="path" :title="hit.dir">{{ hit.dir }}</span>
        <span>{{ formatBytes(hit.size) }}</span>
        <span v-if="hit.display_time">{{ hit.display_time }}</span>
        <span v-if="hit.metadata?.resolution">{{ hit.metadata.resolution }}</span>
        <span v-if="hit.metadata?.camera">{{ hit.metadata.camera }}</span>
        <span v-if="hit.metadata?.page_count">{{ hit.metadata.page_count }} 页</span>
      </div>

      <div v-for="(sn, idx) in contentSnippets.slice(0, 2)" :key="idx" class="snippet">
        <span v-if="sn.location" class="snippet-loc">{{ sn.location }}：</span>
        <template v-for="(seg, sIdx) in splitHighlights(sn)" :key="sIdx">
          <mark v-if="seg.mark">{{ seg.text }}</mark>
          <template v-else>{{ seg.text }}</template>
        </template>
      </div>
    </div>

    <div class="acts" @click.stop>
      <button
        type="button"
        class="icon-btn"
        data-tip="预览"
        aria-label="预览"
        @click="emit('select'); emit('preview', hit)"
      >
        <svg class="ic" viewBox="0 0 24 24">
          <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z" />
          <circle cx="12" cy="12" r="3" />
        </svg>
      </button>

      <a
        :href="api.downloadURL(hit.rel_path)"
        class="icon-btn"
        data-tip="下载"
        aria-label="下载"
      >
        <svg class="ic" viewBox="0 0 24 24">
          <path d="M12 4v12m-5-5 5 5 5-5M5 20h14" />
        </svg>
      </a>

      <button
        type="button"
        class="icon-btn"
        data-tip="复制路径"
        aria-label="复制路径"
        @click="copyText(hit.rel_path, '路径')"
      >
        <svg class="ic" viewBox="0 0 24 24">
          <rect x="9" y="9" width="11" height="11" rx="2" />
          <path d="M5 15V5a2 2 0 0 1 2-2h10" />
        </svg>
      </button>

      <button
        v-if="hit.smb_path"
        type="button"
        class="icon-btn"
        data-tip="SMB 链接"
        aria-label="SMB 链接"
        @click="copyText(hit.smb_path!, ' SMB 链接')"
      >
        <svg class="ic" viewBox="0 0 24 24">
          <path d="M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1" />
          <path d="M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1" />
        </svg>
      </button>
    </div>
  </div>
</template>
