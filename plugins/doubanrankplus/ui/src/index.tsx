import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

interface PresetRank {
  id: string
  title: string
  path: string
  url: string
}

interface HistoryRecord {
  title: string
  type: string
  year: string
  poster: string
  overview: string
  tmdbid: string
  doubanid: string
  unique: string
  time: string
  time_full: string
  vote: number
  status: string
}

interface RunStats {
  success: boolean
  dry_run?: boolean
  message: string
  started_at?: string
  finished_at?: string
  feeds_total?: number
  items_scanned?: number
  added?: number
  media_exists?: number
  sub_exists?: number
  year_filtered?: number
  rating_filtered?: number
  unrecognized?: number
  rate_limit_hits?: number
  canceled?: boolean
  errors?: string[]
}

interface RunProgress {
  running: boolean
  current_feed?: string
  feed_index?: number
  feeds_total?: number
  item_index?: number
  items_total?: number
  last_run?: RunStats | null
}

interface PluginConfig {
  enabled: boolean
  cron: string
  onlyonce: boolean
  proxy: boolean
  rsshub_host?: string
  vote: number
  ranks: string[]
  rss_addrs: string
  clear: boolean
  clear_unrecognized: boolean
  release_year: number
  sleep_time: string
  is_seasons_all: boolean
  is_only_movies: boolean
  history_type: string
  is_exit_ip_rate_limit: boolean
  migrate_from_url: string
  migrate_api_token: string
  migrate_once: boolean
  subscribe_username?: string
}

const DEFAULT_CONFIG: PluginConfig = {
  enabled: false,
  cron: '',
  onlyonce: false,
  proxy: false,
  rsshub_host: '',
  vote: 0,
  ranks: [],
  rss_addrs: '',
  clear: false,
  clear_unrecognized: false,
  release_year: 0,
  sleep_time: '3,10',
  is_seasons_all: true,
  is_only_movies: false,
  history_type: '最新12条历史',
  is_exit_ip_rate_limit: false,
  migrate_from_url: '',
  migrate_api_token: '',
  migrate_once: false,
  subscribe_username: '豆瓣榜单Plus',
}

const CRON_PRESETS = [
  { label: '每天 08:00 (默认)', value: '0 8 * * *' },
  { label: '每 6 小时', value: '0 */6 * * *' },
  { label: '每 12 小时', value: '0 */12 * * *' },
  { label: '每天 20:00', value: '0 20 * * *' },
]

const HISTORY_VIEW_OPTIONS = [
  { label: '最新12条历史', value: '最新12条历史' },
  { label: '已识别历史', value: '已识别历史' },
  { label: '未识别历史', value: '未识别历史' },
  { label: '所有历史', value: '所有历史' },
]

const STATUS_FILTERS = ['全部', '已添加订阅', '媒体库已存在', '订阅已存在', '评分不符合', '年份不符合', '未识别']

function normalizeConfig(raw?: Partial<PluginConfig>): PluginConfig {
  return {
    ...DEFAULT_CONFIG,
    ...(raw || {}),
    ranks: Array.isArray(raw?.ranks) ? [...raw.ranks] : [],
    vote: Number(raw?.vote ?? 0) || 0,
    release_year: Number(raw?.release_year ?? 0) || 0,
  }
}

function statusTone(status: string): 'ok' | 'info' | 'warn' | 'err' | 'neutral' {
  switch (status) {
    case '已添加订阅':
      return 'ok'
    case '媒体库已存在':
    case '订阅已存在':
      return 'info'
    case '评分不符合':
    case '年份不符合':
    case '已识别未分类':
      return 'warn'
    case '未识别':
      return 'err'
    default:
      return 'neutral'
  }
}

function buildItemHref(item: HistoryRecord): string | null {
  if (item.tmdbid && item.tmdbid !== '0') {
    const kind = item.type === '电影' ? 'movie' : 'tv'
    return `https://www.themoviedb.org/${kind}/${encodeURIComponent(item.tmdbid)}`
  }
  if (item.doubanid && item.doubanid !== '0') {
    return `https://movie.douban.com/subject/${encodeURIComponent(item.doubanid)}`
  }
  return null
}

/* ==================== 向下兼容旧宿主的同构 UI 原语回退 ==================== */

function FallbackSectionHeader({
  title,
  description,
  actions,
  className = '',
}: {
  title: string
  description?: string
  actions?: any
  className?: string
}) {
  return (
    <div className={`flex items-center justify-between gap-3 ${className}`}>
      <div className="min-w-0">
        <h2 className="text-[13.5px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)] leading-5">{title}</h2>
        {description && <p className="mt-0.5 text-xs text-[var(--fg-muted)] truncate">{description}</p>}
      </div>
      {actions && <div className="flex items-center gap-2 shrink-0">{actions}</div>}
    </div>
  )
}

