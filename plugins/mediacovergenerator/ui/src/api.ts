import { DEFAULT_CONFIG, DEFAULT_STYLES, isAnimatedStyle, SIGN_TTL_MS } from './constants'
import type {
  DirectoryPickerListResult,
  HistoryEntry,
  HostCapabilities,
  LibraryItem,
  LibraryItemsPage,
  LibraryView,
  LivePreviewResult,
  TaskState,
  WorkshopConfig,
  WorkshopState,
} from './types'

const MAX_SIGNED_CACHE_ENTRIES = 256

function numOr(val: unknown, fallback: number): number {
  if (val === null || val === undefined || val === '') return fallback
  const n = Number(val)
  return Number.isFinite(n) ? n : fallback
}

interface SignedCacheEntry {
  url: string
  exp: number
  promise?: Promise<string>
}

export interface ProxyApiResponse<T = unknown> {
  success?: boolean
  message?: string
  data?: T
  detail?: string
  error?: string
}

function cleanRelPath(path: string): string {
  return String(path || '').replace(/^\/+/, '')
}

function unwrapProxyResponse<T>(res: unknown): { data: T; message: string } {
  if (!res || typeof res !== 'object') {
    return { data: res as T, message: '' }
  }
  const obj = res as ProxyApiResponse<T>
  if (obj.success === false) {
    throw new Error(obj.message || obj.detail || obj.error || '请求失败')
  }
  const data = obj.data !== undefined ? obj.data : (res as T)
  return { data, message: obj.message || '' }
}

export function normalizeTask(raw: any): TaskState {
  const t = raw || {}
  const warnings = Array.isArray(t.warnings)
    ? t.warnings.map((w: any) => String(w || '').trim()).filter(Boolean)
    : []
  return {
    running: Boolean(t.running),
    done: Number(t.done ?? t.completed ?? 0),
    total: Number(t.total ?? 0),
    current: String(t.current || t.stage || ''),
    library: String(t.library || t.current_library || ''),
    message: String(t.message || ''),
    last_error: String(t.last_error || ''),
    warnings,
  }
}

export function normalizeLibrary(lib: any, cfg: WorkshopConfig): LibraryView {
  const key = lib.key || `${lib.server_id || ''}::${lib.library_id || lib.id || ''}`
  const rawOverride = lib.override || cfg?.library_overrides?.[key] || {}
  const rawTitleColor = String(rawOverride.title_color || rawOverride.color_hex || '')
  const lastStatusObj = typeof lib.last_status === 'object' && lib.last_status ? lib.last_status : null
  const statusStr =
    typeof lib.last_status === 'string'
      ? lib.last_status
      : lastStatusObj
        ? lastStatusObj.ok
          ? 'ok'
          : 'error'
        : ''
  const effectiveStyle = lib.effective_style || cfg.cover_style || 'animated_1'
  return {
    key,
    server_id: lib.server_id || '',
    server_name: lib.server_name || lib.server_id || 'MediaServer',
    server_type: lib.server_type || lib.type || '',
    library_id: lib.library_id || lib.id || '',
    name: lib.name || key,
    collection_type: lib.collection_type || '',
    effective_style: effectiveStyle,
    effective_animated: lib.effective_animated ?? isAnimatedStyle(effectiveStyle),
    custom_style: lib.custom_style || '',
    locked: Boolean(lib.locked ?? rawOverride.locked),
    title: String(lib.title ?? rawOverride.title ?? ''),
    subtitle: String(lib.subtitle ?? rawOverride.subtitle ?? ''),
    title_color: String(lib.title_color ?? rawTitleColor),
    latest_cover_file: lib.latest_cover_file || lib.current_cover_file || lastStatusObj?.file || '',
    last_status: statusStr,
    last_error: lib.last_error || lastStatusObj?.message || '',
    last_updated: lib.last_updated || lastStatusObj?.time || '',
    material_count: Number(lib.material_count ?? 0),
    override: {
      style_id: String(rawOverride.style_id ?? lib.custom_style ?? ''),
      title: String(rawOverride.title ?? ''),
      subtitle: String(rawOverride.subtitle ?? ''),
      title_color: rawTitleColor,
      color_hex: rawTitleColor,
      sort_by: String(rawOverride.sort_by || ''),
      bg_color: String(rawOverride.bg_color || ''),
      locked: Boolean(rawOverride.locked ?? lib.locked),
      custom_dir: String(rawOverride.custom_dir || ''),
      rotate_styles: Array.isArray(rawOverride.rotate_styles) ? rawOverride.rotate_styles.map(Number) : [],
      pinned_items: Array.isArray(rawOverride.pinned_items) ? rawOverride.pinned_items : [],
      excluded_items: Array.isArray(rawOverride.excluded_items) ? rawOverride.excluded_items : [],
    },
  }
}

