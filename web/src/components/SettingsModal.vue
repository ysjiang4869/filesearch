<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { api, formatBytes } from '../api'
import DynamicFilterForm from './DynamicFilterForm.vue'
import type {
  DirectoryRootSetting,
  PluginSettingsDescriptor,
  Sist2IndexFileInfo,
  Sist2ScheduleConfig,
  Sist2SharePolicy,
  Sist2Status,
} from '../types'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
  updated: []
}>()

const activeSection = ref<'directories' | 'plugins'>('directories')
const activePluginID = ref('sist2')
const loading = ref(false)
const saving = ref(false)
const notice = ref('')
const errorMsg = ref('')

// Directory settings state
const dirRoots = ref<DirectoryRootSetting[]>([])
const ignoreNames = ref<string[]>([])
const ignoreDraft = ref('')

// Plugin settings state
const plugins = ref<PluginSettingsDescriptor[]>([])
const pluginDrafts = reactive<Record<string, Record<string, unknown>>>({})

// sist2 structured state
const sist2Schedule = ref<Sist2ScheduleConfig>({
  enabled: false,
  mode: 'weekly',
  weekday: 0,
  time: '03:30',
  cron: '30 3 * * 0',
})
const sist2Shares = ref<Sist2SharePolicy[]>([])
const sist2ExcludeDrafts = reactive<Record<string, string>>({})
const sist2Status = ref<Sist2Status | null>(null)
const expandedRunID = ref<number | null>(null)

let pollTimer: ReturnType<typeof setInterval> | null = null

const activePlugin = computed(() => plugins.value.find((p) => p.id === activePluginID.value))

const indexFileByShare = computed(() => {
  const map: Record<string, Sist2IndexFileInfo> = {}
  for (const item of sist2Status.value?.index_files || []) {
    map[item.share] = item
  }
  return map
})

watch(
  () => props.open,
  async (isOpen) => {
    if (isOpen) {
      notice.value = ''
      errorMsg.value = ''
      await loadAll()
    } else {
      stopPolling()
    }
  },
)

onUnmounted(() => {
  stopPolling()
})

function startPolling() {
  if (pollTimer !== null) return
  pollTimer = setInterval(async () => {
    try {
      const prevRunning = sist2Status.value?.active_job.running
      const st = await api.sist2Status()
      sist2Status.value = st
      if (prevRunning && !st.active_job.running) {
        stopPolling()
        emit('updated')
      }
      if (!st.active_job.running) {
        stopPolling()
      }
    } catch {
      // ignore transient poll errors
    }
  }, 2500)
}

