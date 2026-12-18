import { useCallback, useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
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
  targeted: boolean
  latest?: SiteSignResult
}

interface SignRunSummary {
  run_id: string
  trigger: string
  started_at: string
  finished_at: string
  duration_ms: number
  total_sites: number
  signed_count: number
  already_count: number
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
    today_ok: number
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
  visited: { label: '访问保活', tone: 'ok' },
  cookie_expired: { label: 'Cookie 失效', tone: 'err' },
  cloudflare: { label: 'CF 质询', tone: 'warn' },
  failed: { label: '签到失败', tone: 'err' },
  skipped: { label: '已跳过', tone: 'neutral' },
}

const CRON_PRESETS = [
  { label: '每日 08:00', value: '0 8 * * *' },
  { label: '每日 00:15', value: '15 0 * * *' },
  { label: '早晚 8/20 点', value: '0 8,20 * * *' },
]

function normalizeConfig(raw?: Partial<AutoSignInConfig>): AutoSignInConfig {
  return {
    ...DEFAULT_CONFIG,
    ...(raw || {}),
    selected_sites: Array.isArray(raw?.selected_sites) ? [...raw.selected_sites] : [],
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

function formatTimeShort(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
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

export default function AutoSignInPanel({ pluginId = 'AutoSignIn', sdk }: PluginPanelProps) {
  const { ui, api, toast } = sdk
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
  const SettingRow = ui.SettingRow || FallbackSettingRow
  const ChoiceChip = ui.ChoiceChip || FallbackChoiceChip
  const UnsavedChangesBar = ui.UnsavedChangesBar || FallbackUnsavedChangesBar

  const [tab, setTab] = useState<'board' | 'config' | 'history'>('board')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [clearingHistory, setClearingHistory] = useState(false)
  const [confirmClearOpen, setConfirmClearOpen] = useState(false)
  const [runningBatch, setRunningBatch] = useState(false)
  const [signingSiteId, setSigningSiteId] = useState<number | null>(null)
  const [overview, setOverview] = useState<OverviewPayload | null>(null)
  const [cfg, setCfg] = useState<AutoSignInConfig>(DEFAULT_CONFIG)
  const [savedCfg, setSavedCfg] = useState<AutoSignInConfig>(DEFAULT_CONFIG)
  const [siteQuery, setSiteQuery] = useState('')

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

  const handleRunBatch = async (force: boolean) => {
    setRunningBatch(true)
    try {
      const resp = await api.post(`${actionBase}/run`, { force })
      if (resp?.success === false) {
        toast?.error?.(resp?.message || '签到执行失败')
        return
      }
      const s: SignRunSummary | undefined = resp?.data
      if (s) {
        const ok = (s.signed_count || 0) + (s.already_count || 0) + (s.visited_count || 0)
        const bad = (s.failed_count || 0) + (s.expired_count || 0)
        toast?.success?.(`签到完成：成功/保活 ${ok} 站，跳过 ${s.skipped_count || 0} 站，异常 ${bad} 站`)
      } else {
        toast?.success?.('签到任务已完成')
      }
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '执行批量签到失败')
    } finally {
      setRunningBatch(false)
    }
  }

  const handleSignSingle = async (siteId: number, siteName: string) => {
    setSigningSiteId(siteId)
    try {
      const resp = await api.post(`${actionBase}/site/sign`, { site_id: siteId })
      if (resp?.success === false) {
        toast?.error?.(resp?.message || `${siteName} 签到失败`)
        return
      }
      const r: SiteSignResult | undefined = resp?.data
      if (r && (r.status === 'signed' || r.status === 'already' || r.status === 'visited')) {
        toast?.success?.(`${siteName}：${r.message}`)
      } else {
        toast?.error?.(`${siteName}：${r?.message || '签到未成功'}`)
      }
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || `${siteName} 签到请求失败`)
    } finally {
      setSigningSiteId(null)
    }
  }

  const handleClearHistory = async () => {
    setClearingHistory(true)
    try {
      await api.post(`${actionBase}/history/clear`, {})
      toast?.success?.('已清空签到历史记录')
      setConfirmClearOpen(false)
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '清空历史失败')
    } finally {
      setClearingHistory(false)
    }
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

  const filteredSites = useMemo(() => {
    const list = overview?.sites || []
    const q = siteQuery.trim().toLowerCase()
    if (!q) return list
    return list.filter(
      s => s.name.toLowerCase().includes(q) || s.domain.toLowerCase().includes(q),
    )
  }, [overview?.sites, siteQuery])

  const kpi = overview?.kpi || {
    total_private_sites: 0,
    targeted_sites: 0,
    today_ok: 0,
    today_fail: 0,
  }

  const tabOptions = useMemo(
    () => [
      { value: 'board', label: '签到看板' },
      { value: 'config', label: '策略与规则' },
      { value: 'history', label: '签到历史', badge: overview?.history?.length || 0 },
    ],
    [overview?.history?.length],
  )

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

  const siteModeLabel =
    cfg.site_mode === 'all' ? '全部已启用私站' : cfg.site_mode === 'include' ? '仅签到选中站点' : '排除选中站点'

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧唯一 SegmentedControl 主导航 + 右侧 ≤2 个高频动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl value={tab} onValueChange={setTab} options={tabOptions} size="sm" />
        <div className="flex items-center gap-2 shrink-0">
          <Button variant="secondary" size="sm" onClick={() => void loadOverview()} disabled={loading}>
            刷新
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={runningBatch}
            disabled={loading}
            onClick={() => void handleRunBatch(false)}
          >
            {runningBatch ? '签到中...' : '立即全部签到'}
          </Button>
        </div>
      </div>

      {/* 2. 可选异常提示条（常态隐藏） */}
      {overview?.sites_error && (
        <InlineNote tone="warn">
          读取宿主站点列表失败（请确认已授予「读取站点脱敏列表」与「代表站点发起受控请求」权限）：{overview.sites_error}
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示，固定 2/4 列 MetricTile） */}
      {tab === 'board' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="今日正常 / 保活"
            value={kpi.today_ok}
            tone="ok"
            hint={`统计日期 ${overview?.today || '—'}`}
          />
          <MetricTile
            label="今日异常 / 失效"
            value={kpi.today_fail}
            tone={kpi.today_fail > 0 ? 'err' : 'neutral'}
            hint={kpi.today_fail > 0 ? '建议检查 Cookie 或单站重签' : '当前无签到异常'}
          />
          <MetricTile
            label="纳入签到站点"
            value={`${kpi.targeted_sites} / ${kpi.total_private_sites}`}
            tone="accent"
            hint={cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
          />
          <MetricTile
            label="自定义规则数"
            value={cfg.custom_rules.length}
            tone="info"
            hint={`模式：${siteModeLabel}`}
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {tab === 'board' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title={`站点签到状态（今日：${overview?.today || '—'}）`}
            description="通过宿主受控 SiteFetch 能力桥复用主程序站点 Cookie、UA 与代理（凭据永不出宿主）"
            actions={
              <Button
                variant="secondary"
                size="sm"
                disabled={runningBatch || loading}
                onClick={() => void handleRunBatch(true)}
              >
                强制重签
              </Button>
            }
          />

          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="w-full max-w-xs">
              {SearchInput ? (
                <SearchInput
                  size="sm"
                  value={siteQuery}
                  onValueChange={setSiteQuery}
                  placeholder="筛选站点名称或域名..."
                />
              ) : (
                <Input
                  value={siteQuery}
                  onChange={(e: any) => setSiteQuery(e.target.value)}
                  placeholder="筛选站点名称或域名..."
                />
              )}
            </div>
            <Badge tone={cfg.enabled ? 'ok' : 'neutral'}>
              {cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
            </Badge>
          </div>

          {loading ? (
            <div className="space-y-2">
              {Skeleton ? (
                <>
                  <Skeleton className="h-14 w-full" />
                  <Skeleton className="h-14 w-full" />
                  <Skeleton className="h-14 w-full" />
                </>
              ) : (
                <div className="py-8 text-center text-xs text-[var(--fg-muted)]">加载中...</div>
              )}
            </div>
          ) : filteredSites.length === 0 ? (
            <EmptyState
              title="暂无私站可签到"
              description="请先在「站点管理」中添加并启用 PT 站点，并确保为本插件授予 site:read 与 site:fetch 权限。"
            />
          ) : (
            <div className="space-y-2">
              {filteredSites.map(s => {
                const latest = s.latest
                const isToday = latest && latest.signed_date === overview?.today
                const meta = latest
                  ? STATUS_META[latest.status] || { label: latest.status, tone: 'neutral' as const }
                  : null
                const busy = signingSiteId === s.id
                return (
                  <Well
                    key={s.id}
                    padding="sm"
                    className="flex flex-wrap items-center justify-between gap-3"
                  >
                    <div className="min-w-0 flex-1 space-y-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[13px] font-medium text-[var(--fg-primary)] truncate">{s.name}</span>
                        <span className="text-xs font-mono text-[var(--fg-muted)] truncate">{s.domain}</span>
                        {!s.enabled && <Badge tone="neutral">已禁用</Badge>}
                        {s.enabled && !s.targeted && <Badge tone="neutral">未纳入策略</Badge>}
                        {meta && (
                          <Badge tone={isToday ? meta.tone : 'neutral'}>
                            {isToday ? meta.label : `历史: ${meta.label}`}
                          </Badge>
                        )}
                        {latest?.streak_days ? (
                          <Badge tone="info">连续 {latest.streak_days} 天</Badge>
                        ) : null}
                      </div>
                      <div className="text-xs text-[var(--fg-muted)] tabular-nums truncate">
                        {latest
                          ? `${latest.message}${latest.strategy ? ` · ${latest.strategy}` : ''} · ${latest.duration_ms}ms · ${formatTimeShort(latest.updated_at)}`
                          : '尚未执行过签到'}
                      </div>
                    </div>
                    <div className="shrink-0">
                      <Button
                        variant="secondary"
                        size="sm"
                        loading={busy}
                        disabled={runningBatch}
                        onClick={() => void handleSignSingle(s.id, s.name)}
                      >
                        {busy ? '签到中...' : '单站签到'}
                      </Button>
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
              title="调度与执行策略"
              description="配置每日定时调度、通知告警与站点并发请求参数"
              actions={
                <Badge tone={cfg.enabled ? 'ok' : 'neutral'}>
                  {cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
                </Badge>
              }
            />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <SettingRow
                title="启用每日定时签到"
                description="按下方 5 段 Cron 表达式由宿主自动调度"
                control={
                  <Switch
                    checked={cfg.enabled}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, enabled: v }))}
                  />
                }
              />
              <SettingRow
                title="跳过今日已签站点"
                description="同一天内已成功签到或保活的站点自动跳过"
                control={
                  <Switch
                    checked={cfg.skip_signed_today}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, skip_signed_today: v }))}
                  />
                }
              />
              <SettingRow
                title="推送签到汇总通知"
                description="批量签到完成后通过宿主通知渠道推送结果"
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
                <Label>站点筛选模式</Label>
                <Select
                  value={cfg.site_mode}
                  onValueChange={(v: any) => setCfg(prev => ({ ...prev, site_mode: v }))}
                  options={[
                    { value: 'all', label: '全部已启用私站' },
                    { value: 'include', label: '仅签到选中站点' },
                    { value: 'exclude', label: '排除选中站点' },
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
                  {cfg.site_mode === 'include' ? '选择参与签到的站点' : '选择排除签到的站点'}（已选{' '}
                  <span className="tabular-nums">{cfg.selected_sites.length}</span> 个）
                </Label>
                <div className="flex flex-wrap gap-2">
                  {(overview?.sites || []).map(s => {
                    const active = cfg.selected_sites.includes(s.id)
                    return (
                      <ChoiceChip
                        key={s.id}
                        selected={active}
                        onClick={() => toggleSiteSelected(s.id)}
                      >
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
              description="默认自动适配 NexusPHP / signin.php / TTG 与首页保活；小众站点可自定义相对路径、POST 表单与关键词"
              actions={
                <Button variant="secondary" size="sm" onClick={addCustomRule}>
                  新增规则
                </Button>
              }
            />

            {cfg.custom_rules.length === 0 ? (
              <InlineNote tone="neutral">
                当前未配置自定义规则，默认将自动匹配主流 PT 站点签到端点与首页保活。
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

      {tab === 'history' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="最近签到记录"
            description="展示定时任务、手动批量与单站签到的结果统计与执行耗时"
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
              title="暂无签到历史"
              description="点击上方「立即全部签到」或等待每日定时任务执行后即可在此查看记录。"
            />
          ) : (
            <div className="space-y-2">
              {overview.history.map(h => (
                <Well key={h.run_id} padding="sm" className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone={h.failed_count + h.expired_count > 0 ? 'warn' : 'ok'}>
                        {h.trigger === 'cron' ? '定时任务' : h.trigger === 'single' ? '单站签到' : '手动批量'}
                      </Badge>
                      <span className="text-xs font-mono text-[var(--fg-muted)] tabular-nums">
                        {formatTimeShort(h.started_at)}
                      </span>
                      <span className="text-xs text-[var(--fg-muted)] tabular-nums">耗时 {h.duration_ms}ms</span>
                    </div>
                    <div className="text-xs text-[var(--fg-secondary)] tabular-nums">
                      总计 {h.total_sites} · 首次 {h.signed_count} · 已签 {h.already_count} · 保活 {h.visited_count} · 跳过{' '}
                      {h.skipped_count} · 失效 {h.expired_count} · 失败 {h.failed_count}
                    </div>
                  </div>
                </Well>
              ))}
            </div>
          )}
        </Surface>
      )}

      {/* 5. 统一未保存吸底栏 */}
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
          title="清空全部签到历史？"
          description="将清除插件保存的所有历史签到汇总记录，不影响已配置策略与规则。"
          confirmText="清空记录"
          loading={clearingHistory}
          onConfirm={handleClearHistory}
        />
      ) : ConfirmDialog ? (
        <ConfirmDialog
          open={confirmClearOpen}
          onOpenChange={setConfirmClearOpen}
          title="清空全部签到历史？"
          description="将清除插件保存的所有历史签到汇总记录，不影响已配置策略与规则。"
          confirmText="清空记录"
          tone="danger"
          loading={clearingHistory}
          onConfirm={handleClearHistory}
        />
      ) : null}
    </div>
  )
}
