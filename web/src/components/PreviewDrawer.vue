<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, formatBytes } from '../api'
import type { SearchHit } from '../types'

const props = defineProps<{
  hit: SearchHit | null
}>()

const emit = defineEmits<{
  close: []
}>()

const loading = ref(false)
const textContent = ref('')
const textTruncated = ref(false)
const loadErr = ref('')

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
</script>

<template>
  <div v-if="hit" class="drawer-mask" @click.self="emit('close')">
    <aside class="drawer">
      <header class="drawer-head">
        <div>
          <h3 class="drawer-title">{{ hit.name }}</h3>
          <div class="drawer-sub">{{ hit.rel_path }} · {{ formatBytes(hit.size) }}</div>
        </div>
        <div class="drawer-head-actions">
          <a :href="api.downloadURL(hit.rel_path)" class="btn btn-primary btn-sm">下载原文件</a>
          <button type="button" class="btn btn-secondary btn-sm" @click="emit('close')">关闭</button>
        </div>
      </header>

      <div class="drawer-body">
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

        <div v-else-if="hit.preview_kind === 'text' || hit.preview_kind === 'markdown'" class="preview-text-wrap">
          <div v-if="loading" class="hint-text">加载文本中...</div>
          <div v-else-if="loadErr" class="err-text">{{ loadErr }}</div>
          <template v-else>
            <div v-if="textTruncated" class="warn-banner">文件较大，仅预览前 512 KB 内容，请下载查看完整文件。</div>
            <pre class="preview-pre">{{ textContent }}</pre>
          </template>
        </div>

        <div v-else class="preview-unsupported">
          <p>浏览器暂不支持直接渲染 <code>.{{ hit.ext }}</code> 原图/格式（如 HEIC / RAW / Office）。</p>
          <p v-if="hit.smb_path">SMB 路径：<code>{{ hit.smb_path }}</code></p>
        </div>

        <div v-if="hit.metadata?.ocr_text" class="ocr-box">
          <div class="group-title">QuMagie OCR 识别文字</div>
          <pre class="preview-pre ocr-pre">{{ hit.metadata.ocr_text }}</pre>
        </div>

        <div v-if="hit.metadata && Object.keys(hit.metadata).length" class="meta-box">
          <div class="group-title">扩展元数据</div>
          <dl class="meta-grid">
            <template v-for="(val, k) in hit.metadata" :key="k">
              <template v-if="k !== 'ocr_text'">
                <dt>{{ k }}</dt>
                <dd>{{ val }}</dd>
              </template>
            </template>
          </dl>
        </div>
      </div>
    </aside>
  </div>
</template>
