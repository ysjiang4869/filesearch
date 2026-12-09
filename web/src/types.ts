export interface OptionItem {
  value: string | number
  label: string
  count?: number
  group?: string
}

export interface FieldSchema {
  key: string
  label: string
  description?: string
  widget: string
  placeholder?: string
  default_value?: unknown
  options?: OptionItem[]
  modes?: OptionItem[]
  min?: number
  max?: number
}

export interface SortOption {
  value: string
  label: string
}

export interface ProviderHealth {
  available: boolean
  message?: string
}

export interface ProviderCapability {
  id: string
  name: string
  description: string
  order: number
  health: ProviderHealth
  filter_ids: string[]
  sorts: SortOption[]
  query: { regex: boolean; case_sensitive: boolean; hint: string }
  option_schema?: FieldSchema[]
}

export interface FilterCapability {
  id: string
  label: string
  group: string
  order: number
  stages: string[]
  applicable_providers: string[]
  schema: FieldSchema
  has_dynamic_options: boolean
}

export interface ExtractorCapability {
  id: string
  name: string
  priority: number
  needs_ocr: boolean
  extensions: string[]
  available: boolean
}

export interface Capabilities {
  providers: ProviderCapability[]
  filters: FilterCapability[]
  extractors: ExtractorCapability[]
}

export interface RootInfo {
  name: string
  label: string
  logical_path: string
}

export interface TreeNode {
  name: string
  logical_path: string
  has_children: boolean
}

export interface Badge {
  type: string
  label: string
}

export interface Snippet {
  source: string
  location?: string
  text: string
  highlights?: [number, number][]
}

export interface SearchHit {
  id: string
  rel_path: string
  name: string
  dir: string
  ext: string
  size: number
  mtime: number
  display_time: string
  display_time_label: string
  sources: string[]
  source_labels?: Record<string,string>
  score: number
  preview_kind: string
  badges?: Badge[]
  snippets?: Snippet[]
  metadata?: Record<string, unknown>
  smb_path?: string
}

export interface SearchRequest {
  provider: string
  roots: string[]
  query: string
  regex: boolean
  case_sensitive: boolean
  filters: Record<string, unknown>
  options: Record<string, unknown>
  sort_by: string
  sort_order: 'asc' | 'desc'
  limit: number
}

export interface Preset {
  id: string
  name: string
  description: string
  query: SearchRequest
  created_at: number
  updated_at: number
}

export interface HistoryItem {
  id: number
  provider_id: string
  query_text: string
  query: SearchRequest
  result_count: number
  elapsed_ms: number
  created_at: number
}

export interface CacheStats {
  doc_entries: number
  ocr_entries: number
  total_bytes: number
  max_bytes: number
  preset_count: number
  history_count: number
}

export interface DirectoryRootSetting {
  name: string
  label: string
  logical_path: string
  enabled: boolean
  mounted: boolean
}

export interface DirectorySettings {
  roots: DirectoryRootSetting[]
  ignore_names: string[]
}

export interface PluginSettingsDescriptor {
  id: string
  name: string
  description: string
  order: number
  schema: FieldSchema[]
  values: Record<string, unknown>
}

export interface SettingsResponse {
  directories: DirectorySettings
  plugins: PluginSettingsDescriptor[]
}

export interface Sist2ScheduleConfig {
  enabled: boolean
  mode: 'weekly' | 'daily' | 'cron'
  weekday: number
  time: string
  cron: string
}

export interface Sist2SharePolicy {
  share: string
  mode: 'off' | 'fast' | 'full' | 'ocr'
  exclude_dirs: string[]
}

export interface Sist2IndexFileInfo {
  share: string
  file_name: string
  exists: boolean
  size_bytes: number
  updated_at: number
}

export interface Sist2ActiveJob {
  running: boolean
  run_id?: number
  trigger?: string
  phase?: string
  current_share?: string
  completed_shares: number
  total_shares: number
  started_at?: number
  log_lines?: string[]
}

export interface TaskRun {
  id: number
  plugin_id: string
  trigger: string
  status: string
  summary: string
  log_tail: string
  started_at: number
  finished_at: number
}

export interface Sist2Status {
  managed: boolean
  web_running: boolean
  web_error?: string
  next_run_at?: number
  search_db_bytes: number
  search_db_updated_at: number
  index_files: Sist2IndexFileInfo[]
  active_job: Sist2ActiveJob
  history: TaskRun[]
}
