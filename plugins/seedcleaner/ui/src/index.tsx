import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

interface DownloaderOverview {
  name: string
  type: string
  torrent_count: number
  seeding_count: number
  total_size: number
  free_space_gb?: number | null
  low_space?: boolean
}

interface CleanupRule {
  id: string
  name: string
  enabled: boolean
  downloaders?: string[]
  delete_files?: boolean
  require_transferred?: boolean
  allow_incomplete?: boolean
  max_delete_per_run?: number
  metric_logic?: 'all' | 'any'
  name_regex?: string
  exclude_name_regex?: string
  save_path_regex?: string
  tracker_regex?: string
  tracker_msg_regex?: string
  tag_regex?: string
  min_ratio?: number | null
  max_ratio?: number | null
  min_seeding_hours?: number | null
  min_added_hours?: number | null
  min_size_gb?: number | null
  max_size_gb?: number | null
  max_upspeed_kbps?: number | null
}

interface DryRunCandidate {
  downloader: string
  hash: string
  name: string
  size: number
  ratio: number
  seeding_hours: number
  rule_name?: string
  matched_rule?: string
  cloud_uploaded?: boolean
  cloud_safe?: boolean
  reason: string
}

interface SeedCleanerConfig {
  enabled: boolean
  cron: string
  only_completed: boolean
  notify: boolean
  protect_tags: string[]
  global_exclude_regex: string
  disk_guard: {
    enabled: boolean
    free_space_threshold_gb: number
    target_free_space_gb: number
    min_protect_hours: number
    sort_by: string
    delete_files: boolean
  }
  rules: CleanupRule[]
  [key: string]: any
}

const DEFAULT_CONFIG: SeedCleanerConfig = {
  enabled: true,
  cron: '0 */6 * * *',
  only_completed: true,
  notify: true,
  protect_tags: ['keep', '保种', 'H&R'],
  global_exclude_regex: '',
  disk_guard: {
    enabled: true,
    free_space_threshold_gb: 200,
    target_free_space_gb: 500,
    min_protect_hours: 24,
    sort_by: 'oldest_seeding',
    delete_files: true,
  },
  rules: [],
}

const CRON_PRESETS = [
  { label: '每 30 分钟', value: '*/30 * * * *' },
  { label: '每小时', value: '0 * * * *' },
  { label: '每 6 小时', value: '0 */6 * * *' },
  { label: '每天 04:00', value: '0 4 * * *' },
]

function normalizeSeedConfig(raw: any): SeedCleanerConfig {
  if (!raw || typeof raw !== 'object') {
    return {
      ...DEFAULT_CONFIG,
      protect_tags: [...DEFAULT_CONFIG.protect_tags],
      disk_guard: { ...DEFAULT_CONFIG.disk_guard },
      rules: [],
    }
  }
  return {
    ...DEFAULT_CONFIG,
    ...raw,
    enabled: raw.enabled !== false,
    cron: typeof raw.cron === 'string' ? raw.cron : DEFAULT_CONFIG.cron,
    only_completed: raw.only_completed !== false,
    notify: Boolean(raw.notify),
    protect_tags: Array.isArray(raw.protect_tags)
      ? raw.protect_tags.map((s: any) => String(s || '').trim()).filter(Boolean)
      : [...DEFAULT_CONFIG.protect_tags],
    global_exclude_regex: typeof raw.global_exclude_regex === 'string' ? raw.global_exclude_regex : '',
    disk_guard: {
      ...DEFAULT_CONFIG.disk_guard,
      ...(raw.disk_guard && typeof raw.disk_guard === 'object' ? raw.disk_guard : {}),
    },
    rules: Array.isArray(raw.rules) ? raw.rules : [],
  }
}

function parseProtectTags(raw: string): string[] {
  return raw
    .split(/[,，]/)
    .map(s => s.trim())
    .filter(Boolean)
}

function serializePolicyComparable(cfg: SeedCleanerConfig, protectTagsRaw: string): string {
  return JSON.stringify({
    enabled: cfg.enabled !== false,
    cron: cfg.cron || '',
    only_completed: cfg.only_completed !== false,
    notify: Boolean(cfg.notify),
    protect_tags: parseProtectTags(protectTagsRaw),
    global_exclude_regex: cfg.global_exclude_regex || '',
    disk_guard: {
      enabled: Boolean(cfg.disk_guard?.enabled),
      free_space_threshold_gb: Number(cfg.disk_guard?.free_space_threshold_gb ?? 200),
      target_free_space_gb: Number(cfg.disk_guard?.target_free_space_gb ?? 500),
      min_protect_hours: Number(cfg.disk_guard?.min_protect_hours ?? 24),
      sort_by: cfg.disk_guard?.sort_by || 'oldest_seeding',
      delete_files: cfg.disk_guard?.delete_files !== false,
    },
  })
}

function createEmptyRule(): CleanupRule {
  return {
    id: `rule_${Date.now().toString(36)}`,
    name: '',
    enabled: true,
    downloaders: [],
    delete_files: true,
    require_transferred: true,
    allow_incomplete: false,
    max_delete_per_run: 0,
    metric_logic: 'all',
    name_regex: '',
    exclude_name_regex: '',
    save_path_regex: '',
    tracker_regex: '',
    tracker_msg_regex: '',
    tag_regex: '',
    min_ratio: null,
    max_ratio: null,
    min_seeding_hours: 72,
    min_added_hours: null,
    min_size_gb: null,
    max_size_gb: null,
    max_upspeed_kbps: null,
  }
}

function parseOptionalNumber(raw: string): number | null {
  const s = raw.trim()
  if (!s) return null
  const n = Number(s)
  return Number.isFinite(n) ? n : null
}