export function normalizeHistoryItem(item: any): HistoryEntry {
  const file = item.file || item.filename || ''
  const ext = String(file).toLowerCase()
  const animated = item.animated ?? (ext.endsWith('.gif') || ext.endsWith('.webp'))
  return {
    file,
    library_key: item.library_key || item.library || '',
    library_name: item.library_name || item.library || file,
    style: item.style || item.style_id || '',
    size_bytes: Number(item.size_bytes ?? item.size ?? 0),
    created_at: item.created_at || item.time || item.mod_time || '',
    animated: Boolean(animated),
    width: Number(item.width ?? 0),
    height: Number(item.height ?? 0),
  }
}

export function normalizeState(raw: any): WorkshopState {
  const data = raw || {}
  const rawCfg = data.config || {}
  const config: WorkshopConfig = {
    ...DEFAULT_CONFIG,
    ...rawCfg,
    blur_size: numOr(rawCfg.blur_size, DEFAULT_CONFIG.blur_size),
    color_ratio: numOr(rawCfg.color_ratio, DEFAULT_CONFIG.color_ratio),
    title_scale: numOr(rawCfg.title_scale, DEFAULT_CONFIG.title_scale),
    delay: numOr(rawCfg.delay, DEFAULT_CONFIG.delay),
    zh_font_size: numOr(rawCfg.zh_font_size, DEFAULT_CONFIG.zh_font_size),
    en_font_size: numOr(rawCfg.en_font_size, DEFAULT_CONFIG.en_font_size),
    zh_font_offset: numOr(rawCfg.zh_font_offset, DEFAULT_CONFIG.zh_font_offset),
    title_spacing: numOr(rawCfg.title_spacing, DEFAULT_CONFIG.title_spacing),
    en_line_spacing: numOr(rawCfg.en_line_spacing, DEFAULT_CONFIG.en_line_spacing),
    zh_letter_spacing: numOr(rawCfg.zh_letter_spacing, DEFAULT_CONFIG.zh_letter_spacing),
    en_letter_spacing: numOr(rawCfg.en_letter_spacing, DEFAULT_CONFIG.en_letter_spacing),
    animation_duration: numOr(rawCfg.animation_duration, DEFAULT_CONFIG.animation_duration),
    animation_fps: numOr(rawCfg.animation_fps, DEFAULT_CONFIG.animation_fps),
    animation_image_count: numOr(rawCfg.animation_image_count, DEFAULT_CONFIG.animation_image_count),
    covers_history_limit_per_library: numOr(
      rawCfg.covers_history_limit_per_library,
      DEFAULT_CONFIG.covers_history_limit_per_library,
    ),
    covers_page_history_limit: numOr(rawCfg.covers_page_history_limit, DEFAULT_CONFIG.covers_page_history_limit),
    max_cache_mb: numOr(rawCfg.max_cache_mb, DEFAULT_CONFIG.max_cache_mb),
    rotate_styles: Array.isArray(rawCfg.rotate_styles)
      ? rawCfg.rotate_styles.map(Number)
      : [...DEFAULT_CONFIG.rotate_styles],
    selected_servers: Array.isArray(rawCfg.selected_servers) ? rawCfg.selected_servers : [],
    include_libraries: Array.isArray(rawCfg.include_libraries) ? rawCfg.include_libraries : [],
    library_overrides: rawCfg.library_overrides || {},
  }

  const styles =
    Array.isArray(data.styles) && data.styles.length > 0
      ? data.styles.map((s: any, idx: number) => ({
          ...(DEFAULT_STYLES[idx] || DEFAULT_STYLES[0]),
          ...s,
          number: Number(s.number ?? idx + 1),
          base_id: s.base_id || `static_${s.number ?? idx + 1}`,
        }))
      : [...DEFAULT_STYLES]

  const servers = Array.isArray(data.servers) ? data.servers : []
  const libraries = Array.isArray(data.libraries) ? data.libraries.map((l: any) => normalizeLibrary(l, config)) : []
  const rawHistory = Array.isArray(data.history)
    ? data.history
    : Array.isArray(data.saved_covers)
      ? data.saved_covers
      : []
  const history = rawHistory.map(normalizeHistoryItem)
  const fonts = data.fonts || { zh: [], en: [], uploaded: [], builtin: [] }
  const builtinSubtitles = data.builtin_subtitles || {}
  const capabilities = {
    has_ffmpeg: Boolean(data.capabilities?.has_ffmpeg),
    supports_gif: Boolean(data.capabilities?.supports_gif),
    supports_webp: Boolean(data.capabilities?.supports_webp),
    ffmpeg_path: String(data.capabilities?.ffmpeg_path || ''),
  }
  const rawHostCaps =
    data.host_capabilities && typeof data.host_capabilities === 'object' ? data.host_capabilities : null
  const hostCapabilities: HostCapabilities = {
    core_version: String(rawHostCaps?.core_version || ''),
    mediaserver_library_media: rawHostCaps ? rawHostCaps.mediaserver_library_media !== false : true,
    mediaserver_artwork_write: rawHostCaps ? rawHostCaps.mediaserver_artwork_write !== false : true,
    media_exists_libraries: rawHostCaps ? rawHostCaps.media_exists_libraries !== false : true,
    event_media_scraped_details: rawHostCaps ? rawHostCaps.event_media_scraped_details !== false : true,
    ui_directory_picker: rawHostCaps
      ? rawHostCaps.ui_directory_picker !== false && rawHostCaps['ui.directory_picker.v1'] !== false
      : true,
  }
  const discoveryError = String(data.discovery_error || '')
  const rawCache = data.cache || data.storage || {}
  const totalBytes = Number(rawCache.total_bytes ?? rawCache.cache_bytes ?? 0)
  const cache = {
    total_bytes: totalBytes,
    total_mb: Number(rawCache.total_mb ?? totalBytes / (1024 * 1024)),
    max_cache_mb: Number(rawCache.max_cache_mb ?? config.max_cache_mb ?? 256),
    cover_count: Number(rawCache.cover_count ?? history.length),
    material_count: Number(rawCache.material_count ?? 0),
    font_count: Number(rawCache.font_count ?? (fonts.uploaded?.length || 0)),
  }
  const task = normalizeTask(data.task)

  return {
    config,
    styles,
    servers,
    libraries,
    history,
    fonts,
    capabilities,
    hostCapabilities,
    discoveryError,
    cache,
    task,
    builtinSubtitles,
  }
}