function FallbackWell({
  padding = 'sm',
  className = '',
  children,
}: {
  padding?: 'none' | 'sm' | 'md'
  className?: string
  children?: any
}) {
  const padClass = padding === 'none' ? 'p-0' : padding === 'md' ? 'p-4' : 'p-3'
  return <div className={`mp-well rounded-[10px] bg-[var(--surface-recessed)] ${padClass} ${className}`}>{children}</div>
}

function FallbackMetricTile({
  label,
  value,
  hint,
  tone = 'neutral',
  className = '',
}: {
  label: string
  value: any
  hint?: any
  tone?: 'neutral' | 'accent' | 'info' | 'ok' | 'warn' | 'err'
  className?: string
}) {
  const toneClass =
    tone === 'accent'
      ? 'text-[var(--accent-text)]'
      : tone === 'info'
        ? 'text-[var(--status-info)]'
        : tone === 'ok'
          ? 'text-[var(--status-ok)]'
          : tone === 'warn'
            ? 'text-[var(--status-warn)]'
            : tone === 'err'
              ? 'text-[var(--status-err)]'
              : 'text-[var(--fg-primary)]'
  return (
    <div className={`rounded-xl bg-[var(--bg-surface)] border border-[var(--border-hairline)] p-3 min-w-0 ${className}`}>
      <div className="text-xs font-medium text-[var(--fg-muted)] truncate">{label}</div>
      <div className={`mt-1.5 text-[20px] font-semibold tracking-[-0.02em] leading-7 tabular-nums truncate ${toneClass}`}>
        {value}
      </div>
      {hint && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4 truncate">{hint}</div>}
    </div>
  )
}

function FallbackSettingRow({
  title,
  description,
  control,
  disabled = false,
  className = '',
}: {
  title: any
  description?: any
  control: any
  disabled?: boolean
  className?: string
}) {
  return (
    <div
      className={`mp-well flex items-center justify-between gap-3 rounded-[10px] bg-[var(--surface-recessed)] px-4 py-3 min-h-[44px] ${disabled ? 'opacity-60' : ''} ${className}`}
    >
      <div className="min-w-0 flex-1">
        <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
        {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
      </div>
      <div className="shrink-0 flex items-center gap-2">{control}</div>
    </div>
  )
}

function FallbackChoiceChip({
  selected = false,
  size = 'md',
  className = '',
  children,
  onClick,
  disabled,
}: {
  selected?: boolean
  size?: 'sm' | 'md'
  className?: string
  children?: any
  onClick?: () => void
  disabled?: boolean
}) {
  const sizeClass = size === 'sm' ? 'h-7 px-2.5' : 'h-8 px-3'
  const stateClass = selected
    ? 'bg-[var(--accent-soft)] text-[var(--accent-text)] border-[var(--accent-primary)]'
    : 'bg-[var(--tile-bg)] text-[var(--fg-secondary)] border-transparent hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)]'
  return (
    <button
      type="button"
      aria-pressed={selected}
      disabled={disabled}
      onClick={onClick}
      className={`inline-flex items-center justify-center gap-1.5 rounded-lg border text-xs font-medium whitespace-nowrap transition-colors cursor-pointer disabled:pointer-events-none disabled:opacity-50 ${sizeClass} ${stateClass} ${className}`}
    >
      {children}
    </button>
  )
}

function FallbackSegmentedControl({
  options,
  value,
  onValueChange,
}: {
  options: Array<{ value: string; label: string; badge?: number | string }>
  value: string
  onValueChange: (val: any) => void
}) {
  return (
    <div className="mp-tab-groove inline-flex items-center gap-0.5 p-0.5 rounded-[9px] bg-[var(--surface-recessed)]">
      {options.map(opt => {
        const active = opt.value === value
        return (
          <button
            key={opt.value}
            type="button"
            onClick={() => onValueChange(opt.value)}
            className={`inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md text-xs transition-colors cursor-pointer ${
              active
                ? 'bg-[var(--bg-surface)] text-[var(--fg-primary)] font-semibold'
                : 'text-[var(--fg-secondary)] font-medium hover:text-[var(--fg-primary)]'
            }`}
          >
            <span>{opt.label}</span>
            {opt.badge !== undefined && (
              <span className="mp-text-ui text-[var(--fg-muted)] tabular-nums">{opt.badge}</span>
            )}
          </button>
        )
      })}
    </div>
  )
}

function FallbackUnsavedChangesBar({
  visible,
  saving = false,
  onSave,
  onDiscard,
  saveText = '保存配置',
  discardText = '放弃修改',
}: {
  visible: boolean
  saving?: boolean
  onSave: () => void | Promise<void>
  onDiscard: () => void
  saveText?: string
  discardText?: string
}) {
  if (!visible) return null
  return (
    <div className="sticky bottom-4 z-20 mt-4 flex items-center justify-between gap-3 rounded-xl border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-4 py-3">
      <div className="flex items-center gap-2 text-[13px] font-medium text-[var(--fg-primary)]">
        <span className="h-1.5 w-1.5 rounded-full bg-[var(--status-warn)]" />
        <span>有未保存的更改</span>
      </div>
      <div className="flex items-center gap-2 shrink-0">
        <button
          type="button"
          disabled={saving}
          onClick={onDiscard}
          className="h-8 px-2.5 rounded-lg text-xs font-medium text-[var(--fg-secondary)] hover:text-[var(--fg-primary)] hover:bg-[var(--tile-bg)] cursor-pointer"
        >
          {discardText}
        </button>
        <button
          type="button"
          disabled={saving}
          onClick={() => void onSave()}
          className="h-8 px-2.5 rounded-lg text-xs font-medium bg-[var(--accent-primary)] text-[var(--accent-fg)] cursor-pointer"
        >
          {saving ? '保存中...' : saveText}
        </button>
      </div>
    </div>
  )
}

/**
 * DoubanRankPlus 豆瓣榜单Plus Go 原生插件面板（零独立 React 打包，复用主站 Quiet Workbench 原语）。
 */
export default function DoubanRankPlusPanel({ pluginId = 'DoubanRankPlus', sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    Button,
    Badge,
    StatusDot,
    Input,
    NumberInput,
    SearchInput,
    Select,
    Textarea,
    Label,
    Switch,
    InlineNote,
    ConfirmDialog,
    DangerConfirmDialog,
    EmptyState,
  } = ui

  const SegmentedControl = ui.SegmentedControl || FallbackSegmentedControl
  const SectionHeader = ui.SectionHeader || FallbackSectionHeader
  const MetricTile = ui.MetricTile || FallbackMetricTile
  const Well = ui.Well || FallbackWell
  const SettingRow = ui.SettingRow || FallbackSettingRow
  const ChoiceChip = ui.ChoiceChip || FallbackChoiceChip
  const UnsavedChangesBar = ui.UnsavedChangesBar || FallbackUnsavedChangesBar

  const {
    Play,
    Pause,
    FlaskConical,
    RefreshCw,
    Trash2,
    ExternalLink,
    Download,
    Film,
    X,
    Check,
  } = lucide

  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [tab, setTab] = useState<'history' | 'config' | 'migrate'>('history')
  const [config, setConfig] = useState<PluginConfig>(DEFAULT_CONFIG)
  const [savedConfig, setSavedConfig] = useState<PluginConfig>(DEFAULT_CONFIG)
  const [presetRanks, setPresetRanks] = useState<PresetRank[]>([])
  const [history, setHistory] = useState<HistoryRecord[]>([])
  const [stats, setStats] = useState<any>({
    total: 0,
    recognized: 0,
    unrecognized: 0,
    added: 0,
    feeds_count: 0,
  })
  const [progress, setProgress] = useState<RunProgress>({ running: false })
  const [viewMode, setViewMode] = useState<string>('最新12条历史')
  const [statusFilter, setStatusFilter] = useState<string>('全部')
  const [searchQuery, setSearchQuery] = useState<string>('')
  const [busy, setBusy] = useState<string | null>(null)
  const [confirmClearMode, setConfirmClearMode] = useState<'all' | 'unrecognized' | null>(null)
  const [migrateMsg, setMigrateMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [failedPosters, setFailedPosters] = useState<Record<string, boolean>>({})

  const loadOverview = async (silent = false) => {
    if (!silent) setBusy('load')
    try {
      const res = await api.get(`${base}/overview`)
      const data = res?.data || {}
      // 静默轮询刷新仅更新运行态/统计/历史，不覆盖用户正在表单中编辑的未保存配置
      if (!silent && data.config && typeof data.config === 'object') {
        const nextCfg = normalizeConfig(data.config)
        setConfig(nextCfg)
        setSavedConfig(nextCfg)
        if (data.config.history_type) {
          setViewMode(data.config.history_type)
        }
      }
      if (Array.isArray(data.preset_ranks)) setPresetRanks(data.preset_ranks)
      if (Array.isArray(data.history)) setHistory(data.history)
      if (data.stats) setStats(data.stats)
      if (data.progress) setProgress(data.progress)
    } catch (err: any) {
      if (!silent) toast.error(err?.message || '加载豆瓣榜单Plus 数据失败')
    } finally {
      if (!silent) setBusy(null)
    }
  }

  useEffect(() => {
    void loadOverview(false)
  }, [])

  // 运行中每 2 秒轮询进度（带防重入与卸载取消保护），完成后静默刷新统计与历史
  useEffect(() => {
    if (!progress.running) return
    let cancelled = false
    let inFlight = false
    const timer = window.setInterval(async () => {
      if (cancelled || inFlight) return
      inFlight = true
      try {
        const res = await api.get(`${base}/status`)
        if (cancelled) return
        const p: RunProgress = res?.data || { running: false }
        setProgress(p)
        if (!p.running) {
          void loadOverview(true)
          if (p.last_run?.message) {
            if (p.last_run.success) toast.success(p.last_run.message)
            else toast.warning(p.last_run.message)
          }
        }
      } catch {
        // 忽略瞬态轮询失败
      } finally {
        inFlight = false
      }
    }, 2000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [progress.running, base])

  const isDirty = useMemo(
    () => JSON.stringify(config) !== JSON.stringify(savedConfig),
    [config, savedConfig],
  )

  const saveConfig = async (runNow = false) => {
    setBusy(runNow ? 'save_run' : 'save')
    try {
      const payload = {
        ...config,
        vote: Number(config.vote) || 0,
        release_year: Number(config.release_year) || 0,
        onlyonce: runNow,
      }
      const res = await api.post(`${base}/config`, payload)
      if (res?.success === false) {
        toast.error(res?.message || '保存失败')
        return
      }
      const persisted = res?.data ? normalizeConfig({ ...config, ...res.data }) : normalizeConfig(payload)
      setConfig(persisted)
      setSavedConfig(persisted)
      toast.success(res?.message || '配置已保存')
      if (runNow) {
        setProgress(prev => ({ ...prev, running: true }))
      } else {
        void loadOverview(true)
      }
    } catch (err: any) {
      toast.error(err?.message || '保存配置失败')
    } finally {
      setBusy(null)
    }
  }

  const resetConfig = () => {
    setConfig(normalizeConfig(savedConfig))
  }

  const triggerRun = async (dryRun: boolean) => {
    setBusy(dryRun ? 'dry' : 'run')
    try {
      // Dry-Run 与真实刷新统一走异步模式，避免多榜单超过 35s UDS RPC 超时
      const res = await api.post(`${base}/run`, { dry_run: dryRun, async: true })
      if (res?.success === false) {
        toast.warning(res?.message || '执行失败')
        return
      }
      toast.success(res?.message || (dryRun ? '已启动 Dry-Run 模拟任务' : '已启动榜单刷新'))
      setProgress(prev => ({ ...prev, running: true }))
    } catch (err: any) {
      toast.error(err?.message || '触发运行失败')
    } finally {
      setBusy(null)
    }
  }

  const triggerStop = async () => {
    setBusy('stop')
    try {
      const res = await api.post(`${base}/stop`, {})
      toast.info(res?.message || '已发送停止信号')
      void loadOverview(true)
    } catch (err: any) {
      toast.error(err?.message || '停止失败')
    } finally {
      setBusy(null)
    }
  }

  const deleteSingleHistory = async (unique: string) => {
    if (progress.running) {
      toast.warning('当前有刷新任务正在运行，请停止或等待完成后再删除历史')
      return
    }
    try {
      const res = await api.delete(`${base}/history?key=${encodeURIComponent(unique)}`)
      if (res?.success === false) {
        toast.error(res?.message || '删除失败')
        return
      }
      setHistory(prev => prev.filter(h => h.unique !== unique))
      toast.success('已删除该条历史记录')
      void loadOverview(true)
    } catch (err: any) {
      toast.error(err?.message || '删除失败')
    }
  }

  const clearHistoryByMode = async (mode: 'all' | 'unrecognized') => {
    setBusy('clear')
    try {
      const res = await api.delete(`${base}/history?mode=${mode}`)
      if (res?.success === false) {
        toast.error(res?.message || '清理失败')
        return
      }
      toast.success(res?.message || '历史清理完成')
      void loadOverview(true)
    } catch (err: any) {
      toast.error(err?.message || '清理失败')
    } finally {
      setBusy(null)
      setConfirmClearMode(null)
    }
  }

  const runMigration = async () => {
    if (progress.running) {
      toast.warning('当前有刷新任务正在运行，请停止或等待完成后再执行迁移')
      return
    }
    if (!config.migrate_from_url.trim() || !config.migrate_api_token.trim()) {
      toast.warning('请先填写原 MP 地址与原 MP API Token')
      return
    }
    setBusy('migrate')
    setMigrateMsg(null)
    try {
      const res = await api.post(`${base}/migrate`, {
        migrate_from_url: config.migrate_from_url.trim(),
        migrate_api_token: config.migrate_api_token.trim(),
      })
      const ok = res?.success !== false
      const msg = res?.message || (ok ? '迁移完成' : '迁移失败')
      setMigrateMsg({ ok, text: msg })
      if (ok) {
        toast.success(msg)
        void loadOverview(false)
      } else {
        toast.error(msg)
      }
    } catch (err: any) {
      const msg = err?.message || '迁移请求失败'
      setMigrateMsg({ ok: false, text: msg })
      toast.error(msg)
    } finally {
      setBusy(null)
    }
  }

  const toggleRank = (rankId: string) => {
    setConfig(prev => {
      const cur = Array.isArray(prev.ranks) ? prev.ranks : []
      const next = cur.includes(rankId) ? cur.filter(id => id !== rankId) : [...cur, rankId]
      return { ...prev, ranks: next }
    })
  }

  const displayedHistory = useMemo(() => {
    const q = searchQuery.trim().toLowerCase()
    let list = history
    if (viewMode === '已识别历史') {
      list = list.filter(h => h.status !== '未识别')
    } else if (viewMode === '未识别历史') {
      list = list.filter(h => h.status === '未识别')
    }
    if (statusFilter !== '全部') {
      list = list.filter(h => h.status === statusFilter)
    }
    if (q) {
      list = list.filter(
        h =>
          (h.title || '').toLowerCase().includes(q) ||
          (h.doubanid || '').toLowerCase().includes(q) ||
          (h.tmdbid || '').toLowerCase().includes(q),
      )
    }
    if (viewMode === '最新12条历史') {
      return list.slice(0, 12)
    }
    return list
  }, [history, viewMode, statusFilter, searchQuery])

  const tabOptions = useMemo(
    () => [
      { value: 'history', label: '数据面板', badge: history.length },
      { value: 'config', label: '榜单与过滤配置' },
      { value: 'migrate', label: '从旧 MP 迁移' },
    ],
    [history.length],
  )

  const historySummaryDesc = progress.last_run?.message
    ? `最近执行：${progress.last_run.message}`
    : config.enabled
      ? `定时刷新已启用 · Cron ${config.cron || '0 8 * * *'}`
      : '未启用定时刷新，可点击右上角手动触发或模拟运行'

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧唯一 SegmentedControl 主导航 + 右侧 ≤2 个高频动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl value={tab} onValueChange={setTab} options={tabOptions} size="sm" />
        <div className="flex items-center gap-2 shrink-0">
          {progress.running ? (
            <>
              <Button size="sm" variant="secondary" loading={busy === 'load'} onClick={() => void loadOverview(false)}>
                <RefreshCw className="h-3.5 w-3.5" /> 刷新
              </Button>
              <Button size="sm" variant="danger" loading={busy === 'stop'} onClick={() => void triggerStop()}>
                <Pause className="h-3.5 w-3.5" /> 停止任务
              </Button>
            </>
          ) : (
            <>
              <Button size="sm" variant="secondary" loading={busy === 'dry'} onClick={() => void triggerRun(true)}>
                <FlaskConical className="h-3.5 w-3.5" /> Dry-Run 模拟
              </Button>
              <Button size="sm" variant="primary" loading={busy === 'run'} onClick={() => void triggerRun(false)}>
                <Play className="h-3.5 w-3.5" /> 立即刷新榜单
              </Button>
            </>
          )}
        </div>
      </div>

      {/* 2. 可选状态提示条（运行进度或最近失败告警时展示，常态隐藏） */}
      {progress.running && (
        <InlineNote tone="info">
          <div className="flex flex-wrap items-center gap-2">
            <StatusDot status="warn" pulse />
            <span className="font-medium tabular-nums">
              刷新中 ({progress.feed_index || 0}/{progress.feeds_total || 0}) {progress.current_feed || ''}
            </span>
            {(progress.items_total || 0) > 0 && (
              <Badge tone="info">
                条目 {progress.item_index}/{progress.items_total}
              </Badge>
            )}
          </div>
        </InlineNote>
      )}
      {!progress.running && progress.last_run && !progress.last_run.success && progress.last_run.message && (
        <InlineNote tone="warn">{progress.last_run.message}</InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示，固定 2/4 列 MetricTile） */}
      {tab === 'history' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="历史总计数量"
            value={stats.total ?? 0}
            tone="neutral"
            hint={`已添加订阅 ${stats.added ?? 0} · 库已有 ${stats.media_exists ?? 0}`}
          />
          <MetricTile
            label="已识别数量"
            value={stats.recognized ?? 0}
            tone="ok"
            hint={`订阅已有 ${stats.sub_exists ?? 0} · 条件过滤 ${stats.filtered ?? 0}`}
          />
          <MetricTile
            label="未识别数量"
            value={stats.unrecognized ?? 0}
            tone={stats.unrecognized ? 'warn' : 'neutral'}
            hint="清理未识别后可触发重新识别"
          />
          <MetricTile
            label="已配置榜单数量"
            value={stats.feeds_count ?? 0}
            tone="accent"
            hint={
              config.enabled
                ? `定时开启 · ${config.cron || '0 8 * * *'}`
                : `内置 ${(config.ranks || []).length} 个 + 自定义 RSS`
            }
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {tab === 'history' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="榜单识别历史"
            description={historySummaryDesc}
            actions={
              <>
                <Button
                  size="sm"
                  variant="ghost"
                  loading={busy === 'load'}
                  onClick={() => void loadOverview(false)}
                >
                  <RefreshCw className="h-3.5 w-3.5" /> 刷新
                </Button>
                <Button
                  size="sm"
                  variant="tonal"
                  disabled={!stats.unrecognized || progress.running}
                  onClick={() => setConfirmClearMode('unrecognized')}
                >
                  <Trash2 className="h-3.5 w-3.5" /> 清未识别
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={!history.length || progress.running}
                  onClick={() => setConfirmClearMode('all')}
                >
                  清空全部
                </Button>
              </>
            }
          />

          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {HISTORY_VIEW_OPTIONS.map(opt => (
                  <ChoiceChip
                    key={opt.value}
                    size="sm"
                    selected={viewMode === opt.value}
                    onClick={() => setViewMode(opt.value)}
                  >
                    {opt.label}
                  </ChoiceChip>
                ))}
              </div>
              <div className="w-full max-w-xs">
                <SearchInput
                  size="sm"
                  value={searchQuery}
                  onValueChange={setSearchQuery}
                  placeholder="搜索标题 / TMDB / 豆瓣ID"
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              {STATUS_FILTERS.map(st => (
                <ChoiceChip
                  key={st}
                  size="sm"
                  selected={statusFilter === st}
                  onClick={() => setStatusFilter(st)}
                >
                  {st}
                </ChoiceChip>
              ))}
            </div>
          </div>

          {displayedHistory.length === 0 ? (
            <EmptyState
              icon={<Film className="h-8 w-8 opacity-40" />}
              title="暂无匹配的历史记录"
              description="在「榜单与过滤配置」勾选热门榜单或填写自定义 RSS 后点击「立即刷新榜单」。"
            />
          ) : (
            <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3">
              {displayedHistory.map(item => {
                const href = buildItemHref(item)
                const posterKey = item.unique || item.poster || `${item.title}-${item.time_full}`
                const showPoster = Boolean(item.poster) && !failedPosters[posterKey]
                return (
                  <Well
                    key={item.unique || `${item.title}-${item.time_full}`}
                    padding="sm"
                    className="relative flex gap-3"
                  >
                    <Button
                      size="icon-xs"
                      variant="ghost"
                      disabled={progress.running}
                      onClick={() => void deleteSingleHistory(item.unique)}
                      title={progress.running ? '刷新任务运行期间不可删除历史' : '删除该条历史（下次刷新将重新处理）'}
                      className="absolute top-2 right-2 text-[var(--fg-muted)] hover:text-[var(--status-err)]"
                    >
                      <X className="h-3.5 w-3.5" />
                    </Button>

                    <div
                      style={{ width: 74, height: 110 }}
                      className="shrink-0 rounded-lg overflow-hidden bg-[var(--tile-bg)] flex items-center justify-center"
                    >
                      {showPoster ? (
                        <img
                          src={item.poster}
                          alt={item.title}
                          loading="lazy"
                          referrerPolicy="no-referrer"
                          onError={() =>
                            setFailedPosters(prev => (prev[posterKey] ? prev : { ...prev, [posterKey]: true }))
                          }
                          className="w-full h-full object-cover"
                        />
                      ) : (
                        <Film className="h-6 w-6 text-[var(--fg-muted)] opacity-50" />
                      )}
                    </div>

                    <div className="min-w-0 flex-1 pr-6 flex flex-col justify-between">
                      <div className="space-y-2">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {href ? (
                            <a
                              href={href}
                              target="_blank"
                              rel="noreferrer"
                              className="text-[13px] font-medium text-[var(--fg-primary)] hover:text-[var(--accent-text)] truncate inline-flex items-center gap-1"
                            >
                              <span className="truncate">{item.title}</span>
                              <ExternalLink className="h-3 w-3 shrink-0 opacity-60" />
                            </a>
                          ) : (
                            <span className="text-[13px] font-medium text-[var(--fg-primary)] truncate">
                              {item.title}
                            </span>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5 mp-text-ui text-[var(--fg-secondary)] tabular-nums">
                          <span>{item.type || '未知'}</span>
                          <span>·</span>
                          <span className="font-mono">{item.year || '-'}</span>
                          <span>·</span>
                          <span className="font-mono text-[var(--status-warn)]">
                            ★ {Number(item.vote || 0).toFixed(1)}
                          </span>
                        </div>
                      </div>

                      <div className="mt-2 flex items-center justify-between gap-2">
                        <Badge tone={statusTone(item.status)}>{item.status}</Badge>
                        <span className="mp-text-ui font-mono text-[var(--fg-muted)] tabular-nums">{item.time}</span>
                      </div>
                    </div>
                  </Well>
                )
              })}
            </div>
          )}
        </Surface>
      )}

      {tab === 'config' && (
        <div className="space-y-4">
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="基础策略与过滤参数"
              description="配置定时刷新周期、评分与年份门槛以及豆瓣访问防护策略"
              actions={
                <Button size="sm" variant="tonal" loading={busy === 'save_run'} onClick={() => void saveConfig(true)}>
                  <Play className="h-3.5 w-3.5" /> 保存并立即运行
                </Button>
              }
            />

            {/* 开关网格 */}
            <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
              <SettingRow
                title="启用定时刷新"
                control={
                  <Switch
                    checked={Boolean(config.enabled)}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, enabled: v }))}
                  />
                }
              />
              <SettingRow
                title="使用宿主代理抓 RSS"
                control={
                  <Switch
                    checked={Boolean(config.proxy)}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, proxy: v }))}
                  />
                }
              />
              <SettingRow
                title="订阅剧集全季度"
                control={
                  <Switch
                    checked={config.is_seasons_all !== false}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, is_seasons_all: v }))}
                  />
                }
              />
              <SettingRow
                title="只订阅电影"
                control={
                  <Switch
                    checked={Boolean(config.is_only_movies)}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, is_only_movies: v }))}
                  />
                }
              />
              <SettingRow
                title="豆瓣限流时立即结束"
                control={
                  <Switch
                    checked={Boolean(config.is_exit_ip_rate_limit)}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, is_exit_ip_rate_limit: v }))}
                  />
                }
              />
            </div>

            {/* 参数输入网格 */}
            <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
              <div className="space-y-2">
                <div>
                  <Label>执行周期 (5 位 Cron)</Label>
                  <Input
                    value={config.cron}
                    onChange={(e: any) => setConfig(p => ({ ...p, cron: e.target.value }))}
                    placeholder="留空默认 0 8 * * *（每天 08:00）"
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {CRON_PRESETS.map(pr => (
                    <ChoiceChip
                      key={pr.value}
                      size="sm"
                      selected={config.cron === pr.value}
                      onClick={() => setConfig(p => ({ ...p, cron: pr.value }))}
                    >
                      {pr.label}
                    </ChoiceChip>
                  ))}
                </div>
              </div>

              <div>
                <Label>随机休眠范围 (秒)</Label>
                <Input
                  value={config.sleep_time}
                  onChange={(e: any) => setConfig(p => ({ ...p, sleep_time: e.target.value }))}
                  placeholder="默认 3,10（降低豆瓣访问频率）"
                />
              </div>

              <div>
                <Label>最低评分过滤</Label>
                <NumberInput
                  min={0}
                  max={10}
                  step={0.1}
                  value={Number(config.vote ?? 0)}
                  onValueChange={(v: number) => setConfig(p => ({ ...p, vote: Number.isFinite(v) ? v : 0 }))}
                  placeholder="评分大于等于该值才订阅（0 不限）"
                />
              </div>

              <div>
                <Label>最早上映年份</Label>
                <NumberInput
                  min={0}
                  max={2099}
                  step={1}
                  value={Number(config.release_year ?? 0)}
                  onValueChange={(v: number) =>
                    setConfig(p => ({ ...p, release_year: Number.isFinite(v) ? Math.trunc(v) : 0 }))
                  }
                  placeholder="年份大于等于该值才订阅（0 不限）"
                />
              </div>

              <div>
                <Label>自定义 RSSHub 域名（可选）</Label>
                <Input
                  value={config.rsshub_host || ''}
                  onChange={(e: any) => setConfig(p => ({ ...p, rsshub_host: e.target.value }))}
                  placeholder="默认 https://rsshub.app（支持自建如 http://192.168.1.10:1200）"
                />
              </div>

              <div>
                <Label>默认数据面板视图</Label>
                <Select
                  value={config.history_type}
                  onValueChange={(val: string) => setConfig(p => ({ ...p, history_type: val }))}
                  options={HISTORY_VIEW_OPTIONS}
                />
              </div>
            </div>
          </Surface>

          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="内置榜单与自定义 RSS"
              description="勾选内置豆瓣热门榜单，或按行补充自定义 RSSHub 地址与分流规则"
              actions={<Badge tone="accent">已选 {(config.ranks || []).length} 个内置榜单</Badge>}
            />

            {/* 8 大豆瓣热门榜单多选 */}
            <Well padding="sm" className="space-y-2">
              <Label className="mb-0">内置豆瓣热门榜单（点击多选）</Label>
              <div className="flex flex-wrap gap-2">
                {presetRanks.map(rank => {
                  const selected = (config.ranks || []).includes(rank.id)
                  return (
                    <ChoiceChip
                      key={rank.id}
                      selected={selected}
                      onClick={() => toggleRank(rank.id)}
                    >
                      {selected && <Check className="h-3.5 w-3.5" />}
                      {rank.title}
                    </ChoiceChip>
                  )
                })}
              </div>
            </Well>

            {/* 自定义 RSS 地址 */}
            <div className="space-y-2">
              <div>
                <Label>自定义榜单 RSS 地址（每行一条）</Label>
                <Textarea
                  rows={5}
                  value={config.rss_addrs}
                  onChange={(e: any) => setConfig(p => ({ ...p, rss_addrs: e.target.value }))}
                  placeholder={`https://rsshub.app/douban/movie/ustop\nhttps://rsshub.app/douban/doulist/44852852;/movies#/tv#/anime;@movies@`}
                />
              </div>
              <InlineNote tone="info">
                每行一个地址，完全兼容原版分号语法：第一个分号后为下载保存路径（可用 <code>#</code> 按 <code>电影#电视剧#动漫</code> 分流），第二个分号后可用 <code>@movies@</code> 或 <code>@tv@</code> 限定订阅类型（如 <code>url;;@tv@</code>）。
              </InlineNote>
            </div>
          </Surface>
        </div>
      )}

      {tab === 'migrate' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="从旧版 MoviePilot 迁移"
            description="直接同步原实例「豆瓣榜单Plus」的全部配置与历史去重记录"
          />

          <InlineNote tone="info">
            可从旧版 Python MoviePilot（v1/v2）或另一台 Go 版实例直接迁移「豆瓣榜单Plus」的全部配置与历史去重记录。请确保原 MP 已安装并启用 <code>DoubanRankPlus</code> 插件。
          </InlineNote>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <div>
              <Label>原 MP 地址</Label>
              <Input
                value={config.migrate_from_url}
                onChange={(e: any) => setConfig(p => ({ ...p, migrate_from_url: e.target.value }))}
                placeholder="例如 http://192.168.1.10:3000"
              />
            </div>
            <div>
              <Label>原 MP API Token</Label>
              <Input
                type="text"
                autoComplete="off"
                className="font-mono text-xs mp-privacy"
                value={config.migrate_api_token}
                onChange={(e: any) => setConfig(p => ({ ...p, migrate_api_token: e.target.value }))}
                placeholder="原 MP 的 API_TOKEN"
              />
            </div>
          </div>

          {migrateMsg && (
            <InlineNote tone={migrateMsg.ok ? 'ok' : 'err'}>{migrateMsg.text}</InlineNote>
          )}

          <div className="flex items-center justify-end gap-2">
            <Button
              size="sm"
              variant="primary"
              disabled={progress.running}
              loading={busy === 'migrate'}
              onClick={() => void runMigration()}
            >
              <Download className="h-3.5 w-3.5" /> 立即迁移配置与历史
            </Button>
          </div>
        </Surface>
      )}

      {/* 5. 统一未保存吸底栏 */}
      <UnsavedChangesBar
        visible={isDirty}
        saving={busy === 'save'}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void saveConfig(false)}
        onDiscard={resetConfig}
      />

      {/* 清理历史确认弹窗 */}
      {DangerConfirmDialog ? (
        <DangerConfirmDialog
          open={confirmClearMode !== null}
          onOpenChange={(open: boolean) => {
            if (!open) setConfirmClearMode(null)
          }}
          title={confirmClearMode === 'all' ? '清空全部历史记录？' : '清理未识别历史记录？'}
          description={
            confirmClearMode === 'all'
              ? '清空后，下次刷新榜单时将重新识别并评估榜单中的所有条目（已存在的媒体库影片与订阅会自动跳过）。'
              : '仅删除状态为「未识别」的历史记录，方便下次刷新时重新尝试匹配识别。'
          }
          confirmText="确认清理"
          loading={busy === 'clear'}
          onConfirm={() => {
            if (confirmClearMode) void clearHistoryByMode(confirmClearMode)
          }}
        />
      ) : (
        <ConfirmDialog
          open={confirmClearMode !== null}
          onOpenChange={(open: boolean) => {
            if (!open) setConfirmClearMode(null)
          }}
          title={confirmClearMode === 'all' ? '清空全部历史记录？' : '清理未识别历史记录？'}
          description={
            confirmClearMode === 'all'
              ? '清空后，下次刷新榜单时将重新识别并评估榜单中的所有条目（已存在的媒体库影片与订阅会自动跳过）。'
              : '仅删除状态为「未识别」的历史记录，方便下次刷新时重新尝试匹配识别。'
          }
          confirmText="确认清理"
          tone="danger"
          loading={busy === 'clear'}
          onConfirm={() => {
            if (confirmClearMode) void clearHistoryByMode(confirmClearMode)
          }}
        />
      )}
    </div>
  )
}
