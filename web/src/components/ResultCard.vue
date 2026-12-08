<script setup lang="ts">
import { ref } from 'vue'
import { api, formatBytes } from '../api'
import type { SearchHit, Snippet } from '../types'

const props = defineProps<{
  hit: SearchHit
}>()

const emit = defineEmits<{
  preview: [hit: SearchHit]
}>()

const copied = ref('')

const sourceLabel: Record<string, string> = {
  filename: '文件名',
  content: '文档正文',
  ondemand_ocr: '按需 OCR',
  qumagie_ocr: 'QuMagie OCR',
  qumagie_ai: 'QuMagie AI',
  qumagie_meta: 'QuMagie 媒体',
  qumagie_video: 'QuMagie 视频',
}

function fileIcon(kind: string): string {
  switch (kind) {
    case 'image':
    case 'image_raw':
      return '🖼️'
    case 'pdf':
      return '📕'
    case 'markdown':
    case 'text':
      return '📝'
    case 'video':
      return '🎬'
    default:
      return '📄'
  }
}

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

async function copyText(text: string, tag: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = tag
    setTimeout(() => {
      if (copied.value === tag) copied.value = ''
    }, 1500)
  } catch {
    // ignore clipboard restrictions
  }
}
</script>

<template>
  <article class="result-card">
    <div class="result-head">
      <div class="result-title-wrap">
        <span class="result-icon">{{ fileIcon(hit.preview_kind) }}</span>
        <button type="button" class="result-name" @click="emit('preview', hit)">
          {{ hit.name }}
        </button>
        <span v-for="s in hit.sources" :key="s" class="badge badge-source">
          {{ hit.source_labels?.[s] || sourceLabel[s] || s }}
        </span>
        <span v-for="(b, i) in hit.badges || []" :key="i" class="badge" :class="`badge-${b.type}`">
          {{ b.label }}
        </span>
      </div>
      <div class="result-actions">
        <button type="button" class="btn btn-ghost btn-xs" @click="emit('preview', hit)">预览</button>
        <a :href="api.downloadURL(hit.rel_path)" class="btn btn-ghost btn-xs">下载</a>
        <button type="button" class="btn btn-ghost btn-xs" @click="copyText(hit.rel_path, 'nas')">
          {{ copied === 'nas' ? '已复制' : '复制路径' }}
        </button>
        <button
          v-if="hit.smb_path"
          type="button"
          class="btn btn-ghost btn-xs"
          @click="copyText(hit.smb_path!, 'smb')"
        >
          {{ copied === 'smb' ? '已复制' : 'SMB' }}
        </button>
      </div>
    </div>

    <div class="result-meta">
      <span class="result-path">{{ hit.dir }}</span>
      <span>•</span>
      <span>{{ formatBytes(hit.size) }}</span>
      <span v-if="hit.display_time">• {{ hit.display_time_label }}：{{ hit.display_time }}</span>
      <span v-if="hit.metadata?.camera">• {{ hit.metadata.camera }}</span>
      <span v-if="hit.metadata?.resolution">• {{ hit.metadata.resolution }}</span>
      <span v-if="hit.metadata?.page_count">• {{ hit.metadata.page_count }} 页</span>
    </div>

    <div v-if="hit.snippets?.length" class="snippets">
      <div v-for="(sn, idx) in hit.snippets" :key="idx" class="snippet-row">
        <span v-if="sn.location" class="snippet-loc">{{ sn.location }}</span>
        <span class="snippet-text">
          <template v-for="(seg, sIdx) in splitHighlights(sn)" :key="sIdx">
            <mark v-if="seg.mark">{{ seg.text }}</mark>
            <template v-else>{{ seg.text }}</template>
          </template>
        </span>
      </div>
    </div>
  </article>
</template>