function summarizeRule(r: CleanupRule): string {
  const parts: string[] = []
  if (Array.isArray(r.downloaders) && r.downloaders.length > 0) parts.push(`下载器: ${r.downloaders.join('/')}`)
  if (r.min_seeding_hours != null) parts.push(`做种 ≥ ${r.min_seeding_hours}h`)
  if (r.min_added_hours != null) parts.push(`添加 ≥ ${r.min_added_hours}h`)
  if (r.min_ratio != null) parts.push(`分享率 ≥ ${r.min_ratio}`)
  if (r.max_ratio != null) parts.push(`分享率 ≤ ${r.max_ratio}`)
  if (r.min_size_gb != null) parts.push(`≥ ${r.min_size_gb}GB`)
  if (r.max_size_gb != null) parts.push(`≤ ${r.max_size_gb}GB`)
  if (r.max_upspeed_kbps != null) parts.push(`上传 ≤ ${r.max_upspeed_kbps}KB/s`)
  if (r.require_transferred) parts.push('仅已入库上云')
  if (r.tracker_regex) parts.push(`Tracker: ${r.tracker_regex}`)
  if (r.tag_regex) parts.push(`标签: ${r.tag_regex}`)
  if (r.name_regex) parts.push(`名称: ${r.name_regex}`)
  if (r.tracker_msg_regex) parts.push(`报错: ${r.tracker_msg_regex}`)
  return parts.length > 0 ? parts.join(' · ') : '按规则条件匹配'
}

/**
 * SeedCleaner 保种删种管家精简完整面板（严格遵循统一 5 层插件 UI 规范）。
 */
