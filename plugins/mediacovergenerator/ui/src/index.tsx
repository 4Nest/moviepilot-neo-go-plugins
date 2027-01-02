import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createWorkshopClient } from './api'
import { HistoryLightboxModal } from './components/HistoryLightboxModal'
import { LibraryCustomizeModal } from './components/LibraryCustomizeModal'
import { PresetModal } from './components/PresetModal'
import { SettingsTab } from './components/SettingsTab'
import { SignedImage } from './components/SignedImage'
import {
  ASPECT_LABELS,
  DEFAULT_CONFIG,
  DEFAULT_STYLES,
  deepClone,
  formatBytes,
  formatTime,
  isAnimatedStyle,
  parseStyleNumber,
  styleIdFor,
  styleLabelById,
} from './constants'
import type {
  HistoryEntry,
  LibraryView,
  PluginPanelProps,
  WorkshopConfig,
  WorkshopState,
} from './types'

type WorkshopTab = 'gallery' | 'libraries' | 'history' | 'settings'

interface BatchConfirmState {
  kind: 'assign' | 'rotate'
  generateAfter: boolean
}

const INITIAL_STATE: WorkshopState = {
  config: deepClone(DEFAULT_CONFIG),
  styles: [...DEFAULT_STYLES],
  servers: [],
  libraries: [],
  history: [],
  fonts: { zh: [], en: [], uploaded: [], builtin: [] },
  capabilities: { has_ffmpeg: false, supports_gif: false, supports_webp: false, ffmpeg_path: '' },
  hostCapabilities: {
    core_version: '',
    mediaserver_library_media: true,
    mediaserver_artwork_write: true,
    media_exists_libraries: true,
    event_media_scraped_details: true,
    ui_directory_picker: true,
  },
  discoveryError: '',
  cache: { total_bytes: 0, total_mb: 0, max_cache_mb: 256, cover_count: 0, material_count: 0, font_count: 0 },
  task: { running: false, done: 0, total: 0, current: '', library: '', message: '', last_error: '', warnings: [] },
  builtinSubtitles: {},
}

