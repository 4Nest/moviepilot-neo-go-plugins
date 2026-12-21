import { useCallback, useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

type ServiceMode = 'builtin' | 'external' | 'remap_only'
type RemapDirection = 'split' | 'merge'
type TabKey = 'overview' | 'config' | 'sandbox' | 'history'

interface CureConfig {
  enabled: boolean
  service_mode: ServiceMode
  remap_direction: RemapDirection
  proxy_bind_host: string
  proxy_port: number
  external_url: string
  management_token: string
  tmdb_api_url: string
  bangumi_api_url: string
  tvdb_api_url: string
  use_host_proxy: boolean
  bangumi_use_proxy: boolean
  cure_source_url: string
  custom_rules_json: string
  enable_correction: boolean
  anime_only: boolean
  assume_season_by_window: boolean
  production_cycle_gap_days: number
  grace_episodes: number
  history_max_records: number
}

interface ProxyStatus {
  running: boolean
  listen_addr?: string
  access_url?: string
  started_at?: string
  last_error?: string
  req_count: number
  rewrite_hits: number
  cached_plans: number
}

interface ExternalHealth {
  connected: boolean
  service?: string
  status?: string
  version?: string
  latency_ms?: number
  error?: string
}

interface HostCapabilities {
  core_version?: string
  episode_remap: boolean
  tmdb_tv_episodes: boolean
  net_fetch: boolean
}

interface RulesSummary {
  remote_count: number
  custom_count: number
  effective_count: number
  last_refreshed_at?: string
  last_source_url?: string
  last_error?: string
}

interface HistoryStats {
  total_calls: number
  changed_count: number
  unchanged_count: number
  skipped_count: number
  failed_count: number
  last_hit_at?: string
}

interface CureSeasonRule {
  season_number: number
  name?: string
  episode_count: number
}

interface RuleView {
  tmdb_id: number
  name: string
  source: 'custom' | 'remote'
  season_count: number
  total_episodes: number
  seasons: CureSeasonRule[]
}

interface UpstreamProbeItem {
  name: string
  state: 'available' | 'degraded' | 'failed' | 'unknown'
  reachable: boolean | null
  available: boolean | null
  status_code: number | null
  latency_ms: number | null
  message: string
  slot_start?: number
  slot_end?: number
  checked_at?: number | null
}

interface UpstreamSeriesView {
  name: string
  latest: UpstreamProbeItem | null
  samples: UpstreamProbeItem[]
  stats: {
    sample_count: number
    reachable_count: number
    reachability_percent: number | null
    latency_sample_count: number
    avg_latency_ms: number | null
    p90_latency_ms: number | null
  }
}

interface UpstreamHistorySnapshot {
  interval_seconds: number
  window_hours: number
  checked_at: number | null
  items: UpstreamSeriesView[]
}

interface CorrectionRecord {
  key: string
  tmdb_id: number
  media_title: string
  resource_title: string
  resource_subtitle?: string
  scene: string
  result: 'changed' | 'unchanged' | 'skipped' | 'failed'
  strategy?: string
  strategy_name?: string
  original_range?: string
  final_range?: string
  reason?: string
  hit_count: number
  first_seen_at: string
  updated_at: string
}

interface SandboxResult {
  original_range: string
  final_range: string
  changed: boolean
  skipped: boolean
  strategy: string
  strategy_name: string
  reason: string
  segments?: Array<{ season: number; episodes: number[] }>
  rejected_candidates?: Array<{
    strategy_name: string
    target_range: { begin: { season: number; episode: number }; end: { season: number; episode: number } }
    rejected_reason?: string
  }>
  direction: string
  rule_source?: string
  rule_name?: string
  mapping_size: number
  known_season_counts?: Array<{ season: number; count: number }>
}

const MASK_TOKEN = '********'

const DEFAULT_CONFIG: CureConfig = {
  enabled: false,
  service_mode: 'builtin',
  remap_direction: 'split',
  proxy_bind_host: '127.0.0.1',
  proxy_port: 8632,
  external_url: 'http://127.0.0.1:8632',
  management_token: '',
  tmdb_api_url: 'https://api.themoviedb.org',
  bangumi_api_url: 'https://api.bgm.tv',
  tvdb_api_url: 'https://api4.thetvdb.com/v4',
  use_host_proxy: true,
  bangumi_use_proxy: true,
  cure_source_url: 'https://raw.githubusercontent.com/wikrin/CureTMDb/main/tv.json',
  custom_rules_json: '',
  enable_correction: true,
  anime_only: true,
  assume_season_by_window: false,
  production_cycle_gap_days: 70,
  grace_episodes: 2,
  history_max_records: 2000,
}

interface SandboxPreset {
  id: string
  label: string
  tmdb_id: string
  title: string
  subtitle: string
  year: string
  publish_time: string
  begin_season: string
  end_season: string
  begin_episode: string
  end_episode: string
  direction: RemapDirection
  assume_season_by_window: boolean
  mock_seasons: string
  mock_rule_seasons: string
}

const SANDBOX_PRESETS: SandboxPreset[] = [
  {
    id: 'split-single',
    label: '累计集号拆分 (S01E25 → S02E01)',
    tmdb_id: '220542',
    title: '[ExampleSub] Kusuriya no Hitorigoto - 25 [1080p].mkv',
    subtitle: '第25话 简日双语',
    year: '2025',
    publish_time: '2025-01-10',
    begin_season: '1',
    end_season: '1',
    begin_episode: '25',
    end_episode: '25',
    direction: 'split',
    assume_season_by_window: false,
    mock_seasons: '1:24,2:24',
    mock_rule_seasons: '1:24,2:24',
  },
  {
    id: 'split-cross-season',
    label: '跨季合集拆分 (S01E01-E24 → Segments)',
    tmdb_id: '240411',
    title: '[ExampleSub] Dandadan 01-24 Complete [1080p]',
    subtitle: '全24集 跨两季合集',
    year: '2025',
    publish_time: '2025-10-01',
    begin_season: '1',
    end_season: '1',
    begin_episode: '1',
    end_episode: '24',
    direction: 'split',
    assume_season_by_window: false,
    mock_seasons: '1:12,2:12',
    mock_rule_seasons: '1:12,2:12',
  },
  {
    id: 'merge-reverse',
    label: '免代理反向合并 (S02E01 → S01E25)',
    tmdb_id: '220542',
    title: '[ExampleSub] Kusuriya no Hitorigoto S02E01 [1080p].mkv',
    subtitle: '第二季第1话',
    year: '2025',
    publish_time: '2025-01-10',
    begin_season: '2',
    end_season: '2',
    begin_episode: '1',
    end_episode: '1',
    direction: 'merge',
    assume_season_by_window: false,
    mock_seasons: '1:48',
    mock_rule_seasons: '1:24,2:24',
  },
  {
    id: 'abs-overflow',
    label: '无规则累计集定位 (S01E15 → S02E03)',
    tmdb_id: '999001',
    title: '[ExampleSub] Sample Anime - 15 [1080p].mkv',
    subtitle: '第15话',
    year: '2025',
    publish_time: '2025-04-20',
    begin_season: '1',
    end_season: '1',
    begin_episode: '15',
    end_episode: '15',
    direction: 'split',
    assume_season_by_window: false,
    mock_seasons: '1:12,2:12',
    mock_rule_seasons: '',
  },
]

const UPSTREAM_LABELS: Record<string, string> = {
  tmdb: 'TMDB API',
  tvdb: 'TheTVDB v4',
  bangumi: 'Bangumi API',
  curetmdb: 'CureTMDb 规则源',
}

const RESULT_META: Record<string, { label: string; tone: 'ok' | 'info' | 'warn' | 'err' | 'neutral' }> = {
  changed: { label: '已改写', tone: 'ok' },
  unchanged: { label: '保持原范围', tone: 'info' },
  skipped: { label: '已跳过', tone: 'neutral' },
  failed: { label: '失败', tone: 'err' },
}

const SCENE_LABELS: Record<string, string> = {
  search: '搜索',
  rss: 'RSS',
  subscribe: '订阅',
  transfer: '整理',
  recognize: '识别',
}

function normalizeConfig(raw: Partial<CureConfig> | null | undefined): CureConfig {
  const c = { ...DEFAULT_CONFIG, ...(raw || {}) }
  return {
    ...c,
    enabled: Boolean(c.enabled),
    service_mode: (['builtin', 'external', 'remap_only'].includes(c.service_mode) ? c.service_mode : 'builtin') as ServiceMode,
    remap_direction: (c.remap_direction === 'merge' ? 'merge' : 'split') as RemapDirection,
    proxy_bind_host: String(c.proxy_bind_host || '127.0.0.1'),
    proxy_port: Number(c.proxy_port) || 8632,
    external_url: String(c.external_url || 'http://127.0.0.1:8632'),
    management_token: String(c.management_token || ''),
    tmdb_api_url: String(c.tmdb_api_url || 'https://api.themoviedb.org'),
    bangumi_api_url: String(c.bangumi_api_url || 'https://api.bgm.tv'),
    tvdb_api_url: String(c.tvdb_api_url || 'https://api4.thetvdb.com/v4'),
    use_host_proxy: c.use_host_proxy !== false,
    bangumi_use_proxy: c.bangumi_use_proxy !== false,
    cure_source_url: String(c.cure_source_url ?? DEFAULT_CONFIG.cure_source_url),
    custom_rules_json: String(c.custom_rules_json || ''),
    enable_correction: c.enable_correction !== false,
    anime_only: c.anime_only !== false,
    assume_season_by_window: Boolean(c.assume_season_by_window),
    production_cycle_gap_days: Number(c.production_cycle_gap_days) || 70,
    grace_episodes: Number.isFinite(Number(c.grace_episodes)) ? Number(c.grace_episodes) : 2,
    history_max_records: Number(c.history_max_records) || 2000,
  }
}

function formatSlotTime(unixSec?: number): string {
  if (!unixSec) return ''
  const d = new Date(unixSec * 1000)
  const hh = String(d.getHours()).padStart(2, '0')
  const mm = String(d.getMinutes()).padStart(2, '0')
  return `${hh}:${mm}`
}

function slotToneClass(state: UpstreamProbeItem['state']): string {
  switch (state) {
    case 'available':
      return 'bg-[var(--status-ok)]'
    case 'degraded':
      return 'bg-[var(--status-warn)]'
    case 'failed':
      return 'bg-[var(--status-err)]'
    default:
      return 'bg-[var(--border-subtle)]'
  }
}

function parseSeasonCountsText(raw: string): CureSeasonRule[] | null {
  const parts = raw
    .split(/[,，\s]+/)
    .map(s => s.trim())
    .filter(Boolean)
  if (parts.length === 0) return null
  const out: CureSeasonRule[] = []
  for (let i = 0; i < parts.length; i++) {
    const n = Number(parts[i])
    if (!Number.isInteger(n) || n < 1 || n > 5000) return null
    out.push({
      season_number: i + 1,
      name: `第 ${i + 1} 季`,
      episode_count: n,
    })
  }
  return out
}

export default function CureTMDbAnimePanel({ pluginId, sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    Well: HostWell,
    SectionHeader: HostSectionHeader,
    MetricTile: HostMetricTile,
    SettingRow: HostSettingRow,
    ChoiceChip: HostChoiceChip,
    SegmentedControl,
    Button,
    Badge,
    Input,
    Textarea,
    Label,
    Switch,
    InlineNote,
    DangerConfirmDialog,
    ConfirmDialog,
    UnsavedChangesBar,
    EmptyState,
  } = ui
  const {
    Activity,
    AlertTriangle,
    Check,
    CheckCircle2,
    Copy,
    Edit3,
    Film,
    FlaskConical,
    Globe,
    Pause,
    Play,
    Plus,
    Power,
    RefreshCw,
    RotateCcw,
    ScrollText,
    Search,
    Settings,
    ShieldCheck,
    Sparkles,
    Trash2,
    Zap,
  } = lucide

  const Well =
    HostWell ||
    function FallbackWell({ padding = 'sm', className = '', children, ...props }: any) {
      const padCls = padding === 'none' ? 'p-0' : padding === 'md' ? 'p-4' : 'p-3'
      return (
        <div className={`mp-well ${padCls} ${className}`} {...props}>
          {children}
        </div>
      )
    }

  const SectionHeader =
    HostSectionHeader ||
    function FallbackSectionHeader({ title, description, actions, className = '' }: any) {
      return (
        <div className={`flex items-center justify-between gap-3 ${className}`}>
          <div className="min-w-0">
            <h2 className="text-[13.5px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)] leading-5">{title}</h2>
            {description && <p className="mt-1 text-xs text-[var(--fg-muted)] truncate">{description}</p>}
          </div>
          {actions && <div className="flex items-center gap-2 shrink-0">{actions}</div>}
        </div>
      )
    }

  const MetricTile =
    HostMetricTile ||
    function FallbackMetricTile({ label, value, hint, tone = 'neutral', icon, className = '' }: any) {
      const toneMap: Record<string, string> = {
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
          <div className={`mt-1.5 text-[20px] font-semibold tracking-[-0.02em] leading-7 tabular-nums truncate ${toneMap[tone] || toneMap.neutral}`}>
            {value}
          </div>
          {hint && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4 truncate">{hint}</div>}
        </Surface>
      )
    }

  const SettingRow =
    HostSettingRow ||
    function FallbackSettingRow({ title, description, control, disabled = false, className = '', ...props }: any) {
      return (
        <div className={`mp-well flex items-center justify-between gap-3 px-4 py-3 min-h-[44px] ${disabled ? 'opacity-60' : ''} ${className}`} {...props}>
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
            {description && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
          </div>
          <div className="shrink-0 flex items-center gap-2">{control}</div>
        </div>
      )
    }

  const ChoiceChip =
    HostChoiceChip ||
    function FallbackChoiceChip({ selected = false, size = 'md', className = '', type = 'button', children, ...props }: any) {
      return (
        <button
          type={type}
          aria-pressed={selected}
          className={`inline-flex items-center justify-center gap-1.5 rounded-lg border text-xs font-medium whitespace-nowrap transition-colors cursor-pointer disabled:pointer-events-none disabled:opacity-50 ${
            size === 'sm' ? 'h-7 px-2.5' : 'h-8 px-3'
          } ${
            selected
              ? 'bg-[var(--accent-soft)] text-[var(--accent-text)] border-[color-mix(in_srgb,var(--accent-primary)_42%,transparent)]'
              : 'bg-[var(--tile-bg)] text-[var(--fg-secondary)] border-transparent hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)]'
          } ${className}`}
          {...props}
        >
          {children}
        </button>
      )
    }

  const ConfirmModal = DangerConfirmDialog || ConfirmDialog
  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [activeTab, setActiveTab] = useState<TabKey>('overview')
  const [initialLoaded, setInitialLoaded] = useState(false)
  const [config, setConfig] = useState<CureConfig>(() => normalizeConfig(DEFAULT_CONFIG))
  const [savedConfig, setSavedConfig] = useState<CureConfig | null>(null)

  // 数字输入框字符串草稿（允许退格清空重输，不弹回默认值）
  const [numDraft, setNumDraft] = useState({
    proxy_port: '8632',
    grace_episodes: '2',
    production_cycle_gap_days: '70',
    history_max_records: '2000',
  })

  // 掩码管理令牌独立编辑态（不将 ******** 放进密码框避免误改破坏原密钥）
  const [tokenInput, setTokenInput] = useState('')
  const [clearSavedToken, setClearSavedToken] = useState(false)

  const [proxyStatus, setProxyStatus] = useState<ProxyStatus>({ running: false, req_count: 0, rewrite_hits: 0, cached_plans: 0 })
  const [externalHealth, setExternalHealth] = useState<ExternalHealth | null>(null)
  const [hostCaps, setHostCaps] = useState<HostCapabilities>({
    episode_remap: false,
    tmdb_tv_episodes: false,
    net_fetch: false,
  })
  const [rulesSummary, setRulesSummary] = useState<RulesSummary>({ remote_count: 0, custom_count: 0, effective_count: 0 })
  const [stats, setStats] = useState<HistoryStats>({ total_calls: 0, changed_count: 0, unchanged_count: 0, skipped_count: 0, failed_count: 0 })
  const [effectiveAddress, setEffectiveAddress] = useState<string>('')
  const [busy, setBusy] = useState<string | null>(null)
  const [copiedAddr, setCopiedAddr] = useState(false)

  // 上游监测
  const [upstreamHistory, setUpstreamHistory] = useState<UpstreamHistorySnapshot | null>(null)
  const [liveProbeItems, setLiveProbeItems] = useState<UpstreamProbeItem[] | null>(null)

  // 规则浏览与快捷自定义编辑
  const [ruleItems, setRuleItems] = useState<RuleView[]>([])
  const [ruleTotal, setRuleTotal] = useState(0)
  const [rulePage, setRulePage] = useState(1)
  const [ruleQuery, setRuleQuery] = useState('')
  const [ruleSourceFilter, setRuleSourceFilter] = useState<'' | 'custom' | 'remote'>('')
  const [customDraftId, setCustomDraftId] = useState('')
  const [customDraftName, setCustomDraftName] = useState('')
  const [customDraftCounts, setCustomDraftCounts] = useState('12, 12')
  const [confirmDeleteRuleID, setConfirmDeleteRuleID] = useState<number | null>(null)

  // 沙盒
  const [sandboxForm, setSandboxForm] = useState<SandboxPreset>(SANDBOX_PRESETS[0])
  const [sandboxResult, setSandboxResult] = useState<SandboxResult | null>(null)

  // 修正历史
  const [historyItems, setHistoryItems] = useState<CorrectionRecord[]>([])
  const [historyTotal, setHistoryTotal] = useState(0)
  const [historyPage, setHistoryPage] = useState(1)
  const [historyQuery, setHistoryQuery] = useState('')
  const [historyResultFilter, setHistoryResultFilter] = useState('')
  const [historySceneFilter, setHistorySceneFilter] = useState('')
  const [confirmCleanupScope, setConfirmCleanupScope] = useState<'all' | 'filtered' | null>(null)

  const syncFormFromConfig = useCallback((next: CureConfig) => {
    setConfig(next)
    setSavedConfig(next)
    setNumDraft({
      proxy_port: String(next.proxy_port),
      grace_episodes: String(next.grace_episodes),
      production_cycle_gap_days: String(next.production_cycle_gap_days),
      history_max_records: String(next.history_max_records),
    })
    setTokenInput('')
    setClearSavedToken(false)
  }, [])

  // 运行时已生效配置（总览状态与快捷启停严格基于 savedConfig，不混读未保存草稿）
  const runtimeCfg = savedConfig ?? config
  const hasSavedToken = Boolean(savedConfig?.management_token === MASK_TOKEN && !clearSavedToken)
  const customJsonUnsaved = Boolean(savedConfig && config.custom_rules_json !== savedConfig.custom_rules_json)
  const cureSourceUnsaved = Boolean(savedConfig && config.cure_source_url !== savedConfig.cure_source_url)

  const buildPendingSavePayload = useCallback(
    (baseCfg: CureConfig): CureConfig => {
      const next: CureConfig = {
        ...baseCfg,
        proxy_port: Number(numDraft.proxy_port) || baseCfg.proxy_port,
        grace_episodes: numDraft.grace_episodes.trim() === '' ? baseCfg.grace_episodes : Number(numDraft.grace_episodes),
        production_cycle_gap_days: Number(numDraft.production_cycle_gap_days) || baseCfg.production_cycle_gap_days,
        history_max_records: Number(numDraft.history_max_records) || baseCfg.history_max_records,
      }
      if (tokenInput.trim() !== '') {
        next.management_token = tokenInput.trim()
      } else if (clearSavedToken) {
        next.management_token = ''
      } else if (savedConfig?.management_token === MASK_TOKEN) {
        next.management_token = MASK_TOKEN
      }
      return next
    },
    [clearSavedToken, numDraft, savedConfig, tokenInput],
  )

  const isDirty = useMemo(() => {
    if (!savedConfig) return false
    if (tokenInput.trim() !== '' || clearSavedToken) return true
    if (
      numDraft.proxy_port !== String(savedConfig.proxy_port) ||
      numDraft.grace_episodes !== String(savedConfig.grace_episodes) ||
      numDraft.production_cycle_gap_days !== String(savedConfig.production_cycle_gap_days) ||
      numDraft.history_max_records !== String(savedConfig.history_max_records)
    ) {
      return true
    }
    return JSON.stringify(config) !== JSON.stringify(savedConfig)
  }, [clearSavedToken, config, numDraft, savedConfig, tokenInput])

  const applyOverviewPayload = useCallback(
    (data: any, overwriteForm: boolean) => {
      if (!data || typeof data !== 'object') return
      if (overwriteForm && data.config) {
        syncFormFromConfig(normalizeConfig(data.config))
      }
      if (data.proxy_status) setProxyStatus(data.proxy_status)
      if (data.external_health !== undefined) setExternalHealth(data.external_health || null)
      if (data.host_capabilities) setHostCaps(data.host_capabilities)
      if (data.rules_summary) setRulesSummary(data.rules_summary)
      if (data.stats) setStats(data.stats)
      if (typeof data.effective_address === 'string') setEffectiveAddress(data.effective_address)
    },
    [syncFormFromConfig],
  )

  const loadOverview = useCallback(
    async (overwriteForm = true, silent = false) => {
      if (!silent) setBusy('load')
      try {
        const res = await api.get(`${base}/overview`)
        if (res?.success === false) {
          if (!silent) toast.error(res?.message || '加载番剧分季修正配置失败')
          return
        }
        applyOverviewPayload(res?.data, overwriteForm)
      } catch (err: any) {
        if (!silent) toast.error(err?.message || '加载插件概览失败')
        setSavedConfig(prev => prev ?? normalizeConfig(DEFAULT_CONFIG))
      } finally {
        setInitialLoaded(true)
        if (!silent) setBusy(null)
      }
    },
    [api, applyOverviewPayload, base, toast],
  )

  const loadUpstreamHistory = useCallback(async () => {
    try {
      const res = await api.get(`${base}/upstreams/history`)
      if (res?.success !== false && res?.data) {
        setUpstreamHistory(res.data)
      }
    } catch {
      // 静默忽略
    }
  }, [api, base])

  const loadRules = useCallback(
    async (page = rulePage, query = ruleQuery, source = ruleSourceFilter) => {
      try {
        const qs = new URLSearchParams({
          page: String(page),
          page_size: '15',
          query,
          source,
        })
        const res = await api.get(`${base}/rules/list?${qs.toString()}`)
        if (res?.success === false) {
          toast.error(res?.message || '加载规则列表失败')
          return
        }
        if (res?.data) {
          const total = Number(res.data.total) || 0
          const maxPage = Math.max(1, Math.ceil(total / 15))
          if (page > maxPage && total > 0) {
            setRulePage(maxPage)
            return
          }
          setRuleItems(Array.isArray(res.data.items) ? res.data.items : [])
          setRuleTotal(total)
          if (res.data.summary) setRulesSummary(res.data.summary)
        }
      } catch (err: any) {
        toast.error(err?.message || '加载规则列表失败')
      }
    },
    [api, base, rulePage, ruleQuery, ruleSourceFilter, toast],
  )

  const loadHistory = useCallback(
    async (page = historyPage, query = historyQuery, result = historyResultFilter, scene = historySceneFilter) => {
      try {
        const qs = new URLSearchParams({
          page: String(page),
          page_size: '20',
          query,
          result,
          scene,
        })
        const res = await api.get(`${base}/history?${qs.toString()}`)
        if (res?.success === false) {
          toast.error(res?.message || '加载修正历史失败')
          return
        }
        if (res?.data) {
          setHistoryItems(Array.isArray(res.data.items) ? res.data.items : [])
          setHistoryTotal(Number(res.data.total) || 0)
          if (res.data.stats) setStats(res.data.stats)
        }
      } catch (err: any) {
        toast.error(err?.message || '加载修正历史失败')
      }
    },
    [api, base, historyPage, historyQuery, historyResultFilter, historySceneFilter, toast],
  )

  useEffect(() => {
    void loadOverview(true, false)
    void loadUpstreamHistory()
  }, [loadOverview, loadUpstreamHistory])

  useEffect(() => {
    if (activeTab === 'config') {
      void loadRules(rulePage, ruleQuery, ruleSourceFilter)
    } else if (activeTab === 'history') {
      void loadHistory(historyPage, historyQuery, historyResultFilter, historySceneFilter)
    }
  }, [activeTab, rulePage, ruleQuery, ruleSourceFilter, historyPage, historyQuery, historyResultFilter, historySceneFilter, loadRules, loadHistory])

  const saveConfig = async (overrideCfg?: CureConfig, keepDraft = false) => {
    const payload = overrideCfg ?? buildPendingSavePayload(config)
    setBusy('save')
    try {
      const res = await api.post(`${base}/config`, payload)
      if (res?.success === false) {
        toast.error(res?.message || '保存配置失败')
        return
      }
      if (res?.data?.overview) {
        if (keepDraft && res.data.overview.config) {
          const nextSaved = normalizeConfig(res.data.overview.config)
          setSavedConfig(nextSaved)
          setConfig(prev => ({ ...prev, enabled: nextSaved.enabled }))
          applyOverviewPayload(res.data.overview, false)
        } else {
          applyOverviewPayload(res.data.overview, true)
        }
      } else {
        syncFormFromConfig(normalizeConfig(payload))
      }
      if (res?.data?.warning) {
        toast.warning(res.data.warning)
      } else {
        toast.success(res?.message || '配置已保存并生效')
      }
      if (rulePage !== 1) {
        setRulePage(1)
      } else {
        void loadRules(1, ruleQuery, ruleSourceFilter)
      }
    } catch (err: any) {
      toast.error(err?.message || '保存配置失败')
    } finally {
      setBusy(null)
    }
  }

  const togglePluginEnabled = async () => {
    // 仅基于已保存的运行配置切换启停，避免意外提交配置页中尚未审核的草稿改动
    const nextRuntime: CureConfig = {
      ...runtimeCfg,
      enabled: !runtimeCfg.enabled,
    }
    if (isDirty) {
      toast.info('已按当前生效配置切换启停（配置页未保存草稿已保留）')
    }
    await saveConfig(nextRuntime, isDirty)
  }

  const controlProxy = async (action: 'start' | 'stop' | 'restart' | 'probe') => {
    setBusy(`proxy-${action}`)
    try {
      const res = await api.post(`${base}/proxy/control`, { action })
      if (res?.data?.overview) {
        applyOverviewPayload(res.data.overview, false)
      }
      if (res?.success === false) {
        toast.error(res?.message || '操作失败')
        return
      }
      if (action === 'probe') {
        if (res?.data?.connected) {
          toast.success('代理服务连通正常')
        } else {
          toast.warning(res?.data?.external_health?.error || '代理服务未运行或不可达')
        }
      } else {
        toast.success(res?.message || '操作成功')
      }
    } catch (err: any) {
      if (err?.payload?.data?.overview) {
        applyOverviewPayload(err.payload.data.overview, false)
      }
      toast.error(err?.message || '控制服务失败')
    } finally {
      setBusy(null)
    }
  }

  const refreshRules = async () => {
    if (cureSourceUnsaved) {
      toast.warning('你修改了规则源地址但尚未保存，请先保存配置后再拉取新地址')
      return
    }
    setBusy('refresh-rules')
    try {
      const res = await api.post(`${base}/rules/refresh`, {})
      if (res?.data?.summary) setRulesSummary(res.data.summary)
      if (res?.success === false) {
        toast.error(res?.message || '规则源刷新失败')
        return
      }
      toast.success(res?.message || '规则源已更新')
      if (rulePage !== 1) {
        setRulePage(1)
      } else {
        void loadRules(1, ruleQuery, ruleSourceFilter)
      }
    } catch (err: any) {
      if (err?.payload?.data?.summary) {
        setRulesSummary(err.payload.data.summary)
      }
      toast.error(err?.message || '规则源刷新失败')
    } finally {
      setBusy(null)
    }
  }

  const probeUpstreams = async () => {
    setBusy('probe-upstreams')
    try {
      const res = await api.post(`${base}/upstreams/probe`, {})
      if (res?.success === false) {
        toast.error(res?.message || '探测失败')
        return
      }
      if (Array.isArray(res?.data?.items)) {
        setLiveProbeItems(res.data.items)
      }
      if (res?.data?.external_health) {
        setExternalHealth(res.data.external_health)
      }
      toast.success('已完成即时上游连通性检测（不影响自动巡检统计）')
    } catch (err: any) {
      toast.error(err?.message || '上游探测失败')
    } finally {
      setBusy(null)
    }
  }

  const upsertCustomRule = async () => {
    if (customJsonUnsaved) {
      toast.warning('高级 JSON 编辑器中有未保存改动，请先保存或放弃后再使用快捷表单')
      return
    }
    const id = Number(customDraftId.trim())
    if (!Number.isInteger(id) || id <= 0) {
      toast.error('请输入有效的正整数 TMDB ID')
      return
    }
    const seasons = parseSeasonCountsText(customDraftCounts)
    if (!seasons) {
      toast.error('季度集数格式无效，请输入逗号分隔的正整数，如 12, 12 或 24, 24')
      return
    }
    setBusy('custom-rule')
    try {
      const res = await api.post(`${base}/rules/custom`, {
        action: 'upsert',
        tmdb_id: id,
        name: customDraftName.trim() || `TMDB #${id}`,
        seasons,
      })
      if (res?.success === false) {
        toast.error(res?.message || '保存自定义规则失败')
        return
      }
      const nextJSON = String(res?.data?.custom_rules_json || '')
      setConfig(prev => ({ ...prev, custom_rules_json: nextJSON }))
      setSavedConfig(prev => (prev ? { ...prev, custom_rules_json: nextJSON } : prev))
      if (res?.data?.summary) setRulesSummary(res.data.summary)
      setCustomDraftId('')
      setCustomDraftName('')
      setCustomDraftCounts('12, 12')
      toast.success(`已保存 TMDB #${id} 自定义分季规则`)
      if (rulePage !== 1) {
        setRulePage(1)
      } else {
        void loadRules(1, ruleQuery, ruleSourceFilter)
      }
    } catch (err: any) {
      toast.error(err?.message || '保存自定义规则失败')
    } finally {
      setBusy(null)
    }
  }

  const deleteCustomRule = async (tmdbID: number) => {
    if (customJsonUnsaved) {
      toast.warning('高级 JSON 编辑器中有未保存改动，请先保存或放弃后再删除')
      setConfirmDeleteRuleID(null)
      return
    }
    setBusy(`del-rule-${tmdbID}`)
    try {
      const res = await api.post(`${base}/rules/custom`, {
        action: 'delete',
        tmdb_id: tmdbID,
      })
      if (res?.success === false) {
        toast.error(res?.message || '删除自定义规则失败')
        return
      }
      const nextJSON = String(res?.data?.custom_rules_json || '')
      setConfig(prev => ({ ...prev, custom_rules_json: nextJSON }))
      setSavedConfig(prev => (prev ? { ...prev, custom_rules_json: nextJSON } : prev))
      if (res?.data?.summary) setRulesSummary(res.data.summary)
      setConfirmDeleteRuleID(null)
      toast.success(`已移除 TMDB #${tmdbID} 自定义覆盖规则`)
      void loadRules(rulePage, ruleQuery, ruleSourceFilter)
    } catch (err: any) {
      toast.error(err?.message || '删除规则失败')
    } finally {
      setBusy(null)
    }
  }

  const runSandbox = async () => {
    setBusy('sandbox')
    try {
      const res = await api.post(`${base}/sandbox/test`, {
        tmdb_id: Number(sandboxForm.tmdb_id) || 0,
        title: sandboxForm.title,
        subtitle: sandboxForm.subtitle,
        year: sandboxForm.year,
        publish_time: sandboxForm.publish_time,
        begin_season: Number(sandboxForm.begin_season) || 1,
        end_season: Number(sandboxForm.end_season) || Number(sandboxForm.begin_season) || 1,
        begin_episode: Number(sandboxForm.begin_episode) || 1,
        end_episode: Number(sandboxForm.end_episode) || Number(sandboxForm.begin_episode) || 1,
        direction: sandboxForm.direction,
        assume_season_by_window: sandboxForm.assume_season_by_window,
        mock_seasons: sandboxForm.mock_seasons,
        mock_rule_seasons: sandboxForm.mock_rule_seasons,
      })
      if (res?.success === false) {
        toast.error(res?.message || '沙盒推演失败')
        return
      }
      setSandboxResult(res?.data || null)
    } catch (err: any) {
      toast.error(err?.message || '沙盒推演失败')
    } finally {
      setBusy(null)
    }
  }

  const cleanupHistory = async (scope: 'all' | 'filtered') => {
    setBusy('cleanup')
    try {
      const res = await api.post(`${base}/history/cleanup`, {
        scope,
        query: historyQuery,
        result: historyResultFilter,
        scene: historySceneFilter,
        confirmed: true,
      })
      if (res?.success === false) {
        toast.error(res?.message || '清理历史失败')
        return
      }
      toast.success(res?.message || '历史清理完成')
      setConfirmCleanupScope(null)
      if (historyPage !== 1) {
        setHistoryPage(1)
      } else {
        void loadHistory(1, historyQuery, historyResultFilter, historySceneFilter)
      }
    } catch (err: any) {
      toast.error(err?.message || '清理历史失败')
    } finally {
      setBusy(null)
    }
  }

  const copyProxyAddress = async () => {
    const addr = effectiveAddress || proxyStatus.access_url || ''
    if (!addr) return
    try {
      await navigator.clipboard.writeText(addr)
      setCopiedAddr(true)
      toast.success('已复制代理地址')
      setTimeout(() => setCopiedAddr(false), 1800)
    } catch {
      toast.error('剪贴板复制失败，请手动选中复制')
    }
  }

  const serviceStatusSummary = useMemo(() => {
    if (!runtimeCfg.enabled) return { label: '未启用', tone: 'neutral' as const, hint: '在配置中开启插件以激活' }
    if (runtimeCfg.service_mode === 'builtin') {
      if (proxyStatus.running) {
        return { label: '代理运行中', tone: 'ok' as const, hint: proxyStatus.listen_addr || effectiveAddress }
      }
      return { label: '代理已停止', tone: 'warn' as const, hint: proxyStatus.last_error || '点击启动内置代理' }
    }
    if (runtimeCfg.service_mode === 'external') {
      if (externalHealth?.connected) {
        return {
          label: '外部已连接',
          tone: 'ok' as const,
          hint: `${externalHealth.version || 'CTMDbA'} · ${externalHealth.latency_ms ?? 0}ms`,
        }
      }
      return { label: '待检测/未连通', tone: 'warn' as const, hint: externalHealth?.error || runtimeCfg.external_url }
    }
    return {
      label: '仅季集修正',
      tone: 'info' as const,
      hint: runtimeCfg.remap_direction === 'merge' ? '反向合并回官方单季' : '配合已有分季数据源',
    }
  }, [runtimeCfg, proxyStatus, externalHealth, effectiveAddress])

  const activeCapsCount = [hostCaps.episode_remap, hostCaps.tmdb_tv_episodes, hostCaps.net_fetch].filter(Boolean).length

  return (
    <div className="space-y-4">
      {/* 1. 顶部单行主导航 + 快捷动作栏（不重复渲染宿主 PluginDetailPage 页头与日志按钮） */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={(val: TabKey) => setActiveTab(val)}
          roleMode="tab"
          ariaLabel="番剧分季修正视图切换"
          options={[
            { value: 'overview', label: '总览与巡检', icon: <Activity className="h-3.5 w-3.5" /> },
            { value: 'config', label: '配置与规则', icon: <Settings className="h-3.5 w-3.5" /> },
            { value: 'sandbox', label: '演练沙盒', icon: <FlaskConical className="h-3.5 w-3.5" /> },
            {
              value: 'history',
              label: '修正历史',
              badge: stats.total_calls > 0 ? stats.total_calls : undefined,
              icon: <ScrollText className="h-3.5 w-3.5" />,
            },
          ]}
        />

        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={runtimeCfg.enabled ? 'ok' : 'neutral'}>{runtimeCfg.enabled ? '运行中' : '未启用'}</Badge>
          <Badge tone="accent">{runtimeCfg.remap_direction === 'merge' ? '反向合并' : '多季拆分'}</Badge>
          <Button size="sm" variant="outline" loading={busy === 'save'} disabled={busy !== null} onClick={() => void togglePluginEnabled()}>
            <Power className="h-3.5 w-3.5" />
            {runtimeCfg.enabled ? '停用插件' : '启用插件'}
          </Button>
          <Button size="sm" variant="outline" loading={busy === 'refresh-rules'} disabled={busy !== null} onClick={() => void refreshRules()}>
            <RefreshCw className="h-3.5 w-3.5" />
            同步规则
          </Button>
        </div>
      </div>

      {/* 2. Tab 1: 总览与巡检 */}
      {activeTab === 'overview' && (
        <div className="space-y-4">
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            <MetricTile
              label="服务状态"
              value={serviceStatusSummary.label}
              hint={<span className="mp-privacy">{serviceStatusSummary.hint}</span>}
              tone={serviceStatusSummary.tone}
              icon={<Zap className="h-4 w-4" />}
            />
            <MetricTile
              label="已加载番剧规则"
              value={rulesSummary.effective_count}
              hint={`远程 ${rulesSummary.remote_count} · 本地自定义 ${rulesSummary.custom_count}`}
              tone="accent"
              icon={<Film className="h-4 w-4" />}
            />
            <MetricTile
              label="累计季集改写"
              value={stats.changed_count}
              hint={`总处理 ${stats.total_calls} 次 · 保持 ${stats.unchanged_count}`}
              tone={stats.changed_count > 0 ? 'ok' : 'neutral'}
              icon={<Sparkles className="h-4 w-4" />}
            />
            <MetricTile
              label="宿主能力就绪"
              value={`${activeCapsCount} / 3`}
              hint={hostCaps.episode_remap ? `核心 ${hostCaps.core_version || '就绪'} · Hook 已连通` : '需升级宿主支持 episode.remap'}
              tone={hostCaps.episode_remap ? 'ok' : 'warn'}
              icon={<ShieldCheck className="h-4 w-4" />}
            />
          </div>

          {initialLoaded && !hostCaps.episode_remap && (
            <InlineNote tone="warn">
              当前宿主未宣告 <code>hook.episode_remap.v1</code> 能力，全链路自动季集修正将无法被宿主触发；内置 TMDB 分季代理仍可独立工作，建议升级主程序至支持 <code>episode.remap</code> 的版本。
            </InlineNote>
          )}

          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title={
                runtimeCfg.service_mode === 'builtin'
                  ? '内置纯 Go TMDB 分季代理'
                  : runtimeCfg.service_mode === 'external'
                    ? '外部 CureTMDbAnime 服务连接'
                    : '免代理纯季集修正模式'
              }
              description={
                runtimeCfg.service_mode === 'builtin'
                  ? '单二进制内置运行，无需下载外部可执行文件；同时兼容 TMDB v3 API Key 与 v4 Bearer Token'
                  : runtimeCfg.service_mode === 'external'
                    ? '直连用户独立部署的 CureTMDbAnime 容器，复用其 /cache/mapping 逐集映射与健康接口'
                    : '不启动代理端口，直接通过 episode.remap Hook 修正候选季集（可配合反向合并模式零改 TMDB 直用）'
              }
              actions={
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="xs"
                    variant="ghost"
                    disabled={busy !== null}
                    onClick={() => {
                      void loadOverview(false, false)
                      void loadUpstreamHistory()
                    }}
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${busy === 'load' ? 'animate-spin' : ''}`} />
                    刷新状态
                  </Button>
                  {runtimeCfg.service_mode === 'builtin' && (
                    <>
                      {proxyStatus.running ? (
                        <>
                          <Button size="xs" variant="outline" loading={busy === 'proxy-restart'} disabled={busy !== null} onClick={() => void controlProxy('restart')}>
                            <RotateCcw className="h-3.5 w-3.5" />
                            重启
                          </Button>
                          <Button size="xs" variant="outline" loading={busy === 'proxy-stop'} disabled={busy !== null} onClick={() => void controlProxy('stop')}>
                            <Pause className="h-3.5 w-3.5" />
                            停止
                          </Button>
                        </>
                      ) : (
                        <Button
                          size="xs"
                          variant="primary"
                          loading={busy === 'proxy-start'}
                          disabled={busy !== null || !runtimeCfg.enabled}
                          onClick={() => void controlProxy('start')}
                        >
                          <Play className="h-3.5 w-3.5" />
                          启动代理
                        </Button>
                      )}
                    </>
                  )}
                  {runtimeCfg.service_mode === 'external' && (
                    <Button size="xs" variant="outline" loading={busy === 'proxy-probe'} disabled={busy !== null} onClick={() => void controlProxy('probe')}>
                      <Activity className="h-3.5 w-3.5" />
                      检测连通
                    </Button>
                  )}
                </div>
              }
            />

            {effectiveAddress && (
              <Well padding="sm" className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0 space-y-1">
                  <div className="text-xs font-medium text-[var(--fg-secondary)]">推荐填入主程序「设置 → 系统 / 网络 → TMDB API 域名 (TMDB_API_DOMAIN)」</div>
                  <div className="font-mono text-[13px] text-[var(--accent-text)] break-all mp-privacy">{effectiveAddress}</div>
                </div>
                <Button size="xs" variant="outline" onClick={() => void copyProxyAddress()}>
                  {copiedAddr ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                  {copiedAddr ? '已复制' : '复制地址'}
                </Button>
              </Well>
            )}

            {runtimeCfg.service_mode === 'builtin' && (
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
                <Well padding="sm">
                  <div className="text-[var(--fg-muted)]">转发请求总数</div>
                  <div className="mt-1 font-mono text-[15px] font-semibold tabular-nums text-[var(--fg-primary)]">{proxyStatus.req_count}</div>
                </Well>
                <Well padding="sm">
                  <div className="text-[var(--fg-muted)]">分季重写命中</div>
                  <div className="mt-1 font-mono text-[15px] font-semibold tabular-nums text-[var(--accent-text)]">{proxyStatus.rewrite_hits}</div>
                </Well>
                <Well padding="sm">
                  <div className="text-[var(--fg-muted)]">缓存分季计划</div>
                  <div className="mt-1 font-mono text-[15px] font-semibold tabular-nums text-[var(--fg-primary)]">{proxyStatus.cached_plans}</div>
                </Well>
                <Well padding="sm">
                  <div className="text-[var(--fg-muted)]">兼容映射端点</div>
                  <div className="mt-1 font-mono text-xs text-[var(--fg-secondary)] truncate">/cache/mapping/:id</div>
                </Well>
              </div>
            )}

            {proxyStatus.last_error && runtimeCfg.service_mode === 'builtin' && (
              <InlineNote tone="err">代理启动异常：{proxyStatus.last_error}</InlineNote>
            )}

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2 pt-1">
              {[
                { label: 'episode.remap Hook', ok: hostCaps.episode_remap },
                { label: 'TMDB 逐集只读桥', ok: hostCaps.tmdb_tv_episodes },
                { label: '宿主代理 NetFetch', ok: hostCaps.net_fetch },
              ].map(cap => (
                <Well key={cap.label} padding="sm" className="flex items-center justify-between gap-2">
                  <span className="text-xs text-[var(--fg-secondary)] truncate">{cap.label}</span>
                  {cap.ok ? (
                    <CheckCircle2 className="h-3.5 w-3.5 text-[var(--status-ok)] shrink-0" />
                  ) : (
                    <AlertTriangle className="h-3.5 w-3.5 text-[var(--status-warn)] shrink-0" />
                  )}
                </Well>
              ))}
            </div>
          </Surface>

          {/* 24 小时上游连通性监测 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title="上游服务连通性监测（24 小时 / 48 槽）"
              description="每 30 分钟后台自动采样一次；点击「即时探测」仅返回实时状态，不计入自动历史统计"
              actions={
                <Button size="xs" variant="outline" loading={busy === 'probe-upstreams'} disabled={busy !== null} onClick={() => void probeUpstreams()}>
                  <Globe className="h-3.5 w-3.5" />
                  {busy === 'probe-upstreams' ? '探测中...' : '即时探测'}
                </Button>
              }
            />

            {liveProbeItems && (
              <Well padding="sm" className="space-y-2">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-medium text-[var(--fg-primary)]">本次手动探测结果</span>
                  <Button size="xs" variant="ghost" onClick={() => setLiveProbeItems(null)}>
                    收起
                  </Button>
                </div>
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2">
                  {liveProbeItems.map(item => (
                    <div key={item.name} className="rounded-lg bg-[var(--tile-bg)] px-3 py-2 text-xs space-y-1">
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-medium text-[var(--fg-primary)]">{UPSTREAM_LABELS[item.name] || item.name}</span>
                        <Badge tone={item.state === 'available' ? 'ok' : item.state === 'degraded' ? 'warn' : item.state === 'failed' ? 'err' : 'neutral'}>
                          {item.state === 'available' ? '可用' : item.state === 'degraded' ? '降级' : item.state === 'failed' ? '不可达' : '未知'}
                        </Badge>
                      </div>
                      <div className="text-[var(--fg-muted)] font-mono truncate">
                        {item.latency_ms != null ? `${item.latency_ms}ms · ` : ''}
                        {item.message}
                      </div>
                    </div>
                  ))}
                </div>
              </Well>
            )}

            {(!upstreamHistory || upstreamHistory.checked_at == null) && (
              <InlineNote tone="info">暂无自动巡检记录：插件启用后将每 30 分钟自动记录 24 小时上游连通性，也可点击右上角「即时探测」立即验证网络。</InlineNote>
            )}

            <div className="space-y-2">
              {(upstreamHistory?.items || []).map(series => (
                <Well key={series.name} padding="sm" className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-[var(--fg-primary)]">{UPSTREAM_LABELS[series.name] || series.name}</span>
                      <Badge
                        tone={
                          series.latest?.state === 'available'
                            ? 'ok'
                            : series.latest?.state === 'degraded'
                              ? 'warn'
                              : series.latest?.state === 'failed'
                                ? 'err'
                                : 'neutral'
                        }
                      >
                        {series.latest?.state === 'available'
                          ? '正常'
                          : series.latest?.state === 'degraded'
                            ? '降级'
                            : series.latest?.state === 'failed'
                              ? '失败'
                              : '未采样'}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-3 font-mono tabular-nums text-[var(--fg-muted)]">
                      <span>可用率 {series.stats.reachability_percent != null ? `${series.stats.reachability_percent}%` : '--'}</span>
                      <span>均值 {series.stats.avg_latency_ms != null ? `${series.stats.avg_latency_ms}ms` : '--'}</span>
                      <span>P90 {series.stats.p90_latency_ms != null ? `${series.stats.p90_latency_ms}ms` : '--'}</span>
                    </div>
                  </div>
                  {/* 子元素各自固定 h-3，避免窄屏 12/24 列折行时被父容器压扁 */}
                  <div className="grid grid-cols-12 sm:grid-cols-24 lg:grid-cols-48 gap-1">
                    {series.samples.map((slot, idx) => (
                      <div
                        key={idx}
                        title={`${formatSlotTime(slot.slot_start)}-${formatSlotTime(slot.slot_end)} | ${slot.message}${
                          slot.latency_ms != null ? ` (${slot.latency_ms}ms)` : ''
                        }`}
                        className={`rounded-sm h-3 ${slotToneClass(slot.state)}`}
                      />
                    ))}
                  </div>
                </Well>
              ))}
            </div>
          </Surface>
        </div>
      )}

      {/* 3. Tab 2: 配置与规则库 */}
      {activeTab === 'config' && (
        <div className="space-y-4">
          <Surface padding="md" className="space-y-3">
            <SectionHeader title="运行模式与映射方向" description="内置纯 Go 代理适合基于规则库开箱即用；如需 TVDB/Bangumi 自动动态分季，可切换对接外部容器" />

            <SettingRow
              title="启用番剧分季修正插件"
              description="开启后将按所选模式启动代理服务并激活全链路 episode.remap 季集修正 Hook"
              control={<Switch checked={config.enabled} onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, enabled: v }))} />}
            />

            <Well padding="sm" className="space-y-2">
              <Label>服务运行模式</Label>
              <div className="flex flex-wrap gap-2">
                <ChoiceChip selected={config.service_mode === 'builtin'} onClick={() => setConfig(prev => ({ ...prev, service_mode: 'builtin' }))}>
                  内置纯 Go 代理（推荐）
                </ChoiceChip>
                <ChoiceChip selected={config.service_mode === 'external'} onClick={() => setConfig(prev => ({ ...prev, service_mode: 'external' }))}>
                  外部 CureTMDbAnime 容器
                </ChoiceChip>
                <ChoiceChip selected={config.service_mode === 'remap_only'} onClick={() => setConfig(prev => ({ ...prev, service_mode: 'remap_only' }))}>
                  仅季集修正（无代理）
                </ChoiceChip>
              </div>
              <p className="text-xs text-[var(--fg-muted)]">
                {config.service_mode === 'builtin'
                  ? '插件在本机监听轻量 TMDB 分季代理（依据 CureTMDb + 本地自定义规则），兼容 v3/v4 鉴权，零外部二进制下载。'
                  : config.service_mode === 'external'
                    ? '复用你已部署的 wikrin/CureTMDbAnime 容器（含 TVDB/Bangumi 自动分季）及其 /cache/mapping 映射表。'
                    : '不启动代理端口，仅运行 episode.remap 季集修正引擎；不改 TMDB 域名时推荐搭配「反向合并」方向。'}
              </p>
            </Well>

            <Well padding="sm" className="space-y-2">
              <Label>季集映射方向</Label>
              <div className="flex flex-wrap gap-2">
                <ChoiceChip selected={config.remap_direction === 'split'} onClick={() => setConfig(prev => ({ ...prev, remap_direction: 'split' }))}>
                  拆分为多季（S01E25 → S02E01，原版默认）
                </ChoiceChip>
                <ChoiceChip selected={config.remap_direction === 'merge'} onClick={() => setConfig(prev => ({ ...prev, remap_direction: 'merge' }))}>
                  反向合并回官方单季（S02E01 → S01E25，免改 TMDB）
                </ChoiceChip>
              </div>
            </Well>

            {config.service_mode === 'builtin' && (
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div className="space-y-1.5">
                  <Label>监听地址</Label>
                  <div className="flex flex-wrap gap-1.5">
                    {[
                      { host: '127.0.0.1', label: '本机 IPv4 (127.0.0.1)' },
                      { host: '0.0.0.0', label: '全部网卡 (0.0.0.0)' },
                      { host: '::1', label: '本机 IPv6 (::1)' },
                    ].map(item => (
                      <ChoiceChip
                        key={item.host}
                        size="sm"
                        selected={config.proxy_bind_host === item.host}
                        onClick={() => setConfig(prev => ({ ...prev, proxy_bind_host: item.host }))}
                      >
                        {item.label}
                      </ChoiceChip>
                    ))}
                  </div>
                </div>
                <div className="space-y-1.5">
                  <Label>监听端口 (1024~65535)</Label>
                  <Input
                    type="number"
                    min={1024}
                    max={65535}
                    value={numDraft.proxy_port}
                    onChange={(e: any) => setNumDraft(prev => ({ ...prev, proxy_port: e.target.value }))}
                    onBlur={() => {
                      const n = Number(numDraft.proxy_port)
                      if (Number.isInteger(n) && n >= 1024 && n <= 65535) {
                        setConfig(prev => ({ ...prev, proxy_port: n }))
                      }
                    }}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>上游 TMDB API 基址</Label>
                  <Input
                    className="mp-privacy"
                    value={config.tmdb_api_url}
                    placeholder="https://api.themoviedb.org"
                    onChange={(e: any) => setConfig(prev => ({ ...prev, tmdb_api_url: e.target.value }))}
                  />
                </div>
              </div>
            )}

            {config.service_mode === 'external' && (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <Label>外部服务基础地址</Label>
                  <Input
                    className="mp-privacy"
                    value={config.external_url}
                    placeholder="http://127.0.0.1:8632"
                    onChange={(e: any) => setConfig(prev => ({ ...prev, external_url: e.target.value }))}
                  />
                </div>
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <Label>管理令牌（MANAGEMENT_TOKEN，可选）</Label>
                    {hasSavedToken && (
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => {
                          setClearSavedToken(true)
                          setTokenInput('')
                        }}
                      >
                        清除已保存令牌
                      </Button>
                    )}
                  </div>
                  <Input
                    type="password"
                    autoComplete="new-password"
                    className="mp-privacy"
                    value={tokenInput}
                    placeholder={
                      clearSavedToken
                        ? '已标记清空，保存后生效；直接输入可设置新令牌'
                        : hasSavedToken
                          ? '已配置令牌，留空保持不变；输入新值覆盖'
                          : '留空表示外部服务无管理鉴权'
                    }
                    onChange={(e: any) => {
                      setTokenInput(e.target.value)
                      if (e.target.value !== '') setClearSavedToken(false)
                    }}
                  />
                </div>
              </div>
            )}

            <SettingRow
              title="公网请求复用宿主代理（NetFetch 零凭据泄露）"
              description="通过宿主 /host/v1/net/fetch 代发 TMDB / GitHub / 上游探活请求，自动沿用主程序 PROXY_HOST"
              control={<Switch checked={config.use_host_proxy} onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, use_host_proxy: v }))} />}
            />

            <details className="pt-1">
              <summary className="text-xs text-[var(--fg-muted)] cursor-pointer hover:text-[var(--fg-primary)]">
                高级：上游连通性探活地址配置（TMDB / Bangumi / TVDB）
              </summary>
              <div className="mt-3 space-y-3">
                <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                  {config.service_mode !== 'builtin' && (
                    <div className="space-y-1.5">
                      <Label>TMDB 探活基址</Label>
                      <Input
                        className="mp-privacy"
                        value={config.tmdb_api_url}
                        onChange={(e: any) => setConfig(prev => ({ ...prev, tmdb_api_url: e.target.value }))}
                      />
                    </div>
                  )}
                  <div className="space-y-1.5">
                    <Label>Bangumi 探活地址</Label>
                    <Input
                      className="mp-privacy"
                      value={config.bangumi_api_url}
                      onChange={(e: any) => setConfig(prev => ({ ...prev, bangumi_api_url: e.target.value }))}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>TVDB v4 探活地址</Label>
                    <Input
                      className="mp-privacy"
                      value={config.tvdb_api_url}
                      onChange={(e: any) => setConfig(prev => ({ ...prev, tvdb_api_url: e.target.value }))}
                    />
                  </div>
                </div>
                <SettingRow
                  title="Bangumi 探测请求走宿主代理"
                  description="国内直连 Bangumi 更稳时可关闭此项"
                  control={<Switch checked={config.bangumi_use_proxy} onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, bangumi_use_proxy: v }))} />}
                />
              </div>
            </details>
          </Surface>

          {/* 6 级决策引擎参数 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader title="元数据修正引擎（6 级级联策略）" description="在搜索、RSS、订阅与整理链路按显式映射 → 范围归一化 → 播出窗口 → 累计集序 → 制作周期依次裁决" />

            <SettingRow
              title="启用 episode.remap 全链路修正"
              description="开启后自动修正字幕组累计集号与跨季合集包，命中后宿主自动防 EpisodeOffset 二次偏移"
              control={<Switch checked={config.enable_correction} onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, enable_correction: v }))} />}
            />
            <SettingRow
              title="仅对动画 / 规则库作品生效"
              description="仅放行命中分季规则库或 TMDB 类型包含动画（genre_id=16）的剧集，防止误伤普通剧集"
              control={<Switch checked={config.anime_only} onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, anime_only: v }))} />}
            />
            <SettingRow
              title="按播出窗口推测省略的季号（实验性）"
              description="当资源默认落入 S01 且非合集包时，结合种子发布时间与 TMDB 逐集播出日反推真实季号"
              control={
                <Switch
                  checked={config.assume_season_by_window}
                  onCheckedChange={(v: boolean) => setConfig(prev => ({ ...prev, assume_season_by_window: v }))}
                />
              }
            />

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="space-y-1.5">
                <Label>连载宽限集数 (0~5)</Label>
                <Input
                  type="number"
                  min={0}
                  max={5}
                  value={numDraft.grace_episodes}
                  onChange={(e: any) => setNumDraft(prev => ({ ...prev, grace_episodes: e.target.value }))}
                  onBlur={() => {
                    const n = Number(numDraft.grace_episodes)
                    if (numDraft.grace_episodes.trim() !== '' && Number.isInteger(n) && n >= 0 && n <= 5) {
                      setConfig(prev => ({ ...prev, grace_episodes: n }))
                    }
                  }}
                />
              </div>
              <div className="space-y-1.5">
                <Label>制作周期切分间隔天数 (20~365)</Label>
                <Input
                  type="number"
                  min={20}
                  max={365}
                  value={numDraft.production_cycle_gap_days}
                  onChange={(e: any) => setNumDraft(prev => ({ ...prev, production_cycle_gap_days: e.target.value }))}
                  onBlur={() => {
                    const n = Number(numDraft.production_cycle_gap_days)
                    if (Number.isInteger(n) && n >= 20 && n <= 365) {
                      setConfig(prev => ({ ...prev, production_cycle_gap_days: n }))
                    }
                  }}
                />
              </div>
              <div className="space-y-1.5">
                <Label>历史最大保留条数 (100~10000)</Label>
                <Input
                  type="number"
                  min={100}
                  max={10000}
                  value={numDraft.history_max_records}
                  onChange={(e: any) => setNumDraft(prev => ({ ...prev, history_max_records: e.target.value }))}
                  onBlur={() => {
                    const n = Number(numDraft.history_max_records)
                    if (Number.isInteger(n) && n >= 100 && n <= 10000) {
                      setConfig(prev => ({ ...prev, history_max_records: n }))
                    }
                  }}
                />
              </div>
            </div>
          </Surface>

          {/* 规则库与本地自定义覆写 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title="番剧分季规则库（本地自定义 > CureTMDb 远程源）"
              description={
                rulesSummary.last_refreshed_at
                  ? `最近同步：${rulesSummary.last_refreshed_at} · 远程 ${rulesSummary.remote_count} 部 · 本地自定义 ${rulesSummary.custom_count} 部`
                  : '支持远程同步 CureTMDb/tv.json 并用本地自定义规则随时新增或覆写单部番剧'
              }
              actions={
                <Button size="xs" variant="outline" loading={busy === 'refresh-rules'} disabled={busy !== null} onClick={() => void refreshRules()}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  立即拉取远程源
                </Button>
              }
            />

            <div className="space-y-1.5">
              <Label>远程 CureTMDb 规则 JSON 地址</Label>
              <Input
                className="mp-privacy"
                value={config.cure_source_url}
                placeholder="https://raw.githubusercontent.com/wikrin/CureTMDb/main/tv.json"
                onChange={(e: any) => setConfig(prev => ({ ...prev, cure_source_url: e.target.value }))}
              />
            </div>

            {rulesSummary.last_error && <InlineNote tone="warn">最近一次远程同步提示：{rulesSummary.last_error}</InlineNote>}

            {/* 快捷新增自定义规则 */}
            <Well padding="sm" className="space-y-2">
              <div className="text-xs font-medium text-[var(--fg-primary)]">快捷添加 / 覆写单部番剧自定义规则（即时保存生效）</div>
              <div className="grid grid-cols-1 sm:grid-cols-4 gap-2">
                <Input placeholder="TMDB ID（如 220542）" value={customDraftId} onChange={(e: any) => setCustomDraftId(e.target.value)} />
                <Input placeholder="番剧名称（如 药屋少女的呢喃）" value={customDraftName} onChange={(e: any) => setCustomDraftName(e.target.value)} />
                <Input placeholder="各季集数（逗号分隔，如 24, 24）" value={customDraftCounts} onChange={(e: any) => setCustomDraftCounts(e.target.value)} />
                <Button size="sm" variant="primary" loading={busy === 'custom-rule'} disabled={busy !== null} onClick={() => void upsertCustomRule()}>
                  <Plus className="h-3.5 w-3.5" />
                  添加/覆盖规则
                </Button>
              </div>
              {customJsonUnsaved && <InlineNote tone="warn">下方高级 JSON 编辑器存在未保存改动，请先保存或放弃后再使用上方快捷按钮。</InlineNote>}
            </Well>

            {/* 规则列表搜索 */}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex-1 min-w-[200px]">
                <Input
                  placeholder="按番剧名或 TMDB ID 检索已加载规则..."
                  value={ruleQuery}
                  onChange={(e: any) => {
                    setRuleQuery(e.target.value)
                    setRulePage(1)
                  }}
                />
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {[
                  { key: '' as const, label: '全部' },
                  { key: 'custom' as const, label: '本地自定义' },
                  { key: 'remote' as const, label: '远程源' },
                ].map(opt => (
                  <ChoiceChip
                    key={opt.key || 'all'}
                    size="sm"
                    selected={ruleSourceFilter === opt.key}
                    onClick={() => {
                      setRuleSourceFilter(opt.key)
                      setRulePage(1)
                    }}
                  >
                    {opt.label}
                  </ChoiceChip>
                ))}
              </div>
            </div>

            {ruleItems.length === 0 ? (
              <EmptyState
                icon={<Film className="h-6 w-6" />}
                title="暂无匹配的番剧分季规则"
                description="可点击右上角「立即拉取远程源」同步 CureTMDb 官方规则库，或在上方快捷表单手动添加自定义番剧拆分规则。"
              />
            ) : (
              <div className="overflow-x-auto rounded-lg border border-[var(--border-subtle)]">
                <table className="w-full min-w-[540px] text-left border-collapse text-xs">
                  <thead>
                    <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                      <th className="px-3 py-2 font-medium">TMDB ID</th>
                      <th className="px-3 py-2 font-medium">番剧与来源</th>
                      <th className="px-3 py-2 font-medium">分季结构</th>
                      <th className="px-3 py-2 font-medium text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {ruleItems.map(item => (
                      <tr key={item.tmdb_id} className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)]">
                        <td className="px-3 py-2 font-mono tabular-nums text-[var(--fg-secondary)]">#{item.tmdb_id}</td>
                        <td className="px-3 py-2">
                          <div className="font-medium text-[var(--fg-primary)]">{item.name || `TMDB #${item.tmdb_id}`}</div>
                          <div className="mt-1 flex flex-wrap items-center gap-1.5">
                            <Badge tone={item.source === 'custom' ? 'accent' : 'neutral'}>
                              {item.source === 'custom' ? '本地自定义' : 'CureTMDb'}
                            </Badge>
                            <span className="text-[11px] text-[var(--fg-muted)]">
                              共 {item.season_count} 季 · {item.total_episodes} 集
                            </span>
                          </div>
                        </td>
                        <td className="px-3 py-2">
                          <div className="flex flex-wrap gap-1.5">
                            {item.seasons.map(s => (
                              <span
                                key={s.season_number}
                                className="px-2 py-0.5 rounded-md bg-[var(--tile-bg)] text-[11px] font-mono text-[var(--fg-secondary)]"
                              >
                                S{String(s.season_number).padStart(2, '0')}: {s.episode_count}集
                              </span>
                            ))}
                          </div>
                        </td>
                        <td className="px-3 py-2 text-right whitespace-nowrap">
                          <div className="inline-flex items-center gap-1">
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() => {
                                setCustomDraftId(String(item.tmdb_id))
                                setCustomDraftName(item.name)
                                setCustomDraftCounts(item.seasons.map(s => s.episode_count).join(', '))
                              }}
                            >
                              <Edit3 className="h-3.5 w-3.5" />
                              编辑
                            </Button>
                            {item.source === 'custom' && (
                              <Button
                                size="xs"
                                variant="ghost"
                                aria-label={`删除 TMDB #${item.tmdb_id} 自定义规则`}
                                title="删除自定义规则"
                                disabled={busy !== null}
                                onClick={() => setConfirmDeleteRuleID(item.tmdb_id)}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            )}
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}

            {ruleTotal > 15 && (
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--fg-muted)]">
                <span>
                  共 {ruleTotal} 条规则，第 {rulePage} / {Math.ceil(ruleTotal / 15)} 页
                </span>
                <div className="flex items-center gap-1.5">
                  <Button size="xs" variant="outline" disabled={rulePage <= 1} onClick={() => setRulePage(p => Math.max(1, p - 1))}>
                    上一页
                  </Button>
                  <Button size="xs" variant="outline" disabled={rulePage * 15 >= ruleTotal} onClick={() => setRulePage(p => p + 1)}>
                    下一页
                  </Button>
                </div>
              </div>
            )}

            <details className="pt-1">
              <summary className="text-xs text-[var(--fg-muted)] cursor-pointer hover:text-[var(--fg-primary)]">
                高级：直接编辑本地自定义规则原始 JSON（支持自定义季名与非连续季号）
              </summary>
              <div className="mt-2">
                <Textarea
                  rows={6}
                  className="font-mono text-xs"
                  placeholder='{"220542":{"name":"药屋少女的呢喃","seasons":[{"season_number":1,"name":"第一季","episode_count":24},{"season_number":2,"name":"第二季","episode_count":24}]}}'
                  value={config.custom_rules_json}
                  onChange={(e: any) => setConfig(prev => ({ ...prev, custom_rules_json: e.target.value }))}
                />
              </div>
            </details>
          </Surface>
        </div>
      )}

      {/* 4. Tab 3: 演练沙盒 */}
      {activeTab === 'sandbox' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="番剧季集修正演练沙盒"
            description="模拟任意字幕组资源进入 episode.remap Hook 的 6 级策略推演过程（不写入真实修正历史）"
            actions={
              rulesSummary.effective_count === 0 ? (
                <Button size="xs" variant="outline" loading={busy === 'refresh-rules'} disabled={busy !== null} onClick={() => void refreshRules()}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  同步远程规则
                </Button>
              ) : undefined
            }
          />

          <div className="flex flex-wrap gap-2">
            {SANDBOX_PRESETS.map(preset => (
              <ChoiceChip
                key={preset.id}
                size="sm"
                selected={sandboxForm.id === preset.id}
                onClick={() => {
                  setSandboxForm(preset)
                  setSandboxResult(null)
                }}
              >
                {preset.label}
              </ChoiceChip>
            ))}
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div className="space-y-1.5">
              <Label>TMDB ID</Label>
              <Input
                value={sandboxForm.tmdb_id}
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', tmdb_id: e.target.value, mock_rule_seasons: '' }))}
              />
            </div>
            <div className="space-y-1.5 md:col-span-2">
              <Label>资源标题 / 文件名</Label>
              <Input value={sandboxForm.title} onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', title: e.target.value }))} />
            </div>
            <div className="space-y-1.5">
              <Label>副标题（可选）</Label>
              <Input value={sandboxForm.subtitle} onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', subtitle: e.target.value }))} />
            </div>
            <div className="space-y-1.5">
              <Label>年份（可选）</Label>
              <Input value={sandboxForm.year} placeholder="如 2025" onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', year: e.target.value }))} />
            </div>
            <div className="space-y-1.5">
              <Label>发布日期（可选，YYYY-MM-DD）</Label>
              <Input
                value={sandboxForm.publish_time}
                placeholder="如 2025-07-12"
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', publish_time: e.target.value }))}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label>模拟作品季集拓扑（如 1:24,2:24，留空查真实规则与宿主 TMDB）</Label>
              <Input value={sandboxForm.mock_seasons} onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', mock_seasons: e.target.value }))} />
            </div>
            <div className="space-y-1.5">
              <Label>模拟分季规则（可选，仅在规则库未命中时兜底演示）</Label>
              <Input
                value={sandboxForm.mock_rule_seasons}
                placeholder="如 1:24,2:24，留空仅用真实规则库"
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', mock_rule_seasons: e.target.value }))}
              />
            </div>
          </div>

          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
            <div className="space-y-1.5">
              <Label>起始季</Label>
              <Input
                type="number"
                min={1}
                value={sandboxForm.begin_season}
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', begin_season: e.target.value }))}
              />
            </div>
            <div className="space-y-1.5">
              <Label>结束季</Label>
              <Input
                type="number"
                min={1}
                value={sandboxForm.end_season}
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', end_season: e.target.value }))}
              />
            </div>
            <div className="space-y-1.5">
              <Label>起始集</Label>
              <Input
                type="number"
                min={1}
                value={sandboxForm.begin_episode}
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', begin_episode: e.target.value }))}
              />
            </div>
            <div className="space-y-1.5">
              <Label>结束集</Label>
              <Input
                type="number"
                min={1}
                value={sandboxForm.end_episode}
                onChange={(e: any) => setSandboxForm(p => ({ ...p, id: 'custom', end_episode: e.target.value }))}
              />
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="flex flex-wrap items-center gap-3">
              <div className="flex items-center gap-1.5">
                <ChoiceChip
                  size="sm"
                  selected={sandboxForm.direction === 'split'}
                  onClick={() => setSandboxForm(p => ({ ...p, id: 'custom', direction: 'split' }))}
                >
                  拆分 (split)
                </ChoiceChip>
                <ChoiceChip
                  size="sm"
                  selected={sandboxForm.direction === 'merge'}
                  onClick={() => setSandboxForm(p => ({ ...p, id: 'custom', direction: 'merge' }))}
                >
                  合并 (merge)
                </ChoiceChip>
              </div>
              <label className="inline-flex items-center gap-2 text-xs text-[var(--fg-secondary)] cursor-pointer">
                <Switch
                  checked={sandboxForm.assume_season_by_window}
                  onCheckedChange={(v: boolean) => setSandboxForm(p => ({ ...p, id: 'custom', assume_season_by_window: v }))}
                />
                按播出窗口推季号
              </label>
            </div>
            <Button size="sm" variant="primary" loading={busy === 'sandbox'} disabled={busy !== null} onClick={() => void runSandbox()}>
              <Play className="h-3.5 w-3.5" />
              {busy === 'sandbox' ? '推演中...' : '运行沙盒推演'}
            </Button>
          </div>

          {sandboxForm.assume_season_by_window && sandboxForm.mock_seasons.trim() !== '' && (
            <InlineNote tone="info">提示：「按播出窗口推季号」依赖宿主 TMDB 逐集播出日期，如需测试真实播出窗口请清空「模拟作品季集拓扑」。</InlineNote>
          )}

          {sandboxResult && (
            <Well padding="md" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 flex-wrap">
                  <Badge tone={sandboxResult.changed ? 'ok' : sandboxResult.skipped ? 'neutral' : 'info'}>
                    {sandboxResult.changed ? '触发季集改写' : sandboxResult.skipped ? '跳过处理' : '保持原始范围'}
                  </Badge>
                  <Badge tone="accent">{sandboxResult.strategy_name || sandboxResult.strategy}</Badge>
                  {sandboxResult.rule_source && (
                    <Badge tone="neutral">
                      规则来源：{sandboxResult.rule_name || sandboxResult.rule_source} ({sandboxResult.mapping_size} 集映射)
                    </Badge>
                  )}
                </div>
                <div className="font-mono text-sm font-semibold text-[var(--fg-primary)]">
                  <span className="text-[var(--fg-muted)]">{sandboxResult.original_range}</span>
                  <span className="mx-2 text-[var(--fg-muted)]">→</span>
                  <span className={sandboxResult.changed ? 'text-[var(--accent-text)]' : 'text-[var(--fg-primary)]'}>
                    {sandboxResult.final_range}
                  </span>
                </div>
              </div>

              <div className="text-xs text-[var(--fg-secondary)] leading-5">{sandboxResult.reason}</div>

              {Array.isArray(sandboxResult.known_season_counts) && sandboxResult.known_season_counts.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                  <span className="text-[var(--fg-muted)]">参考季拓扑：</span>
                  {sandboxResult.known_season_counts.map(sc => (
                    <span key={sc.season} className="px-2 py-0.5 rounded-md bg-[var(--tile-bg)] font-mono text-[11px] text-[var(--fg-secondary)]">
                      S{String(sc.season).padStart(2, '0')}: {sc.count}集
                    </span>
                  ))}
                </div>
              )}

              {Array.isArray(sandboxResult.segments) && sandboxResult.segments.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-[11px] font-medium text-[var(--fg-muted)]">跨季结构化 Segments（宿主将按目标季精准收敛）</div>
                  <div className="flex flex-wrap gap-2">
                    {sandboxResult.segments.map(seg => (
                      <span key={seg.season} className="px-2.5 py-1 rounded-md bg-[var(--tile-bg)] text-xs font-mono text-[var(--accent-text)]">
                        S{String(seg.season).padStart(2, '0')}: E{String(seg.episodes[0] || 0).padStart(2, '0')}
                        {seg.episodes.length > 1 ? `-E${String(seg.episodes[seg.episodes.length - 1]).padStart(2, '0')}` : ''} ({seg.episodes.length}集)
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {Array.isArray(sandboxResult.rejected_candidates) && sandboxResult.rejected_candidates.length > 0 && (
                <div className="space-y-1">
                  <div className="text-[11px] font-medium text-[var(--fg-muted)]">被硬约束拦截的候选 ({sandboxResult.rejected_candidates.length})</div>
                  {sandboxResult.rejected_candidates.map((rej, idx) => (
                    <div key={idx} className="px-3 py-1.5 rounded-md bg-[var(--tile-bg)] text-xs text-[var(--fg-muted)]">
                      [{rej.strategy_name}] {rej.rejected_reason}
                    </div>
                  ))}
                </div>
              )}
            </Well>
          )}
        </Surface>
      )}

      {/* 5. Tab 4: 修正历史 */}
      {activeTab === 'history' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)] space-y-3">
            <SectionHeader
              title="季集修正审计历史"
              description={`按媒体与资源聚合记录，最多保留 ${runtimeCfg.history_max_records} 条${stats.last_hit_at ? ` · 最近触发 ${stats.last_hit_at}` : ''}`}
              actions={
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="xs"
                    variant="ghost"
                    disabled={busy !== null}
                    onClick={() => void loadHistory(historyPage, historyQuery, historyResultFilter, historySceneFilter)}
                  >
                    <RefreshCw className="h-3.5 w-3.5" />
                    刷新
                  </Button>
                  <Button
                    size="xs"
                    variant="outline"
                    disabled={historyTotal === 0 || busy !== null}
                    onClick={() => setConfirmCleanupScope(historyQuery || historyResultFilter || historySceneFilter ? 'filtered' : 'all')}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    {historyQuery || historyResultFilter || historySceneFilter ? '清理筛选结果' : '清空历史'}
                  </Button>
                </div>
              }
            />

            <div className="flex flex-wrap items-center gap-2">
              <div className="flex-1 min-w-[200px]">
                <Input
                  placeholder="搜索番剧名、TMDB ID、原资源标题或理由..."
                  value={historyQuery}
                  onChange={(e: any) => {
                    setHistoryQuery(e.target.value)
                    setHistoryPage(1)
                  }}
                />
              </div>
              <div className="flex flex-wrap gap-1.5">
                {[
                  { key: '', label: '全部结果' },
                  { key: 'changed', label: '已改写' },
                  { key: 'unchanged', label: '未改动' },
                  { key: 'skipped', label: '已跳过' },
                  { key: 'failed', label: '失败' },
                ].map(opt => (
                  <ChoiceChip
                    key={opt.key || 'all-res'}
                    size="sm"
                    selected={historyResultFilter === opt.key}
                    onClick={() => {
                      setHistoryResultFilter(opt.key)
                      setHistoryPage(1)
                    }}
                  >
                    {opt.label}
                  </ChoiceChip>
                ))}
              </div>
              <div className="flex flex-wrap gap-1.5">
                {[
                  { key: '', label: '全部场景' },
                  { key: 'search', label: '搜索' },
                  { key: 'rss', label: 'RSS' },
                  { key: 'subscribe', label: '订阅' },
                  { key: 'transfer', label: '整理' },
                  { key: 'recognize', label: '识别' },
                ].map(opt => (
                  <ChoiceChip
                    key={opt.key || 'all-scene'}
                    size="sm"
                    selected={historySceneFilter === opt.key}
                    onClick={() => {
                      setHistorySceneFilter(opt.key)
                      setHistoryPage(1)
                    }}
                  >
                    {opt.label}
                  </ChoiceChip>
                ))}
              </div>
            </div>
          </div>

          {historyItems.length === 0 ? (
            <EmptyState
              icon={<Search className="h-6 w-6" />}
              title="暂无季集修正历史"
              description="启用插件后，在搜索、RSS、订阅匹配或整理命中番剧资源时，此处将展示改写前后季集与决策原因。"
            />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[640px] text-left border-collapse text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">时间与媒体</th>
                    <th className="px-4 py-2 font-medium">资源与决策详情</th>
                    <th className="px-4 py-2 font-medium whitespace-nowrap text-right">季集变化</th>
                  </tr>
                </thead>
                <tbody>
                  {historyItems.map(item => {
                    const meta = RESULT_META[item.result] || { label: item.result, tone: 'neutral' as const }
                    return (
                      <tr key={item.key} className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] align-top">
                        <td className="px-4 py-3 whitespace-nowrap space-y-1">
                          <div className="font-mono tabular-nums text-[var(--fg-muted)]">{item.updated_at}</div>
                          <div className="font-medium text-[var(--fg-primary)] mp-privacy">{item.media_title}</div>
                          <div className="flex flex-wrap items-center gap-1">
                            <Badge tone="neutral">TMDB #{item.tmdb_id}</Badge>
                            <Badge tone="neutral">{SCENE_LABELS[item.scene] || item.scene}</Badge>
                            {item.hit_count > 1 && <Badge tone="info">×{item.hit_count}</Badge>}
                          </div>
                        </td>
                        <td className="px-4 py-3 space-y-1">
                          <div className="font-mono text-[var(--fg-primary)] break-all mp-privacy">{item.resource_title}</div>
                          {item.resource_subtitle && <div className="text-[11px] text-[var(--fg-muted)] break-all mp-privacy">{item.resource_subtitle}</div>}
                          <div className="text-xs text-[var(--fg-secondary)]">{item.reason}</div>
                        </td>
                        <td className="px-4 py-3 text-right whitespace-nowrap space-y-1">
                          <div>
                            <Badge tone={meta.tone}>{meta.label}</Badge>
                          </div>
                          <div className="font-mono text-xs text-[var(--fg-primary)]">
                            <span className="text-[var(--fg-muted)]">{item.original_range || '-'}</span>
                            <span className="mx-1 text-[var(--fg-muted)]">→</span>
                            <span className={item.result === 'changed' ? 'text-[var(--accent-text)] font-semibold' : ''}>
                              {item.final_range || '-'}
                            </span>
                          </div>
                          {item.strategy_name && <div className="text-[11px] text-[var(--fg-muted)]">{item.strategy_name}</div>}
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}

          {historyTotal > 20 && (
            <div className="px-4 py-3 border-t border-[var(--border-subtle)] flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--fg-muted)]">
              <span>
                共 {historyTotal} 条聚合记录，第 {historyPage} / {Math.ceil(historyTotal / 20)} 页
              </span>
              <div className="flex items-center gap-1.5">
                <Button size="xs" variant="outline" disabled={historyPage <= 1} onClick={() => setHistoryPage(p => Math.max(1, p - 1))}>
                  上一页
                </Button>
                <Button size="xs" variant="outline" disabled={historyPage * 20 >= historyTotal} onClick={() => setHistoryPage(p => p + 1)}>
                  下一页
                </Button>
              </div>
            </div>
          )}
        </Surface>
      )}

      {/* 6. 吸底未保存变更守卫与二次确认弹窗 */}
      <UnsavedChangesBar
        visible={isDirty}
        saving={busy === 'save'}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void saveConfig()}
        onDiscard={() => {
          if (savedConfig) syncFormFromConfig(savedConfig)
        }}
      />

      {ConfirmModal && (
        <ConfirmModal
          open={confirmCleanupScope !== null}
          onOpenChange={(open: boolean) => {
            if (!open) setConfirmCleanupScope(null)
          }}
          title={confirmCleanupScope === 'all' ? '清空全部季集修正历史？' : '清理当前筛选匹配的修正历史？'}
          description="仅删除已记录的历史明细，不影响当前配置、规则库与累计统计。"
          confirmText="确认清理"
          tone="danger"
          loading={busy === 'cleanup'}
          onConfirm={() => {
            if (confirmCleanupScope) void cleanupHistory(confirmCleanupScope)
          }}
        />
      )}

      {ConfirmModal && (
        <ConfirmModal
          open={confirmDeleteRuleID !== null}
          onOpenChange={(open: boolean) => {
            if (!open) setConfirmDeleteRuleID(null)
          }}
          title={`删除 TMDB #${confirmDeleteRuleID ?? ''} 的本地自定义规则？`}
          description="移除后该番剧将回退使用远程 CureTMDb 规则（若有）或默认分季。"
          confirmText="确认删除"
          tone="danger"
          loading={busy === `del-rule-${confirmDeleteRuleID}`}
          onConfirm={() => {
            if (confirmDeleteRuleID !== null) void deleteCustomRule(confirmDeleteRuleID)
          }}
        />
      )}
    </div>
  )
}
