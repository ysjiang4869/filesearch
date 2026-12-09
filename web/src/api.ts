import type {
  CacheStats,
  Capabilities,
  DirectorySettings,
  HistoryItem,
  OptionItem,
  Preset,
  RootInfo,
  SearchHit,
  SearchRequest,
  SettingsResponse,
  Sist2Status,
  TreeNode,
} from './types'

async function reqJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init)
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const data = await res.json()
      if (data?.error) msg = data.error
    } catch {
      // ignore
    }
    throw new Error(msg)
  }
  return res.json()
}

export const api = {
  capabilities: () => reqJSON<Capabilities>('/api/capabilities'),
  roots: () => reqJSON<{ roots: RootInfo[]; smb_host: string }>('/api/roots'),
  tree: (path: string) =>
    reqJSON<{ path: string; nodes: TreeNode[] }>(`/api/tree?path=${encodeURIComponent(path)}`),
  filterOptions: (id: string) =>
    reqJSON<{ options: OptionItem[] }>(`/api/filters/${encodeURIComponent(id)}/options`),
  presets: () => reqJSON<{ presets: Preset[] }>('/api/presets'),
  savePreset: (p: { name: string; description: string; query: SearchRequest }) =>
    reqJSON<Preset>('/api/presets', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(p),
    }),
  deletePreset: (id: string) =>
    reqJSON<{ status: string }>(`/api/presets/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  history: () => reqJSON<{ history: HistoryItem[] }>('/api/history'),
  clearHistory: () => reqJSON<{ status: string }>('/api/history', { method: 'DELETE' }),
  cacheStats: () => reqJSON<CacheStats>('/api/cache'),
  clearCache: () => reqJSON<{ status: string }>('/api/cache', { method: 'DELETE' }),
  settings: () => reqJSON<SettingsResponse>('/api/settings'),
  saveDirectorySettings: (payload: DirectorySettings) =>
    reqJSON<{ directories: DirectorySettings; roots: RootInfo[] }>('/api/settings/directories', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  savePluginSettings: (id: string, values: Record<string, unknown>) =>
    reqJSON<{ id: string; values: Record<string, unknown> }>(
      `/api/settings/plugins/${encodeURIComponent(id)}`,
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(values),
      },
    ),
  sist2Status: () => reqJSON<Sist2Status>('/api/plugins/sist2/status'),
  sist2Run: (shares?: string[]) =>
    reqJSON<{ status: string; state: Sist2Status }>('/api/plugins/sist2/run', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(shares && shares.length ? { shares } : {}),
    }),
  sist2Stop: () =>
    reqJSON<{ stopped: boolean; state: Sist2Status }>('/api/plugins/sist2/stop', {
      method: 'POST',
    }),
  previewJSON: (path: string) =>
    reqJSON<{ kind: string; name: string; size: number; truncated: boolean; content: string }>(
      `/api/files/preview?format=json&path=${encodeURIComponent(path)}`,
    ),
  previewURL: (path: string) => `/api/files/preview?path=${encodeURIComponent(path)}`,
  downloadURL: (path: string) => `/api/files/download?path=${encodeURIComponent(path)}`,
}

export interface StreamHandlers {
  onStage?: (data: Record<string, unknown>) => void
  onProgress?: (data: Record<string, unknown>) => void
  onHit?: (hit: SearchHit) => void
  onSnapshot?: (hits: SearchHit[]) => void
  onDone?: (data: Record<string, unknown>) => void
  onError?: (msg: string) => void
}

export async function searchStream(
  req: SearchRequest,
  handlers: StreamHandlers,
  signal: AbortSignal,
): Promise<void> {
  const res = await fetch('/api/search/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req),
    signal,
  })
  if (!res.ok || !res.body) {
    let msg = `搜索失败 (HTTP ${res.status})`
    try {
      const data = await res.json()
      if (data?.error) msg = data.error
    } catch {
      // ignore
    }
    throw new Error(msg)
  }

  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''

  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })

    let idx: number
    while ((idx = buffer.indexOf('\n\n')) !== -1) {
      const rawBlock = buffer.slice(0, idx)
      buffer = buffer.slice(idx + 2)
      dispatchSSEBlock(rawBlock, handlers)
    }
  }
  if (buffer.trim()) {
    dispatchSSEBlock(buffer, handlers)
  }
}

function dispatchSSEBlock(block: string, handlers: StreamHandlers) {
  let evType = 'message'
  const dataLines: string[] = []
  for (const line of block.split('\n')) {
    if (line.startsWith('event:')) {
      evType = line.slice(6).trim()
    } else if (line.startsWith('data:')) {
      dataLines.push(line.slice(5).trim())
    }
  }
  if (!dataLines.length) return
  try {
    const payload = JSON.parse(dataLines.join('\n'))
    switch (evType) {
      case 'stage':
        handlers.onStage?.(payload)
        break
      case 'progress':
        handlers.onProgress?.(payload)
        break
      case 'hit':
        handlers.onHit?.(payload as SearchHit)
        break
      case 'snapshot':
        handlers.onSnapshot?.(payload as SearchHit[])
        break
      case 'done':
        handlers.onDone?.(payload)
        break
      case 'error':
        handlers.onError?.(payload?.message || '未知错误')
        break
    }
  } catch {
    // ignore malformed frame
  }
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes < 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`
}