export default function MediaCoverGeneratorPanel({
  pluginId = 'MediaCoverGenerator',
  sdk,
}: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    SectionHeader,
    SegmentedControl,
    InlineNote,
    EmptyState,
    Button,
    Badge,
    SearchInput,
    Select,
    Switch,
    ConfirmDialog,
    Skeleton,
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
  } = ui

  // 兼容旧宿主未导出新原语时的同构安全回退
  const MetricTile =
    ui.MetricTile ||
    (({ label, value, hint, tone = 'neutral', icon, className = '' }: any) => {
      const toneCls: Record<string, string> = {
        neutral: 'text-[var(--fg-primary)]',
        accent: 'text-[var(--accent-text)]',
        info: 'text-[var(--status-info)]',
        ok: 'text-[var(--status-ok)]',
        warn: 'text-[var(--status-warn)]',
        err: 'text-[var(--status-err)]',
      }
      return (
        <Surface padding="sm" className={`min-w-0 ${className}`}>
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-[var(--fg-muted)] truncate">{label}</span>
            {icon && <span className="text-[var(--fg-muted)] shrink-0">{icon}</span>}
          </div>
          <div
            className={`mt-1.5 text-lg font-semibold leading-7 tabular-nums truncate ${toneCls[tone] || toneCls.neutral}`}
          >
            {value}
          </div>
          {hint && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4 truncate">{hint}</div>}
        </Surface>
      )
    })

  const Well =
    ui.Well ||
    (({ padding = 'sm', interactive = false, className = '', children, ...rest }: any) => {
      const padCls: Record<string, string> = {
        none: 'p-0',
        xs: 'p-2',
        sm: 'p-3',
        md: 'p-4',
        lg: 'p-5',
      }
      return (
        <div className={`${interactive ? 'mp-tile' : 'mp-well'} ${padCls[padding] || 'p-3'} ${className}`} {...rest}>
          {children}
        </div>
      )
    })

  const SettingRow =
    ui.SettingRow ||
    (({ title, description, control, disabled = false, className = '', ...rest }: any) => (
      <div
        className={`mp-well flex items-center justify-between gap-3 px-3.5 py-2.5 min-h-[44px] ${disabled ? 'opacity-60' : ''} ${className}`}
        {...rest}
      >
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
          {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
        </div>
        <div className="shrink-0 flex items-center gap-2">{control}</div>
      </div>
    ))

  const ChoiceChip =
    ui.ChoiceChip ||
    (({ selected = false, size = 'md', className = '', children, ...rest }: any) => (
      <button
        type="button"
        aria-pressed={selected}
        className={`mp-touch-target inline-flex items-center justify-center gap-1.5 rounded-lg border text-xs font-medium whitespace-nowrap transition-colors duration-150 cursor-pointer disabled:pointer-events-none disabled:opacity-50 ${
          size === 'sm' ? 'h-7 px-2.5' : 'h-8 px-3'
        } ${
          selected
            ? 'bg-[var(--accent-soft)] text-[var(--accent-text)] border-[color-mix(in_srgb,var(--accent-primary)_42%,transparent)]'
            : 'bg-[var(--tile-bg)] text-[var(--fg-secondary)] border-transparent hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)]'
        } ${className}`}
        {...rest}
      >
        {children}
      </button>
    ))

  const UnsavedChangesBar =
    ui.UnsavedChangesBar ||
    (({ visible, saving = false, onSave, onDiscard, saveText = '保存配置', discardText = '放弃修改' }: any) => {
      if (!visible) return null
      return (
        <div className="sticky bottom-4 z-[var(--z-dropdown)] mt-4 flex items-center justify-between gap-3 rounded-xl border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3.5 py-2.5">
          <p className="flex items-center gap-2 min-w-0 text-[13px] font-medium text-[var(--fg-primary)]">
            <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--status-warn)]" />
            <span className="truncate">有未保存的工坊设置更改</span>
          </p>
          <div className="flex items-center gap-2 shrink-0">
            <Button variant="ghost" size="sm" disabled={saving} onClick={onDiscard}>
              {discardText}
            </Button>
            <Button variant="primary" size="sm" loading={saving} onClick={() => void onSave()}>
              {saveText}
            </Button>
          </div>
        </div>
      )
    })

  const Slider =
    ui.Slider ||
    (({ value, onValueChange, min = 0, max = 100, step = 1, disabled = false, 'aria-label': ariaLabel }: any) => (
      <input
        type="range"
        value={value}
        min={min}
        max={max}
        step={step}
        disabled={disabled}
        aria-label={ariaLabel}
        onChange={e => onValueChange(Number(e.target.value))}
        className="w-full cursor-pointer"
      />
    ))

  const ProgressBar =
    ui.ProgressBar ||
    (({ value, tone = 'accent' }: any) => {
      const clamped = Math.max(0, Math.min(100, Number(value) || 0))
      const barCls =
        tone === 'warn'
          ? 'bg-[var(--status-warn)]'
          : tone === 'err'
            ? 'bg-[var(--status-err)]'
            : tone === 'ok'
              ? 'bg-[var(--status-ok)]'
              : 'bg-[var(--accent-primary)]'
      return (
        <div className="h-2 w-full overflow-hidden rounded-full bg-[var(--tile-bg)]">
          <div className={`h-full rounded-full transition-all ${barCls}`} style={{ width: `${clamped}%` }} />
        </div>
      )
    })

  const {
    Sparkles,
    Film,
    Clock,
    Settings,
    RefreshCw,
    Play,
    Pause,
    Lock,
    Edit3,
    Eye,
    HardDrive,
    Zap,
    RotateCcw,
    Check,
  } = lucide
  const LockOpenIcon = lucide.LockOpen || lucide.Lock
  const ShuffleIcon = lucide.Shuffle || lucide.RefreshCw

  const client = useMemo(() => createWorkshopClient(pluginId, api), [pluginId, api])

  const [state, setState] = useState<WorkshopState>(INITIAL_STATE)
  const [draft, setDraft] = useState<WorkshopConfig>(deepClone(DEFAULT_CONFIG))
  const [settingsDirty, setSettingsDirty] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [savingSettings, setSavingSettings] = useState(false)
  const [refreshNonce, setRefreshNonce] = useState(0)

  const [activeTab, setActiveTab] = useState<WorkshopTab>('gallery')
  const [galleryMode, setGalleryMode] = useState<'animated' | 'static'>('animated')
  const [galleryTargetLib, setGalleryTargetLib] = useState('')
  const [libSearch, setLibSearch] = useState('')
  const [libServerFilter, setLibServerFilter] = useState('')
  const [historyLibFilter, setHistoryLibFilter] = useState('')
  const [historySearch, setHistorySearch] = useState('')

  const [previewStyleId, setPreviewStyleId] = useState('static_1')
  const [previewTriggerNonce, setPreviewTriggerNonce] = useState(0)

  const [editingLibKey, setEditingLibKey] = useState<string | null>(null)
  const [lightboxItem, setLightboxItem] = useState<HistoryEntry | null>(null)
  const [presetMode, setPresetMode] = useState<'export' | 'import' | null>(null)
  const [presetExportJson, setPresetExportJson] = useState('')
  const [cleanCacheScope, setCleanCacheScope] = useState<'history' | 'materials' | 'all' | null>(null)
  const [cleaningCache, setCleaningCache] = useState(false)
  const [batchConfirm, setBatchConfirm] = useState<BatchConfirmState | null>(null)
  const [batchRunning, setBatchRunning] = useState(false)

  const settingsDirtyRef = useRef(settingsDirty)
  settingsDirtyRef.current = settingsDirty
  const dirtyKeysRef = useRef<Set<string>>(new Set())
  const draftBaseRef = useRef<WorkshopConfig>(deepClone(DEFAULT_CONFIG))
  const galleryTargetRef = useRef(galleryTargetLib)
  galleryTargetRef.current = galleryTargetLib
  const wasRunningRef = useRef(false)
  const initialSyncedRef = useRef(false)

  const loadState = useCallback(
    async ({ silent = false }: { silent?: boolean } = {}) => {
      if (!silent) setLoading(true)
      try {
        const next = await client.getState()
        setState(next)
        setLoadError('')
        draftBaseRef.current = deepClone(next.config)
        if (!settingsDirtyRef.current || dirtyKeysRef.current.size === 0) {
          dirtyKeysRef.current.clear()
          setDraft(deepClone(next.config))
        } else {
          // Keep user-edited keys intact while refreshing untouched server fields.
          setDraft(prev => {
            const merged = deepClone(next.config)
            for (const key of dirtyKeysRef.current) {
              if (key in prev) {
                merged[key] = deepClone(prev[key])
              }
            }
            return merged
          })
        }
        if (!initialSyncedRef.current) {
          initialSyncedRef.current = true
          if (!galleryTargetRef.current && next.config.cover_style) {
            setGalleryMode(isAnimatedStyle(next.config.cover_style) ? 'animated' : 'static')
            setPreviewStyleId(`static_${parseStyleNumber(next.config.cover_style, next.styles.length)}`)
          }
        }
      } catch (err: any) {
        const msg = err?.message || '加载动态封面工坊状态失败'
        setLoadError(msg)
        if (!silent) {
          toast?.error?.('加载状态失败', msg)
        }
      } finally {
        setLoading(false)
      }
    },
    [client, toast],
  )

  useEffect(() => {
    void loadState()
  }, [loadState])

  // Live task progress polling
  useEffect(() => {
    if (!state.task.running) {
      if (wasRunningRef.current) {
        wasRunningRef.current = false
        if (state.task.last_error) {
          toast?.warning?.('封面生成任务已结束', state.task.last_error)
        } else if (state.task.warnings.length > 0) {
          const warnCount = state.task.warnings.length
          const firstWarn = state.task.warnings[0]
          const warnDetail = warnCount > 1 ? `${firstWarn}（共 ${warnCount} 条警告）` : firstWarn
          toast?.warning?.(state.task.message || '封面生成任务已完成（存在告警）', warnDetail)
        } else {
          toast?.success?.(state.task.message || '封面生成任务已完成')
        }
        client.clearSignedCache()
        setRefreshNonce(n => n + 1)
        void loadState({ silent: true })
      }
      return
    }

    wasRunningRef.current = true
    const timer = window.setInterval(() => {
      client
        .getTaskState()
        .then(nextTask => {
          setState(prev => ({ ...prev, task: nextTask }))
        })
        .catch(() => {
          // Ignore transient poll errors
        })
    }, 1200)

    return () => window.clearInterval(timer)
  }, [state.task.running, state.task.last_error, state.task.message, state.task.warnings, client, toast, loadState])

  const handleRefreshAll = async () => {
    client.clearSignedCache()
    setRefreshNonce(n => n + 1)
    await loadState()
  }

  const handleTriggerGenerate = async (libraryKey = '') => {
    try {
      const res = await client.generateNow(libraryKey)
      toast?.info?.(res.message || (libraryKey ? '已启动单库封面生成' : '已启动全部封面生成'))
      setState(prev => ({ ...prev, task: { ...res.data, running: true } }))
    } catch (err: any) {
      toast?.error?.('启动生成失败', err?.message)
    }
  }

  const handleStopTask = async () => {
    try {
      const res = await client.stopTask()
      toast?.info?.(res.message || '已发送停止任务信号')
      setState(prev => ({ ...prev, task: res.data }))
    } catch (err: any) {
      toast?.error?.('停止任务失败', err?.message)
    }
  }

  const handleApplyStyle = async (styleId: string, animated: boolean, libraryKey = '') => {
    try {
      const res = await client.setStyle(styleId, animated, libraryKey)
      toast?.success?.(res.message || `已应用风格 ${styleLabelById(styleId, state.styles)}`)
      await loadState({ silent: true })
    } catch (err: any) {
      toast?.error?.('设置风格失败', err?.message)
    }
  }

  const handleClearLibraryStyle = async (libraryKey: string) => {
    try {
      const res = await client.clearLibraryStyle(libraryKey)
      toast?.success?.(res.message || '已恢复跟随全局默认风格')
      await loadState({ silent: true })
    } catch (err: any) {
      toast?.error?.('清除独立风格失败', err?.message)
    }
  }

  const handleToggleLock = async (lib: LibraryView) => {
    const nextLocked = !lib.locked
    try {
      const ov = { ...lib.override, locked: nextLocked }
      await client.saveLibraryOverride(lib.key, ov)
      toast?.success?.(nextLocked ? `已锁定「${lib.name}」` : `已解锁「${lib.name}」`)
      await loadState({ silent: true })
    } catch (err: any) {
      toast?.error?.('更新锁定状态失败', err?.message)
    }
  }

  const handleConfirmBatch = async () => {
    if (!batchConfirm) return
    setBatchRunning(true)
    try {
      if (batchConfirm.kind === 'assign') {
        const res = await client.assignStyles(galleryMode === 'animated', batchConfirm.generateAfter)
        toast?.success?.(res.message || '已按顺序分配 01–16 风格')
        setBatchConfirm(null)
        await loadState({ silent: true })
        if (batchConfirm.generateAfter && !res.data?.task?.running) {
          await handleTriggerGenerate('')
        }
      } else {
        const res = await client.rotateStyles(batchConfirm.generateAfter)
        const rotatedCount =
          res.data?.rotated && typeof res.data.rotated === 'object'
            ? Object.keys(res.data.rotated).length
            : 0
        toast?.success?.(res.message || (rotatedCount > 0 ? `已轮换 ${rotatedCount} 个媒体库风格` : '风格轮换已执行'))
        setBatchConfirm(null)
        await loadState({ silent: true })
      }
    } catch (err: any) {
      toast?.error?.(batchConfirm.kind === 'assign' ? '顺序分配失败' : '轮换风格失败', err?.message)
    } finally {
      setBatchRunning(false)
    }
  }

  const handleDraftChange = useCallback((patch: Partial<WorkshopConfig>, triggerPreview = false) => {
    for (const key of Object.keys(patch)) {
      dirtyKeysRef.current.add(key)
    }
    setDraft(prev => ({ ...prev, ...patch }))
    setSettingsDirty(true)
    if (triggerPreview) {
      setPreviewTriggerNonce(n => n + 1)
    }
  }, [])

  const handleSaveSettings = async () => {
    setSavingSettings(true)
    try {
      const base = draftBaseRef.current
      const patch: Partial<WorkshopConfig> = {}
      for (const key of dirtyKeysRef.current) {
        const nextVal = draft[key]
        const prevVal = base[key]
        if (JSON.stringify(nextVal) !== JSON.stringify(prevVal)) {
          patch[key] = deepClone(nextVal)
        }
      }
      if ('delay' in patch) {
        patch.delay = Math.max(5, Number(patch.delay ?? 60))
      }
      if ('covers_history_limit_per_library' in patch) {
        patch.covers_history_limit_per_library = Math.max(1, Number(patch.covers_history_limit_per_library ?? 10))
      }
      if ('max_cache_mb' in patch) {
        patch.max_cache_mb = Math.max(16, Number(patch.max_cache_mb ?? 256))
      }
      if ('blur_size' in patch) {
        patch.blur_size = Math.max(0, Math.min(200, Number(patch.blur_size ?? 50)))
      }
      if ('color_ratio' in patch) {
        patch.color_ratio = Math.max(0, Math.min(1, Number(patch.color_ratio ?? 0.8)))
      }
      if (Object.keys(patch).length === 0) {
        dirtyKeysRef.current.clear()
        setSettingsDirty(false)
        toast?.info?.('没有需要保存的配置变更')
        return
      }
      const res = await client.saveConfig(patch)
      dirtyKeysRef.current.clear()
      setSettingsDirty(false)
      toast?.success?.(res.message || '工坊设置已保存')
      await loadState({ silent: true })
    } catch (err: any) {
      toast?.error?.('保存设置失败', err?.message)
    } finally {
      setSavingSettings(false)
    }
  }

  const handleDiscardSettings = () => {
    dirtyKeysRef.current.clear()
    setDraft(deepClone(state.config))
    setSettingsDirty(false)
    toast?.info?.('已还原未保存的设置更改')
  }

  const handleExportPreset = async () => {
    try {
      const preset = await client.exportPreset()
      setPresetExportJson(JSON.stringify(preset, null, 2))
      setPresetMode('export')
    } catch (err: any) {
      toast?.error?.('导出预设失败', err?.message)
    }
  }

  const handleConfirmCleanCache = async () => {
    if (!cleanCacheScope) return
    setCleaningCache(true)
    try {
      const res = await client.cleanCache(cleanCacheScope)
      toast?.success?.(res.message || '缓存清理完成')
      setCleanCacheScope(null)
      client.clearSignedCache()
      setRefreshNonce(n => n + 1)
      await loadState({ silent: true })
    } catch (err: any) {
      toast?.error?.('清理缓存失败', err?.message)
    } finally {
      setCleaningCache(false)
    }
  }

  const handleJumpPreview = (styleNumber: number) => {
    setPreviewStyleId(`static_${styleNumber}`)
    setPreviewTriggerNonce(n => n + 1)
    setActiveTab('settings')
  }

  // Derived selections & filters
  const targetLibObj = useMemo(
    () => state.libraries.find(l => l.key === galleryTargetLib) || null,
    [state.libraries, galleryTargetLib],
  )

  const galleryTargetOptions = useMemo(
    () => [
      { value: '', label: '全局默认风格' },
      ...state.libraries.map(l => ({
        value: l.key,
        label: `${l.server_name} / ${l.name}${l.custom_style ? ` [${styleLabelById(l.custom_style, state.styles)}]` : ''}`,
      })),
    ],
    [state.libraries, state.styles],
  )

  const serverFilterOptions = useMemo(() => {
    const map = new Map<string, string>()
    for (const s of state.servers) {
      map.set(s.id || s.name, s.name || s.id)
    }
    for (const l of state.libraries) {
      if (l.server_id && !map.has(l.server_id)) {
        map.set(l.server_id, l.server_name || l.server_id)
      }
    }
    return [
      { value: '', label: '全部媒体服务器' },
      ...Array.from(map.entries()).map(([value, label]) => ({ value, label })),
    ]
  }, [state.servers, state.libraries])

  const filteredLibraries = useMemo(() => {
    const q = libSearch.trim().toLowerCase()
    return state.libraries.filter(lib => {
      if (libServerFilter && lib.server_id !== libServerFilter) return false
      if (q && !`${lib.name} ${lib.server_name} ${lib.title} ${lib.subtitle}`.toLowerCase().includes(q)) {
        return false
      }
      return true
    })
  }, [state.libraries, libServerFilter, libSearch])

  const libStyleSelectOptions = useMemo(() => {
    const globalLabel = styleLabelById(state.config.cover_style || 'animated_1', state.styles)
    const opts: Array<{ value: string; label: string }> = [
      { value: '', label: `跟随全局 (${globalLabel})` },
    ]
    for (const s of state.styles) {
      const n = String(s.number).padStart(2, '0')
      opts.push({ value: `animated_${s.number}`, label: `${n} ${s.name} · 动态` })
      opts.push({ value: `static_${s.number}`, label: `${n} ${s.name} · 静态` })
    }
    return opts
  }, [state.config.cover_style, state.styles])

  const historyLibOptions = useMemo(() => {
    const map = new Map<string, string>()
    for (const h of state.history) {
      const k = h.library_key || h.library_name
      if (k && !map.has(k)) map.set(k, h.library_name || k)
    }
    return [
      { value: '', label: '全部媒体库' },
      ...Array.from(map.entries()).map(([value, label]) => ({ value, label })),
    ]
  }, [state.history])

  const filteredHistory = useMemo(() => {
    const q = historySearch.trim().toLowerCase()
    return state.history.filter(h => {
      const key = h.library_key || h.library_name
      if (historyLibFilter && key !== historyLibFilter) return false
      if (q && !`${h.file} ${h.library_name} ${h.style}`.toLowerCase().includes(q)) return false
      return true
    })
  }, [state.history, historyLibFilter, historySearch])

  const editingLibrary = useMemo(
    () => (editingLibKey ? state.libraries.find(l => l.key === editingLibKey) || null : null),
    [state.libraries, editingLibKey],
  )

  const activeStyleId = targetLibObj
    ? targetLibObj.effective_style || state.config.cover_style || 'animated_1'
    : state.config.cover_style || 'animated_1'
  const activeStyleNum = parseStyleNumber(activeStyleId, state.styles.length)
  const activeStyleAnim = isAnimatedStyle(activeStyleId)
  const wantAnim = galleryMode === 'animated'

  const taskPct =
    state.task.total > 0 ? Math.min(100, Math.round((state.task.done / state.task.total) * 100)) : 12

  const ffmpegSummary = state.capabilities.has_ffmpeg
    ? [state.capabilities.supports_gif ? 'GIF' : '', state.capabilities.supports_webp ? 'WebP' : '']
        .filter(Boolean)
        .join(' / ') || 'FFmpeg 就绪'
    : '仅静态模式'

  const tabOptions = [
    { value: 'gallery' as const, label: '风格画廊', icon: <Sparkles className="h-3.5 w-3.5" />, badge: state.styles.length },
    { value: 'libraries' as const, label: '媒体库', icon: <Film className="h-3.5 w-3.5" />, badge: state.libraries.length },
    { value: 'history' as const, label: '历史封面', icon: <Clock className="h-3.5 w-3.5" />, badge: state.history.length },
    {
      value: 'settings' as const,
      label: '工坊设置',
      icon: <Settings className="h-3.5 w-3.5" />,
      badge: settingsDirty ? '未保存' : undefined,
    },
  ]

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧 SegmentedControl + 右侧 <=2 个主操作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={(v: WorkshopTab) => setActiveTab(v)}
          options={tabOptions}
          size="sm"
          roleMode="tab"
          ariaLabel="动态封面工坊视图切换"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button size="sm" variant="secondary" onClick={() => void handleRefreshAll()} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </Button>
          {state.task.running ? (
            <Button size="sm" variant="danger" onClick={() => void handleStopTask()}>
              <Pause className="h-3.5 w-3.5" />
              停止任务
            </Button>
          ) : (
            <Button size="sm" variant="primary" onClick={() => void handleTriggerGenerate('')}>
              <Play className="h-3.5 w-3.5" />
              立即生成全部
            </Button>
          )}
        </div>
      </div>

      {/* 2. 可选状态提示条 & 实时任务进度条 */}
      {loadError && (
        <InlineNote tone="err">
          无法连接到动态封面工坊后端：{loadError}
        </InlineNote>
      )}

      {!loading && state.discoveryError && (
        <InlineNote tone="warn">
          媒体服务器发现异常：{state.discoveryError}
        </InlineNote>
      )}

      {!loading &&
        (!state.hostCapabilities.mediaserver_library_media ||
          !state.hostCapabilities.mediaserver_artwork_write) && (
          <InlineNote tone="warn">
            当前宿主版本{state.hostCapabilities.core_version ? `（${state.hostCapabilities.core_version}）` : ''}
            未提供完整的媒体服务器桥接能力（
            {[
              !state.hostCapabilities.mediaserver_library_media ? '媒体库条目检索' : '',
              !state.hostCapabilities.mediaserver_artwork_write ? '媒体库封面写入' : '',
            ]
              .filter(Boolean)
              .join('、')}
            ），部分封面选图或写入功能将受限。
          </InlineNote>
        )}

      {!loading && !state.capabilities.has_ffmpeg && (
        <InlineNote tone="warn">
          未在宿主环境检测到 FFmpeg，当前仅支持静态 JPEG 封面生成（选择动态风格时会自动降级为静态渲染）。
        </InlineNote>
      )}

      {!state.task.running && state.task.warnings.length > 0 && (
        <InlineNote tone="warn">
          {state.task.message ? `${state.task.message}：` : '最近一次任务存在告警：'}
          {state.task.warnings[0]}
          {state.task.warnings.length > 1 ? `（共 ${state.task.warnings.length} 条）` : ''}
        </InlineNote>
      )}

      {state.task.running && (
        <Surface padding="sm" className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <p className="text-[13px] font-semibold text-[var(--fg-primary)] truncate">
                {state.task.library ? `正在处理：${state.task.library}` : '正在生成媒体库封面…'}
              </p>
              <p className="text-xs text-[var(--fg-muted)] truncate">
                {state.task.current || '后台渲染与上传中'}
              </p>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <span className="font-mono text-xs tabular-nums text-[var(--fg-secondary)]">
                {state.task.total > 0 ? `${state.task.done} / ${state.task.total} (${taskPct}%)` : '准备中…'}
              </span>
              <Button size="xs" variant="danger" onClick={() => void handleStopTask()}>
                停止
              </Button>
            </div>
          </div>
          <ProgressBar value={taskPct} tone="accent" />
        </Surface>
      )}

      {/* 3. KPI 概览条（仅主视图展示） */}
      {activeTab === 'gallery' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="全局默认风格"
            value={styleLabelById(state.config.cover_style, state.styles)}
            hint={state.config.enabled !== false ? '工坊运行中' : '已暂停自动调度'}
            tone="accent"
            icon={<Sparkles className="h-3.5 w-3.5" />}
          />
          <MetricTile
            label="托管媒体库"
            value={state.libraries.length}
            hint={`已连接 ${state.servers.length} 台媒体服务器`}
            tone="info"
            icon={<Film className="h-3.5 w-3.5" />}
          />
          <MetricTile
            label="历史封面归档"
            value={state.history.length}
            hint={`已占缓存 ${state.cache.total_mb.toFixed(1)} / ${state.cache.max_cache_mb} MB`}
            tone="neutral"
            icon={<HardDrive className="h-3.5 w-3.5" />}
          />
          <MetricTile
            label="动图编码引擎"
            value={ffmpegSummary}
            hint={state.capabilities.has_ffmpeg ? `默认 ${state.config.animation_format.toUpperCase()} · ${state.config.animation_fps}fps` : '未检测到 ffmpeg'}
            tone={state.capabilities.has_ffmpeg ? 'ok' : 'warn'}
            icon={<Zap className="h-3.5 w-3.5" />}
          />
        </div>
      )}

      {/* 加载骨架屏 */}
      {loading && state.libraries.length === 0 && state.history.length === 0 ? (
        <Surface padding="md" className="space-y-3">
          <Skeleton className="h-6 w-48" />
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
            {Array.from({ length: 8 }).map((_, i) => (
              <Skeleton key={i} className="h-44 w-full" />
            ))}
          </div>
        </Surface>
      ) : null}

      {/* Tab 1: 风格画廊 (01-16) */}
      {activeTab === 'gallery' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="01–16 电影级封面风格画廊"
            description="选择动态或静态形态并应用至全局默认或指定媒体库，也可一键顺序分配 01–16 风格或立即轮换"
            actions={
              <>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => setBatchConfirm({ kind: 'assign', generateAfter: false })}
                >
                  <Sparkles className="h-3.5 w-3.5" />
                  顺序分配 01–16
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => setBatchConfirm({ kind: 'rotate', generateAfter: true })}
                >
                  <ShuffleIcon className="h-3.5 w-3.5" />
                  立即轮换
                </Button>
              </>
            }
          />

          <Well padding="sm" className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <SegmentedControl
                value={galleryMode}
                onValueChange={(v: 'animated' | 'static') => setGalleryMode(v)}
                size="sm"
                options={[
                  { value: 'animated', label: '动态封面' },
                  { value: 'static', label: '静态封面' },
                ]}
              />
              <div className="w-60 max-w-full">
                <Select
                  size="sm"
                  value={galleryTargetLib}
                  onValueChange={(val: string) => {
                    setGalleryTargetLib(val)
                    const lib = state.libraries.find(l => l.key === val)
                    if (lib?.effective_style) {
                      setGalleryMode(isAnimatedStyle(lib.effective_style) ? 'animated' : 'static')
                    }
                  }}
                  options={galleryTargetOptions}
                />
              </div>
              {targetLibObj?.custom_style && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => void handleClearLibraryStyle(targetLibObj.key)}
                >
                  <RotateCcw className="h-3.5 w-3.5" />
                  恢复跟随全局
                </Button>
              )}
            </div>

            {galleryTargetLib && (
              <Button
                size="sm"
                variant="tonal"
                disabled={state.task.running}
                onClick={() => void handleTriggerGenerate(galleryTargetLib)}
              >
                <Play className="h-3.5 w-3.5" />
                仅生成所选库
              </Button>
            )}
          </Well>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-3">
            {state.styles.map(style => {
              const targetStyleId = styleIdFor(style.number, wantAnim)
              const isCurrent = style.number === activeStyleNum && wantAnim === activeStyleAnim
              const isSameFamily = style.number === activeStyleNum && wantAnim !== activeStyleAnim
              const numStr = String(style.number).padStart(2, '0')
              const aspectText = ASPECT_LABELS[style.aspect] || style.aspect || '混排'
              const applyLabel = targetLibObj ? '应用到所选库' : '设为全局默认'

              return (
                <div
                  key={style.number}
                  className={`rounded-xl border overflow-hidden bg-[var(--bg-surface)] flex flex-col transition-colors ${
                    isCurrent
                      ? 'border-[var(--accent-primary)]'
                      : 'border-[var(--border-hairline)]'
                  }`}
                >
                  <div className="aspect-video w-full relative overflow-hidden bg-[var(--surface-recessed)]">
                    <SignedImage
                      client={client}
                      path={`example?style_id=${encodeURIComponent(style.base_id || `static_${style.number}`)}`}
                      alt={`${numStr} ${style.name} 预览`}
                      refreshNonce={refreshNonce}
                      fallbackTitle={`${numStr} ${style.name}`}
                      fallbackSubtitle={style.subtitle}
                    />
                    <div className="absolute top-2 left-2 flex items-center gap-1">
                      <Badge tone="neutral">{aspectText}</Badge>
                      <Badge tone="neutral">{style.slots} 图</Badge>
                    </div>
                    {isCurrent && (
                      <div className="absolute top-2 right-2">
                        <Badge tone="accent">当前使用</Badge>
                      </div>
                    )}
                    {!isCurrent && isSameFamily && (
                      <div className="absolute top-2 right-2">
                        <Badge tone="info">另一形态使用中</Badge>
                      </div>
                    )}
                  </div>

                  <div className="p-3 flex flex-col flex-1 gap-2">
                    <div className="flex items-baseline justify-between gap-2">
                      <h3 className="text-sm font-semibold text-[var(--fg-primary)] truncate">
                        <span className="font-mono text-[var(--accent-text)] mr-1.5">{numStr}</span>
                        {style.name}
                      </h3>
                    </div>
                    <p className="text-xs text-[var(--fg-secondary)] leading-4 line-clamp-2 flex-1">
                      {style.description || style.subtitle}
                    </p>
                    <div className="flex items-center justify-between gap-2 pt-1 border-t border-[var(--border-subtle)]">
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => handleJumpPreview(style.number)}
                      >
                        <Eye className="h-3 w-3" />
                        排版预览
                      </Button>
                      <Button
                        size="xs"
                        variant={isCurrent ? 'tonal' : 'primary'}
                        onClick={() => void handleApplyStyle(targetStyleId, wantAnim, galleryTargetLib)}
                      >
                        {isCurrent ? (
                          <>
                            <Check className="h-3 w-3" />
                            已生效
                          </>
                        ) : (
                          applyLabel
                        )}
                      </Button>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </Surface>
      )}

      {/* Tab 2: 媒体库管理 */}
      {activeTab === 'libraries' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="媒体库封面与精细定制"
            description={`显示 ${filteredLibraries.length} / ${state.libraries.length} 个媒体库 · 支持按库独立分配 01–16 风格、锁定保护、置顶/排除条目与自定义素材`}
            actions={
              <Button
                size="sm"
                variant="primary"
                disabled={state.task.running}
                onClick={() => void handleTriggerGenerate('')}
              >
                <Play className="h-3.5 w-3.5" />
                生成全部封面
              </Button>
            }
          />

          <Well padding="sm" className="flex flex-wrap items-center gap-2.5">
            <SearchInput
              value={libSearch}
              onValueChange={setLibSearch}
              placeholder="搜索媒体库名称、服务器或自定义标题…"
              size="sm"
              className="flex-1 min-w-48"
            />
            <div className="w-48 max-w-full">
              <Select
                size="sm"
                value={libServerFilter}
                onValueChange={setLibServerFilter}
                options={serverFilterOptions}
              />
            </div>
          </Well>

          {filteredLibraries.length === 0 ? (
            <EmptyState
              icon={<Film className="h-6 w-6 text-[var(--fg-muted)]" />}
              title="暂无匹配的媒体库"
              description="请确认已在 MoviePilot 中配置 Emby / Jellyfin 媒体服务器并授予插件 mediaserver:read 权限"
              action={
                <Button size="sm" variant="secondary" onClick={() => setActiveTab('settings')}>
                  前往工坊设置
                </Button>
              }
            />
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
              {filteredLibraries.map(lib => {
                const statusTone =
                  lib.last_status === 'ok' || lib.last_status === 'uploaded' || lib.last_status === 'success'
                    ? 'ok'
                    : lib.last_status === 'error' || lib.last_status === 'failed'
                      ? 'err'
                      : 'neutral'
                const statusText =
                  statusTone === 'ok' ? '已更新' : statusTone === 'err' ? '上次失败' : '待生成'
                const pinnedCount = lib.override?.pinned_items?.length || 0
                const excludedCount = lib.override?.excluded_items?.length || 0

                return (
                  <div
                    key={lib.key}
                    className="rounded-xl border border-[var(--border-hairline)] overflow-hidden bg-[var(--bg-surface)] flex flex-col"
                  >
                    <div className="aspect-video w-full relative overflow-hidden bg-[var(--surface-recessed)]">
                      {lib.latest_cover_file ? (
                        <SignedImage
                          client={client}
                          path={`saved_cover?file=${encodeURIComponent(lib.latest_cover_file)}`}
                          alt={`${lib.name} 当前封面`}
                          refreshNonce={refreshNonce}
                          fallbackTitle={lib.title || lib.name}
                          fallbackSubtitle={lib.subtitle || '尚未生成封面'}
                        />
                      ) : (
                        <div className="flex h-full w-full flex-col items-center justify-center gap-1 p-3 text-center">
                          <span className="text-sm font-semibold text-[var(--fg-secondary)]">
                            {lib.title || lib.name}
                          </span>
                          <span className="text-xs text-[var(--fg-muted)]">
                            {lib.subtitle || '尚未生成封面'}
                          </span>
                        </div>
                      )}
                      <div className="absolute top-2 left-2">
                        <Badge tone="neutral">{lib.server_name}</Badge>
                      </div>
                      <div className="absolute top-2 right-2">
                        <Badge tone="accent">{styleLabelById(lib.effective_style, state.styles)}</Badge>
                      </div>
                    </div>

                    <div className="p-3 flex flex-col flex-1 gap-2.5">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <h3 className="text-sm font-semibold text-[var(--fg-primary)] truncate">
                            {lib.name}
                          </h3>
                          <div className="mt-1 flex flex-wrap items-center gap-1.5">
                            <Badge tone={statusTone} title={lib.last_error || undefined}>
                              {statusText}
                            </Badge>
                            <span className="text-xs text-[var(--fg-muted)]">
                              {formatTime(lib.last_updated)}
                            </span>
                            {lib.material_count > 0 && <Badge tone="info">素材 {lib.material_count}</Badge>}
                            {pinnedCount > 0 && <Badge tone="ok">置顶 {pinnedCount}</Badge>}
                            {excludedCount > 0 && <Badge tone="warn">排除 {excludedCount}</Badge>}
                            {lib.override?.custom_dir && <Badge tone="accent">自定义目录</Badge>}
                          </div>
                        </div>

                        <Button
                          size="icon-sm"
                          variant={lib.locked ? 'tonal' : 'ghost'}
                          title={lib.locked ? '已锁定（点击解锁）' : '未锁定（点击锁定，自动任务将跳过此库）'}
                          aria-label={lib.locked ? '解锁媒体库' : '锁定媒体库'}
                          onClick={() => void handleToggleLock(lib)}
                        >
                          {lib.locked ? <Lock className="h-3.5 w-3.5" /> : <LockOpenIcon className="h-3.5 w-3.5" />}
                        </Button>
                      </div>

                      <Select
                        size="sm"
                        aria-label={`选择 ${lib.name} 风格`}
                        value={lib.custom_style || ''}
                        onValueChange={(val: string) => {
                          if (!val) {
                            void handleClearLibraryStyle(lib.key)
                          } else {
                            void handleApplyStyle(val, isAnimatedStyle(val), lib.key)
                          }
                        }}
                        options={libStyleSelectOptions}
                      />

                      <div className="flex items-center gap-2 pt-1 border-t border-[var(--border-subtle)]">
                        <Button
                          size="sm"
                          variant="primary"
                          className="flex-1"
                          disabled={state.task.running}
                          onClick={() => void handleTriggerGenerate(lib.key)}
                        >
                          <Play className="h-3.5 w-3.5" />
                          生成封面
                        </Button>
                        <Button
                          size="sm"
                          variant="secondary"
                          className="flex-1"
                          onClick={() => setEditingLibKey(lib.key)}
                        >
                          <Edit3 className="h-3.5 w-3.5" />
                          精细定制
                        </Button>
                      </div>
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </Surface>
      )}

      {/* Tab 3: 历史封面 */}
      {activeTab === 'history' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="历史封面归档"
            description={`共 ${filteredHistory.length} 条记录 · 点击任意封面可打开灯箱预览、重新应用至媒体库或删除`}
          />

          <Well padding="sm" className="flex flex-wrap items-center gap-2.5">
            <div className="w-56 max-w-full">
              <Select
                size="sm"
                value={historyLibFilter}
                onValueChange={setHistoryLibFilter}
                options={historyLibOptions}
              />
            </div>
            <SearchInput
              value={historySearch}
              onValueChange={setHistorySearch}
              placeholder="按文件名、媒体库或风格搜索…"
              size="sm"
              className="flex-1 min-w-48"
            />
          </Well>

          {filteredHistory.length === 0 ? (
            <EmptyState
              icon={<Clock className="h-6 w-6 text-[var(--fg-muted)]" />}
              title="暂无历史封面记录"
              description="生成封面后，若已在设置中开启「保留历史封面归档」，成果会自动保存于此"
            />
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-3">
              {filteredHistory.map(item => (
                <button
                  key={item.file}
                  type="button"
                  onClick={() => setLightboxItem(item)}
                  className="text-left rounded-xl border border-[var(--border-hairline)] overflow-hidden bg-[var(--bg-surface)] hover:border-[var(--accent-primary)] transition-colors cursor-pointer flex flex-col"
                >
                  <div className="aspect-video w-full relative overflow-hidden bg-[var(--surface-recessed)]">
                    <SignedImage
                      client={client}
                      path={`saved_cover?file=${encodeURIComponent(item.file)}`}
                      alt={item.library_name || item.file}
                      refreshNonce={refreshNonce}
                      fallbackTitle={item.library_name || item.file}
                    />
                    <div className="absolute top-2 left-2">
                      <Badge tone={item.animated ? 'accent' : 'neutral'}>
                        {item.animated ? '动图' : '静态'}
                      </Badge>
                    </div>
                    {item.style && (
                      <div className="absolute top-2 right-2">
                        <Badge tone="info">{styleLabelById(item.style, state.styles)}</Badge>
                      </div>
                    )}
                  </div>
                  <div className="p-3 space-y-1">
                    <p className="text-[13px] font-medium text-[var(--fg-primary)] truncate">
                      {item.library_name}
                    </p>
                    <div className="flex items-center justify-between gap-2 text-xs text-[var(--fg-muted)]">
                      <span className="truncate">{formatTime(item.created_at)}</span>
                      <span className="font-mono tabular-nums shrink-0">{formatBytes(item.size_bytes)}</span>
                    </div>
                  </div>
                </button>
              ))}
            </div>
          )}
        </Surface>
      )}

      {/* Tab 4: 工坊设置与维护 */}
      {activeTab === 'settings' && (
        <>
          <SettingsTab
            draft={draft}
            styles={state.styles}
            servers={state.servers}
            libraries={state.libraries}
            fonts={state.fonts}
            capabilities={state.capabilities}
            cache={state.cache}
            previewStyleId={previewStyleId}
            previewTriggerNonce={previewTriggerNonce}
            onPreviewStyleIdChange={setPreviewStyleId}
            onDraftChange={handleDraftChange}
            onExportPreset={handleExportPreset}
            onOpenImportPreset={() => setPresetMode('import')}
            onRequestCleanCache={scope => setCleanCacheScope(scope)}
            onStateChanged={() => loadState({ silent: true })}
            client={client}
            sdk={sdk}
            primitives={{ Well, SettingRow, ChoiceChip, Slider, ProgressBar }}
          />
          <UnsavedChangesBar
            visible={settingsDirty}
            saving={savingSettings}
            onSave={handleSaveSettings}
            onDiscard={handleDiscardSettings}
            saveText="保存全部设置"
            discardText="放弃修改"
          />
        </>
      )}

      {/* 弹窗 1：媒体库精细定制 */}
      <LibraryCustomizeModal
        library={editingLibrary}
        styles={state.styles}
        builtinSubtitles={state.builtinSubtitles}
        canUseDirectoryPicker={state.hostCapabilities.ui_directory_picker}
        client={client}
        sdk={sdk}
        onClose={() => setEditingLibKey(null)}
        onSaved={() => loadState({ silent: true })}
      />

      {/* 弹窗 2：历史封面灯箱 */}
      <HistoryLightboxModal
        item={lightboxItem}
        libraries={state.libraries}
        styles={state.styles}
        client={client}
        sdk={sdk}
        onClose={() => setLightboxItem(null)}
        onChanged={() => loadState({ silent: true })}
      />

      {/* 弹窗 3：导出 / 导入预设 JSON */}
      <PresetModal
        mode={presetMode}
        initialJson={presetExportJson}
        client={client}
        sdk={sdk}
        onClose={() => setPresetMode(null)}
        onImported={async () => {
          dirtyKeysRef.current.clear()
          setSettingsDirty(false)
          await loadState({ silent: true })
        }}
      />

      {/* 弹窗 4：顺序分配 / 立即轮换确认 */}
      <Dialog open={Boolean(batchConfirm)} onOpenChange={(open: boolean) => !open && setBatchConfirm(null)}>
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>
              {batchConfirm?.kind === 'assign' ? '按顺序分配 01–16 风格' : '立即轮换风格'}
            </DialogTitle>
            <DialogDescription>
              {batchConfirm?.kind === 'assign'
                ? '将为所有未锁定的媒体库按顺序依次分配 01 序幕 至 16 窥视 风格，使首页每个媒体库呈现不同视觉。'
                : '将按轮换池顺序为所有未锁定的媒体库顺延切换至下一款风格。'}
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <SettingRow
              title={batchConfirm?.kind === 'assign' ? '分配完成后立即生成全部封面' : '轮换后立即重新生成封面'}
              control={
                <Switch
                  checked={Boolean(batchConfirm?.generateAfter)}
                  onCheckedChange={(checked: boolean) =>
                    setBatchConfirm(prev => (prev ? { ...prev, generateAfter: checked } : null))
                  }
                />
              }
            />
          </DialogBody>
          <DialogFooter>
            <Button variant="ghost" size="sm" disabled={batchRunning} onClick={() => setBatchConfirm(null)}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={batchRunning} onClick={() => void handleConfirmBatch()}>
              {batchConfirm?.kind === 'assign' ? '确认分配' : '立即轮换'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 弹窗 5：清理缓存二次确认 */}
      <ConfirmDialog
        open={Boolean(cleanCacheScope)}
        onOpenChange={(open: boolean) => !open && setCleanCacheScope(null)}
        title={
          cleanCacheScope === 'history'
            ? '清理历史封面'
            : cleanCacheScope === 'materials'
              ? '清空自定义上传素材'
              : '清理生成历史与选图缓存'
        }
        description={
          cleanCacheScope === 'history'
            ? `确定要清理全部本地历史封面记录（共 ${state.cache.cover_count} 张）吗？清理后不可恢复，不会删除已上传的自定义素材原图，也不影响媒体服务器已生效的封面。`
            : cleanCacheScope === 'materials'
              ? `高危操作：确定要永久删除全部自定义上传素材原图（当前共 ${state.cache.material_count} 张）吗？删除后无法恢复，后续生成将回退使用媒体服务器剧照或自定义目录。`
              : '确定要清理全部生成历史封面与选图去重缓存吗？此操作不会删除您手动上传的自定义素材原图，也不影响媒体服务器已生效的封面。'
        }
        confirmText={
          cleanCacheScope === 'materials'
            ? '永久清空素材'
            : cleanCacheScope === 'history'
              ? '确认清理历史'
              : '确认清理缓存'
        }
        tone="danger"
        loading={cleaningCache}
        onConfirm={handleConfirmCleanCache}
      />
    </div>
  )
}
