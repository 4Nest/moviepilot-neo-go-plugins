export interface PluginPanelProps {
  pluginId: string
  sdk: any
}

export interface StyleSpec {
  id: string
  base_id: string
  number: number
  name: string
  subtitle: string
  description: string
  aspect: string
  slots: number
  supports_animation: boolean
  default_animated: boolean
}

export interface ItemRef {
  id: string
  name?: string
}

export interface LibraryOverride {
  title?: string
  subtitle?: string
  title_color?: string
  color_hex?: string
  style_id?: string
  sort_by?: string
  bg_color?: string
  locked?: boolean
  custom_dir?: string
  rotate_styles?: number[]
  pinned_items?: ItemRef[]
  excluded_items?: ItemRef[]
}

export interface WorkshopConfig {
  enabled: boolean
  transfer_monitor: boolean
  notify: boolean
  cron: string
  rotate_style: boolean
  rotate_cron: string
  rotate_styles: number[]
  delay: number
  selected_servers: string[]
  include_libraries: string[]
  sort_by: string
  use_primary: string

  cover_style: string
  cover_style_base: string
  cover_style_variant: string

  resolution: string
  blur_size: number
  color_ratio: number
  bg_color_mode: string
  custom_bg_color: string

  title_scale: number
  zh_font_preset: string
  en_font_preset: string
  zh_font_custom: string
  en_font_custom: string
  zh_font_size: number
  en_font_size: number
  zh_font_offset: number
  title_spacing: number
  en_line_spacing: number
  zh_letter_spacing: number
  en_letter_spacing: number

  animation_duration: number
  animation_fps: number
  animation_resolution: string
  animation_format: string
  animation_reduce_colors: string
  animation_image_count: number

  save_recent_covers: boolean
  covers_history_limit_per_library: number
  covers_page_history_limit: number
  max_cache_mb: number
  custom_dir: string

  library_overrides: Record<string, LibraryOverride>
  [key: string]: unknown
}

export interface MediaServerSummary {
  id: string
  name: string
  type?: string
  enabled?: boolean
}

export interface LibraryView {
  key: string
  server_id: string
  server_name: string
  server_type: string
  library_id: string
  name: string
  collection_type: string
  effective_style: string
  effective_animated: boolean
  custom_style: string
  locked: boolean
  title: string
  subtitle: string
  title_color: string
  latest_cover_file: string
  last_status: string
  last_error: string
  last_updated: string
  material_count: number
  override: LibraryOverride
}

export interface HistoryEntry {
  file: string
  library_key: string
  library_name: string
  style: string
  size_bytes: number
  created_at: string
  animated: boolean
  width: number
  height: number
}

export interface FontOption {
  id?: string
  name?: string
  label?: string
  path?: string
}

export interface FontInventory {
  zh?: Array<FontOption | string>
  en?: Array<FontOption | string>
  uploaded?: Array<FontOption | string>
  builtin?: Array<FontOption | string>
}

export interface EngineCapabilities {
  has_ffmpeg: boolean
  supports_gif: boolean
  supports_webp: boolean
  ffmpeg_path: string
}

export interface HostCapabilities {
  core_version?: string
  mediaserver_library_media: boolean
  mediaserver_artwork_write: boolean
  media_exists_libraries: boolean
  event_media_scraped_details: boolean
  ui_directory_picker: boolean
}

export interface CacheStats {
  total_bytes: number
  total_mb: number
  max_cache_mb: number
  cover_count: number
  material_count: number
  font_count: number
}

export interface TaskState {
  running: boolean
  done: number
  total: number
  current: string
  library: string
  message: string
  last_error: string
  warnings: string[]
}

export interface WorkshopState {
  config: WorkshopConfig
  styles: StyleSpec[]
  servers: MediaServerSummary[]
  libraries: LibraryView[]
  history: HistoryEntry[]
  fonts: FontInventory
  capabilities: EngineCapabilities
  hostCapabilities: HostCapabilities
  discoveryError: string
  cache: CacheStats
  task: TaskState
  builtinSubtitles: Record<string, string>
}

export interface LibraryItemsPage {
  items: LibraryItem[]
  total: number
  start: number
  limit: number
  sort_by?: string
}

export interface LibraryItem {
  id: string
  name: string
  type?: string
  year?: number
  has_primary?: boolean
  primary_tag?: string
  backdrop_tag?: string
  pinned?: boolean
  excluded?: boolean
}

export interface LivePreviewResult {
  content_type: string
  data_base64: string
  width: number
  height: number
}

export interface DirectoryPickerRoot {
  path: string
  name: string
  storage: string
}

export interface DirectoryPickerEntry {
  name: string
  path: string
  type?: string
  is_dir?: boolean
}

export interface DirectoryPickerListResult {
  plugin_id: string
  storage: string
  scope: string
  path: string
  roots: DirectoryPickerRoot[]
  entries: DirectoryPickerEntry[]
}
