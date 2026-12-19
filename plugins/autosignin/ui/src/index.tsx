import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

type RunMode = 'auto' | 'signin' | 'login'
type ActionType = 'signin' | 'login'
type StepMode = 'direct' | 'form'
type SiteFilterKey = 'all' | 'fail' | 'ok' | 'signin' | 'off'
type HistoryFilterKey = 'all' | 'attention'

interface SitePolicy {
  signin: boolean
  login: boolean
}

interface CustomSiteRule {
  site_id?: number
  domain?: string
  method: string
  path: string
  step_mode?: StepMode
  headers?: Record<string, string>
  body?: string
  content_type?: string
  success_keywords?: string[]
  already_keywords?: string[]
  fail_keywords?: string[]
}

/** 前端编辑态规则（保留原始逗号关键字与请求头草稿文本，避免输入逗号时被实时吞字） */
interface CustomRuleDraft {
  uid: string
  site_id?: number
  domain: string
  method: string
  path: string
  step_mode: StepMode
  body: string
  content_type: string
  headers_text: string
  success_text: string
  already_text: string
  fail_text: string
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
  captcha_count?: number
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
    today_captcha?: number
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
  captcha_required: { label: '需验证码', tone: 'warn' },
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

const CONTENT_TYPE_OPTIONS = [
  { value: '', label: '自动（默认）' },
  { value: 'application/x-www-form-urlencoded', label: 'Form 表单 (x-www-form-urlencoded)' },
  { value: 'application/json', label: 'JSON (application/json)' },
]

function parseKeywordsInput(raw: string): string[] {
  return String(raw || '')
    .split(/[,，]/)
    .map(x => x.trim())
    .filter(Boolean)
}

function serializeHeadersMap(headers?: Record<string, string>): string {
  if (!headers || typeof headers !== 'object') return ''
  return Object.entries(headers)
    .filter(([k, v]) => k.trim() && String(v || '').trim())
    .map(([k, v]) => `${k.trim()}: ${String(v).trim()}`)
    .join('\n')
}

function parseHeadersText(raw: string): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const line of String(raw || '').split(/\r?\n/)) {
    const trimmed = line.trim()
    if (!trimmed) continue
    const idx = trimmed.indexOf(':')
    if (idx <= 0) continue
    const k = trimmed.slice(0, idx).trim()
    const v = trimmed.slice(idx + 1).trim()
    if (k && v) out[k] = v
  }
  return Object.keys(out).length > 0 ? out : undefined
}

function rulesToDrafts(rules: CustomSiteRule[]): CustomRuleDraft[] {
  return (rules || []).map((r, i) => ({
    uid: `rule-${i}-${r.site_id || r.domain || 'new'}`,
    site_id: r.site_id && r.site_id > 0 ? r.site_id : undefined,
    domain: r.domain || '',
    method: r.method || 'GET',
    path: r.path || '/attendance.php',
    step_mode: r.step_mode === 'form' ? 'form' : 'direct',
    body: r.body || '',
    content_type: r.content_type || '',
    headers_text: serializeHeadersMap(r.headers),
    success_text: (r.success_keywords || []).join(', '),
    already_text: (r.already_keywords || []).join(', '),
    fail_text: (r.fail_keywords || []).join(', '),
  }))
}

function canonicalizeCustomRules(rules?: CustomSiteRule[]): CustomSiteRule[] {
  if (!Array.isArray(rules)) return []
  return rules.map(r => {
    const rule: CustomSiteRule = {
      method: (r.method || 'GET').toUpperCase(),
      path: (r.path || '').trim(),
      step_mode: r.step_mode === 'form' ? 'form' : 'direct',
    }
    if (r.site_id && r.site_id > 0) rule.site_id = r.site_id
    if ((r.domain || '').trim()) rule.domain = (r.domain || '').trim().toLowerCase()
    if ((r.body || '').trim()) rule.body = r.body
    if ((r.content_type || '').trim()) rule.content_type = (r.content_type || '').trim()
    if (r.headers && typeof r.headers === 'object') {
      const sortedKeys = Object.keys(r.headers)
        .map(k => k.trim())
        .filter(k => k && String(r.headers![k] || '').trim())
        .sort()
      if (sortedKeys.length > 0) {
        const cleanHeaders: Record<string, string> = {}
        for (const k of sortedKeys) {
          cleanHeaders[k] = String(r.headers[k]).trim()
        }
        rule.headers = cleanHeaders
      }
    }
    const succ = Array.isArray(r.success_keywords) ? r.success_keywords.map(x => x.trim()).filter(Boolean) : []
    if (succ.length > 0) rule.success_keywords = succ
    const alr = Array.isArray(r.already_keywords) ? r.already_keywords.map(x => x.trim()).filter(Boolean) : []
    if (alr.length > 0) rule.already_keywords = alr
    const fail = Array.isArray(r.fail_keywords) ? r.fail_keywords.map(x => x.trim()).filter(Boolean) : []
    if (fail.length > 0) rule.fail_keywords = fail
    return rule
  })
}