function stopPolling() {
  if (pollTimer !== null) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

async function loadAll() {
  loading.value = true
  errorMsg.value = ''
  try {
    const [res, st] = await Promise.all([api.settings(), api.sist2Status()])
    dirRoots.value = (res.directories.roots || []).map((r) => ({ ...r }))
    ignoreNames.value = [...(res.directories.ignore_names || [])]
    plugins.value = res.plugins || []

    for (const p of plugins.value) {
      pluginDrafts[p.id] = { ...(p.values || {}) }
      if (p.id === 'sist2') {
        hydrateSist2Draft(p.values || {})
      }
    }
    if (plugins.value.length && !plugins.value.some((p) => p.id === activePluginID.value)) {
      const preferred = plugins.value.find((p) => p.id === 'sist2') || plugins.value[0]
      activePluginID.value = preferred.id
    }

    sist2Status.value = st
    if (st.active_job?.running) {
      startPolling()
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '加载设置失败'
  } finally {
    loading.value = false
  }
}

function hydrateSist2Draft(vals: Record<string, unknown>) {
  const sched = (vals.schedule || {}) as Partial<Sist2ScheduleConfig>
  sist2Schedule.value = {
    enabled: Boolean(sched.enabled),
    mode: (sched.mode as Sist2ScheduleConfig['mode']) || 'weekly',
    weekday: typeof sched.weekday === 'number' ? sched.weekday : 0,
    time: sched.time || '03:30',
    cron: sched.cron || '30 3 * * 0',
  }
  const shares = Array.isArray(vals.shares) ? (vals.shares as Sist2SharePolicy[]) : []
  sist2Shares.value = shares.map((s) => ({
    share: s.share,
    mode: s.mode || 'off',
    exclude_dirs: Array.isArray(s.exclude_dirs) ? [...s.exclude_dirs] : [],
  }))
  for (const s of sist2Shares.value) {
    sist2ExcludeDrafts[s.share] = (s.exclude_dirs || []).join(', ')
  }
}

function moveRoot(idx: number, delta: number) {
  const target = idx + delta
  if (target < 0 || target >= dirRoots.value.length) return
  const next = [...dirRoots.value]
  const tmp = next[idx]
  next[idx] = next[target]
  next[target] = tmp
  dirRoots.value = next
}

function addIgnoreName() {
  const raw = ignoreDraft.value.trim()
  if (!raw) return
  for (const part of raw.split(/[,，\s]+/)) {
    const s = part.trim()
    if (s && !ignoreNames.value.includes(s)) {
      ignoreNames.value.push(s)
    }
  }
  ignoreDraft.value = ''
}

function removeIgnoreName(name: string) {
  ignoreNames.value = ignoreNames.value.filter((n) => n !== name)
}

async function saveDirectories() {
  saving.value = true
  notice.value = ''
  errorMsg.value = ''
  try {
    const res = await api.saveDirectorySettings({
      roots: dirRoots.value,
      ignore_names: ignoreNames.value,
    })
    dirRoots.value = (res.directories.roots || []).map((r) => ({ ...r }))
    ignoreNames.value = [...(res.directories.ignore_names || [])]
    notice.value = '搜索目录与忽略规则已保存并热生效。'
    emit('updated')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '保存目录设置失败'
  } finally {
    saving.value = false
  }
}

async function saveActivePlugin() {
  const p = activePlugin.value
  if (!p) return
  saving.value = true
  notice.value = ''
  errorMsg.value = ''
  try {
    const payload: Record<string, unknown> = { ...(pluginDrafts[p.id] || {}) }
    if (p.id === 'sist2') {
      payload.schedule = { ...sist2Schedule.value }
      payload.shares = sist2Shares.value.map((s) => ({
        share: s.share,
        mode: s.mode,
        exclude_dirs: (sist2ExcludeDrafts[s.share] || '')
          .split(/[,，\n]+/)
          .map((x) => x.trim())
          .filter(Boolean),
      }))
    }
    const res = await api.savePluginSettings(p.id, payload)
    pluginDrafts[p.id] = { ...(res.values || {}) }
    if (p.id === 'sist2') {
      hydrateSist2Draft(res.values || {})
      sist2Status.value = await api.sist2Status()
    }
    notice.value = `「${p.name}」设置已保存并立即生效。`
    emit('updated')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '保存插件设置失败'
  } finally {
    saving.value = false
  }
}

async function triggerSist2Scan(shares?: string[]) {
  notice.value = ''
  errorMsg.value = ''
  try {
    // Save current sist2 policy first if scanning all so the run uses latest edits.
    if (!shares?.length) {
      await saveActivePlugin()
      if (errorMsg.value) return
    }
    const res = await api.sist2Run(shares)
    sist2Status.value = res.state
    notice.value = shares?.length
      ? `已启动 /${shares.join(', /')} 的增量索引扫描...`
      : '已启动全部已启用目录的增量索引扫描...'
    startPolling()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '启动索引任务失败'
  }
}

async function stopSist2Scan() {
  errorMsg.value = ''
  try {
    const res = await api.sist2Stop()
    sist2Status.value = res.state
    notice.value = '已发送停止信号，正在终止当前扫描进程...'
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止任务失败'
  }
}

function formatTime(ts?: number): string {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function formatDuration(start?: number, end?: number): string {
  if (!start || !end || end < start) return '—'
  const sec = end - start
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  return `${min}m ${sec % 60}s`
}

function statusLabel(status: string): string {
  switch (status) {
    case 'success':
      return '成功'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已中止'
    case 'running':
      return '运行中'
    default:
      return status
  }
}

const weekdays = [
  { value: 0, label: '周日' },
  { value: 1, label: '周一' },
  { value: 2, label: '周二' },
  { value: 3, label: '周三' },
  { value: 4, label: '周四' },
  { value: 5, label: '周五' },
  { value: 6, label: '周六' },
]
</script>

<template>
  <div v-if="open" class="drawer-mask" @click.self="emit('close')">
    <aside class="drawer drawer-settings">
      <header class="drawer-head">
        <div>
          <h3 class="drawer-title">⚙️ 系统与插件设置</h3>
          <div class="hint-text">配置持久化于 SQLite，保存后热生效（无需重启容器）</div>
        </div>
        <button type="button" class="btn btn-secondary btn-sm" @click="emit('close')">关闭</button>
      </header>

      <div class="settings-nav">
        <button
          type="button"
          class="tab-btn"
          :class="{ active: activeSection === 'directories' }"
          @click="activeSection = 'directories'; notice = ''; errorMsg = ''"
        >
          📁 搜索目录
        </button>
        <button
          type="button"
          class="tab-btn"
          :class="{ active: activeSection === 'plugins' }"
          @click="activeSection = 'plugins'; notice = ''; errorMsg = ''"
        >
          🧩 插件设置与定时任务
        </button>
      </div>

      <div class="drawer-body">
        <div v-if="loading" class="hint-text">正在加载配置...</div>
        <div v-if="notice" class="ok-banner mb-2">✅ {{ notice }}</div>
        <div v-if="errorMsg" class="err-banner mb-2">{{ errorMsg }}</div>

        <!-- Section 1: Directories & Ignore Names -->
        <div v-if="!loading && activeSection === 'directories'" class="settings-section">
          <div class="group-title">已挂载共享目录（勾选控制哪些目录参与搜索与目录树展示）</div>
          <p class="hint-text mb-2">
            物理可读边界仍由容器 <code>/nas/*:ro</code> 挂载决定；此处用于按需裁剪、重命名与排序，保存后即时生效。
          </p>

          <table class="settings-table">
            <thead>
              <tr>
                <th style="width: 56px">启用</th>
                <th style="width: 140px">目录路径</th>
                <th>页面显示名称</th>
                <th style="width: 90px">挂载状态</th>
                <th style="width: 92px">排序</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(r, idx) in dirRoots" :key="r.name">
                <td>
                  <input v-model="r.enabled" type="checkbox" :disabled="!r.mounted" />
                </td>
                <td><code>{{ r.logical_path }}</code></td>
                <td>
                  <input v-model="r.label" type="text" class="input input-sm" :disabled="!r.mounted" />
                </td>
                <td>
                  <span class="badge" :class="r.mounted ? 'badge-ok' : 'badge-off'">
                    {{ r.mounted ? '已挂载' : '未挂载' }}
                  </span>
                </td>
                <td>
                  <button type="button" class="btn btn-ghost btn-xs" :disabled="idx === 0" @click="moveRoot(idx, -1)">↑</button>
                  <button type="button" class="btn btn-ghost btn-xs" :disabled="idx === dirRoots.length - 1" @click="moveRoot(idx, 1)">↓</button>
                </td>
              </tr>
            </tbody>
          </table>

          <div class="group-title mt-3">全局忽略目录 / 文件名（实时遍历与 sist2 扫描共用）</div>
          <div class="tag-input-row mb-2">
            <input
              v-model="ignoreDraft"
              type="text"
              class="input input-sm"
              placeholder="输入要忽略的目录或文件名，如 @Recycle, .git, node_modules"
              @keydown.enter.prevent="addIgnoreName"
            />
            <button type="button" class="btn btn-secondary btn-sm" @click="addIgnoreName">添加</button>
          </div>
          <div class="chip-list mb-3">
            <span v-for="n in ignoreNames" :key="n" class="chip chip-active">
              {{ n }}
              <button type="button" class="chip-x" @click="removeIgnoreName(n)">×</button>
            </span>
          </div>

          <div class="settings-footer">
            <button type="button" class="btn btn-primary" :disabled="saving" @click="saveDirectories">
              {{ saving ? '保存中...' : '保存目录设置' }}
            </button>
          </div>
        </div>

        <!-- Section 2: Plugin Settings -->
        <div v-if="!loading && activeSection === 'plugins'" class="settings-section">
          <div class="plugin-subtabs mb-3">
            <button
              v-for="p in plugins"
              :key="p.id"
              type="button"
              class="chip"
              :class="{ 'chip-active': activePluginID === p.id }"
              @click="activePluginID = p.id; notice = ''; errorMsg = ''"
            >
              {{ p.name }}
            </button>
          </div>

          <div v-if="activePlugin" class="plugin-card">
            <div class="plugin-card-head">
              <div>
                <div class="field-label">{{ activePlugin.name }}</div>
                <div class="hint-text">{{ activePlugin.description }}</div>
              </div>
              <button type="button" class="btn btn-primary btn-sm" :disabled="saving" @click="saveActivePlugin">
                {{ saving ? '保存中...' : '保存插件设置' }}
              </button>
            </div>

            <!-- Dedicated sist2 Index Policy + Built-in Scheduler + Task Runner -->
            <template v-if="activePlugin.id === 'sist2'">
              <div class="sist2-status-bar">
                <div class="sist2-status-meta">
                  <span class="badge" :class="sist2Status?.web_running ? 'badge-ok' : 'badge-off'">
                    {{ sist2Status?.managed ? (sist2Status.web_running ? '内置 sist2 就绪' : '内置 sist2 未运行') : '外部 sist2 模式' }}
                  </span>
                  <span v-if="sist2Status?.search_db_bytes" class="hint-text">
                    检索库 {{ formatBytes(sist2Status.search_db_bytes) }}（更新于 {{ formatTime(sist2Status.search_db_updated_at) }}）
                  </span>
                  <span v-if="sist2Schedule.enabled && sist2Status?.next_run_at" class="hint-text">
                    · 下次定时：<strong>{{ formatTime(sist2Status.next_run_at) }}</strong>
                  </span>
                </div>
                <div v-if="sist2Status?.managed" class="sist2-status-actions">
                  <button
                    v-if="!sist2Status.active_job.running"
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click="triggerSist2Scan()"
                  >
                    ▶ 立即增量更新全部
                  </button>
                  <button v-else type="button" class="btn btn-danger btn-sm" @click="stopSist2Scan">
                    ⏹ 停止当前扫描
                  </button>
                </div>
              </div>

              <div v-if="sist2Status?.web_error" class="warn-banner mb-2">{{ sist2Status.web_error }}</div>

              <div v-if="sist2Status?.active_job.running" class="job-live-box mb-3">
                <div class="status-live mb-1">
                  <span class="spinner"></span>
                  <span>
                    {{ sist2Status.active_job.phase === 'merging' ? '正在合并检索库 search.sist2...' : sist2Status.active_job.phase === 'reloading' ? '正在重载内置 sist2 服务...' : `正在扫描 /${sist2Status.active_job.current_share || ''}（${sist2Status.active_job.completed_shares}/${sist2Status.active_job.total_shares}）` }}
                  </span>
                </div>
                <pre v-if="sist2Status.active_job.log_lines?.length" class="log-box">{{ sist2Status.active_job.log_lines.slice(-15).join('\n') }}</pre>
              </div>

              <div class="group-title mt-2">1. 目录索引策略（按目录独立配置，避免全盘重型扫描）</div>
              <table class="settings-table mb-3">
                <thead>
                  <tr>
                    <th style="width: 120px">共享目录</th>
                    <th style="width: 170px">索引模式</th>
                    <th>排除子路径（逗号分隔）</th>
                    <th style="width: 145px">已有索引</th>
                    <th v-if="sist2Status?.managed" style="width: 72px">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="sp in sist2Shares" :key="sp.share">
                    <td><code>/{{ sp.share }}</code></td>
                    <td>
                      <select v-model="sp.mode" class="input input-sm">
                        <option value="off">不索引</option>
                        <option value="fast">仅文件名 (--fast)</option>
                        <option value="full">全文索引（无缩略图）</option>
                        <option value="ocr">全文 + 图片 OCR（慢）</option>
                      </select>
                    </td>
                    <td>
                      <input
                        v-model="sist2ExcludeDrafts[sp.share]"
                        type="text"
                        class="input input-sm"
                        placeholder="如 container, temp"
                        :disabled="sp.mode === 'off'"
                      />
                    </td>
                    <td class="hint-text">
                      <template v-if="indexFileByShare[sp.share]?.exists">
                        {{ formatBytes(indexFileByShare[sp.share].size_bytes) }}
                        <div class="tiny-text">{{ formatTime(indexFileByShare[sp.share].updated_at) }}</div>
                      </template>
                      <template v-else>未建索引</template>
                    </td>
                    <td v-if="sist2Status?.managed">
                      <button
                        type="button"
                        class="btn btn-ghost btn-xs"
                        :disabled="sp.mode === 'off' || Boolean(sist2Status.active_job.running)"
                        @click="triggerSist2Scan([sp.share])"
                      >
                        更新
                      </button>
                    </td>
                  </tr>
                </tbody>
              </table>

              <div class="group-title">2. 定时增量扫描（内置调度，不依赖宿主机 crontab）</div>
              <div class="schedule-grid mb-3">
                <label class="toggle-row">
                  <input v-model="sist2Schedule.enabled" type="checkbox" />
                  <span>启用定时增量索引</span>
                </label>

                <div class="schedule-row">
                  <label class="sort-label">
                    周期
                    <select v-model="sist2Schedule.mode" class="input input-sm" style="width: 130px">
                      <option value="weekly">每周一次</option>
                      <option value="daily">每天一次</option>
                      <option value="cron">自定义 Cron</option>
                    </select>
                  </label>

                  <label v-if="sist2Schedule.mode === 'weekly'" class="sort-label">
                    星期
                    <select v-model.number="sist2Schedule.weekday" class="input input-sm" style="width: 96px">
                      <option v-for="w in weekdays" :key="w.value" :value="w.value">{{ w.label }}</option>
                    </select>
                  </label>

                  <label v-if="sist2Schedule.mode !== 'cron'" class="sort-label">
                    时间
                    <input v-model="sist2Schedule.time" type="time" class="input input-sm" style="width: 120px" />
                  </label>

                  <label v-else class="sort-label" style="flex: 1">
                    5 段 Cron（分 时 日 月 周）
                    <input v-model="sist2Schedule.cron" type="text" class="input input-sm" placeholder="30 3 * * 0" />
                  </label>
                </div>
              </div>

              <div class="group-title">3. 扫描资源保护参数</div>
            </template>

            <!-- Generic Schema-driven Plugin Settings -->
            <DynamicFilterForm
              v-if="activePlugin.schema?.length"
              :filters="activePlugin.schema.map((o) => ({ id: o.key, label: o.label, group: 'custom', order: 0, stages: [], applicable_providers: [], schema: o, has_dynamic_options: false }))"
              :flat="true"
              :provider-options="[]"
              :filter-values="pluginDrafts[activePlugin.id] || {}"
              :option-values="{}"
              @update:filter-values="pluginDrafts[activePlugin.id] = $event"
            />

            <!-- sist2 Recent Task History -->
            <template v-if="activePlugin.id === 'sist2' && sist2Status?.history?.length">
              <div class="group-title mt-3">4. 最近索引执行记录</div>
              <div class="history-list">
                <div v-for="run in sist2Status.history" :key="run.id" class="run-row">
                  <div class="run-head" @click="expandedRunID = expandedRunID === run.id ? null : run.id">
                    <span class="badge" :class="run.status === 'success' ? 'badge-ok' : run.status === 'running' ? 'badge-source' : 'badge-off'">
                      {{ statusLabel(run.status) }}
                    </span>
                    <span class="run-summary">{{ run.summary || '执行中' }}</span>
                    <span class="hint-text">
                      {{ run.trigger === 'schedule' ? '定时' : '手动' }} · {{ formatTime(run.started_at) }} · 耗时 {{ formatDuration(run.started_at, run.finished_at) }}
                    </span>
                  </div>
                  <pre v-if="expandedRunID === run.id && run.log_tail" class="log-box mt-1">{{ run.log_tail }}</pre>
                </div>
              </div>
            </template>
          </div>
        </div>
      </div>
    </aside>
  </div>
</template>