export function createWorkshopClient(pluginId: string, api: any) {
  const encodedId = encodeURIComponent(pluginId)
  const proxyPrefix = `plugin/proxy/${encodedId}`
  const signedCache = new Map<string, SignedCacheEntry>()

  async function proxyGet<T>(relPath: string, params?: Record<string, string | number | boolean | undefined>) {
    const target = `${proxyPrefix}/${cleanRelPath(relPath)}`
    const res = await api.get(target, params)
    return unwrapProxyResponse<T>(res)
  }

  async function proxyPost<T>(relPath: string, body?: unknown) {
    const target = `${proxyPrefix}/${cleanRelPath(relPath)}`
    const res = await api.post(target, body ?? {})
    return unwrapProxyResponse<T>(res)
  }

  function pruneSignedCache(now: number) {
    for (const [k, entry] of signedCache.entries()) {
      if (!entry.promise && entry.exp > 0 && entry.exp <= now) {
        signedCache.delete(k)
      }
    }
    while (signedCache.size >= MAX_SIGNED_CACHE_ENTRIES) {
      const oldestKey = signedCache.keys().next().value
      if (oldestKey === undefined) break
      signedCache.delete(oldestKey)
    }
  }

  async function getSignedUrl(rawPath: string, forceRefresh = false): Promise<string> {
    const rel = cleanRelPath(rawPath)
    const now = Date.now()
    const cached = signedCache.get(rel)
    if (!forceRefresh && cached) {
      if (cached.url && cached.exp > now) return cached.url
      if (cached.promise) return cached.promise
    }
    if (forceRefresh) {
      signedCache.delete(rel)
    }
    pruneSignedCache(now)

    const fallbackUrl = `/api/v1/${proxyPrefix}/${rel}`
    const promise = Promise.resolve()
      .then(async () => {
        const res = await api.post('plugin/proxy-sign', {
          plugin_id: pluginId,
          path: rel,
        })
        const payload = res && typeof res === 'object' && 'data' in res && res.data ? res.data : res
        let resolved = ''
        if (payload && typeof payload.url === 'string' && payload.url.trim()) {
          resolved = payload.url.trim()
        } else if (payload && typeof payload.signed_url === 'string' && payload.signed_url.trim()) {
          resolved = payload.signed_url.trim()
        } else if (payload && typeof payload.sig === 'string' && payload.sig.trim()) {
          const sep = fallbackUrl.includes('?') ? '&' : '?'
          resolved = `${fallbackUrl}${sep}sig=${encodeURIComponent(payload.sig.trim())}`
        } else {
          resolved = fallbackUrl
        }
        pruneSignedCache(Date.now())
        signedCache.set(rel, { url: resolved, exp: Date.now() + SIGN_TTL_MS })
        return resolved
      })
      .catch(() => {
        if (signedCache.get(rel)?.promise === promise) {
          signedCache.delete(rel)
        }
        return fallbackUrl
      })

    signedCache.set(rel, { url: '', exp: 0, promise })
    return promise
  }

  function clearSignedCache() {
    signedCache.clear()
  }

  return {
    getSignedUrl,
    clearSignedCache,

    async getState(): Promise<WorkshopState> {
      const { data } = await proxyGet<any>('state')
      return normalizeState(data)
    },

    async getTaskState(): Promise<TaskState> {
      const { data } = await proxyGet<any>('task_state')
      return normalizeTask(data)
    },

    async saveConfig(patch: Partial<WorkshopConfig>) {
      return proxyPost<WorkshopConfig>('config', patch)
    },

    async generateNow(libraryKey = '', force = false) {
      const body = libraryKey
        ? { library_key: libraryKey, library: libraryKey, force }
        : { force }
      const res = await proxyPost<any>('generate_now', body)
      return { ...res, data: normalizeTask(res.data) }
    },

    async stopTask() {
      const res = await proxyPost<any>('stop_task', {})
      return { ...res, data: normalizeTask(res.data) }
    },

    async setStyle(styleId: string, animated: boolean, libraryKey = '') {
      return proxyPost<WorkshopConfig>('set_style', {
        style_id: styleId,
        style: styleId,
        animated,
        library_key: libraryKey,
        library: libraryKey,
      })
    },

    async clearLibraryStyle(libraryKey: string) {
      return proxyPost<WorkshopConfig>('clear_library_style', {
        library_key: libraryKey,
        library: libraryKey,
      })
    },

    async assignStyles(animated: boolean, generate: boolean) {
      return proxyPost<{ config: WorkshopConfig; task: TaskState }>('assign_styles', {
        animated,
        generate,
      })
    },

    async rotateStyles(generate: boolean) {
      return proxyPost<{ rotated: Record<string, string>; task: TaskState }>('rotate_styles', {
        generate,
      })
    },

    async saveLibraryOverride(libraryKey: string, override: Record<string, unknown>) {
      return proxyPost<WorkshopConfig>('library_override', {
        library_key: libraryKey,
        library: libraryKey,
        ...override,
        override,
      })
    },

    async listLibraryItems(
      serverId: string,
      libraryId: string,
      query: string,
      opts?: { start?: number; limit?: number; sortBy?: string; collectionType?: string },
    ): Promise<LibraryItemsPage> {
      const start = Math.max(0, Number(opts?.start ?? 0))
      const limit = Math.max(1, Number(opts?.limit ?? 60))
      const { data } = await proxyGet<any>('library_items', {
        server_id: serverId,
        library_id: libraryId,
        q: query,
        start,
        limit,
        sort_by: opts?.sortBy || undefined,
        collection_type: opts?.collectionType || undefined,
      })
      const items: LibraryItem[] = Array.isArray(data?.items)
        ? data.items
        : Array.isArray(data)
          ? data
          : []
      const rawTotal = Number(data?.total ?? items.length)
      return {
        items,
        total: Number.isFinite(rawTotal) ? Math.max(rawTotal, start + items.length) : start + items.length,
        start,
        limit,
        sort_by: typeof data?.sort_by === 'string' ? data.sort_by : undefined,
      }
    },

    async applySavedCover(file: string, libraryKey: string) {
      return proxyPost<{ file: string }>('apply_saved_cover', {
        file,
        library_key: libraryKey,
        library: libraryKey,
      })
    },

    async deleteSavedCover(file: string) {
      return proxyPost<{ deleted: string }>('delete_saved_cover', { file })
    },

    async uploadMaterial(libraryKey: string, filename: string, dataBase64: string) {
      return proxyPost<{ library_key: string; filename: string; count: number }>('upload_material', {
        library_key: libraryKey,
        library: libraryKey,
        filename,
        data_base64: dataBase64,
      })
    },

    async uploadFont(filename: string, dataBase64: string) {
      return proxyPost<any>('upload_font', {
        filename,
        data_base64: dataBase64,
      })
    },

    async renderLivePreview(payload: Record<string, unknown>): Promise<LivePreviewResult> {
      const { data } = await proxyPost<LivePreviewResult>('live_preview', payload)
      return data
    },

    async cleanCache(scope: 'history' | 'materials' | 'all') {
      return proxyPost<{ removed: number }>('clean_cache', { scope, confirmed: true })
    },

    async exportPreset() {
      const { data } = await proxyGet<any>('export_preset')
      return data?.preset ?? data
    },

    async importPreset(preset: unknown, merge: boolean) {
      return proxyPost<WorkshopConfig>('import_preset', { preset, merge })
    },

    async listConfiguredDirectory(path = '/'): Promise<DirectoryPickerListResult> {
      const res = await api.post(
        'plugin/directory-picker/list',
        {
          plugin_id: pluginId,
          storage: 'local',
          scope: 'configured_roots',
          path,
        },
        { skipForbiddenToast: true },
      )
      const { data } = unwrapProxyResponse<any>(res)
      return {
        plugin_id: data?.plugin_id || pluginId,
        storage: data?.storage || 'local',
        scope: data?.scope || 'configured_roots',
        path: data?.path || path,
        roots: Array.isArray(data?.roots) ? data.roots : [],
        entries: Array.isArray(data?.entries) ? data.entries : [],
      }
    },

    async confirmConfiguredDirectory(path: string): Promise<string> {
      const res = await api.post(
        'plugin/directory-picker/confirm',
        {
          plugin_id: pluginId,
          storage: 'local',
          scope: 'configured_roots',
          path,
        },
        { skipForbiddenToast: true },
      )
      const { data } = unwrapProxyResponse<any>(res)
      if (!data?.path) throw new Error('宿主未返回合法的目录路径')
      return String(data.path)
    },
  }
}

export type WorkshopClient = ReturnType<typeof createWorkshopClient>