function draftsToRules(drafts: CustomRuleDraft[]): CustomSiteRule[] {
  return canonicalizeCustomRules(
    drafts.map(d => ({
      site_id: d.site_id && d.site_id > 0 ? d.site_id : undefined,
      domain: d.domain,
      method: d.method || 'GET',
      path: d.path,
      step_mode: d.step_mode === 'form' ? 'form' : 'direct',
      body: d.body,
      content_type: d.content_type,
      headers: parseHeadersText(d.headers_text),
      success_keywords: parseKeywordsInput(d.success_text),
      already_keywords: parseKeywordsInput(d.already_text),
      fail_keywords: parseKeywordsInput(d.fail_text),
    })),
  )
}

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
    custom_rules: canonicalizeCustomRules(raw?.custom_rules),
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
  return status === 'cookie_expired' || status === 'cloudflare' || status === 'captcha_required' || status === 'failed'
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
  selected = false,
  className = '',
  style,
  children,
}: {
  padding?: 'none' | 'xs' | 'sm' | 'md'
  selected?: boolean
  className?: string
  style?: any
  children?: any
}) {
  const padClass = padding === 'none' ? 'p-0' : padding === 'xs' ? 'p-2.5' : padding === 'md' ? 'p-4' : 'p-3'
  const selClass = selected ? 'is-selected' : ''
  return (
    <div style={style} className={`mp-well rounded-[10px] bg-[var(--surface-recessed)] ${padClass} ${selClass} ${className}`}>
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
  onClick,
}: {
  label: string
  value: any
  hint?: any
  tone?: 'neutral' | 'accent' | 'info' | 'ok' | 'warn' | 'err'
  className?: string
  onClick?: () => void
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
    <div
      onClick={onClick}
      className={`rounded-xl bg-[var(--bg-surface)] border border-[var(--border-hairline)] p-3 min-w-0 ${onClick ? 'cursor-pointer hover:bg-[var(--tile-bg)] transition-colors' : ''} ${className}`}
    >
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
  count,
  saving = false,
  onSave,
  onDiscard,
  saveText = '保存配置',
  discardText = '放弃修改',
}: {
  visible: boolean
  count?: number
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
        <span className="tabular-nums">{count && count > 0 ? `有 ${count} 项未保存更改` : '有未保存的策略更改'}</span>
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

interface ActionMenuItemSpec {
  key: string
  label: string
  hint?: string
  icon?: any
  danger?: boolean
  disabled?: boolean
  onSelect: () => void
}

/** 统一动作收纳菜单：优先复用宿主 Radix DropdownMenu，老宿主未导出时优雅降级 */
function CompactActionMenu({
  ui,
  label,
  icon,
  chevronIcon,
  variant = 'secondary',
  size = 'sm',
  disabled = false,
  loading = false,
  items,
}: {
  ui: any
  label: string
  icon?: any
  chevronIcon?: any
  variant?: 'secondary' | 'ghost'
  size?: 'sm' | 'xs'
  disabled?: boolean
  loading?: boolean
  items: ActionMenuItemSpec[]
}) {
  const { Button, DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem } = ui
  const [fallbackOpen, setFallbackOpen] = useState(false)
  const hasNativeMenu = Boolean(DropdownMenu && DropdownMenuTrigger && DropdownMenuContent && DropdownMenuItem)

  if (hasNativeMenu) {
    return (
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant={variant} size={size} loading={loading} disabled={disabled}>
            {icon}
            <span>{label}</span>
            {chevronIcon}
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {items.map(item => (
            <DropdownMenuItem
              key={item.key}
              disabled={item.disabled}
              onSelect={() => item.onSelect()}
              className={item.danger ? 'text-[var(--status-err)]' : undefined}
            >
              <div className="flex items-center gap-2 min-w-0">
                {item.icon}
                <div className="min-w-0">
                  <div className="text-xs font-medium leading-4">{item.label}</div>
                  {item.hint && <div className="text-[11px] text-[var(--fg-muted)] leading-4">{item.hint}</div>}
                </div>
              </div>
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    )
  }

  return (
    <div className="relative inline-flex">
      <Button
        variant={variant}
        size={size}
        loading={loading}
        disabled={disabled}
        aria-expanded={fallbackOpen}
        onClick={() => setFallbackOpen(v => !v)}
      >
        {icon}
        <span>{label}</span>
        {chevronIcon}
      </Button>
      {fallbackOpen && (
        <div className="absolute right-0 top-full mt-1 z-20 min-w-[180px] rounded-[10px] border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-1 space-y-0.5">
          {items.map(item => (
            <button
              key={item.key}
              type="button"
              disabled={item.disabled}
              onClick={() => {
                setFallbackOpen(false)
                item.onSelect()
              }}
              className={`w-full flex items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-[var(--tile-hover-bg)] cursor-pointer disabled:opacity-50 ${
                item.danger ? 'text-[var(--status-err)]' : 'text-[var(--fg-primary)]'
              }`}
            >
              {item.icon}
              <span className="truncate">{item.label}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

/** 遵守 React Hooks 规则的可选未保存路由护栏组件 */
function HostUnsavedGuard({
  useUnsavedGuardHook,
  isDirty,
  count,
}: {
  useUnsavedGuardHook: (dirty: boolean, opts?: { count?: number }) => { guardDialog: any }
  isDirty: boolean
  count: number
}) {
  const { guardDialog } = useUnsavedGuardHook(isDirty, { count })
  return guardDialog || null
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
    ShieldAlert,
    AlertTriangle,
    CheckCircle2,
    XCircle,
    Settings,
    Plus,
    Trash2,
    Clock,
    RotateCcw,
  } = lucide

  const {
    Surface,
    Button,
    Badge,
    Input,
    SearchInput,
    NumberInput,
    Select,
    Textarea,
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
  const [ruleDrafts, setRuleDrafts] = useState<CustomRuleDraft[]>([])
  const [siteQuery, setSiteQuery] = useState('')
  const [siteFilter, setSiteFilter] = useState<SiteFilterKey>('all')
  const [historyFilter, setHistoryFilter] = useState<HistoryFilterKey>('all')
  const [expandedRunId, setExpandedRunId] = useState<string | null>(null)
  const [expandedMsgKey, setExpandedMsgKey] = useState<string | null>(null)

  const searchWrapRef = useRef<HTMLDivElement | null>(null)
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
        setRuleDrafts(rulesToDrafts(nextCfg.custom_rules))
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

  // 支持按下 `/` 快速聚焦站点搜索框（不拦截输入框内按键）
  useEffect(() => {
    if (typeof window === 'undefined' || tab !== 'board') return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      const target = e.target as HTMLElement | null
      const tag = target?.tagName?.toLowerCase()
      if (tag === 'input' || tag === 'textarea' || tag === 'select' || target?.isContentEditable) return
      const inputEl = searchWrapRef.current?.querySelector('input')
      if (inputEl) {
        e.preventDefault()
        inputEl.focus()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [tab])

  const effectiveCfg = useMemo<AutoSignInConfig>(
    () => ({
      ...cfg,
      custom_rules: draftsToRules(ruleDrafts),
    }),
    [cfg, ruleDrafts],
  )

  const dirtyCount = useMemo(() => {
    let changes = 0
    const scalarKeys: Array<keyof AutoSignInConfig> = [
      'enabled',
      'cron',
      'notify',
      'notify_on_failure_only',
      'skip_signed_today',
      'site_mode',
      'retry_count',
      'delay_min_sec',
      'delay_max_sec',
      'concurrency',
      'timeout_sec',
      'clean_days',
    ]
    for (const k of scalarKeys) {
      if (effectiveCfg[k] !== savedCfg[k]) changes++
    }
    if (JSON.stringify(effectiveCfg.selected_sites) !== JSON.stringify(savedCfg.selected_sites)) {
      changes++
    }
    const policyKeys = new Set([
      ...Object.keys(effectiveCfg.site_policies || {}),
      ...Object.keys(savedCfg.site_policies || {}),
    ])
    for (const k of policyKeys) {
      const id = Number(k)
      if (!Number.isFinite(id) || id <= 0) continue
      const a = resolveSitePolicyLocal(id, effectiveCfg)
      const b = resolveSitePolicyLocal(id, savedCfg)
      if (a.signin !== b.signin || a.login !== b.login) changes++
    }
    if (JSON.stringify(effectiveCfg.custom_rules) !== JSON.stringify(savedCfg.custom_rules)) {
      changes++
    }
    return changes
  }, [effectiveCfg, savedCfg])

  const isDirty = dirtyCount > 0

  const handleSaveConfig = async () => {
    setSaving(true)
    try {
      const resp = await api.post(`${actionBase}/config`, effectiveCfg)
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
    const reset = normalizeConfig(savedCfg)
    setCfg(reset)
    setRuleDrafts(rulesToDrafts(reset.custom_rules))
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
        const bad = (s.failed_count || 0) + (s.expired_count || 0) + (s.captcha_count || 0)
        const modeLabel = mode === 'signin' ? '批量签到' : mode === 'login' ? '批量模拟登录' : '批量任务'
        if ((s.total_sites || 0) === 0) {
          toast?.info?.(`${modeLabel}：当前没有符合条件的已启用站点`)
        } else {
          const capPart = (s.captcha_count || 0) > 0 ? `，需验证码 ${s.captcha_count} 项` : ''
          toast?.success?.(`${modeLabel}完成：正常 ${ok} 项，跳过 ${s.skipped_count || 0} 项${capPart}，需关注 ${bad} 项`)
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
      } else if (r && r.status === 'captcha_required') {
        toast?.warning?.(`${siteName}：检测到图形验证码，建议改用「模拟登录」保活`)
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

  const setSitePolicy = (siteId: number, next: SitePolicy) => {
    setCfg(prev => ({
      ...prev,
      site_policies: {
        ...prev.site_policies,
        [String(siteId)]: next,
      },
    }))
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

  const switchCaptchaSiteToLogin = (siteId: number, siteName: string) => {
    setSitePolicy(siteId, { signin: false, login: true })
    toast?.info?.(`已将「${siteName}」切换为模拟登录草稿，点击底部「保存配置」生效`)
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

  const siteMetrics = useMemo(() => {
    let signinEnabled = 0
    let loginEnabled = 0
    let countFail = 0
    let countOK = 0
    let countOff = 0
    let countCaptcha = 0

    for (const s of allSites) {
      const pol = resolveSitePolicyLocal(s.id, cfg)
      if (s.enabled) {
        if (pol.signin) signinEnabled++
        if (pol.login) loginEnabled++
      }
      const signToday = s.latest_signin && s.latest_signin.signed_date === today ? s.latest_signin : undefined
      const loginToday = s.latest_login && s.latest_login.signed_date === today ? s.latest_login : undefined
      const hasCaptcha = signToday?.status === 'captcha_required' || s.latest_signin?.status === 'captcha_required'
      const hasFail = isFailureStatus(signToday?.status) || isFailureStatus(loginToday?.status)
      const hasOK = !hasFail && (isSuccessStatus(signToday?.status) || isSuccessStatus(loginToday?.status))

      if (hasCaptcha) countCaptcha++
      if (hasFail) countFail++
      if (hasOK) countOK++
      if (!s.enabled || (!pol.signin && !pol.login)) countOff++
    }
    return {
      signinEnabled,
      loginEnabled,
      countAll: allSites.length,
      countFail,
      countOK,
      countOff,
      countCaptcha,
    }
  }, [allSites, cfg, today])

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
        case 'fail':
          return hasFail
        case 'ok':
          return hasOK
        case 'signin':
          return s.enabled && pol.signin
        case 'off':
          return !s.enabled || (!pol.signin && !pol.login)
        default:
          return true
      }
    })
  }, [allSites, cfg, siteFilter, siteQuery, today])

  const filteredHistory = useMemo(() => {
    const list = overview?.history || []
    if (historyFilter === 'all') return list
    return list.filter(h => (h.failed_count || 0) + (h.expired_count || 0) + (h.captcha_count || 0) > 0)
  }, [overview?.history, historyFilter])

  const kpi = overview?.kpi || {
    total_private_sites: 0,
    targeted_sites: 0,
    signin_enabled_sites: 0,
    login_enabled_sites: 0,
    today_ok: 0,
    today_signin_ok: 0,
    today_login_ok: 0,
    today_fail: 0,
    today_captcha: 0,
  }

  const todayCaptcha = kpi.today_captcha ?? 0
  const todayOtherFail = Math.max(0, (kpi.today_fail || 0) - todayCaptcha)

  const tabOptions = useMemo(
    () => [
      { value: 'board', label: '站点看板' },
      { value: 'config', label: '策略与规则' },
      { value: 'history', label: '执行历史', badge: overview?.history?.length || 0 },
    ],
    [overview?.history?.length],
  )

  const filterOptions: Array<{ value: SiteFilterKey; label: string; count: number }> = [
    { value: 'all', label: '全部', count: siteMetrics.countAll },
    { value: 'fail', label: '需关注', count: siteMetrics.countFail },
    { value: 'ok', label: '今日正常', count: siteMetrics.countOK },
    { value: 'signin', label: '已启签到', count: siteMetrics.signinEnabled },
    { value: 'off', label: '未启用', count: siteMetrics.countOff },
  ]

  const siteSelectOptions = useMemo(
    () => [
      { value: '', label: '按域名手动匹配' },
      ...allSites.map(s => ({
        value: String(s.id),
        label: `${s.name} (${s.domain})`,
      })),
    ],
    [allSites],
  )

  const addCustomRule = () => {
    setRuleDrafts(prev => [
      ...prev,
      {
        uid: `rule-new-${Date.now()}-${prev.length}`,
        domain: '',
        method: 'GET',
        path: '/attendance.php',
        step_mode: 'direct',
        body: '',
        content_type: '',
        headers_text: '',
        success_text: '',
        already_text: '',
        fail_text: '',
      },
    ])
  }

  const updateRuleDraft = (uid: string, patch: Partial<CustomRuleDraft>) => {
    setRuleDrafts(prev => prev.map(r => (r.uid === uid ? { ...r, ...patch } : r)))
  }

  const removeRuleDraft = (uid: string) => {
    setRuleDrafts(prev => prev.filter(r => r.uid !== uid))
  }

  const anyBatchRunning = runningKey !== null

  const renderTrackStatusIcon = (rec?: SiteSignResult, isToday?: boolean) => {
    if (!rec) {
      return Clock ? <Clock className="h-3.5 w-3.5 shrink-0 text-[var(--fg-muted)]" /> : null
    }
    if (rec.status === 'captcha_required') {
      return ShieldAlert ? <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" /> : null
    }
    if (rec.status === 'cloudflare') {
      return AlertTriangle ? <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" /> : null
    }
    if (isFailureStatus(rec.status)) {
      return XCircle ? <XCircle className="h-3.5 w-3.5 shrink-0 text-[var(--status-err)]" /> : null
    }
    if (isToday && isSuccessStatus(rec.status)) {
      return CheckCircle2 ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-[var(--status-ok)]" /> : null
    }
    return Clock ? <Clock className="h-3.5 w-3.5 shrink-0 text-[var(--fg-muted)]" /> : null
  }

  const batchRunMenuItems: ActionMenuItemSpec[] = [
    {
      key: 'signin',
      label: '仅执行全部签到',
      hint: `覆盖 ${siteMetrics.signinEnabled} 个已启用签到站点`,
      icon: Check ? <Check className="h-3.5 w-3.5 text-[var(--accent-text)]" /> : null,
      disabled: loading || anyBatchRunning,
      onSelect: () => void handleRunBatch('signin', false),
    },
    {
      key: 'login',
      label: '仅执行全部模拟登录',
      hint: `覆盖 ${siteMetrics.loginEnabled} 个已启用保活站点`,
      icon: KeyRound ? <KeyRound className="h-3.5 w-3.5 text-[var(--status-info)]" /> : null,
      disabled: loading || anyBatchRunning,
      onSelect: () => void handleRunBatch('login', false),
    },
    {
      key: 'force',
      label: '强制重跑全部',
      hint: '忽略今日已完成状态，重新执行全部策略',
      icon: RotateCcw ? <RotateCcw className="h-3.5 w-3.5 text-[var(--status-warn)]" /> : null,
      disabled: loading || anyBatchRunning,
      onSelect: () => void handleRunBatch('auto', true),
    },
  ]

  const batchPolicyMenuItems: ActionMenuItemSpec[] = [
    {
      key: 'select-signin',
      label: '当前筛选全选签到',
      hint: `对当前 ${filteredSites.filter(s => s.enabled).length} 个启用站开启自动签到`,
      icon: Check ? <Check className="h-3.5 w-3.5 text-[var(--accent-text)]" /> : null,
      disabled: filteredSites.length === 0,
      onSelect: () => applyBatchPolicy(filteredSites, cur => ({ ...cur, signin: true })),
    },
    {
      key: 'select-login',
      label: '当前筛选全选模拟登录',
      hint: '开启模拟登录刷新活跃度，不触碰签到接口',
      icon: KeyRound ? <KeyRound className="h-3.5 w-3.5 text-[var(--status-info)]" /> : null,
      disabled: filteredSites.length === 0,
      onSelect: () => applyBatchPolicy(filteredSites, cur => ({ ...cur, login: true })),
    },
    {
      key: 'clear-policy',
      label: '清空当前筛选策略',
      hint: '关闭签到与模拟登录定时策略（可放弃修改恢复）',
      icon: Trash2 ? <Trash2 className="h-3.5 w-3.5" /> : null,
      danger: true,
      disabled: filteredSites.length === 0,
      onSelect: () => applyBatchPolicy(filteredSites, () => ({ signin: false, login: false })),
    },
  ]

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：唯一 SegmentedControl 主导航 + 右侧恒定 2 键 */}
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

      {/* 3. KPI 概览条（加载态显示 4 等高骨架消除假零闪烁；点击 KPI 砖直达对应筛选） */}
      {tab === 'board' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          {loading ? (
            Skeleton ? (
              <>
                <Skeleton className="h-24 w-full" />
                <Skeleton className="h-24 w-full" />
                <Skeleton className="h-24 w-full" />
                <Skeleton className="h-24 w-full" />
              </>
            ) : (
              <div className="col-span-2 lg:col-span-4 py-6 text-center text-xs text-[var(--fg-muted)]">加载概览中...</div>
            )
          ) : (
            <>
              <MetricTile
                label="今日正常站点"
                value={kpi.today_ok}
                tone="ok"
                hint={`签到 ${kpi.today_signin_ok ?? 0} · 模拟登录 ${kpi.today_login_ok ?? 0}`}
                className="cursor-pointer transition-colors hover:bg-[var(--tile-bg)]"
                onClick={() => setSiteFilter(siteFilter === 'ok' ? 'all' : 'ok')}
              />
              <MetricTile
                label="今日异常 / 需关注"
                value={kpi.today_fail}
                tone={kpi.today_fail > 0 ? (todayOtherFail > 0 ? 'err' : 'warn') : 'neutral'}
                hint={
                  kpi.today_fail > 0
                    ? todayCaptcha > 0
                      ? `需验证码 ${todayCaptcha} · 失效/失败 ${todayOtherFail}`
                      : '点击筛选异常站点排查 Cookie'
                    : '当前无执行异常'
                }
                className="cursor-pointer transition-colors hover:bg-[var(--tile-bg)]"
                onClick={() => setSiteFilter(siteFilter === 'fail' ? 'all' : 'fail')}
              />
              <MetricTile
                label="已启用签到"
                value={`${siteMetrics.signinEnabled} / ${kpi.total_private_sites}`}
                tone="accent"
                hint={cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
                className="cursor-pointer transition-colors hover:bg-[var(--tile-bg)]"
                onClick={() => setSiteFilter(siteFilter === 'signin' ? 'all' : 'signin')}
              />
              <MetricTile
                label="已启用模拟登录"
                value={`${siteMetrics.loginEnabled} / ${kpi.total_private_sites}`}
                tone="info"
                hint="仅访问首页保活 · 验证码站首选"
                className="cursor-pointer transition-colors hover:bg-[var(--tile-bg)]"
                onClick={() => setSiteFilter('all')}
              />
            </>
          )}
        </div>
      )}

      {/* 4. 站点看板：双轨紧凑卡片网格 + 极简工具条 */}
      {tab === 'board' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title={`站点看板（今日：${today || '—'}）`}
            description="每条轨道左侧开关控制每日定时策略，右侧按钮立即单站触发；遇图形验证码自动中止并引导改用模拟登录"
            actions={
              <CompactActionMenu
                ui={ui}
                label={runningKey && runningKey !== 'auto' ? '执行中...' : '分项执行'}
                icon={Play ? <Play className="h-3.5 w-3.5" /> : null}
                chevronIcon={ChevronDown ? <ChevronDown className="h-3.5 w-3.5 text-[var(--fg-muted)]" /> : null}
                variant="secondary"
                size="sm"
                loading={runningKey !== null && runningKey !== 'auto'}
                disabled={loading || anyBatchRunning}
                items={batchRunMenuItems}
              />
            }
          />

          {/* 搜索（支持 / 聚焦） + 5 项带计数筛选芯片 + 收纳式批量策略菜单 */}
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
              <div ref={searchWrapRef} className="w-full max-w-xs">
                {SearchInput ? (
                  <SearchInput
                    size="sm"
                    value={siteQuery}
                    onValueChange={setSiteQuery}
                    placeholder="搜索站名或域名（按 / 聚焦）"
                  />
                ) : (
                  <Input
                    value={siteQuery}
                    onChange={(e: any) => setSiteQuery(e.target.value)}
                    placeholder="搜索站名或域名（按 / 聚焦）"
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
                    <span>{opt.label}</span>
                    <span className="mp-text-ui tabular-nums opacity-80">{opt.count}</span>
                  </ChoiceChip>
                ))}
              </div>
            </div>

            {filteredSites.length > 0 && (
              <div className="shrink-0">
                <CompactActionMenu
                  ui={ui}
                  label="批量策略"
                  icon={Settings ? <Settings className="h-3.5 w-3.5" /> : null}
                  chevronIcon={ChevronDown ? <ChevronDown className="h-3.5 w-3.5 text-[var(--fg-muted)]" /> : null}
                  variant="ghost"
                  size="sm"
                  items={batchPolicyMenuItems}
                />
              </div>
            )}
          </div>

          {loading ? (
            <div
              className="grid gap-3"
              style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 300px), 1fr))' }}
            >
              {Skeleton ? (
                <>
                  <Skeleton className="h-40 w-full" />
                  <Skeleton className="h-40 w-full" />
                  <Skeleton className="h-40 w-full" />
                  <Skeleton className="h-40 w-full" />
                  <Skeleton className="h-40 w-full" />
                  <Skeleton className="h-40 w-full" />
                </>
              ) : (
                <div className="py-8 text-center text-xs text-[var(--fg-muted)]">加载站点中...</div>
              )}
            </div>
          ) : filteredSites.length === 0 ? (
            <EmptyState
              title={allSites.length === 0 ? '暂无私站可管理' : '没有符合筛选条件的站点'}
              description={
                allSites.length === 0
                  ? '请先在「站点管理」中添加并启用 PT 站点，并确保为本插件授予 site:read 与 site:fetch 权限。'
                  : '可清空搜索词或点击上方「全部」芯片恢复完整列表。'
              }
            />
          ) : (
            <div
              className="grid gap-3"
              style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 300px), 1fr))' }}
            >
              {filteredSites.map(s => {
                const pol = resolveSitePolicyLocal(s.id, cfg)
                const savedPol = resolveSitePolicyLocal(s.id, savedCfg)
                const policyModified = pol.signin !== savedPol.signin || pol.login !== savedPol.login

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

                const isCaptchaSite = signRec?.status === 'captcha_required'

                const dotStatus: 'ok' | 'warn' | 'err' | 'idle' = !s.enabled
                  ? 'idle'
                  : todayFailRec
                    ? todayFailRec.status === 'cloudflare' || todayFailRec.status === 'captcha_required'
                      ? 'warn'
                      : 'err'
                    : todayOkRec
                      ? 'ok'
                      : 'idle'

                // 右上角仅保留唯一高信号异常/停用徽标（正常态零冗余 Badge）
                let alertBadge: { label: string; tone: 'warn' | 'err' | 'neutral' } | null = null
                if (!s.enabled) {
                  alertBadge = { label: '已禁用', tone: 'neutral' }
                } else if (todayFailRec) {
                  const meta = STATUS_META[todayFailRec.status] || { label: todayFailRec.status, tone: 'err' as const }
                  alertBadge = {
                    label: meta.label,
                    tone: meta.tone === 'warn' ? 'warn' : meta.tone === 'err' ? 'err' : 'neutral',
                  }
                } else if (isCaptchaSite && pol.signin) {
                  alertBadge = { label: '需验证码', tone: 'warn' }
                }

                const signBusy = singleBusyKey === `${s.id}:signin`
                const loginBusy = singleBusyKey === `${s.id}:login`
                const otherSingleBusy = singleBusyKey !== null && !signBusy && !loginBusy

                const signMsgKey = `${s.id}:signin`
                const loginMsgKey = `${s.id}:login`
                const signMsgExpanded = expandedMsgKey === signMsgKey
                const loginMsgExpanded = expandedMsgKey === loginMsgKey
                const signText = signRec ? signRec.message : pol.signin ? '待今日执行' : '未启用定时'
                const loginText = loginRec ? loginRec.message : pol.login ? '待今日执行' : '未启用定时'

                return (
                  <Well
                    key={s.id}
                    padding="sm"
                    selected={policyModified}
                    className={`flex flex-col justify-between gap-2.5 h-full transition-colors ${!s.enabled ? 'opacity-60' : ''}`}
                  >
                    {/* 顶部身份行：StatusDot + 站名/域名(.mp-privacy) + 唯一高信号异常徽标 */}
                    <div className="flex items-start justify-between gap-2 min-w-0">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <StatusDot status={dotStatus} />
                          <span
                            className="text-[13px] font-medium text-[var(--fg-primary)] truncate mp-privacy"
                            title={s.name}
                          >
                            {s.name}
                          </span>
                        </div>
                        <div className="mt-0.5 flex items-center gap-2 min-w-0">
                          <span
                            className="text-[11px] font-mono text-[var(--fg-muted)] truncate mp-privacy"
                            title={s.domain}
                          >
                            {s.domain}
                          </span>
                          {signRec?.streak_days && signRec.streak_days > 0 ? (
                            <span className="text-[11px] text-[var(--fg-muted)] tabular-nums shrink-0">
                              连签 {signRec.streak_days} 天
                            </span>
                          ) : null}
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        {policyModified && <Badge tone="accent">待保存</Badge>}
                        {alertBadge && <Badge tone={alertBadge.tone}>{alertBadge.label}</Badge>}
                      </div>
                    </div>

                    {/* 中部双轨动作行：左策略开关 + 摘要 + 时间 + 右克制单站触发 */}
                    <div className="border-t border-[var(--border-subtle)] pt-2 space-y-2">
                      {/* 轨道 1：签到 */}
                      <div className="space-y-1">
                        <div className="flex items-center justify-between gap-2 min-w-0">
                          <div className="flex items-center gap-2 min-w-0">
                            <Switch
                              checked={pol.signin}
                              disabled={!s.enabled}
                              aria-label={`启用 ${s.name} 自动签到`}
                              onCheckedChange={() => toggleSitePolicy(s.id, 'signin')}
                            />
                            <span className="text-xs font-medium text-[var(--fg-primary)]">签到</span>
                          </div>
                          <div className="flex items-center gap-1.5 shrink-0">
                            {signRec?.updated_at && (
                              <span className="text-[11px] font-mono tabular-nums text-[var(--fg-muted)]">
                                {formatTimeClock(signRec.updated_at)}
                              </span>
                            )}
                            <Button
                              variant="ghost"
                              size="icon-xs"
                              className="mp-touch-target"
                              loading={signBusy}
                              disabled={anyBatchRunning || otherSingleBusy}
                              aria-label={`立即执行 ${s.name} 单站签到`}
                              title="立即签到"
                              onClick={() => void handleRunSingle(s.id, s.name, 'signin')}
                            >
                              {isFailureStatus(signRec?.status)
                                ? RotateCcw && <RotateCcw className="h-3.5 w-3.5" />
                                : Play && <Play className="h-3.5 w-3.5" />}
                            </Button>
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => setExpandedMsgKey(signMsgExpanded ? null : signMsgKey)}
                          className="w-full flex items-start gap-1.5 text-left min-w-0 rounded-md focus-visible:outline-none cursor-pointer"
                          title={signText}
                        >
                          <span className="mt-0.5 shrink-0">{renderTrackStatusIcon(signRec, signIsToday)}</span>
                          <span
                            className={`text-xs leading-4 min-w-0 flex-1 ${signMsgExpanded ? 'break-words' : 'truncate'} ${
                              signRec?.status === 'captcha_required' || signRec?.status === 'cloudflare'
                                ? 'text-[var(--status-warn)]'
                                : signIsToday && isFailureStatus(signRec?.status)
                                  ? 'text-[var(--status-err)]'
                                  : signIsToday && isSuccessStatus(signRec?.status)
                                    ? 'text-[var(--fg-secondary)]'
                                    : 'text-[var(--fg-muted)]'
                            }`}
                          >
                            {signText}
                          </span>
                        </button>
                      </div>

                      {/* 轨道 2：模拟登录 */}
                      <div className="border-t border-[var(--border-subtle)] pt-2 space-y-1">
                        <div className="flex items-center justify-between gap-2 min-w-0">
                          <div className="flex items-center gap-2 min-w-0">
                            <Switch
                              checked={pol.login}
                              disabled={!s.enabled}
                              aria-label={`启用 ${s.name} 自动模拟登录`}
                              onCheckedChange={() => toggleSitePolicy(s.id, 'login')}
                            />
                            <span className="text-xs font-medium text-[var(--fg-primary)]">模拟登录</span>
                          </div>
                          <div className="flex items-center gap-1.5 shrink-0">
                            {loginRec?.updated_at && (
                              <span className="text-[11px] font-mono tabular-nums text-[var(--fg-muted)]">
                                {formatTimeClock(loginRec.updated_at)}
                              </span>
                            )}
                            <Button
                              variant="ghost"
                              size="icon-xs"
                              className="mp-touch-target"
                              loading={loginBusy}
                              disabled={anyBatchRunning || otherSingleBusy}
                              aria-label={`立即执行 ${s.name} 模拟登录`}
                              title="立即模拟登录"
                              onClick={() => void handleRunSingle(s.id, s.name, 'login')}
                            >
                              {isFailureStatus(loginRec?.status)
                                ? RotateCcw && <RotateCcw className="h-3.5 w-3.5" />
                                : Play && <Play className="h-3.5 w-3.5" />}
                            </Button>
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => setExpandedMsgKey(loginMsgExpanded ? null : loginMsgKey)}
                          className="w-full flex items-start gap-1.5 text-left min-w-0 rounded-md focus-visible:outline-none cursor-pointer"
                          title={loginText}
                        >
                          <span className="mt-0.5 shrink-0">{renderTrackStatusIcon(loginRec, loginIsToday)}</span>
                          <span
                            className={`text-xs leading-4 min-w-0 flex-1 ${loginMsgExpanded ? 'break-words' : 'truncate'} ${
                              loginRec?.status === 'cloudflare'
                                ? 'text-[var(--status-warn)]'
                                : loginIsToday && isFailureStatus(loginRec?.status)
                                  ? 'text-[var(--status-err)]'
                                  : loginIsToday && isSuccessStatus(loginRec?.status)
                                    ? 'text-[var(--fg-secondary)]'
                                    : 'text-[var(--fg-muted)]'
                            }`}
                          >
                            {loginText}
                          </span>
                        </button>
                      </div>
                    </div>

                    {/* 条件验证码提示带（仅 captcha_required 渲染，柔和无框底，严禁单侧彩条） */}
                    {isCaptchaSite && (
                      <div className="mt-auto rounded-lg bg-[var(--status-warn-soft)] px-2.5 py-2 flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {ShieldAlert && <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" />}
                          <span className="text-xs text-[var(--fg-primary)] truncate">
                            签到需图形验证码，已中止提交
                          </span>
                        </div>
                        {pol.signin || !pol.login ? (
                          <Button
                            variant="secondary"
                            size="xs"
                            className="shrink-0"
                            disabled={!s.enabled}
                            onClick={() => switchCaptchaSiteToLogin(s.id, s.name)}
                          >
                            改用模拟登录
                          </Button>
                        ) : (
                          <span className="text-[11px] font-medium text-[var(--status-ok)] shrink-0">已切保活</span>
                        )}
                      </div>
                    )}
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
              description="配置每日定时调度、通知告警与请求参数；单站「签到 / 模拟登录」开关请在「站点看板」切换"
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
                description="批量任务完成后通过宿主通知渠道推送签到、验证码提醒与模拟登录汇总"
                control={
                  <Switch
                    checked={cfg.notify}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify: v }))}
                  />
                }
              />
              <SettingRow
                title="仅异常/失效时通知"
                description="全部站点正常时静默，仅失败、Cookie 失效或需验证码时告警"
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
                    className="font-mono"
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
                  <span className="tabular-nums">{cfg.selected_sites.length}</span> 个；看板中单独切换的策略优先）
                </Label>
                <div className="flex flex-wrap gap-2">
                  {allSites.map(s => {
                    const active = cfg.selected_sites.includes(s.id)
                    return (
                      <ChoiceChip key={s.id} selected={active} onClick={() => toggleSiteSelected(s.id)}>
                        <span className="mp-privacy">{s.name}</span>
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
              description="默认自动适配标准直签、两步表单、首页发现与 JSON 响应；非标准端点或需特定 POST Body/Header 时可按站配置"
              actions={
                <Button variant="secondary" size="sm" onClick={addCustomRule}>
                  {Plus && <Plus className="h-3.5 w-3.5" />}
                  新增规则
                </Button>
              }
            />

            {ruleDrafts.length === 0 ? (
              <InlineNote tone="neutral">
                当前未配置自定义规则；带图形验证码或无签到入口的站点可在「站点看板」关闭「签到」并开启「模拟登录」保活。
              </InlineNote>
            ) : (
              <div className="space-y-3">
                {ruleDrafts.map((r, idx) => (
                  <Well key={r.uid} padding="sm" className="space-y-3">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-[var(--fg-secondary)] tabular-nums">
                        规则 #{idx + 1}
                      </span>
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        className="mp-touch-target text-[var(--fg-muted)] hover:text-[var(--status-err)]"
                        aria-label={`删除自定义规则 #${idx + 1}`}
                        onClick={() => removeRuleDraft(r.uid)}
                      >
                        {Trash2 && <Trash2 className="h-3.5 w-3.5" />}
                      </Button>
                    </div>

                    <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
                      <div>
                        <Label>绑定站点</Label>
                        <Select
                          value={r.site_id ? String(r.site_id) : ''}
                          onValueChange={(v: string) => {
                            if (!v) {
                              updateRuleDraft(r.uid, { site_id: undefined })
                              return
                            }
                            const sid = Number(v)
                            const matched = allSites.find(s => s.id === sid)
                            updateRuleDraft(r.uid, {
                              site_id: sid,
                              domain: matched ? matched.domain : r.domain,
                            })
                          }}
                          options={siteSelectOptions}
                        />
                      </div>
                      <div>
                        <Label>匹配域名</Label>
                        <Input
                          value={r.domain}
                          onChange={(e: any) => updateRuleDraft(r.uid, { domain: e.target.value })}
                          placeholder="site.example.com"
                          className="font-mono mp-privacy"
                        />
                      </div>
                      <div>
                        <Label>请求模式</Label>
                        <Select
                          value={r.step_mode}
                          onValueChange={(v: string) =>
                            updateRuleDraft(r.uid, { step_mode: v === 'form' ? 'form' : 'direct' })
                          }
                          options={[
                            { value: 'direct', label: '直接请求（GET / POST）' },
                            { value: 'form', label: '两步表单（先 GET 再提交）' },
                          ]}
                        />
                      </div>
                      <div>
                        <Label>HTTP 方法</Label>
                        <Select
                          value={r.method}
                          onValueChange={(v: string) => updateRuleDraft(r.uid, { method: v })}
                          options={[
                            { value: 'GET', label: 'GET' },
                            { value: 'POST', label: 'POST' },
                          ]}
                        />
                      </div>
                    </div>

                    <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                      <div>
                        <Label>相对签到路径（须以 / 开头）</Label>
                        <Input
                          value={r.path}
                          onChange={(e: any) => updateRuleDraft(r.uid, { path: e.target.value })}
                          placeholder="/attendance.php 或 /api/signin"
                          className="font-mono"
                        />
                      </div>
                      <div>
                        <Label>Content-Type（可选）</Label>
                        <Select
                          value={r.content_type}
                          onValueChange={(v: string) => updateRuleDraft(r.uid, { content_type: v })}
                          options={CONTENT_TYPE_OPTIONS}
                        />
                      </div>
                      <div>
                        <Label>POST Body（可选）</Label>
                        <Input
                          value={r.body}
                          onChange={(e: any) => updateRuleDraft(r.uid, { body: e.target.value })}
                          placeholder='action=sign 或 {"ok":true}'
                          className="font-mono"
                        />
                      </div>
                    </div>

                    <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                      <div>
                        <Label>成功关键字（逗号分隔）</Label>
                        <Input
                          value={r.success_text}
                          onChange={(e: any) => updateRuleDraft(r.uid, { success_text: e.target.value })}
                          placeholder="签到成功, success"
                        />
                      </div>
                      <div>
                        <Label>已签关键字（逗号分隔）</Label>
                        <Input
                          value={r.already_text}
                          onChange={(e: any) => updateRuleDraft(r.uid, { already_text: e.target.value })}
                          placeholder="已经签到, already"
                        />
                      </div>
                      <div>
                        <Label>失败关键字（逗号分隔）</Label>
                        <Input
                          value={r.fail_text}
                          onChange={(e: any) => updateRuleDraft(r.uid, { fail_text: e.target.value })}
                          placeholder="签到失败, error"
                        />
                      </div>
                    </div>

                    <div>
                      <Label>自定义非敏感请求头（可选，每行一条 Key: Value，自动过滤 Cookie/UA/Host）</Label>
                      {Textarea ? (
                        <Textarea
                          rows={2}
                          value={r.headers_text}
                          onChange={(e: any) => updateRuleDraft(r.uid, { headers_text: e.target.value })}
                          placeholder="X-Requested-With: XMLHttpRequest"
                          className="font-mono text-xs"
                        />
                      ) : (
                        <Input
                          value={r.headers_text}
                          onChange={(e: any) => updateRuleDraft(r.uid, { headers_text: e.target.value })}
                          placeholder="X-Requested-With: XMLHttpRequest"
                          className="font-mono"
                        />
                      )}
                    </div>
                  </Well>
                ))}
              </div>
            )}
          </Surface>
        </div>
      )}

      {/* 6. 执行历史页签 */}
      {tab === 'history' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="最近执行记录"
            description="区分展示「签到」「模拟登录」与「需验证码」状态及单站耗时明细"
            actions={
              <div className="flex flex-wrap items-center gap-2">
                <div className="flex items-center gap-1.5">
                  <ChoiceChip
                    size="sm"
                    selected={historyFilter === 'all'}
                    onClick={() => setHistoryFilter('all')}
                  >
                    全部记录
                  </ChoiceChip>
                  <ChoiceChip
                    size="sm"
                    selected={historyFilter === 'attention'}
                    onClick={() => setHistoryFilter('attention')}
                  >
                    仅需关注
                  </ChoiceChip>
                </div>
                {(overview?.history?.length || 0) > 0 && (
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
                )}
              </div>
            }
          />

          {!filteredHistory.length ? (
            <EmptyState
              title={overview?.history?.length ? '没有包含异常或验证码的历史记录' : '暂无执行历史'}
              description={
                overview?.history?.length
                  ? '可切回「全部记录」查看正常执行流水。'
                  : '点击上方「执行全部」或等待每日定时任务执行后即可在此查看明细。'
              }
            />
          ) : (
            <div className="space-y-2">
              {filteredHistory.map((h, idx) => {
                const isExpanded = expandedRunId ? expandedRunId === h.run_id : idx === 0
                const items = h.results || []
                const loginOkCount = (h.logged_in_count || 0) + (h.visited_count || 0)
                const captchaCount = h.captcha_count || 0
                const hasAttention = (h.failed_count || 0) + (h.expired_count || 0) + captchaCount > 0
                return (
                  <Well key={h.run_id} padding="sm" className="space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        {items.length > 0 && (
                          <Button
                            variant="ghost"
                            size="icon-xs"
                            className="mp-touch-target"
                            aria-label={isExpanded ? '收起明细' : '展开明细'}
                            onClick={() => setExpandedRunId(isExpanded ? '__none__' : h.run_id)}
                          >
                            {isExpanded
                              ? ChevronDown && <ChevronDown className="h-3.5 w-3.5" />
                              : ChevronRight && <ChevronRight className="h-3.5 w-3.5" />}
                          </Button>
                        )}
                        <Badge tone={hasAttention ? 'warn' : 'ok'}>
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
                        {h.total_sites} 站 · 新签 {h.signed_count} · 已签 {h.already_count} · 保活 {loginOkCount}
                        {captchaCount > 0 ? ` · 需验证码 ${captchaCount}` : ''} · 跳过 {h.skipped_count} · 失效{' '}
                        {h.expired_count} · 失败 {h.failed_count}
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
                              <div className="flex flex-wrap items-center gap-1.5 min-w-0 flex-1">
                                <Badge tone={act === 'login' ? 'info' : 'accent'}>
                                  {act === 'login' ? '模拟登录' : '签到'}
                                </Badge>
                                <span className="font-medium text-[var(--fg-primary)] truncate mp-privacy">
                                  {r.site_name}
                                </span>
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

      {/* 7. 统一未保存吸底栏（带具体修改项计数） */}
      <UnsavedChangesBar
        visible={isDirty}
        count={dirtyCount}
        saving={saving}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={handleSaveConfig}
        onDiscard={handleResetConfig}
      />

      {typeof ui.useUnsavedGuard === 'function' && (
        <HostUnsavedGuard useUnsavedGuardHook={ui.useUnsavedGuard} isDirty={isDirty} count={dirtyCount} />
      )}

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