export default function SeedCleanerPanel({ pluginId = 'SeedCleaner', sdk }: PluginPanelProps) {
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
    StatusDot,
    InlineNote,
    EmptyState,
    Input,
    SearchInput,
    Label,
    NumberInput,
    Select,
    Switch,
    ConfirmDialog,
    DangerConfirmDialog,
    UnsavedChangesBar,
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
    formatBytes,
  } = ui
  const {
    ShieldCheck,
    Play,
    FlaskConical,
    RefreshCw,
    Save,
    Trash2,
    Plus,
    HardDrive,
    Edit3,
    Clock,
    CheckCircle2,
  } = lucide

  // 旧宿主兼容同构原语回退
  const Well =
    HostWell ||
    function FallbackWell({ padding = 'sm', interactive = false, selected = false, className = '', children, ...props }: any) {
      const padCls = padding === 'none' ? 'p-0' : padding === 'md' ? 'p-4' : padding === 'lg' ? 'p-5' : 'p-3'
      return (
        <div
          className={`${interactive ? 'mp-tile' : 'mp-well'} ${selected ? 'is-selected' : ''} ${padCls} ${className}`}
          {...props}
        >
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
            {description && <p className="mt-0.5 text-xs text-[var(--fg-muted)] truncate">{description}</p>}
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
          <div
            className={`mt-1.5 text-[20px] font-semibold tracking-[-0.02em] leading-7 tabular-nums truncate ${
              toneMap[tone] || toneMap.neutral
            }`}
          >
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
        <div
          className={`mp-well flex items-center justify-between gap-3 px-4 py-3 min-h-[44px] ${
            disabled ? 'opacity-60' : ''
          } ${className}`}
          {...props}
        >
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
            {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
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

  const base = `plugin/${encodeURIComponent(pluginId)}/action`
  const [activeTab, setActiveTab] = useState<'dryrun' | 'rules' | 'history'>('dryrun')
  const [overview, setOverview] = useState<DownloaderOverview[]>([])
  const [config, setConfig] = useState<SeedCleanerConfig>(() => normalizeSeedConfig(DEFAULT_CONFIG))
  const [savedConfig, setSavedConfig] = useState<SeedCleanerConfig | null>(null)
  const [protectTagsText, setProtectTagsText] = useState('keep, 保种, H&R')
  const [dryRunResult, setDryRunResult] = useState<{
    summary?: string
    scanned_count?: number
    freed_bytes?: number
    items: DryRunCandidate[]
  } | null>(null)
  const [drySearch, setDrySearch] = useState('')
  const [history, setHistory] = useState<any[]>([])
  const [historyFilter, setHistoryFilter] = useState<'all' | 'success' | 'failed'>('all')
  const [templates, setTemplates] = useState<any[]>([])
  const [busy, setBusy] = useState<string | null>(null)
  const [confirmRunOpen, setConfirmRunOpen] = useState(false)
  const [confirmClearHistoryOpen, setConfirmClearHistoryOpen] = useState(false)

  // 规则新建/编辑弹窗
  const [ruleModal, setRuleModal] = useState<{ open: boolean; index: number; draft: CleanupRule }>({
    open: false,
    index: -1,
    draft: createEmptyRule(),
  })

  const loadAll = async () => {
    setBusy('load')
    try {
      const [ov, cfg, hist, tpl] = await Promise.all([
        api.get(`${base}/overview`).catch(() => ({ data: { downloaders: [] } })),
        api.get(`${base}/config`).catch(() => ({ data: null })),
        api.get(`${base}/history`).catch(() => ({ data: [] })),
        api.get(`${base}/templates`).catch(() => ({ data: [] })),
      ])
      const ovList = ov?.data?.downloaders || ov?.data?.items || (Array.isArray(ov?.data) ? ov.data : [])
      setOverview(ovList)
      if (cfg?.data && typeof cfg.data === 'object') {
        const next = normalizeSeedConfig(cfg.data)
        setConfig(next)
        setSavedConfig(next)
        setProtectTagsText(next.protect_tags.join(', '))
      }
      setHistory(Array.isArray(hist?.data) ? hist.data : hist?.data?.items || [])
      setTemplates(Array.isArray(tpl?.data) ? tpl.data : [])
    } finally {
      setBusy(null)
    }
  }

  useEffect(() => {
    void loadAll()
  }, [])

  const isDirty = useMemo(() => {
    if (!savedConfig) return false
    return (
      serializePolicyComparable(config, protectTagsText) !==
      serializePolicyComparable(savedConfig, savedConfig.protect_tags.join(', '))
    )
  }, [config, protectTagsText, savedConfig])

  const persistConfig = async (nextCfg: SeedCleanerConfig, successMsg = '策略已保存') => {
    setBusy('save')
    try {
      const parsedTags = parseProtectTags(protectTagsText)
      const payload = { ...nextCfg, protect_tags: parsedTags }
      const res = await api.post(`${base}/config`, payload)
      if (res?.success === false) {
        toast.error(res?.message || '保存失败')
        return false
      }
      const persisted = normalizeSeedConfig(res?.data || payload)
      setConfig(persisted)
      setSavedConfig(persisted)
      setProtectTagsText(persisted.protect_tags.join(', '))
      toast.success(res?.message || successMsg)
      return true
    } catch (err: any) {
      toast.error(err?.message || '保存失败')
      return false
    } finally {
      setBusy(null)
    }
  }

  const discardPolicyChanges = () => {
    if (!savedConfig) return
    setConfig(prev => ({
      ...savedConfig,
      rules: prev.rules,
    }))
    setProtectTagsText(savedConfig.protect_tags.join(', '))
  }

  const runDryOrReal = async (dryRun: boolean) => {
    setBusy(dryRun ? 'dry' : 'run')
    try {
      const res = await api.post(`${base}/${dryRun ? 'dry-run' : 'run'}`, {})
      if (res?.success === false) {
        toast.error(res?.message || (dryRun ? '模拟预演失败' : '清理执行失败'))
        return
      }
      const data = res?.data || {}
      const items: DryRunCandidate[] = data.candidates || data.deleted || data.items || []
      setDryRunResult({
        summary: res?.message || data.message || `命中 ${items.length} 个候选种子`,
        scanned_count: data.scanned_count,
        freed_bytes: data.freed_bytes ?? data.total_size ?? items.reduce((a: number, b: any) => a + (b.size || 0), 0),
        items,
      })
      toast.success(res?.message || (dryRun ? '模拟预演完成' : '清理执行完成'))
      if (dryRun) {
        setActiveTab('dryrun')
      } else {
        void loadAll()
      }
    } catch (err: any) {
      toast.error(err?.message || '执行失败')
    } finally {
      setBusy(null)
      setConfirmRunOpen(false)
    }
  }

  const clearHistory = async () => {
    if (busy === 'clear-history') return
    setBusy('clear-history')
    try {
      const res = await api.delete(`${base}/history`)
      if (res?.success === false) {
        toast.error(res?.message || '清空历史失败')
        return
      }
      setHistory([])
      setConfirmClearHistoryOpen(false)
      toast.success(res?.message || '已清空历史')
    } catch (err: any) {
      toast.error(err?.message || '清空历史失败')
    } finally {
      setBusy(null)
    }
  }

  const importTemplate = async (id: string) => {
    setBusy('tpl')
    try {
      const res = await api.post(`${base}/templates/import`, { ids: [id] })
      if (res?.success === false) {
        toast.error(res?.message || '导入失败')
        return
      }
      toast.success(res?.message || '已添加预设规则')
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '导入失败')
    } finally {
      setBusy(null)
    }
  }

  const toggleRule = (idx: number, enabled: boolean) => {
    const nextRules = (config.rules || []).map((r: CleanupRule, i: number) => (i === idx ? { ...r, enabled } : r))
    const nextCfg = { ...config, rules: nextRules }
    setConfig(nextCfg)
    void persistConfig(nextCfg, enabled ? '规则已启用' : '规则已停用')
  }

  const removeRule = (idx: number) => {
    const nextRules = (config.rules || []).filter((_: CleanupRule, i: number) => i !== idx)
    const nextCfg = { ...config, rules: nextRules }
    setConfig(nextCfg)
    void persistConfig(nextCfg, '已删除规则')
  }

  const openNewRuleModal = () => {
    setRuleModal({ open: true, index: -1, draft: createEmptyRule() })
  }

  const openEditRuleModal = (idx: number, rule: CleanupRule) => {
    setRuleModal({
      open: true,
      index: idx,
      draft: {
        ...createEmptyRule(),
        ...rule,
        downloaders: Array.isArray(rule.downloaders) ? [...rule.downloaders] : [],
      },
    })
  }

  const saveRuleFromModal = async () => {
    const draft = ruleModal.draft
    if (!draft.name.trim()) {
      toast.error('请填写规则名称')
      return
    }
    const cleanDraft: CleanupRule = {
      ...draft,
      id: draft.id || `rule_${Date.now().toString(36)}`,
      name: draft.name.trim(),
    }
    const curRules: CleanupRule[] = Array.isArray(config.rules) ? config.rules : []
    const nextRules =
      ruleModal.index >= 0
        ? curRules.map((r, i) => (i === ruleModal.index ? cleanDraft : r))
        : [...curRules, cleanDraft]
    const nextCfg = { ...config, rules: nextRules }
    const ok = await persistConfig(nextCfg, ruleModal.index >= 0 ? '规则已更新' : '已新增清理规则')
    if (ok) {
      setRuleModal(p => ({ ...p, open: false }))
    }
  }

  const toggleDraftDownloader = (name: string) => {
    setRuleModal(p => {
      const cur = p.draft.downloaders || []
      const next = cur.includes(name) ? cur.filter(x => x !== name) : [...cur, name]
      return { ...p, draft: { ...p.draft, downloaders: next } }
    })
  }

  const rules: CleanupRule[] = Array.isArray(config.rules) ? config.rules : []
  const enabledRulesCount = useMemo(() => rules.filter(r => r.enabled !== false).length, [rules])

  const kpiStats = useMemo(() => {
    let totalTorrents = 0
    let seedingTorrents = 0
    let totalSize = 0
    let minFreeGb: number | null = null
    const lowSpaceNames: string[] = []
    for (const dl of overview) {
      totalTorrents += dl.torrent_count || 0
      seedingTorrents += dl.seeding_count || 0
      totalSize += dl.total_size || 0
      if (dl.free_space_gb !== null && dl.free_space_gb !== undefined) {
        minFreeGb = minFreeGb === null ? dl.free_space_gb : Math.min(minFreeGb, dl.free_space_gb)
      }
      if (dl.low_space) lowSpaceNames.push(dl.name)
    }
    return { totalTorrents, seedingTorrents, totalSize, minFreeGb, lowSpaceNames }
  }, [overview])

  const filteredDryItems = useMemo(() => {
    const items = dryRunResult?.items || []
    const q = drySearch.trim().toLowerCase()
    if (!q) return items
    return items.filter(it =>
      `${it.name} ${it.downloader} ${it.rule_name || ''} ${it.reason || ''}`.toLowerCase().includes(q),
    )
  }, [dryRunResult, drySearch])

  const filteredHistory = useMemo(() => {
    if (historyFilter === 'success') return history.filter((h: any) => h.status !== 'failed')
    if (historyFilter === 'failed') return history.filter((h: any) => h.status === 'failed')
    return history
  }, [history, historyFilter])

  const tabOptions = useMemo(
    () => [
      {
        value: 'dryrun' as const,
        label: '清理预览',
        badge: dryRunResult && dryRunResult.items.length > 0 ? dryRunResult.items.length : undefined,
      },
      {
        value: 'rules' as const,
        label: '策略与规则',
        badge: rules.length,
      },
      {
        value: 'history' as const,
        label: '历史记录',
        badge: history.length,
      },
    ],
    [dryRunResult, rules.length, history.length],
  )

  const historyFilterOptions = useMemo(
    () => [
      { value: 'all' as const, label: '全部', badge: history.length },
      { value: 'success' as const, label: '已清理' },
      { value: 'failed' as const, label: '失败' },
    ],
    [history.length],
  )

  const ConfirmModal = DangerConfirmDialog || ConfirmDialog

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧 SegmentedControl 主导航 + 右侧 ≤2 个核心动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={(v: 'dryrun' | 'rules' | 'history') => setActiveTab(v)}
          options={tabOptions}
          size="sm"
          roleMode="tab"
          ariaLabel="保种删种视图切换"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button size="sm" variant="secondary" loading={busy === 'dry'} onClick={() => void runDryOrReal(true)}>
            <FlaskConical className="h-3.5 w-3.5" />
            模拟预演
          </Button>
          <Button size="sm" variant="danger" loading={busy === 'run'} onClick={() => setConfirmRunOpen(true)}>
            <Play className="h-3.5 w-3.5" />
            执行清理
          </Button>
        </div>
      </div>

      {/* 2. 可选状态提示条（低空间告警时显示，常态隐藏） */}
      {kpiStats.lowSpaceNames.length > 0 && (
        <InlineNote tone="warn">
          检测到低剩余空间下载器：{kpiStats.lowSpaceNames.join('、')}，建议先「模拟预演」确认候选列表或检查低水位应急保盘阈值。
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示） */}
      {activeTab === 'dryrun' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="活跃下载器"
            value={overview.length}
            hint={
              overview.length > 0
                ? `做种 ${kpiStats.seedingTorrents} / 共 ${kpiStats.totalTorrents}`
                : '未检测到活跃下载器'
            }
            tone={kpiStats.lowSpaceNames.length > 0 ? 'err' : 'neutral'}
            icon={<HardDrive className="h-4 w-4" />}
          />
          <MetricTile
            label="保种总占用"
            value={formatBytes(kpiStats.totalSize)}
            hint={kpiStats.minFreeGb !== null ? `最低剩余 ${kpiStats.minFreeGb} GB` : '云盘上云安全锁保护中'}
            tone={kpiStats.lowSpaceNames.length > 0 ? 'warn' : 'info'}
            icon={<ShieldCheck className="h-4 w-4" />}
          />
          <MetricTile
            label="已启用规则"
            value={`${enabledRulesCount} / ${rules.length}`}
            hint={config.enabled !== false ? `定时 ${config.cron || '未配置'}` : '定时巡检已停用'}
            tone="accent"
            icon={<Clock className="h-4 w-4" />}
          />
          <MetricTile
            label="待清理候选"
            value={dryRunResult ? dryRunResult.items.length : '—'}
            hint={
              dryRunResult
                ? `预计释放 ${formatBytes(dryRunResult.freed_bytes || 0)}`
                : '点击「模拟预演」预览待清理种子'
            }
            tone={dryRunResult && dryRunResult.items.length > 0 ? 'warn' : 'ok'}
            icon={<FlaskConical className="h-4 w-4" />}
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {activeTab === 'dryrun' && (
        <div className="space-y-4">
          {/* 下载器状态明细 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title="下载器与安全锁状态"
              description="未完成上云（115 / 移动云盘）的种子受安全锁强制保护，不会误删"
              actions={
                <div className="flex items-center gap-2">
                  <Badge tone="ok">
                    <ShieldCheck className="h-3 w-3" />
                    上云安全锁保护中
                  </Badge>
                  <Button
                    size="xs"
                    variant="ghost"
                    loading={busy === 'load'}
                    disabled={busy !== null}
                    onClick={() => void loadAll()}
                  >
                    <RefreshCw className="h-3.5 w-3.5" />
                    刷新
                  </Button>
                </div>
              }
            />

            {overview.length === 0 ? (
              <Well padding="sm" className="text-center text-xs text-[var(--fg-muted)]">
                未检测到活跃下载器，请确认系统已配置 qBittorrent / Transmission
              </Well>
            ) : (
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                {overview.map(dl => (
                  <Well key={dl.name} padding="sm" className="flex items-center justify-between gap-3">
                    <div className="min-w-0 flex items-center gap-2">
                      <StatusDot status={dl.low_space ? 'err' : 'ok'} pulse={Boolean(dl.low_space)} />
                      <div className="min-w-0">
                        <div className="text-[13px] font-medium text-[var(--fg-primary)] truncate">{dl.name}</div>
                        <div className="text-xs text-[var(--fg-muted)] font-mono tabular-nums">
                          做种 {dl.seeding_count}/{dl.torrent_count} · {formatBytes(dl.total_size)}
                        </div>
                      </div>
                    </div>
                    {dl.free_space_gb !== null && dl.free_space_gb !== undefined && (
                      <Badge tone={dl.low_space ? 'err' : 'neutral'}>剩 {dl.free_space_gb}G</Badge>
                    )}
                  </Well>
                ))}
              </div>
            )}
          </Surface>

          {/* 清理预览标准表格 */}
          <Surface padding="none" className="overflow-hidden">
            <div className="px-4 py-3 border-b border-[var(--border-subtle)] flex flex-wrap items-center justify-between gap-2">
              <SectionHeader
                title="候选清理预览"
                description={dryRunResult?.summary || '点击右上角「模拟预演」预览待清理种子，不会执行真实删种'}
              />
              <div className="flex flex-wrap items-center gap-2">
                {dryRunResult?.scanned_count != null && (
                  <Badge tone="neutral">已扫描 {dryRunResult.scanned_count}</Badge>
                )}
                {dryRunResult && (
                  <Badge tone="accent">预计释放 {formatBytes(dryRunResult.freed_bytes || 0)}</Badge>
                )}
                {(dryRunResult?.items || []).length > 3 && (
                  <SearchInput
                    size="sm"
                    value={drySearch}
                    onValueChange={setDrySearch}
                    placeholder="筛选候选种子..."
                    className="w-44"
                  />
                )}
              </div>
            </div>

            {filteredDryItems.length === 0 ? (
              <EmptyState
                icon={<FlaskConical className="h-6 w-6" />}
                title="暂无待清理种子"
                description={
                  dryRunResult
                    ? '当前筛选条件下没有命中的候选种子'
                    : '点击右上角「模拟预演」扫描活跃下载器并预览命中规则的候选种子'
                }
              />
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full min-w-[540px] text-left border-collapse text-xs">
                  <thead>
                    <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                      <th className="px-4 py-2 font-medium whitespace-nowrap">种子</th>
                      <th className="px-3 py-2 font-medium whitespace-nowrap">体积</th>
                      <th className="px-3 py-2 font-medium whitespace-nowrap">分享率 · 做种</th>
                      <th className="px-3 py-2 font-medium whitespace-nowrap">上云状态</th>
                      <th className="px-4 py-2 font-medium whitespace-nowrap">命中规则</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredDryItems.map((item, i) => {
                      const cloudOk = Boolean(item.cloud_uploaded ?? item.cloud_safe)
                      return (
                        <tr
                          key={item.hash || i}
                          className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors"
                        >
                          <td className="px-4 py-3 max-w-md">
                            <div className="font-medium text-[var(--fg-primary)] truncate mp-privacy">{item.name}</div>
                            <div className="text-[11px] text-[var(--fg-muted)] mp-privacy">{item.downloader}</div>
                          </td>
                          <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                            {formatBytes(item.size)}
                          </td>
                          <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-secondary)]">
                            {item.ratio?.toFixed?.(2) ?? '0.00'} · {Math.round(item.seeding_hours || 0)}h
                          </td>
                          <td className="px-3 py-3 whitespace-nowrap">
                            <Badge tone={cloudOk ? 'ok' : 'err'}>{cloudOk ? '已上云' : '未上云保护'}</Badge>
                          </td>
                          <td className="px-4 py-3 text-[var(--fg-secondary)]">
                            {item.rule_name || item.matched_rule}
                            {item.reason ? ` · ${item.reason}` : ''}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </Surface>
        </div>
      )}

      {activeTab === 'rules' && (
        <div className="space-y-4">
          {/* 规则列表卡片 */}
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title={`清理规则 (${rules.length})`}
              description="按条件匹配可安全清理的保种任务，启停与增删操作立即持久化生效"
              actions={
                <Button size="sm" variant="primary" onClick={openNewRuleModal}>
                  <Plus className="h-3.5 w-3.5" />
                  新建规则
                </Button>
              }
            />

            {templates.length > 0 && (
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-xs text-[var(--fg-muted)]">快速添加预设：</span>
                {templates.map((tpl: any) => (
                  <ChoiceChip
                    key={tpl.id}
                    size="sm"
                    selected={false}
                    disabled={busy === 'tpl'}
                    onClick={() => void importTemplate(tpl.id)}
                    title={tpl.description || '一键添加预设'}
                  >
                    <Plus className="h-3 w-3" />
                    {tpl.name}
                  </ChoiceChip>
                ))}
              </div>
            )}

            {rules.length === 0 ? (
              <EmptyState
                icon={<ShieldCheck className="h-6 w-6" />}
                title="暂无清理规则"
                description="点击右上角「新建规则」或上方预设模板快速添加清理策略"
              />
            ) : (
              <Well padding="none" className="divide-y divide-[var(--border-subtle)] overflow-hidden">
                {rules.map((r, idx) => (
                  <div key={r.id || idx} className="px-4 py-3 flex items-center justify-between gap-3">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2 flex-wrap">
                        <span className="text-[13px] font-medium text-[var(--fg-primary)] truncate">{r.name}</span>
                        {r.delete_files && <Badge tone="warn">删文件</Badge>}
                        {r.require_transferred && <Badge tone="ok">上云锁</Badge>}
                      </div>
                      <div className="text-xs text-[var(--fg-muted)] truncate mt-0.5">{summarizeRule(r)}</div>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <Button size="xs" variant="secondary" onClick={() => openEditRuleModal(idx, r)}>
                        <Edit3 className="h-3 w-3" />
                        编辑
                      </Button>
                      <Switch checked={r.enabled !== false} onCheckedChange={(v: boolean) => toggleRule(idx, v)} />
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        onClick={() => removeRule(idx)}
                        title="删除规则"
                        aria-label="删除规则"
                      >
                        <Trash2 className="h-3.5 w-3.5 text-[var(--status-err)]" />
                      </Button>
                    </div>
                  </div>
                ))}
              </Well>
            )}
          </Surface>

          {/* 全局保护与定时巡检 */}
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="全局保护与定时巡检"
              description="配置永不删种保护标签、全局排除正则与定时任务频率，修改后在底部栏统一保存"
            />

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <div>
                <Label>保护标签（永不删种，逗号分隔）</Label>
                <Input
                  value={protectTagsText}
                  onChange={(e: any) => setProtectTagsText(e.target.value)}
                  placeholder="keep, 保种, H&R"
                />
              </div>
              <div>
                <Label>全局排除关键词（可选正则）</Label>
                <Input
                  value={config.global_exclude_regex || ''}
                  onChange={(e: any) => setConfig(p => ({ ...p, global_exclude_regex: e.target.value }))}
                  placeholder="命中即跳过，留空不限"
                  className="font-mono text-xs"
                />
              </div>
              <div className="space-y-2">
                <div>
                  <Label>定时巡检 Cron</Label>
                  <Input
                    value={config.cron || ''}
                    onChange={(e: any) => setConfig(p => ({ ...p, cron: e.target.value }))}
                    placeholder="0 */6 * * *"
                    className="font-mono text-xs"
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {CRON_PRESETS.map(cp => (
                    <ChoiceChip
                      key={cp.value}
                      size="sm"
                      selected={config.cron === cp.value}
                      onClick={() => setConfig(p => ({ ...p, cron: cp.value }))}
                    >
                      {cp.label}
                    </ChoiceChip>
                  ))}
                </div>
              </div>
            </div>

            <div className="space-y-2">
              <SettingRow
                title="启用定时自动巡检"
                description="按上方 Cron 计划周期性扫描下载器并按启用规则执行清理"
                control={
                  <Switch
                    checked={config.enabled !== false}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, enabled: v }))}
                  />
                }
              />
              <SettingRow
                title="仅清理已完成种子"
                description="跳过仍在下载中或未校验完成的种子，防止中断下载任务"
                control={
                  <Switch
                    checked={config.only_completed !== false}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, only_completed: v }))}
                  />
                }
              />
              <SettingRow
                title="清理完成推送通知"
                description="每次实际清理完成后发送释放体积与种子数量摘要通知"
                control={
                  <Switch
                    checked={Boolean(config.notify)}
                    onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, notify: v }))}
                  />
                }
              />
            </div>
          </Surface>

          {/* 磁盘低水位应急保盘 */}
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="磁盘低水位应急保盘"
              description="当下载器所在存储剩余空间低于触发水位时，按优先级应急清理直至恢复目标水位"
            />

            <div className="space-y-2">
              <SettingRow
                title="启用低水位应急保盘"
                description="自动监测下载器剩余磁盘空间，低于告警阈值时触发应急释放"
                control={
                  <Switch
                    checked={Boolean(config.disk_guard?.enabled)}
                    onCheckedChange={(v: boolean) =>
                      setConfig(p => ({ ...p, disk_guard: { ...p.disk_guard, enabled: v } }))
                    }
                  />
                }
              />
              <SettingRow
                title="应急清理同时删除本地文件"
                description="关闭后仅移除下载器任务记录而不删除磁盘上的实际媒体文件"
                control={
                  <Switch
                    checked={config.disk_guard?.delete_files !== false}
                    onCheckedChange={(v: boolean) =>
                      setConfig(p => ({ ...p, disk_guard: { ...p.disk_guard, delete_files: v } }))
                    }
                  />
                }
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
              <div>
                <Label>触发告警水位</Label>
                <NumberInput
                  min={10}
                  step={10}
                  unit="GB"
                  value={config.disk_guard?.free_space_threshold_gb ?? 200}
                  onValueChange={(v: number) =>
                    setConfig(p => ({
                      ...p,
                      disk_guard: { ...p.disk_guard, free_space_threshold_gb: v },
                    }))
                  }
                />
              </div>
              <div>
                <Label>释放目标水位</Label>
                <NumberInput
                  min={20}
                  step={10}
                  unit="GB"
                  value={config.disk_guard?.target_free_space_gb ?? 500}
                  onValueChange={(v: number) =>
                    setConfig(p => ({
                      ...p,
                      disk_guard: { ...p.disk_guard, target_free_space_gb: v },
                    }))
                  }
                />
              </div>
              <div>
                <Label>新种保护时长</Label>
                <NumberInput
                  min={0}
                  step={6}
                  unit="小时"
                  value={config.disk_guard?.min_protect_hours ?? 24}
                  onValueChange={(v: number) =>
                    setConfig(p => ({
                      ...p,
                      disk_guard: { ...p.disk_guard, min_protect_hours: v },
                    }))
                  }
                />
              </div>
              <div>
                <Label>应急清理优先级</Label>
                <Select
                  value={config.disk_guard?.sort_by || 'oldest_seeding'}
                  onValueChange={(v: string) =>
                    setConfig(p => ({
                      ...p,
                      disk_guard: { ...p.disk_guard, sort_by: v },
                    }))
                  }
                  options={[
                    { value: 'oldest_seeding', label: '做种时间最久优先' },
                    { value: 'largest_size', label: '占用体积最大优先' },
                    { value: 'lowest_upspeed', label: '上传速度最慢优先' },
                    { value: 'highest_ratio', label: '分享率最高优先' },
                  ]}
                />
              </div>
            </div>
          </Surface>
        </div>
      )}

      {activeTab === 'history' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)] flex flex-wrap items-center justify-between gap-2">
            <SectionHeader
              title="清理历史记录"
              description={`共 ${history.length} 条记录，展示最近 50 条实际清理执行明细`}
            />
            <div className="flex flex-wrap items-center gap-2">
              <SegmentedControl
                value={historyFilter}
                onValueChange={(v: 'all' | 'success' | 'failed') => setHistoryFilter(v)}
                options={historyFilterOptions}
                size="sm"
                ariaLabel="清理记录状态筛选"
              />
              <Button
                size="xs"
                variant="ghost"
                loading={busy === 'load'}
                disabled={busy !== null}
                onClick={() => void loadAll()}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                刷新
              </Button>
              {history.length > 0 && (
                <Button
                  size="xs"
                  variant="outline"
                  loading={busy === 'clear-history'}
                  disabled={busy === 'clear-history'}
                  onClick={() => setConfirmClearHistoryOpen(true)}
                >
                  <Trash2 className="h-3 w-3" />
                  清空
                </Button>
              )}
            </div>
          </div>

          {filteredHistory.length === 0 ? (
            <EmptyState
              icon={<CheckCircle2 className="h-6 w-6" />}
              title="暂无清理记录"
              description="当前筛选条件下尚无保种清理执行明细"
            />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[540px] text-left border-collapse text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">状态</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">任务与明细</th>
                    <th className="px-4 py-2 font-medium text-right whitespace-nowrap">释放体积</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredHistory.slice(0, 50).map((h: any, idx: number) => (
                    <tr
                      key={idx}
                      className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors"
                    >
                      <td className="px-4 py-3 whitespace-nowrap">
                        <Badge tone={h.status === 'failed' ? 'err' : 'ok'}>
                          {h.status === 'failed' ? '失败' : '已清理'}
                        </Badge>
                      </td>
                      <td className="px-3 py-3 max-w-xl">
                        <div className="font-medium text-[var(--fg-primary)] truncate mp-privacy">
                          {h.name || h.message || '清理任务'}
                        </div>
                        <div className="text-[11px] text-[var(--fg-muted)] mt-0.5 truncate tabular-nums">
                          {[h.downloader, h.rule_name || h.rule, h.reason, h.time].filter(Boolean).join(' · ') || '—'}
                        </div>
                      </td>
                      <td className="px-4 py-3 text-right font-mono tabular-nums text-[var(--fg-secondary)] whitespace-nowrap">
                        {formatBytes(h.size || 0)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Surface>
      )}

      {/* 5. 统一吸底未保存变更守卫 */}
      <UnsavedChangesBar
        visible={isDirty}
        saving={busy === 'save'}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void persistConfig(config)}
        onDiscard={discardPolicyChanges}
      />

      {/* ==================== 新建 / 编辑清理规则弹窗 ==================== */}
      <Dialog open={ruleModal.open} onOpenChange={(open: boolean) => setRuleModal(p => ({ ...p, open }))}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{ruleModal.index >= 0 ? '编辑清理规则' : '新建清理规则'}</DialogTitle>
            <DialogDescription>留空的数值或正则项表示不限制条件</DialogDescription>
          </DialogHeader>
          <DialogBody className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="sm:col-span-2">
                <Label>规则名称</Label>
                <Input
                  value={ruleModal.draft.name}
                  onChange={(e: any) => setRuleModal(p => ({ ...p, draft: { ...p.draft, name: e.target.value } }))}
                  placeholder="例如：已上云做种满 72 小时清理"
                />
              </div>
              <div>
                <Label>指标匹配逻辑</Label>
                <Select
                  value={ruleModal.draft.metric_logic || 'all'}
                  onValueChange={(v: string) =>
                    setRuleModal(p => ({ ...p, draft: { ...p.draft, metric_logic: v as 'all' | 'any' } }))
                  }
                  options={[
                    { value: 'all', label: '满足全部指标' },
                    { value: 'any', label: '满足任一指标' },
                  ]}
                />
              </div>
            </div>

            {overview.length > 0 && (
              <div className="space-y-2">
                <Label>适用下载器（不选表示全部下载器）</Label>
                <div className="flex flex-wrap gap-2">
                  {overview.map(dl => {
                    const active = (ruleModal.draft.downloaders || []).includes(dl.name)
                    return (
                      <ChoiceChip
                        key={dl.name}
                        size="sm"
                        selected={active}
                        onClick={() => toggleDraftDownloader(dl.name)}
                      >
                        {dl.name}
                      </ChoiceChip>
                    )
                  })}
                </div>
              </div>
            )}

            <div className="space-y-2">
              <SettingRow
                title="同时删除本地文件"
                description="移除种子时同步删除下载目录中的本地数据文件"
                control={
                  <Switch
                    checked={Boolean(ruleModal.draft.delete_files)}
                    onCheckedChange={(v: boolean) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, delete_files: v } }))
                    }
                  />
                }
              />
              <SettingRow
                title="仅清理已入库上云"
                description="仅命中已完成入库并成功上传至云盘的种子，保障媒体安全"
                control={
                  <Switch
                    checked={Boolean(ruleModal.draft.require_transferred)}
                    onCheckedChange={(v: boolean) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, require_transferred: v } }))
                    }
                  />
                }
              />
              <SettingRow
                title="允许未完成种子"
                description="开启后本规则可匹配尚未下载完成的异常或死种任务"
                control={
                  <Switch
                    checked={Boolean(ruleModal.draft.allow_incomplete)}
                    onCheckedChange={(v: boolean) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, allow_incomplete: v } }))
                    }
                  />
                }
              />
            </div>

            {/* 数值门槛 */}
            <div className="pt-3 border-t border-[var(--border-subtle)] space-y-3">
              <SectionHeader title="指标门槛" description="留空表示不限制该项条件" />
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
                <div>
                  <Label>最小做种时长 (h)</Label>
                  <Input
                    type="number"
                    value={ruleModal.draft.min_seeding_hours ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, min_seeding_hours: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="如 72"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最小添加时长 (h)</Label>
                  <Input
                    type="number"
                    value={ruleModal.draft.min_added_hours ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, min_added_hours: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="不限"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最小分享率</Label>
                  <Input
                    type="number"
                    step="0.1"
                    value={ruleModal.draft.min_ratio ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, min_ratio: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="如 2.0"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最大分享率</Label>
                  <Input
                    type="number"
                    step="0.1"
                    value={ruleModal.draft.max_ratio ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, max_ratio: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="不限"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最小体积 (GB)</Label>
                  <Input
                    type="number"
                    value={ruleModal.draft.min_size_gb ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, min_size_gb: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="不限"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最大体积 (GB)</Label>
                  <Input
                    type="number"
                    value={ruleModal.draft.max_size_gb ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, max_size_gb: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="不限"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>最大上传 (KB/s)</Label>
                  <Input
                    type="number"
                    value={ruleModal.draft.max_upspeed_kbps ?? ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({
                        ...p,
                        draft: { ...p.draft, max_upspeed_kbps: parseOptionalNumber(e.target.value) },
                      }))
                    }
                    placeholder="不限"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>单次上限（0 不限）</Label>
                  <NumberInput
                    min={0}
                    value={ruleModal.draft.max_delete_per_run ?? 0}
                    onValueChange={(v: number) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, max_delete_per_run: Math.max(0, v) } }))
                    }
                  />
                </div>
              </div>
            </div>

            {/* 正则匹配 */}
            <div className="pt-3 border-t border-[var(--border-subtle)] space-y-3">
              <SectionHeader title="正则精准过滤" description="可选条件，留空则不参与过滤" />
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <Label>Tracker 正则</Label>
                  <Input
                    value={ruleModal.draft.tracker_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, tracker_regex: e.target.value } }))
                    }
                    placeholder="如 m-team|audiences"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>标签正则</Label>
                  <Input
                    value={ruleModal.draft.tag_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, tag_regex: e.target.value } }))
                    }
                    placeholder="如 已整理"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>种子名称正则</Label>
                  <Input
                    value={ruleModal.draft.name_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, name_regex: e.target.value } }))
                    }
                    placeholder="匹配名称"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>排除名称正则</Label>
                  <Input
                    value={ruleModal.draft.exclude_name_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, exclude_name_regex: e.target.value } }))
                    }
                    placeholder="命中即跳过"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>Tracker 报错消息正则</Label>
                  <Input
                    value={ruleModal.draft.tracker_msg_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, tracker_msg_regex: e.target.value } }))
                    }
                    placeholder="如 unregistered|not registered"
                    className="font-mono text-xs"
                  />
                </div>
                <div>
                  <Label>保存路径正则</Label>
                  <Input
                    value={ruleModal.draft.save_path_regex || ''}
                    onChange={(e: any) =>
                      setRuleModal(p => ({ ...p, draft: { ...p.draft, save_path_regex: e.target.value } }))
                    }
                    placeholder="如 /downloads/movies"
                    className="font-mono text-xs"
                  />
                </div>
              </div>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button variant="ghost" size="sm" onClick={() => setRuleModal(p => ({ ...p, open: false }))}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={busy === 'save'} onClick={() => void saveRuleFromModal()}>
              <Save className="h-3.5 w-3.5" />
              保存规则
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmModal
        open={confirmRunOpen}
        onOpenChange={(next: boolean) => {
          if (!next && busy === 'run') return
          setConfirmRunOpen(next)
        }}
        title="确认执行保种清理"
        description="将按已启用规则清理命中种子（未上云（115 / 移动云盘）的种子仍受安全锁强制保护）。"
        confirmText="立即执行"
        tone="danger"
        loading={busy === 'run'}
        onConfirm={() => void runDryOrReal(false)}
      />

      <ConfirmModal
        open={confirmClearHistoryOpen}
        onOpenChange={(next: boolean) => {
          if (!next && busy === 'clear-history') return
          setConfirmClearHistoryOpen(next)
        }}
        title="确认清空清理历史"
        description="将清空保种删种管家的全部历史清理记录，此操作不可恢复。"
        confirmText="确认清空"
        tone="danger"
        loading={busy === 'clear-history'}
        onConfirm={() => void clearHistory()}
      />
    </div>
  )
}
