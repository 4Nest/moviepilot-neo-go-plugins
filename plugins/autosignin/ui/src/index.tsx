import { useCallback, useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

type RunMode = 'auto' | 'signin' | 'login'
type ActionType = 'signin' | 'login'
type SiteFilterKey = 'all' | 'signin' | 'login' | 'ok' | 'fail' | 'off'

interface SitePolicy {
  signin: boolean
  login: boolean
}

interface CustomSiteRule {
  site_id?: number
  domain?: string
  method: string
  path: string
  body?: string
  content_type?: string
  success_keywords?: string[]
  already_keywords?: string[]
  fail_keywords?: string[]
}

interface AutoSignInConfig {
  enabled: boolean
  cron: string
  notify: boolean
  notify_on_failure_only: boolean
  skip_signed_today: boolean
  site_mode: 'all' | 'include' | 'exclude'
  selected_sites: number[]
  site_policies: Record<string, SitePolicy>
  retry_count: number
  delay_min_sec: number
  delay_max_sec: number
  concurrency: number
  timeout_sec: number
  clean_days: number
  custom_rules: CustomSiteRule[]
}

interface SiteSignResult {
  site_id: number
  site_name: string
  domain: string
  action?: ActionType
  status: string
  message: string
  strategy?: string
  bonus_text?: string
  streak_days?: number
  http_status?: number
  duration_ms: number
  signed_date: string
  updated_at: string
}

interface SiteRowView {
  id: number
  name: string
  domain: string
  enabled: boolean
  public?: boolean
  policy?: SitePolicy
  targeted: boolean
  latest?: SiteSignResult
  latest_signin?: SiteSignResult
  latest_login?: SiteSignResult
}

interface SignRunSummary {
  run_id: string
  trigger: string
  mode?: RunMode
  started_at: string
  finished_at: string
  duration_ms: number
  total_sites: number
  total_tasks?: number
  signed_count: number
  already_count: number
  logged_in_count?: number
  visited_count: number
  failed_count: number
  expired_count: number
  skipped_count: number
  results?: SiteSignResult[]
}

interface OverviewPayload {
  config: AutoSignInConfig
  running: boolean
  today: string
  sites: SiteRowView[]
  sites_error?: string
  history: SignRunSummary[]
  kpi: {
    total_private_sites: number
    targeted_sites: number
    signin_enabled_sites?: number
    login_enabled_sites?: number
    today_ok: number
    today_signin_ok?: number
    today_login_ok?: number
    today_fail: number
  }
}

const DEFAULT_CONFIG: AutoSignInConfig = {
  enabled: false,
  cron: '0 8 * * *',
  notify: true,
  notify_on_failure_only: false,
  skip_signed_today: true,
  site_mode: 'all',
  selected_sites: [],
  site_policies: {},
  retry_count: 1,
  delay_min_sec: 1,
  delay_max_sec: 4,
  concurrency: 2,
  timeout_sec: 20,
  clean_days: 30,
  custom_rules: [],
}

const STATUS_META: Record<string, { label: string; tone: 'ok' | 'info' | 'warn' | 'err' | 'neutral' }> = {
  signed: { label: '签到成功', tone: 'ok' },
  already: { label: '今日已签', tone: 'info' },
  logged_in: { label: '登录有效', tone: 'ok' },
  visited: { label: '访问保活', tone: 'ok' },
  cookie_expired: { label: 'Cookie 失效', tone: 'err' },
  cloudflare: { label: 'CF 质询', tone: 'warn' },
  failed: { label: '执行失败', tone: 'err' },
  skipped: { label: '已跳过', tone: 'neutral' },
}

const CRON_PRESETS = [
  { label: '每日 08:00', value: '0 8 * * *' },
  { label: '每日 00:15', value: '15 0 * * *' },
  { label: '早晚 8/20 点', value: '0 8,20 * * *' },
]

function normalizeConfig(raw?: Partial<AutoSignInConfig>): AutoSignInConfig {
  const policies: Record<string, SitePolicy> = {}
  if (raw?.site_policies && typeof raw.site_policies === 'object') {
    for (const [k, v] of Object.entries(raw.site_policies)) {
      if (v && typeof v === 'object') {
        policies[k] = {
          signin: Boolean((v as any).signin),
          login: Boolean((v as any).login),
        }
      }
    }
  }
  return {
    ...DEFAULT_CONFIG,
    ...(raw || {}),
    selected_sites: Array.isArray(raw?.selected_sites) ? [...raw.selected_sites] : [],
    site_policies: policies,
    custom_rules: Array.isArray(raw?.custom_rules)
      ? raw.custom_rules.map(r => ({
          ...r,
          success_keywords: Array.isArray(r.success_keywords) ? [...r.success_keywords] : [],
          already_keywords: Array.isArray(r.already_keywords) ? [...r.already_keywords] : [],
          fail_keywords: Array.isArray(r.fail_keywords) ? [...r.fail_keywords] : undefined,
        }))
      : [],
  }
}

function resolveSitePolicyLocal(siteId: number, cfg: AutoSignInConfig): SitePolicy {
  const key = String(siteId)
  if (cfg.site_policies && Object.prototype.hasOwnProperty.call(cfg.site_policies, key)) {
    return cfg.site_policies[key]
  }
  const inSelected = cfg.selected_sites.includes(siteId)
  if (cfg.site_mode === 'include') {
    return { signin: inSelected, login: false }
  }
  if (cfg.site_mode === 'exclude') {
    return { signin: !inSelected, login: false }
  }
  return { signin: true, login: false }
}

function isSuccessStatus(status?: string): boolean {
  return status === 'signed' || status === 'already' || status === 'logged_in' || status === 'visited'
}

function isFailureStatus(status?: string): boolean {
  return status === 'cookie_expired' || status === 'cloudflare' || status === 'failed'
}

function inferAction(r?: SiteSignResult): ActionType {
  if (!r) return 'signin'
  if (r.action === 'login' || r.action === 'signin') return r.action
  if (r.status === 'logged_in' || r.status === 'visited') return 'login'
  return 'signin'
}

function formatTimeShort(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

function formatTimeClock(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' })
}

function getRunModeLabel(mode?: RunMode): string {
  if (mode === 'signin') return '仅签到'
  if (mode === 'login') return '仅模拟登录'
  return '按策略全部'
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
    <div className={`flex flex-wrap items-center justify-between gap-3 ${className}`}>
      <div className="min-w-0">
        <h2 className="text-[13.5px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)] leading-5">{title}</h2>
        {description && <p className="mt-0.5 text-xs text-[var(--fg-muted)] truncate">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2 shrink-0">{actions}</div>}
    </div>
  )
}

function FallbackWell({
  padding = 'sm',
  className = '',
  style,
  children,
}: {
  padding?: 'none' | 'xs' | 'sm' | 'md'
  className?: string
  style?: any
  children?: any
}) {
  const padClass = padding === 'none' ? 'p-0' : padding === 'xs' ? 'p-2.5' : padding === 'md' ? 'p-4' : 'p-3'
  return (
    <div style={style} className={`mp-well rounded-[10px] bg-[var(--surface-recessed)] ${padClass} ${className}`}>
      {children}
    </div>
  )
}

function FallbackStatusDot({
  status,
  className = '',
}: {
  status: 'ok' | 'warn' | 'err' | 'accent' | 'idle'
  className?: string
}) {
  const colorClass =
    status === 'ok'
      ? 'bg-[var(--status-ok)]'
      : status === 'warn'
        ? 'bg-[var(--status-warn)]'
        : status === 'err'
          ? 'bg-[var(--status-err)]'
          : status === 'accent'
            ? 'bg-[var(--accent-primary)]'
            : 'bg-[var(--fg-muted)]'
  return <span className={`inline-block h-1.5 w-1.5 rounded-full shrink-0 ${colorClass} ${className}`} />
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
        <span>有未保存的策略更改</span>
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

export default function AutoSignInPanel({ pluginId = 'AutoSignIn', sdk }: PluginPanelProps) {
  const { ui, api, toast } = sdk
  const lucide = sdk?.lucide || {}
  const {
    Check,
    KeyRound,
    ChevronDown,
    ChevronRight,
    RefreshCw,
    Play,
  } = lucide

  const {
    Surface,
    Button,
    Badge,
    Input,
    SearchInput,
    NumberInput,
    Select,
    Label,
    Switch,
    InlineNote,
    EmptyState,
    Skeleton,
    ConfirmDialog,
    DangerConfirmDialog,
  } = ui

  const SegmentedControl = ui.SegmentedControl || FallbackSegmentedControl
  const SectionHeader = ui.SectionHeader || FallbackSectionHeader
  const MetricTile = ui.MetricTile || FallbackMetricTile
  const Well = ui.Well || FallbackWell
  const StatusDot = ui.StatusDot || FallbackStatusDot
  const SettingRow = ui.SettingRow || FallbackSettingRow
  const ChoiceChip = ui.ChoiceChip || FallbackChoiceChip
  const UnsavedChangesBar = ui.UnsavedChangesBar || FallbackUnsavedChangesBar

  const [tab, setTab] = useState<'board' | 'config' | 'history'>('board')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [clearingHistory, setClearingHistory] = useState(false)
  const [confirmClearOpen, setConfirmClearOpen] = useState(false)
  const [runningKey, setRunningKey] = useState<string | null>(null) // 'auto' | 'signin' | 'login' | 'force'
  const [singleBusyKey, setSingleBusyKey] = useState<string | null>(null) // `${siteId}:${mode}`
  const [overview, setOverview] = useState<OverviewPayload | null>(null)
  const [cfg, setCfg] = useState<AutoSignInConfig>(DEFAULT_CONFIG)
  const [savedCfg, setSavedCfg] = useState<AutoSignInConfig>(DEFAULT_CONFIG)
  const [siteQuery, setSiteQuery] = useState('')
  const [siteFilter, setSiteFilter] = useState<SiteFilterKey>('all')
  const [expandedRunId, setExpandedRunId] = useState<string | null>(null)

  const actionBase = `plugin/${pluginId}/action`

  const loadOverview = useCallback(async () => {
    try {
      const resp = await api.get(`${actionBase}/overview`)
      const data: OverviewPayload | undefined = resp?.data
      if (data) {
        setOverview(data)
        const nextCfg = normalizeConfig(data.config)
        setCfg(nextCfg)
        setSavedCfg(nextCfg)
      }
    } catch (err: any) {
      toast?.error?.(err?.message || '加载站点签到状态失败')
    } finally {
      setLoading(false)
    }
  }, [actionBase, api, toast])

  useEffect(() => {
    void loadOverview()
  }, [loadOverview])

  const isDirty = useMemo(() => JSON.stringify(cfg) !== JSON.stringify(savedCfg), [cfg, savedCfg])

  const handleSaveConfig = async () => {
    setSaving(true)
    try {
      const resp = await api.post(`${actionBase}/config`, cfg)
      if (resp?.success === false) {
        toast?.error?.(resp?.message || '保存失败')
        return
      }
      toast?.success?.(resp?.message || '配置已保存')
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '保存配置失败')
    } finally {
      setSaving(false)
    }
  }

  const handleResetConfig = () => {
    setCfg(normalizeConfig(savedCfg))
  }

  const handleRunBatch = async (mode: RunMode, force: boolean) => {
    const key = force ? 'force' : mode
    setRunningKey(key)
    try {
      const resp = await api.post(`${actionBase}/run`, { mode, force })
      if (resp?.success === false) {
        toast?.error?.(resp?.message || '批量任务执行失败')
        return
      }
      const s: SignRunSummary | undefined = resp?.data
      if (s) {
        const ok = (s.signed_count || 0) + (s.already_count || 0) + (s.logged_in_count || 0) + (s.visited_count || 0)
        const bad = (s.failed_count || 0) + (s.expired_count || 0)
        const modeLabel = mode === 'signin' ? '批量签到' : mode === 'login' ? '批量模拟登录' : '批量任务'
        if ((s.total_sites || 0) === 0) {
          toast?.info?.(`${modeLabel}：当前没有符合条件的已启用站点`)
        } else {
          toast?.success?.(`${modeLabel}完成：正常 ${ok} 项，跳过 ${s.skipped_count || 0} 项，异常 ${bad} 项`)
        }
      } else {
        toast?.success?.('任务已完成')
      }
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '执行批量任务失败')
    } finally {
      setRunningKey(null)
    }
  }

  const handleRunSingle = async (siteId: number, siteName: string, mode: 'signin' | 'login') => {
    const key = `${siteId}:${mode}`
    setSingleBusyKey(key)
    const actionLabel = mode === 'login' ? '模拟登录' : '签到'
    try {
      const resp = await api.post(`${actionBase}/site/sign`, { site_id: siteId, mode })
      if (resp?.success === false) {
        toast?.error?.(resp?.message || `${siteName} ${actionLabel}失败`)
        return
      }
      const r: SiteSignResult | undefined = resp?.data
      if (r && isSuccessStatus(r.status)) {
        toast?.success?.(`${siteName}（${actionLabel}）：${r.message}`)
      } else {
        toast?.error?.(`${siteName}（${actionLabel}）：${r?.message || `${actionLabel}未成功`}`)
      }
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || `${siteName} ${actionLabel}请求失败`)
    } finally {
      setSingleBusyKey(null)
    }
  }

  const handleClearHistory = async () => {
    setClearingHistory(true)
    try {
      await api.post(`${actionBase}/history/clear`, {})
      toast?.success?.('已清空执行历史记录')
      setConfirmClearOpen(false)
      setExpandedRunId(null)
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '清空历史失败')
    } finally {
      setClearingHistory(false)
    }
  }

  const toggleSitePolicy = (siteId: number, field: 'signin' | 'login') => {
    setCfg(prev => {
      const cur = resolveSitePolicyLocal(siteId, prev)
      return {
        ...prev,
        site_policies: {
          ...prev.site_policies,
          [String(siteId)]: {
            ...cur,
            [field]: !cur[field],
          },
        },
      }
    })
  }

  const applyBatchPolicy = (
    sitesToUpdate: SiteRowView[],
    patchFn: (cur: SitePolicy) => SitePolicy,
  ) => {
    const enabledList = sitesToUpdate.filter(s => s.enabled)
    if (enabledList.length === 0) return
    setCfg(prev => {
      const nextPolicies: Record<string, SitePolicy> = { ...prev.site_policies }
      for (const s of enabledList) {
        const cur = resolveSitePolicyLocal(s.id, prev)
        nextPolicies[String(s.id)] = patchFn(cur)
      }
      return { ...prev, site_policies: nextPolicies }
    })
  }

  const toggleSiteSelected = (id: number) => {
    setCfg(prev => {
      const has = prev.selected_sites.includes(id)
      return {
        ...prev,
        selected_sites: has ? prev.selected_sites.filter(x => x !== id) : [...prev.selected_sites, id],
      }
    })
  }

  const allSites = overview?.sites || []
  const today = overview?.today || ''

  const siteStatusSummary = useMemo(() => {
    let signinEnabled = 0
    let loginEnabled = 0
    for (const s of allSites) {
      if (!s.enabled) continue
      const pol = resolveSitePolicyLocal(s.id, cfg)
      if (pol.signin) signinEnabled++
      if (pol.login) loginEnabled++
    }
    return { signinEnabled, loginEnabled }
  }, [allSites, cfg])

  const filteredSites = useMemo(() => {
    const q = siteQuery.trim().toLowerCase()
    return allSites.filter(s => {
      if (q && !s.name.toLowerCase().includes(q) && !s.domain.toLowerCase().includes(q)) {
        return false
      }
      const pol = resolveSitePolicyLocal(s.id, cfg)
      const signToday = s.latest_signin && s.latest_signin.signed_date === today ? s.latest_signin : undefined
      const loginToday = s.latest_login && s.latest_login.signed_date === today ? s.latest_login : undefined
      const hasFail = isFailureStatus(signToday?.status) || isFailureStatus(loginToday?.status)
      const hasOK = !hasFail && (isSuccessStatus(signToday?.status) || isSuccessStatus(loginToday?.status))

      switch (siteFilter) {
        case 'signin':
          return s.enabled && pol.signin
        case 'login':
          return s.enabled && pol.login
        case 'ok':
          return hasOK
        case 'fail':
          return hasFail
        case 'off':
          return !s.enabled || (!pol.signin && !pol.login)
        default:
          return true
      }
    })
  }, [allSites, cfg, siteFilter, siteQuery, today])

  const kpi = overview?.kpi || {
    total_private_sites: 0,
    targeted_sites: 0,
    signin_enabled_sites: 0,
    login_enabled_sites: 0,
    today_ok: 0,
    today_signin_ok: 0,
    today_login_ok: 0,
    today_fail: 0,
  }

  const tabOptions = useMemo(
    () => [
      { value: 'board', label: '站点看板' },
      { value: 'config', label: '策略与规则' },
      { value: 'history', label: '执行历史', badge: overview?.history?.length || 0 },
    ],
    [overview?.history?.length],
  )

  const filterOptions: Array<{ value: SiteFilterKey; label: string }> = [
    { value: 'all', label: '全部' },
    { value: 'signin', label: '已启签到' },
    { value: 'login', label: '已启模拟登录' },
    { value: 'ok', label: '今日正常' },
    { value: 'fail', label: '今日异常' },
    { value: 'off', label: '未启用' },
  ]

  const addCustomRule = () => {
    setCfg(prev => ({
      ...prev,
      custom_rules: [
        ...prev.custom_rules,
        {
          domain: '',
          method: 'GET',
          path: '/attendance.php',
          body: '',
          content_type: '',
          success_keywords: [],
          already_keywords: [],
        },
      ],
    }))
  }

  const updateCustomRule = (idx: number, patch: Partial<CustomSiteRule>) => {
    setCfg(prev => ({
      ...prev,
      custom_rules: prev.custom_rules.map((r, i) => (i === idx ? { ...r, ...patch } : r)),
    }))
  }

  const removeCustomRule = (idx: number) => {
    setCfg(prev => ({
      ...prev,
      custom_rules: prev.custom_rules.filter((_, i) => i !== idx),
    }))
  }

  const anyBatchRunning = runningKey !== null

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧 SegmentedControl 主导航 + 右侧高频动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl value={tab} onValueChange={setTab} options={tabOptions} size="sm" />
        <div className="flex items-center gap-2 shrink-0">
          <Button variant="secondary" size="sm" onClick={() => void loadOverview()} disabled={loading || anyBatchRunning}>
            {RefreshCw && <RefreshCw className="h-3.5 w-3.5" />}
            刷新
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={runningKey === 'auto'}
            disabled={loading || (anyBatchRunning && runningKey !== 'auto')}
            onClick={() => void handleRunBatch('auto', false)}
          >
            {Play && <Play className="h-3.5 w-3.5" />}
            {runningKey === 'auto' ? '执行中...' : '执行全部'}
          </Button>
        </div>
      </div>

      {/* 2. 可选异常提示条 */}
      {overview?.sites_error && (
        <InlineNote tone="warn">
          读取宿主站点列表失败（请确认已授予「读取站点脱敏列表」与「代表站点发起受控请求」权限）：{overview.sites_error}
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅看板页展示，固定 2/4 列 MetricTile） */}
      {tab === 'board' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="今日正常站点"
            value={kpi.today_ok}
            tone="ok"
            hint={`签到 ${kpi.today_signin_ok ?? 0} · 模拟登录 ${kpi.today_login_ok ?? 0}`}
          />
          <MetricTile
            label="今日异常 / 失效"
            value={kpi.today_fail}
            tone={kpi.today_fail > 0 ? 'err' : 'neutral'}
            hint={kpi.today_fail > 0 ? '建议检查 Cookie 或单站重试' : '当前无执行异常'}
          />
          <MetricTile
            label="已启用签到"
            value={`${siteStatusSummary.signinEnabled} / ${kpi.total_private_sites}`}
            tone="accent"
            hint={cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
          />
          <MetricTile
            label="已启用模拟登录"
            value={`${siteStatusSummary.loginEnabled} / ${kpi.total_private_sites}`}
            tone="info"
            hint="独立刷新登录态 · 不触碰签到接口"
          />
        </div>
      )}

      {/* 4. 站点看板：紧凑多列等高网格 + 每站独立「签到 / 模拟登录」分控 */}
      {tab === 'board' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title={`站点管理与执行看板（今日：${today || '—'}）`}
            description="每个站点可独立勾选「签到」与「模拟登录」，修改策略后点击底部「保存配置」生效"
            actions={
              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  variant="secondary"
                  size="sm"
                  loading={runningKey === 'signin'}
                  disabled={loading || (anyBatchRunning && runningKey !== 'signin')}
                  onClick={() => void handleRunBatch('signin', false)}
                >
                  全部签到
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  loading={runningKey === 'login'}
                  disabled={loading || (anyBatchRunning && runningKey !== 'login')}
                  onClick={() => void handleRunBatch('login', false)}
                >
                  全部模拟登录
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  loading={runningKey === 'force'}
                  disabled={loading || (anyBatchRunning && runningKey !== 'force')}
                  onClick={() => void handleRunBatch('auto', true)}
                >
                  强制重跑
                </Button>
              </div>
            }
          />

          {/* 搜索 + 状态/模式筛选 + 批量策略微操 */}
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
              <div className="w-full max-w-xs">
                {SearchInput ? (
                  <SearchInput
                    size="sm"
                    value={siteQuery}
                    onValueChange={setSiteQuery}
                    placeholder="搜索站点名或域名..."
                  />
                ) : (
                  <Input
                    value={siteQuery}
                    onChange={(e: any) => setSiteQuery(e.target.value)}
                    placeholder="搜索站点名或域名..."
                  />
                )}
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {filterOptions.map(opt => (
                  <ChoiceChip
                    key={opt.value}
                    size="sm"
                    selected={siteFilter === opt.value}
                    onClick={() => setSiteFilter(opt.value)}
                  >
                    {opt.label}
                  </ChoiceChip>
                ))}
              </div>
            </div>

            {filteredSites.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => applyBatchPolicy(filteredSites, cur => ({ ...cur, signin: true }))}
                >
                  全选签到
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => applyBatchPolicy(filteredSites, cur => ({ ...cur, login: true }))}
                >
                  全选模拟登录
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => applyBatchPolicy(filteredSites, () => ({ signin: false, login: false }))}
                >
                  清空策略
                </Button>
              </div>
            )}
          </div>

          {loading ? (
            <div
              className="grid gap-3"
              style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 280px), 1fr))' }}
            >
              {Skeleton ? (
                <>
                  <Skeleton className="h-36 w-full" />
                  <Skeleton className="h-36 w-full" />
                  <Skeleton className="h-36 w-full" />
                </>
              ) : (
                <div className="py-8 text-center text-xs text-[var(--fg-muted)]">加载中...</div>
              )}
            </div>
          ) : filteredSites.length === 0 ? (
            <EmptyState
              title={allSites.length === 0 ? '暂无私站可管理' : '没有符合筛选条件的站点'}
              description={
                allSites.length === 0
                  ? '请先在「站点管理」中添加并启用 PT 站点，并确保为本插件授予 site:read 与 site:fetch 权限。'
                  : '可尝试清空搜索词或切换上方状态筛选芯片。'
              }
            />
          ) : (
            <div
              className="grid gap-3"
              style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 280px), 1fr))' }}
            >
              {filteredSites.map(s => {
                const pol = resolveSitePolicyLocal(s.id, cfg)
                const signRec = s.latest_signin
                const loginRec = s.latest_login
                const signIsToday = Boolean(signRec && signRec.signed_date === today)
                const loginIsToday = Boolean(loginRec && loginRec.signed_date === today)

                const todayFailRec =
                  (signIsToday && isFailureStatus(signRec?.status) && signRec) ||
                  (loginIsToday && isFailureStatus(loginRec?.status) && loginRec) ||
                  null
                const todayOkRec =
                  (signIsToday && isSuccessStatus(signRec?.status) && signRec) ||
                  (loginIsToday && isSuccessStatus(loginRec?.status) && loginRec) ||
                  null

                const dotStatus: 'ok' | 'warn' | 'err' | 'idle' = !s.enabled
                  ? 'idle'
                  : todayFailRec
                    ? todayFailRec.status === 'cloudflare'
                      ? 'warn'
                      : 'err'
                    : todayOkRec
                      ? 'ok'
                      : 'idle'

                const primaryRec = todayFailRec || todayOkRec || s.latest
                const primaryMeta = primaryRec
                  ? STATUS_META[primaryRec.status] || { label: primaryRec.status, tone: 'neutral' as const }
                  : null
                const primaryIsToday = Boolean(primaryRec && primaryRec.signed_date === today)

                const signBusy = singleBusyKey === `${s.id}:signin`
                const loginBusy = singleBusyKey === `${s.id}:login`
                const otherSingleBusy = singleBusyKey !== null && !signBusy && !loginBusy

                return (
                  <Well
                    key={s.id}
                    padding="sm"
                    className={`flex flex-col justify-between gap-2.5 h-full ${!s.enabled ? 'opacity-60' : ''}`}
                  >
                    {/* 顶部：站点身份 + 状态圆点/胶囊 + 分动作最近简讯 */}
                    <div className="space-y-2 min-w-0">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5 min-w-0">
                            <StatusDot status={dotStatus} />
                            <span
                              className="text-[13px] font-medium text-[var(--fg-primary)] truncate"
                              title={s.name}
                            >
                              {s.name}
                            </span>
                          </div>
                          <div
                            className="mt-0.5 text-[11px] font-mono text-[var(--fg-muted)] truncate"
                            title={s.domain}
                          >
                            {s.domain}
                          </div>
                        </div>
                        <div className="flex items-center gap-1 shrink-0">
                          {!s.enabled ? (
                            <Badge tone="neutral">已禁用</Badge>
                          ) : primaryMeta ? (
                            <Badge tone={primaryIsToday ? primaryMeta.tone : 'neutral'}>
                              {primaryIsToday ? primaryMeta.label : `历史:${primaryMeta.label}`}
                            </Badge>
                          ) : !pol.signin && !pol.login ? (
                            <Badge tone="neutral">未启用</Badge>
                          ) : null}
                        </div>
                      </div>

                      {/* 紧凑结果简讯区：清晰呈现签到与模拟登录各自最新结果 */}
                      <div className="space-y-1 text-xs text-[var(--fg-muted)] min-h-[32px]">
                        {(pol.signin || signRec) && (
                          <div className="flex items-center justify-between gap-2 min-w-0">
                            <span
                              className={`truncate ${
                                signIsToday && isFailureStatus(signRec?.status)
                                  ? 'text-[var(--status-err)]'
                                  : signIsToday && isSuccessStatus(signRec?.status)
                                    ? 'text-[var(--fg-secondary)]'
                                    : 'text-[var(--fg-muted)]'
                              }`}
                              title={signRec ? `签到：${signRec.message}` : '签到：尚未执行'}
                            >
                              签到：{signRec ? signRec.message : '尚未执行'}
                            </span>
                            {signRec?.updated_at && (
                              <span className="text-[11px] font-mono tabular-nums shrink-0 text-[var(--fg-muted)]">
                                {formatTimeClock(signRec.updated_at)}
                              </span>
                            )}
                          </div>
                        )}
                        {(pol.login || loginRec) && (
                          <div className="flex items-center justify-between gap-2 min-w-0">
                            <span
                              className={`truncate ${
                                loginIsToday && isFailureStatus(loginRec?.status)
                                  ? 'text-[var(--status-err)]'
                                  : loginIsToday && isSuccessStatus(loginRec?.status)
                                    ? 'text-[var(--fg-secondary)]'
                                    : 'text-[var(--fg-muted)]'
                              }`}
                              title={loginRec ? `登录：${loginRec.message}` : '登录：尚未执行'}
                            >
                              登录：{loginRec ? loginRec.message : '尚未执行'}
                            </span>
                            {loginRec?.updated_at && (
                              <span className="text-[11px] font-mono tabular-nums shrink-0 text-[var(--fg-muted)]">
                                {formatTimeClock(loginRec.updated_at)}
                              </span>
                            )}
                          </div>
                        )}
                        {!pol.signin && !pol.login && !signRec && !loginRec && (
                          <div className="truncate text-[var(--fg-muted)]">未启用定时策略，可按需勾选或手动触发</div>
                        )}
                      </div>
                    </div>

                    {/* 中部：独立「签到」「模拟登录」策略开关 */}
                    <div className="grid grid-cols-2 gap-1.5">
                      <ChoiceChip
                        size="sm"
                        selected={pol.signin}
                        disabled={!s.enabled}
                        className="w-full"
                        onClick={() => toggleSitePolicy(s.id, 'signin')}
                      >
                        {Check && <Check className="h-3 w-3 shrink-0" />}
                        <span>签到</span>
                      </ChoiceChip>
                      <ChoiceChip
                        size="sm"
                        selected={pol.login}
                        disabled={!s.enabled}
                        className="w-full"
                        onClick={() => toggleSitePolicy(s.id, 'login')}
                      >
                        {KeyRound && <KeyRound className="h-3 w-3 shrink-0" />}
                        <span>模拟登录</span>
                      </ChoiceChip>
                    </div>

                    {/* 底部：单站快速执行操作栏 */}
                    <div className="mt-auto border-t border-[var(--border-subtle)] pt-2 flex items-center gap-1.5">
                      <Button
                        variant="secondary"
                        size="xs"
                        className="flex-1"
                        loading={signBusy}
                        disabled={anyBatchRunning || otherSingleBusy}
                        onClick={() => void handleRunSingle(s.id, s.name, 'signin')}
                      >
                        {signBusy ? '签到中...' : '单站签到'}
                      </Button>
                      <Button
                        variant="secondary"
                        size="xs"
                        className="flex-1"
                        loading={loginBusy}
                        disabled={anyBatchRunning || otherSingleBusy}
                        onClick={() => void handleRunSingle(s.id, s.name, 'login')}
                      >
                        {loginBusy ? '登录中...' : '模拟登录'}
                      </Button>
                    </div>
                  </Well>
                )
              })}
            </div>
          )}
        </Surface>
      )}

      {/* 5. 策略与规则页签 */}
      {tab === 'config' && (
        <div className="space-y-4">
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="调度与执行策略"
              description="配置每日定时调度、通知告警与站点并发请求参数（单站「签到 / 模拟登录」勾选请在「站点看板」直接切换）"
              actions={
                <Badge tone={cfg.enabled ? 'ok' : 'neutral'}>
                  {cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
                </Badge>
              }
            />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <SettingRow
                title="启用每日定时任务"
                description="按下方 5 段 Cron 表达式由宿主自动执行已勾选的签到与模拟登录"
                control={
                  <Switch
                    checked={cfg.enabled}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, enabled: v }))}
                  />
                }
              />
              <SettingRow
                title="跳过今日已完成动作"
                description="同一天内已成功签到或已模拟登录的对应动作自动跳过，互不干扰"
                control={
                  <Switch
                    checked={cfg.skip_signed_today}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, skip_signed_today: v }))}
                  />
                }
              />
              <SettingRow
                title="推送执行汇总通知"
                description="批量任务完成后通过宿主通知渠道推送签到与模拟登录汇总结果"
                control={
                  <Switch
                    checked={cfg.notify}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify: v }))}
                  />
                }
              />
              <SettingRow
                title="仅异常/失效时通知"
                description="全部站点正常时静默，仅失败或 Cookie 失效时告警"
                control={
                  <Switch
                    checked={cfg.notify_on_failure_only}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify_on_failure_only: v }))}
                  />
                }
              />
            </div>

            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="space-y-2">
                <div>
                  <Label>定时 Cron（5 段）</Label>
                  <Input
                    value={cfg.cron}
                    onChange={(e: any) => setCfg(prev => ({ ...prev, cron: e.target.value }))}
                    placeholder="0 8 * * *"
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {CRON_PRESETS.map(p => (
                    <ChoiceChip
                      key={p.value}
                      size="sm"
                      selected={cfg.cron === p.value}
                      onClick={() => setCfg(prev => ({ ...prev, cron: p.value }))}
                    >
                      {p.label}
                    </ChoiceChip>
                  ))}
                </div>
              </div>

              <div>
                <Label>未单独配置站点的默认策略</Label>
                <Select
                  value={cfg.site_mode}
                  onValueChange={(v: any) => setCfg(prev => ({ ...prev, site_mode: v }))}
                  options={[
                    { value: 'all', label: '新站点默认启用签到' },
                    { value: 'include', label: '仅下方选中站点默认签到' },
                    { value: 'exclude', label: '排除下方选中站点' },
                  ]}
                />
              </div>

              <div>
                <Label>并发数（1–4）</Label>
                <NumberInput
                  value={cfg.concurrency}
                  min={1}
                  max={4}
                  onValueChange={(v: number) => setCfg(prev => ({ ...prev, concurrency: v }))}
                />
              </div>

              <div>
                <Label>失败重试次数（0–3）</Label>
                <NumberInput
                  value={cfg.retry_count}
                  min={0}
                  max={3}
                  onValueChange={(v: number) => setCfg(prev => ({ ...prev, retry_count: v }))}
                />
              </div>

              <div>
                <Label>站间最小延迟（秒）</Label>
                <NumberInput
                  value={cfg.delay_min_sec}
                  min={0}
                  max={30}
                  onValueChange={(v: number) => setCfg(prev => ({ ...prev, delay_min_sec: v }))}
                />
              </div>

              <div>
                <Label>单站超时（5–30 秒）</Label>
                <NumberInput
                  value={cfg.timeout_sec}
                  min={5}
                  max={30}
                  onValueChange={(v: number) => setCfg(prev => ({ ...prev, timeout_sec: v }))}
                />
              </div>
            </div>

            {cfg.site_mode !== 'all' && (
              <Well padding="sm" className="space-y-2">
                <Label className="mb-0">
                  {cfg.site_mode === 'include' ? '默认参与签到的站点' : '默认排除签到的站点'}（已选{' '}
                  <span className="tabular-nums">{cfg.selected_sites.length}</span> 个；站点看板中单独切换的策略优先）
                </Label>
                <div className="flex flex-wrap gap-2">
                  {allSites.map(s => {
                    const active = cfg.selected_sites.includes(s.id)
                    return (
                      <ChoiceChip key={s.id} selected={active} onClick={() => toggleSiteSelected(s.id)}>
                        {s.name}
                      </ChoiceChip>
                    )
                  })}
                </div>
              </Well>
            )}
          </Surface>

          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="自定义站点签到规则（可选）"
              description="仅作用于「签到」动作：默认自动适配 NexusPHP / signin.php / TTG；小众站点可自定义路径、POST 表单与关键词"
              actions={
                <Button variant="secondary" size="sm" onClick={addCustomRule}>
                  新增规则
                </Button>
              }
            />

            {cfg.custom_rules.length === 0 ? (
              <InlineNote tone="neutral">
                当前未配置自定义规则；不支持自动签到的站点可在「站点看板」直接关闭「签到」并勾选「模拟登录」。
              </InlineNote>
            ) : (
              <div className="space-y-3">
                {cfg.custom_rules.map((r, idx) => (
                  <Well key={idx} padding="sm" className="space-y-3">
                    <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
                      <div>
                        <Label>匹配域名</Label>
                        <Input
                          value={r.domain || ''}
                          onChange={(e: any) => updateCustomRule(idx, { domain: e.target.value })}
                          placeholder="site.example.com"
                        />
                      </div>
                      <div>
                        <Label>HTTP 方法</Label>
                        <Select
                          value={r.method || 'GET'}
                          onValueChange={(v: string) => updateCustomRule(idx, { method: v })}
                          options={[
                            { value: 'GET', label: 'GET' },
                            { value: 'POST', label: 'POST' },
                          ]}
                        />
                      </div>
                      <div className="md:col-span-2">
                        <Label>相对签到路径（必须以 / 开头）</Label>
                        <Input
                          value={r.path || ''}
                          onChange={(e: any) => updateCustomRule(idx, { path: e.target.value })}
                          placeholder="/attendance.php"
                        />
                      </div>
                    </div>
                    <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                      <div>
                        <Label>POST Body（可选）</Label>
                        <Input
                          value={r.body || ''}
                          onChange={(e: any) => updateCustomRule(idx, { body: e.target.value })}
                          placeholder='action=sign 或 {"ok":true}'
                        />
                      </div>
                      <div>
                        <Label>成功关键字（逗号分隔）</Label>
                        <Input
                          value={(r.success_keywords || []).join(',')}
                          onChange={(e: any) =>
                            updateCustomRule(idx, {
                              success_keywords: String(e.target.value || '')
                                .split(',')
                                .map(x => x.trim())
                                .filter(Boolean),
                            })
                          }
                          placeholder="签到成功,success"
                        />
                      </div>
                      <div className="flex items-end justify-between gap-2">
                        <div className="flex-1 min-w-0">
                          <Label>已签关键字（逗号分隔）</Label>
                          <Input
                            value={(r.already_keywords || []).join(',')}
                            onChange={(e: any) =>
                              updateCustomRule(idx, {
                                already_keywords: String(e.target.value || '')
                                  .split(',')
                                  .map(x => x.trim())
                                  .filter(Boolean),
                              })
                            }
                            placeholder="已经签到,already"
                          />
                        </div>
                        <Button variant="ghost" size="sm" onClick={() => removeCustomRule(idx)}>
                          删除
                        </Button>
                      </div>
                    </div>
                  </Well>
                ))}
              </div>
            )}
          </Surface>
        </div>
      )}

      {/* 6. 执行历史页签（区分签到 vs 模拟登录动作明细） */}
      {tab === 'history' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="最近执行记录"
            description="区分展示「签到」与「模拟登录」执行模式、结果状态与返回消息"
            actions={
              (overview?.history?.length || 0) > 0 ? (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    if (DangerConfirmDialog || ConfirmDialog) {
                      setConfirmClearOpen(true)
                    } else {
                      void handleClearHistory()
                    }
                  }}
                >
                  清空记录
                </Button>
              ) : undefined
            }
          />

          {!overview?.history?.length ? (
            <EmptyState
              title="暂无执行历史"
              description="点击上方「执行全部」「全部签到」「全部模拟登录」或等待每日定时任务执行后即可在此查看明细。"
            />
          ) : (
            <div className="space-y-2">
              {overview.history.map((h, idx) => {
                const isExpanded = expandedRunId ? expandedRunId === h.run_id : idx === 0
                const items = h.results || []
                const loginOkCount = (h.logged_in_count || 0) + (h.visited_count || 0)
                return (
                  <Well key={h.run_id} padding="sm" className="space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        {items.length > 0 && (
                          <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={isExpanded ? '收起明细' : '展开明细'}
                            onClick={() => setExpandedRunId(isExpanded ? '__none__' : h.run_id)}
                          >
                            {isExpanded
                              ? ChevronDown && <ChevronDown className="h-3.5 w-3.5" />
                              : ChevronRight && <ChevronRight className="h-3.5 w-3.5" />}
                          </Button>
                        )}
                        <Badge tone={h.failed_count + h.expired_count > 0 ? 'warn' : 'ok'}>
                          {h.trigger === 'cron' ? '定时任务' : h.trigger === 'single' ? '单站执行' : '手动批量'}
                        </Badge>
                        <Badge tone={h.mode === 'login' ? 'info' : h.mode === 'signin' ? 'accent' : 'neutral'}>
                          {getRunModeLabel(h.mode)}
                        </Badge>
                        <span className="text-xs font-mono text-[var(--fg-muted)] tabular-nums">
                          {formatTimeShort(h.started_at)}
                        </span>
                        <span className="text-xs text-[var(--fg-muted)] tabular-nums">耗时 {h.duration_ms}ms</span>
                      </div>
                      <div className="text-xs text-[var(--fg-secondary)] tabular-nums">
                        {h.total_sites} 站 · 首次签到 {h.signed_count} · 已签 {h.already_count} · 模拟登录 {loginOkCount} ·
                        跳过 {h.skipped_count} · 失效 {h.expired_count} · 失败 {h.failed_count}
                      </div>
                    </div>

                    {isExpanded && items.length > 0 && (
                      <div className="border-t border-[var(--border-subtle)] pt-2 space-y-1.5">
                        {items.map((r, rIdx) => {
                          const act = inferAction(r)
                          const meta = STATUS_META[r.status] || { label: r.status, tone: 'neutral' as const }
                          return (
                            <div
                              key={`${h.run_id}-${r.site_id}-${act}-${rIdx}`}
                              className="flex flex-wrap items-center justify-between gap-2 text-xs py-1"
                            >
                              <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                                <Badge tone={act === 'login' ? 'info' : 'accent'}>
                                  {act === 'login' ? '模拟登录' : '签到'}
                                </Badge>
                                <span className="font-medium text-[var(--fg-primary)] truncate">{r.site_name}</span>
                                <Badge tone={meta.tone}>{meta.label}</Badge>
                                <span className="text-[var(--fg-muted)] truncate">{r.message}</span>
                              </div>
                              <span className="text-[11px] font-mono text-[var(--fg-muted)] tabular-nums shrink-0">
                                {r.duration_ms}ms
                              </span>
                            </div>
                          )
                        })}
                      </div>
                    )}
                  </Well>
                )
              })}
            </div>
          )}
        </Surface>
      )}

      {/* 7. 统一未保存吸底栏 */}
      <UnsavedChangesBar
        visible={isDirty}
        saving={saving}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={handleSaveConfig}
        onDiscard={handleResetConfig}
      />

      {DangerConfirmDialog ? (
        <DangerConfirmDialog
          open={confirmClearOpen}
          onOpenChange={setConfirmClearOpen}
          title="清空全部执行历史？"
          description="将清除插件保存的所有签到与模拟登录历史记录，不影响已配置策略与规则。"
          confirmText="清空记录"
          loading={clearingHistory}
          onConfirm={handleClearHistory}
        />
      ) : ConfirmDialog ? (
        <ConfirmDialog
          open={confirmClearOpen}
          onOpenChange={setConfirmClearOpen}
          title="清空全部执行历史？"
          description="将清除插件保存的所有签到与模拟登录历史记录，不影响已配置策略与规则。"
          confirmText="清空记录"
          tone="danger"
          loading={clearingHistory}
          onConfirm={handleClearHistory}
        />
      ) : null}
    </div>
  )
}
