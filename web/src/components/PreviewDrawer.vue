<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, formatBytes } from '../api'
import type { SearchHit } from '../types'

const props = defineProps<{
  hit: SearchHit | null
}>()

const emit = defineEmits<{
  close: []
  toast: [msg: string]
}>()

const loading = ref(false)
const textContent = ref('')
const textTruncated = ref(false)
const loadErr = ref('')

const extBadge = computed(() => {
  if (!props.hit) return ''
  const e = (props.hit.ext || props.hit.name.split('.').pop() || 'FILE').replace(/^\./, '')
  return e.slice(0, 4).toUpperCase()
})

watch(
  () => props.hit?.rel_path,
  async () => {
    textContent.value = ''
    textTruncated.value = false
    loadErr.value = ''
    if (!props.hit) return
    if (props.hit.preview_kind === 'text' || props.hit.preview_kind === 'markdown') {
      loading.value = true
      try {
        const res = await api.previewJSON(props.hit.rel_path)
        textContent.value = res.content
        textTruncated.value = res.truncated
      } catch (err) {
        loadErr.value = err instanceof Error ? err.message : '预览加载失败'
      } finally {
        loading.value = false
      }
    }
  },
  { immediate: true },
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
  <template v-if="hit">
    <div class="scrim" @click="emit('close')"></div>
    <aside class="drawer" role="dialog" aria-label="文件预览">
      <div class="d-head">
        <div class="ext" :class="`kind-${hit.preview_kind}`">{{ extBadge }}</div>
        <h2 :title="hit.name">{{ hit.name }}</h2>
        <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close')">
          <svg class="ic" viewBox="0 0 24 24"><path d="M18 6 6 18M6 6l12 12" /></svg>
        </button>
      </div>

      <div class="d-body">
        <img
          v-if="hit.preview_kind === 'image'"
          :src="api.previewURL(hit.rel_path)"
          :alt="hit.name"
          class="preview-img"
        />

        <iframe
          v-else-if="hit.preview_kind === 'pdf'"
          :src="api.previewURL(hit.rel_path)"
          class="preview-pdf"
          title="PDF Preview"
        />

        <video
          v-else-if="hit.preview_kind === 'video'"
          :src="api.previewURL(hit.rel_path)"
          controls
          class="preview-video"
        />

        <div v-else-if="hit.preview_kind === 'text' || hit.preview_kind === 'markdown'">
          <div v-if="loading" class="hint-text">加载文本中…</div>
          <div v-else-if="loadErr" class="err-text">{{ loadErr }}</div>
          <template v-else>
            <div v-if="textTruncated" class="warn-banner mb-2">文件较大，仅预览前 512 KB 内容，请下载查看完整文件。</div>
            <pre class="preview-pre">{{ textContent }}</pre>
          </template>
        </div>

        <div v-else class="thumb-placeholder">
          <strong>{{ extBadge }} 暂不支持浏览器直出预览</strong>
          <span>可通过下方按钮下载原文件或复制 SMB 路径打开</span>
        </div>

        <dl class="meta-dl">
          <dt>路径</dt>
          <dd class="mono">{{ hit.rel_path }}</dd>
          <dt>大小</dt>
          <dd>{{ formatBytes(hit.size) }}</dd>
          <dt>{{ hit.display_time_label || '时间' }}</dt>
          <dd>{{ hit.display_time || '—' }}</dd>
          <dt>命中来源</dt>
          <dd>{{ hit.sources.map((s) => hit.source_labels?.[s] || s).join('、') }}</dd>
          <template v-if="hit.metadata">
            <template v-for="(val, k) in hit.metadata" :key="k">
              <template v-if="k !== 'ocr_text'">
                <dt>{{ k }}</dt>
                <dd>{{ val }}</dd>
              </template>
            </template>
          </template>
        </dl>

        <div v-if="hit.metadata?.ocr_text" class="mt-3">
          <div class="group-title">OCR 识别文字</div>
          <pre class="preview-pre">{{ hit.metadata.ocr_text }}</pre>
        </div>
      </div>

      <div class="d-foot">
        <a :href="api.downloadURL(hit.rel_path)" class="btn primary">
          <svg class="ic" viewBox="0 0 24 24"><path d="M12 4v12m-5-5 5 5 5-5M5 20h14" /></svg>
          下载
        </a>
        <button type="button" class="btn" @click="copyText(hit.rel_path, '路径')">
          <svg class="ic" viewBox="0 0 24 24">
            <rect x="9" y="9" width="11" height="11" rx="2" />
            <path d="M5 15V5a2 2 0 0 1 2-2h10" />
          </svg>
          复制路径
        </button>
        <button v-if="hit.smb_path" type="button" class="btn" @click="copyText(hit.smb_path!, ' SMB 链接')">
          <svg class="ic" viewBox="0 0 24 24">
            <path d="M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1" />
            <path d="M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1" />
          </svg>
          SMB 链接
        </button>
      </div>
    </aside>
  </template>
</template>
