import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

type RunMode = 'auto' | 'signin' | 'login'
type ActionType = 'signin' | 'login'
type StepMode = 'direct' | 'form'
type SiteFilterKey = 'all' | 'fail' | 'ok' | 'signin' | 'login' | 'off'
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
  schema?: string
  has_api_key?: boolean
  has_cookie?: boolean
  site_today?: string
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
  logged_in: { label: '保活有效', tone: 'info' },
  visited: { label: '访问保活', tone: 'info' },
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

/** 双栏操作表四列统一模板：站点 | 策略([签][登]) | 今日状态(右对齐) | 执行动作 */
const OPS_TABLE_GRID_STYLE = {
  gridTemplateColumns: 'minmax(0, 1.35fr) 68px minmax(0, 1fr) 28px',
}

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

function compactDomain(domain?: string): string {
  return String(domain || '')
    .trim()
    .replace(/^https?:\/\//i, '')
    .replace(/^www\./i, '')
    .replace(/\/.*$/, '')
}

function compactBonusBadge(raw?: string): string {
  const txt = String(raw || '').trim()
  if (!txt) return ''
  const m = txt.match(/([0-9]+(?:\.[0-9]+)?)/)
  if (m) return `+${m[1]}`
  return txt.startsWith('+') ? txt : `+${txt}`
}

function isAPIKeySite(s?: SiteRowView): boolean {
  const schema = s?.schema?.toLowerCase()
  return schema === 'sunnypt' || schema === 'mtorrent'
}

function isAPIKeySiteOrResult(s?: SiteRowView, r?: SiteSignResult): boolean {
  if (r?.strategy) return r.strategy.startsWith('api:')
  return isAPIKeySite(s)
}

function getStatusMetaForResult(r: SiteSignResult, s?: SiteRowView): { label: string; tone: 'ok' | 'info' | 'warn' | 'err' | 'neutral' } {
  const apiChannel = isAPIKeySiteOrResult(s, r)
  if (r.status === 'cookie_expired' && apiChannel) {
    return {
      label: r.strategy?.endsWith(':missing_key') ? '缺少 API Key' : 'API Key 失效',
      tone: 'err',
    }
  }
  if (r.status === 'cookie_expired' && r.strategy === 'web:missing_cookie') {
    return { label: '缺少 Cookie', tone: 'err' }
  }
  if (r.status === 'logged_in' && apiChannel) {
    return { label: 'API 有效', tone: 'info' }
  }
  return STATUS_META[r.status] || { label: r.status, tone: 'neutral' as const }
}

/** 统一判断站点是否处于「需关注」状态（与工具条计数和筛选完全一致） */
function isSiteNeedsAttention(s: SiteRowView, today: string, pol: SitePolicy): boolean {
  const effectiveToday = s.site_today || today
  const signToday = s.latest_signin && s.latest_signin.signed_date === effectiveToday ? s.latest_signin : undefined
  const loginToday = s.latest_login && s.latest_login.signed_date === effectiveToday ? s.latest_login : undefined
  if (isFailureStatus(signToday?.status) || isFailureStatus(loginToday?.status)) {
    return true
  }
  return Boolean(s.latest_signin?.status === 'captcha_required' && pol.signin)
}

interface RowStatusPresentation {
  mode: 'captcha_action' | 'text'
  text: string
  tone: 'ok' | 'info' | 'warn' | 'err' | 'muted'
  dot: 'ok' | 'info' | 'warn' | 'err' | 'idle'
  tooltip: string
}

function buildRowStatusPresentation(
  s: SiteRowView,
  today: string,
  pol: SitePolicy,
  policyModified: boolean,
): RowStatusPresentation {
  const effectiveToday = s.site_today || today
  const signRec = s.latest_signin
  const loginRec = s.latest_login
  const signIsToday = Boolean(signRec && signRec.signed_date === effectiveToday)
  const loginIsToday = Boolean(loginRec && loginRec.signed_date === effectiveToday)

  const tooltipParts: string[] = []
  if (signRec) {
    tooltipParts.push(`签到(${signRec.signed_date} ${formatTimeClock(signRec.updated_at)}): ${signRec.message}`)
  } else {
    tooltipParts.push(`签到: ${pol.signin ? '待今日执行' : '未启用'}`)
  }
  const loginTrackName = isAPIKeySite(s) ? 'API 校验' : '模拟登录'
  if (loginRec) {
    tooltipParts.push(`${loginTrackName}(${loginRec.signed_date} ${formatTimeClock(loginRec.updated_at)}): ${loginRec.message}`)
  } else {
    tooltipParts.push(`${loginTrackName}: ${pol.login ? '待今日执行' : '未启用'}`)
  }
  const tooltip = tooltipParts.join('\n')

  const isCaptchaSite = Boolean(
    signRec?.status === 'captcha_required' && (signIsToday || pol.signin),
  )

  // 1. 需图形验证码：优先提供内联一键切保活微按钮（零额外占高）
  if (s.enabled && isCaptchaSite) {
    if (pol.signin || !pol.login) {
      return {
        mode: 'captcha_action',
        text: '需验证 · 切保活',
        tone: 'warn',
        dot: 'warn',
        tooltip,
      }
    }
    if (policyModified) {
      return {
        mode: 'text',
        text: '已切保活 · 待保存',
        tone: 'info',
        dot: 'info',
        tooltip,
      }
    }
  }

  // 2. 今日失败 / Cookie 失效 / CF 质询（点击状态可展开完整原因）
  const todayFail =
    (signIsToday && isFailureStatus(signRec?.status) && signRec) ||
    (loginIsToday && isFailureStatus(loginRec?.status) && loginRec) ||
    null
  if (todayFail) {
    const clock = formatTimeClock(todayFail.updated_at)
    const label = getStatusMetaForResult(todayFail, s).label
    const isWarn = todayFail.status === 'cloudflare' || todayFail.status === 'captcha_required'
    return {
      mode: 'text',
      text: clock ? `${label} · ${clock}` : label,
      tone: isWarn ? 'warn' : 'err',
      dot: !s.enabled ? 'idle' : isWarn ? 'warn' : 'err',
      tooltip,
    }
  }

  // 3. 今日正常已签：连签 N 天 · HH:MM / 已签 · +奖励
  if (signIsToday && isSuccessStatus(signRec?.status)) {
    const clock = formatTimeClock(signRec?.updated_at)
    const bonus = compactBonusBadge(signRec?.bonus_text)
    let text: string
    if (signRec?.streak_days && signRec.streak_days > 0) {
      const suffix = bonus || clock
      text = suffix ? `连签 ${signRec.streak_days} 天 · ${suffix}` : `连签 ${signRec.streak_days} 天`
    } else if (bonus) {
      text = `已签 · ${bonus}`
    } else if (clock) {
      text = `已签 · ${clock}`
    } else {
      text = '今日已签'
    }
    return {
      mode: 'text',
      text,
      tone: 'ok',
      dot: !s.enabled ? 'idle' : 'ok',
      tooltip,
    }
  }

  // 4. 今日模拟登录保活 / API 连通性校验有效
  if (loginIsToday && isSuccessStatus(loginRec?.status)) {
    const clock = formatTimeClock(loginRec?.updated_at)
    const okLabel = isAPIKeySiteOrResult(s, loginRec) ? 'API 有效' : '保活有效'
    return {
      mode: 'text',
      text: clock ? `${okLabel} · ${clock}` : okLabel,
      tone: 'info',
      dot: !s.enabled ? 'idle' : 'info',
      tooltip,
    }
  }

  // 5. 禁用 / 未启用 / 历史连签待签 / 待执行
  if (!s.enabled) {
    return { mode: 'text', text: '站点已禁用', tone: 'muted', dot: 'idle', tooltip }
  }
  if (!pol.signin && !pol.login) {
    return { mode: 'text', text: '未启用', tone: 'muted', dot: 'idle', tooltip }
  }
  if (signRec?.streak_days && signRec.streak_days > 0) {
    return { mode: 'text', text: `连签 ${signRec.streak_days} 天 · 待签`, tone: 'muted', dot: 'idle', tooltip }
  }
  return { mode: 'text', text: '待今日执行', tone: 'muted', dot: 'idle', tooltip }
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
  discardText = '还原',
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
  const [expandedSiteId, setExpandedSiteId] = useState<number | null>(null)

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

  const handleRunSingle = async (siteId: number, siteName: string, mode: ActionType) => {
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
  const siteById = useMemo(() => {
    const map = new Map<number, SiteRowView>()
    for (const s of allSites) {
      map.set(s.id, s)
    }
    return map
  }, [allSites])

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
      const effectiveToday = s.site_today || today
      const signToday = s.latest_signin && s.latest_signin.signed_date === effectiveToday ? s.latest_signin : undefined
      const loginToday = s.latest_login && s.latest_login.signed_date === effectiveToday ? s.latest_login : undefined
      const hasAttn = isSiteNeedsAttention(s, today, pol)
      const hasOK = !hasAttn && (isSuccessStatus(signToday?.status) || isSuccessStatus(loginToday?.status))
      const hasCaptcha =
        signToday?.status === 'captcha_required' || (s.latest_signin?.status === 'captcha_required' && pol.signin)

      if (hasCaptcha) countCaptcha++
      if (hasAttn) countFail++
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
      const effectiveToday = s.site_today || today
      const signToday = s.latest_signin && s.latest_signin.signed_date === effectiveToday ? s.latest_signin : undefined
      const loginToday = s.latest_login && s.latest_login.signed_date === effectiveToday ? s.latest_login : undefined
      const hasAttn = isSiteNeedsAttention(s, today, pol)
      const hasOK = !hasAttn && (isSuccessStatus(signToday?.status) || isSuccessStatus(loginToday?.status))

      switch (siteFilter) {
        case 'fail':
          return hasAttn
        case 'ok':
          return hasOK
        case 'signin':
          return s.enabled && pol.signin
        case 'login':
          return s.enabled && pol.login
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

  const tabOptions = useMemo(
    () => [
      { value: 'board', label: '签到看板' },
      { value: 'config', label: '策略与规则' },
      { value: 'history', label: '执行历史', badge: overview?.history?.length || 0 },
    ],
    [overview?.history?.length],
  )

  const statPills: Array<{
    value: SiteFilterKey
    label: string
    count: number
    numTone: 'default' | 'ok' | 'info' | 'warn' | 'err'
    title?: string
  }> = [
    { value: 'all', label: '全部', count: siteMetrics.countAll, numTone: 'default' },
    {
      value: 'fail',
      label: '需关注',
      count: siteMetrics.countFail,
      numTone:
        siteMetrics.countFail > 0
          ? siteMetrics.countFail > siteMetrics.countCaptcha
            ? 'err'
            : 'warn'
          : 'default',
      title:
        siteMetrics.countFail > 0 && siteMetrics.countCaptcha > 0
          ? `含需验证码 ${siteMetrics.countCaptcha} 项（点击筛选）`
          : '筛选失败、失效或需验证码的站点',
    },
    { value: 'ok', label: '今日正常', count: siteMetrics.countOK, numTone: 'ok' },
    { value: 'signin', label: '签到', count: siteMetrics.signinEnabled, numTone: 'ok' },
    { value: 'login', label: '模拟登录', count: siteMetrics.loginEnabled, numTone: 'info' },
    { value: 'off', label: '未启用', count: siteMetrics.countOff, numTone: 'default' },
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
    if (isToday && rec.status === 'cloudflare') {
      return AlertTriangle ? <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" /> : null
    }
    if (isToday && isFailureStatus(rec.status)) {
      return XCircle ? <XCircle className="h-3.5 w-3.5 shrink-0 text-[var(--status-err)]" /> : null
    }
    if (isToday && isSuccessStatus(rec.status)) {
      return CheckCircle2 ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-[var(--status-ok)]" /> : null
    }
    return Clock ? <Clock className="h-3.5 w-3.5 shrink-0 text-[var(--fg-muted)]" /> : null
  }

  const renderSiteDot = (dot: RowStatusPresentation['dot']) => {
    if (dot === 'info') {
      return <span className="inline-block h-1.5 w-1.5 rounded-full shrink-0 bg-[var(--status-info)]" />
    }
    return <StatusDot status={dot} />
  }

  const batchRunMenuItems: ActionMenuItemSpec[] = [
    {
      key: 'signin',
      label: '仅执行全部签到',
      hint: `覆盖 ${siteMetrics.signinEnabled} 个已启用签到站点`,
      icon: Check ? <Check className="h-3.5 w-3.5 text-[var(--status-ok)]" /> : null,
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
      icon: Check ? <Check className="h-3.5 w-3.5 text-[var(--status-ok)]" /> : null,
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
      hint: '关闭签到与模拟登录定时策略（可还原恢复）',
      icon: Trash2 ? <Trash2 className="h-3.5 w-3.5" /> : null,
      danger: true,
      disabled: filteredSites.length === 0,
      onSelect: () => applyBatchPolicy(filteredSites, () => ({ signin: false, login: false })),
    },
  ]

  const renderOperationsPanel = (rows: SiteRowView[], panelIndex: number) => (
    <div
      key={`ops-panel-${panelIndex}`}
      className="rounded-[10px] bg-[var(--bg-surface)] border border-[var(--border-subtle)] overflow-hidden min-w-0"
    >
      {/* 紧凑 4 列表头：站点 | 策略 | 今日状态 | 操作 */}
      <div
        className="grid items-center gap-1.5 px-2.5 py-1.5 bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]"
        style={OPS_TABLE_GRID_STYLE}
      >
        <span>站点</span>
        <span>策略</span>
        <span className="text-right">今日状态</span>
        <span className="sr-only">执行</span>
      </div>

      <div>
        {rows.map((s, rowIdx) => {
          const pol = resolveSitePolicyLocal(s.id, cfg)
          const savedPol = resolveSitePolicyLocal(s.id, savedCfg)
          const policyModified = pol.signin !== savedPol.signin || pol.login !== savedPol.login

          const effectiveToday = s.site_today || today
          const signRec = s.latest_signin
          const loginRec = s.latest_login
          const signIsToday = Boolean(signRec && signRec.signed_date === effectiveToday)
          const loginIsToday = Boolean(loginRec && loginRec.signed_date === effectiveToday)

          const rowStatus = buildRowStatusPresentation(s, today, pol, policyModified)
          const shortHost = compactDomain(s.domain)

          const signBusy = singleBusyKey === `${s.id}:signin`
          const loginBusy = singleBusyKey === `${s.id}:login`
          const rowBusy = signBusy || loginBusy
          const otherSingleBusy = singleBusyKey !== null && !rowBusy

          const defaultAction: ActionType = pol.signin ? 'signin' : pol.login ? 'login' : 'signin'
          const defaultRec = defaultAction === 'login' ? loginRec : signRec
          const defaultRecIsToday = defaultAction === 'login' ? loginIsToday : signIsToday
          const apiSite = isAPIKeySite(s)
          const defaultActionLabel = defaultAction === 'login' ? (apiSite ? 'API 校验' : '模拟登录') : '签到'
          const isExpanded = expandedSiteId === s.id

          const statusToneClass =
            rowStatus.tone === 'ok'
              ? 'text-[var(--status-ok)]'
              : rowStatus.tone === 'info'
                ? 'text-[var(--status-info)]'
                : rowStatus.tone === 'warn'
                  ? 'text-[var(--status-warn)]'
                  : rowStatus.tone === 'err'
                    ? 'text-[var(--status-err)]'
                    : 'text-[var(--fg-muted)]'

          return (
            <div
              key={s.id}
              className={rowIdx > 0 ? 'border-t border-[var(--border-subtle)]' : undefined}
            >
              {/* 单行主体：固定 ~36px 紧凑节奏，零折行 */}
              <div
                className={`group grid items-center gap-1.5 px-2.5 min-h-[36px] py-1 transition-colors hover:bg-[var(--tile-bg)] ${
                  !s.enabled ? 'opacity-50' : ''
                } ${policyModified ? 'bg-[var(--accent-soft)]' : ''}`}
                style={OPS_TABLE_GRID_STYLE}
              >
                {/* 列 1：StatusDot + 站名 + 紧随紧凑域名 */}
                <div className="flex items-center gap-1.5 min-w-0">
                  {renderSiteDot(rowStatus.dot)}
                  <div className="flex items-baseline gap-1.5 min-w-0 flex-1">
                    <span
                      className="text-[13px] font-medium text-[var(--fg-primary)] truncate mp-privacy shrink-0"
                      style={{ maxWidth: '62%' }}
                      title={s.name}
                    >
                      {s.name}
                    </span>
                    {shortHost && (
                      <span
                        className="font-mono text-[11px] text-[var(--fg-muted)] truncate mp-privacy min-w-0"
                        title={s.domain}
                      >
                        {shortHost}
                      </span>
                    )}
                  </div>
                </div>

                {/* 列 2：紧凑双切换微按钮 [签] [登] */}
                <div className="inline-flex items-center gap-1 shrink-0">
                  <button
                    type="button"
                    disabled={!s.enabled}
                    aria-pressed={pol.signin}
                    aria-label={`切换 ${s.name} 自动签到策略`}
                    title={pol.signin ? '每日自动签到：已开启（点击关闭）' : '每日自动签到：未开启（点击开启）'}
                    onClick={() => toggleSitePolicy(s.id, 'signin')}
                    style={
                      pol.signin
                        ? { borderColor: 'color-mix(in srgb, var(--status-ok) 38%, transparent)' }
                        : undefined
                    }
                    className={`h-6 px-2 rounded-md border text-[11px] leading-none transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed ${
                      pol.signin
                        ? 'bg-[var(--status-ok-soft)] text-[var(--status-ok)] font-medium'
                        : 'bg-transparent text-[var(--fg-muted)] border-[var(--border-hairline)] hover:text-[var(--fg-primary)] hover:border-[var(--border-strong)]'
                    }`}
                  >
                    签
                  </button>
                  <button
                    type="button"
                    disabled={!s.enabled}
                    aria-pressed={pol.login}
                    aria-label={apiSite ? `切换 ${s.name} API 连通校验策略` : `切换 ${s.name} 模拟登录策略`}
                    title={
                      apiSite
                        ? pol.login
                          ? `每日 API 连通校验（${(s.schema || '').trim().toLowerCase() === 'mtorrent' ? 'POST /member/profile' : 'GET /profile'}，仅用 API Key）：已开启（点击关闭）`
                          : `每日 API 连通校验（${(s.schema || '').trim().toLowerCase() === 'mtorrent' ? 'POST /member/profile' : 'GET /profile'}，仅用 API Key）：未开启（点击开启）`
                        : pol.login
                          ? '每日模拟登录：已开启（点击关闭）'
                          : '每日模拟登录：未开启（点击开启）'
                    }
                    onClick={() => toggleSitePolicy(s.id, 'login')}
                    style={
                      pol.login
                        ? { borderColor: 'color-mix(in srgb, var(--status-info) 38%, transparent)' }
                        : undefined
                    }
                    className={`h-6 px-2 rounded-md border text-[11px] leading-none transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed ${
                      pol.login
                        ? 'bg-[var(--status-info-soft)] text-[var(--status-info)] font-medium'
                        : 'bg-transparent text-[var(--fg-muted)] border-[var(--border-hairline)] hover:text-[var(--fg-primary)] hover:border-[var(--border-strong)]'
                    }`}
                  >
                    登
                  </button>
                </div>

                {/* 列 3：今日状态（右对齐 tabular-nums；captcha 直接内联切保活微按钮；其余点击展开详情条） */}
                <div className="flex items-center justify-end min-w-0">
                  {rowStatus.mode === 'captcha_action' ? (
                    <button
                      type="button"
                      disabled={!s.enabled}
                      title={`${rowStatus.tooltip}\n点击切换为「仅模拟登录保活」草稿`}
                      aria-label={`将 ${s.name} 从签到切换为模拟登录保活`}
                      onClick={() => switchCaptchaSiteToLogin(s.id, s.name)}
                      style={{ borderColor: 'color-mix(in srgb, var(--status-warn) 38%, transparent)' }}
                      className="h-6 px-2 rounded-md border bg-[var(--status-warn-soft)] text-[var(--status-warn)] text-[11px] font-medium leading-none whitespace-nowrap transition-colors hover:bg-[var(--tile-hover-bg)] cursor-pointer disabled:opacity-40"
                    >
                      {rowStatus.text}
                    </button>
                  ) : (
                    <button
                      type="button"
                      aria-expanded={isExpanded}
                      title={`${rowStatus.tooltip}\n点击展开/收起详情与分项执行`}
                      onClick={() => setExpandedSiteId(isExpanded ? null : s.id)}
                      className={`max-w-full text-right text-[11px] leading-4 tabular-nums truncate rounded-md px-1 py-0.5 transition-colors hover:bg-[var(--tile-hover-bg)] cursor-pointer focus-visible:outline-none ${statusToneClass}`}
                    >
                      {rowStatus.text}
                    </button>
                  )}
                </div>

                {/* 列 4：右侧紧凑单站执行微按钮（默认低调，hover/focus 高亮） */}
                <div className="flex items-center justify-end">
                  <button
                    type="button"
                    disabled={!s.enabled || anyBatchRunning || otherSingleBusy || rowBusy}
                    aria-label={`立即执行 ${s.name} ${defaultActionLabel}`}
                    title={`立即执行 ${s.name}（${defaultActionLabel}）；点击状态文字可展开「仅签 / 仅登」`}
                    onClick={() => void handleRunSingle(s.id, s.name, defaultAction)}
                    className={`mp-touch-target w-6 h-6 rounded-md inline-flex items-center justify-center text-[var(--fg-muted)] hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)] transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed ${
                      rowBusy ? 'opacity-100' : 'opacity-40 group-hover:opacity-100 group-focus-within:opacity-100 focus-visible:opacity-100'
                    }`}
                  >
                    {rowBusy
                      ? RefreshCw && <RefreshCw className="h-3 w-3 animate-spin" />
                      : defaultRecIsToday && isFailureStatus(defaultRec?.status)
                        ? RotateCcw && <RotateCcw className="h-3 w-3" />
                        : Play && <Play className="h-3 w-3" />}
                  </button>
                </div>
              </div>

              {/* 可选展开的柔和详情条（仅主动点击状态文字时展示，不破坏未展开行 36px 整齐节奏） */}
              {isExpanded && (
                <div className="bg-[var(--surface-recessed)] border-t border-[var(--border-subtle)] px-2.5 py-2 space-y-1.5">
                  <div className="flex items-start gap-1.5 min-w-0 text-[11px] leading-4">
                    <span className="mt-0.5 shrink-0">{renderTrackStatusIcon(signRec, signIsToday)}</span>
                    <span className="text-[var(--fg-muted)] shrink-0">签到</span>
                    <span className="text-[var(--fg-secondary)] break-words min-w-0 flex-1">
                      {signRec ? signRec.message : pol.signin ? '待今日执行' : '未启用定时'}
                    </span>
                    {signRec?.updated_at && (
                      <span className="font-mono tabular-nums text-[var(--fg-muted)] shrink-0">
                        {signIsToday
                          ? formatTimeClock(signRec.updated_at)
                          : `${signRec.signed_date} ${formatTimeClock(signRec.updated_at)}`}
                      </span>
                    )}
                  </div>

                  <div className="flex items-start gap-1.5 min-w-0 text-[11px] leading-4">
                    <span className="mt-0.5 shrink-0">{renderTrackStatusIcon(loginRec, loginIsToday)}</span>
                    <span className="text-[var(--fg-muted)] shrink-0">{apiSite ? '校验' : '保活'}</span>
                    <span className="text-[var(--fg-secondary)] break-words min-w-0 flex-1">
                      {loginRec ? loginRec.message : pol.login ? '待今日执行' : '未启用定时'}
                    </span>
                    {loginRec?.updated_at && (
                      <span className="font-mono tabular-nums text-[var(--fg-muted)] shrink-0">
                        {loginIsToday
                          ? formatTimeClock(loginRec.updated_at)
                          : `${loginRec.signed_date} ${formatTimeClock(loginRec.updated_at)}`}
                      </span>
                    )}
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-2 pt-1 border-t border-[var(--border-subtle)]">
                    <span className="text-[11px] font-mono text-[var(--fg-muted)] truncate mp-privacy">
                      {s.domain}
                    </span>
                    <div className="flex items-center gap-1.5 shrink-0">
                      {signRec?.status === 'captcha_required' && (pol.signin || !pol.login) && (
                        <button
                          type="button"
                          disabled={!s.enabled}
                          onClick={() => switchCaptchaSiteToLogin(s.id, s.name)}
                          className="h-6 px-2 rounded-md bg-[var(--status-warn-soft)] text-[var(--status-warn)] text-[11px] font-medium hover:bg-[var(--tile-hover-bg)] transition-colors cursor-pointer disabled:opacity-40"
                        >
                          切保活
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={!s.enabled || anyBatchRunning || otherSingleBusy || signBusy}
                        aria-label={`立即执行 ${s.name} 单站签到`}
                        onClick={() => void handleRunSingle(s.id, s.name, 'signin')}
                        className="inline-flex items-center gap-1 h-6 px-2 rounded-md bg-[var(--tile-bg)] text-[var(--fg-secondary)] text-[11px] font-medium hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)] transition-colors cursor-pointer disabled:opacity-40"
                      >
                        {Play && <Play className="h-3 w-3 shrink-0" />}
                        <span>{signBusy ? '签到中...' : '仅签'}</span>
                      </button>
                      <button
                        type="button"
                        disabled={!s.enabled || anyBatchRunning || otherSingleBusy || loginBusy}
                        aria-label={apiSite ? `立即执行 ${s.name} API 连通校验` : `立即执行 ${s.name} 模拟登录`}
                        title={
                          apiSite
                            ? `立即执行只读 API 连通性校验（${(s.schema || '').trim().toLowerCase() === 'mtorrent' ? 'POST /member/profile' : 'GET /profile'}）`
                            : undefined
                        }
                        onClick={() => void handleRunSingle(s.id, s.name, 'login')}
                        className="inline-flex items-center gap-1 h-6 px-2 rounded-md bg-[var(--tile-bg)] text-[var(--fg-secondary)] text-[11px] font-medium hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)] transition-colors cursor-pointer disabled:opacity-40"
                      >
                        {KeyRound && <KeyRound className="h-3 w-3 shrink-0" />}
                        <span>{loginBusy ? (apiSite ? '校验中...' : '保活中...') : apiSite ? '校验' : '仅登'}</span>
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </div>
          )
        })}
      </div>
    </div>
  )

  const midIndex = Math.ceil(filteredSites.length / 2)
  const leftSites = filteredSites.slice(0, midIndex)
  const rightSites = filteredSites.slice(midIndex)

  return (
    <div className="space-y-2.5">
      {/* 1. 极简顶栏：SegmentedControl 主导航 + 右侧克制操作组（刷新 / 执行全部 / 分项下拉） */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl value={tab} onValueChange={setTab} options={tabOptions} size="sm" />
        <div className="flex items-center gap-1.5 shrink-0">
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
          <CompactActionMenu
            ui={ui}
            label={runningKey && runningKey !== 'auto' ? '执行中...' : '分项'}
            chevronIcon={ChevronDown ? <ChevronDown className="h-3.5 w-3.5 text-[var(--fg-muted)]" /> : null}
            variant="secondary"
            size="sm"
            loading={runningKey !== null && runningKey !== 'auto'}
            disabled={loading || anyBatchRunning}
            items={batchRunMenuItems}
          />
        </div>
      </div>

      {/* 2. 可选异常提示条 */}
      {overview?.sites_error && (
        <InlineNote tone="warn">
          读取宿主站点列表失败（请确认已授予「读取站点脱敏列表」与「代表站点发起受控请求」权限）：{overview.sites_error}
        </InlineNote>
      )}

      {/* 3. 签到看板：单行融合工具条 + 双栏紧凑操作表（方案 A） */}
      {tab === 'board' && (
        <div className="space-y-2.5">
          {/* 单行融合工具条：左侧可点击统计筛选胶囊 + 右侧搜索框(/)与批量策略下拉 */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            {loading ? (
              Skeleton ? (
                <Skeleton className="h-7 w-full" />
              ) : (
                <div className="h-7 flex items-center text-xs text-[var(--fg-muted)]">加载概览中...</div>
              )
            ) : (
              <>
                <div className="flex flex-wrap items-center gap-1 min-w-0">
                  {statPills.map(pill => {
                    const active = siteFilter === pill.value
                    const numColorClass =
                      pill.numTone === 'ok'
                        ? 'text-[var(--status-ok)]'
                        : pill.numTone === 'info'
                          ? 'text-[var(--status-info)]'
                          : pill.numTone === 'warn'
                            ? 'text-[var(--status-warn)]'
                            : pill.numTone === 'err'
                              ? 'text-[var(--status-err)]'
                              : 'text-[var(--fg-primary)]'
                    return (
                      <button
                        key={pill.value}
                        type="button"
                        title={pill.title}
                        aria-pressed={active}
                        onClick={() =>
                          setSiteFilter(
                            pill.value === 'all' ? 'all' : active ? 'all' : pill.value,
                          )
                        }
                        className={`inline-flex items-center gap-1.5 h-7 px-2 rounded-md border text-[11px] whitespace-nowrap transition-colors cursor-pointer ${
                          active
                            ? 'bg-[var(--tile-hover-bg)] border-[var(--border-strong)] text-[var(--fg-primary)] font-medium'
                            : 'bg-[var(--bg-surface)] border-transparent text-[var(--fg-secondary)] hover:bg-[var(--tile-bg)] hover:text-[var(--fg-primary)]'
                        }`}
                      >
                        <span>{pill.label}</span>
                        <span className={`font-semibold tabular-nums ${numColorClass}`}>{pill.count}</span>
                      </button>
                    )
                  })}
                </div>

                <div className="flex items-center gap-1.5 shrink-0 w-full sm:w-auto justify-end">
                  <div ref={searchWrapRef} className="flex-1 sm:w-60">
                    {SearchInput ? (
                      <SearchInput
                        size="sm"
                        value={siteQuery}
                        onValueChange={setSiteQuery}
                        placeholder="搜索站名或域名 (/)"
                      />
                    ) : (
                      <Input
                        value={siteQuery}
                        onChange={(e: any) => setSiteQuery(e.target.value)}
                        placeholder="搜索站名或域名 (/)"
                      />
                    )}
                  </div>
                  {filteredSites.length > 0 && (
                    <CompactActionMenu
                      ui={ui}
                      label="批量策略"
                      icon={Settings ? <Settings className="h-3.5 w-3.5" /> : null}
                      chevronIcon={ChevronDown ? <ChevronDown className="h-3.5 w-3.5 text-[var(--fg-muted)]" /> : null}
                      variant="secondary"
                      size="sm"
                      items={batchPolicyMenuItems}
                    />
                  )}
                </div>
              </>
            )}
          </div>

          {/* 双栏紧凑操作表主体 */}
          {loading ? (
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
              {[0, 1].map(colIdx => (
                <div
                  key={`skel-col-${colIdx}`}
                  className="rounded-[10px] bg-[var(--bg-surface)] border border-[var(--border-subtle)] p-2.5 space-y-2"
                >
                  {Skeleton ? (
                    <>
                      <Skeleton className="h-6 w-full" />
                      <Skeleton className="h-7 w-full" />
                      <Skeleton className="h-7 w-full" />
                      <Skeleton className="h-7 w-full" />
                      <Skeleton className="h-7 w-full" />
                      <Skeleton className="h-7 w-full" />
                    </>
                  ) : (
                    <div className="py-6 text-center text-xs text-[var(--fg-muted)]">加载站点中...</div>
                  )}
                </div>
              ))}
            </div>
          ) : filteredSites.length === 0 ? (
            <Surface padding="md">
              <EmptyState
                title={allSites.length === 0 ? '暂无私站可管理' : '没有符合筛选条件的站点'}
                description={
                  allSites.length === 0
                    ? '请先在「站点管理」中添加并启用 PT 站点，并确保为本插件授予 site:read 与 site:fetch 权限。'
                    : '可清空搜索词或点击上方「全部」胶囊恢复完整列表。'
                }
              />
            </Surface>
          ) : filteredSites.length === 1 ? (
            <div className="grid grid-cols-1 gap-3">
              {renderOperationsPanel(filteredSites, 0)}
            </div>
          ) : (
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-3 items-start">
              {renderOperationsPanel(leftSites, 0)}
              {rightSites.length > 0 && renderOperationsPanel(rightSites, 1)}
            </div>
          )}
        </div>
      )}

      {/* 4. 策略与规则页签（保持高密度紧凑风格） */}
      {tab === 'config' && (
        <div className="space-y-2.5">
          <Surface padding="none" className="p-3 space-y-3">
            <SectionHeader
              title="调度与执行策略"
              description="配置每日定时、通知与请求参数；单站「签 / 登」策略可在「签到看板」直接切换"
              actions={
                <Badge tone={cfg.enabled ? 'ok' : 'neutral'}>
                  {cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
                </Badge>
              }
            />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
              <SettingRow
                title="启用每日定时任务"
                description="按下方 5 段 Cron 自动执行已勾选的签到与模拟登录"
                control={
                  <Switch
                    checked={cfg.enabled}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, enabled: v }))}
                  />
                }
              />
              <SettingRow
                title="跳过今日已完成动作"
                description="同一天内已成功签到或已模拟登录的对应动作自动跳过"
                control={
                  <Switch
                    checked={cfg.skip_signed_today}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, skip_signed_today: v }))}
                  />
                }
              />
              <SettingRow
                title="推送执行汇总通知"
                description="批量任务完成后推送签到、验证码提醒与模拟登录汇总"
                control={
                  <Switch
                    checked={cfg.notify}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify: v }))}
                  />
                }
              />
              <SettingRow
                title="仅异常/失效时通知"
                description="全部正常时静默，仅失败、Cookie / API Key 失效或需验证码时告警"
                control={
                  <Switch
                    checked={cfg.notify_on_failure_only}
                    onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify_on_failure_only: v }))}
                  />
                }
              />
            </div>

            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div className="space-y-1.5">
                <div>
                  <Label>定时 Cron（5 段）</Label>
                  <Input
                    value={cfg.cron}
                    onChange={(e: any) => setCfg(prev => ({ ...prev, cron: e.target.value }))}
                    placeholder="0 8 * * *"
                    className="font-mono"
                  />
                </div>
                <div className="flex flex-wrap gap-1">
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
              <Well padding="xs" className="space-y-1.5">
                <Label className="mb-0">
                  {cfg.site_mode === 'include' ? '默认参与签到的站点' : '默认排除签到的站点'}（已选{' '}
                  <span className="tabular-nums">{cfg.selected_sites.length}</span> 个；看板中单独切换的策略优先）
                </Label>
                <div className="flex flex-wrap gap-1.5">
                  {allSites.map(s => {
                    const active = cfg.selected_sites.includes(s.id)
                    return (
                      <ChoiceChip key={s.id} size="sm" selected={active} onClick={() => toggleSiteSelected(s.id)}>
                        <span className="mp-privacy">{s.name}</span>
                      </ChoiceChip>
                    )
                  })}
                </div>
              </Well>
            )}
          </Surface>

          <Surface padding="none" className="p-3 space-y-3">
            <SectionHeader
              title="自定义站点签到规则（可选）"
              description="默认自动适配标准直签、两步表单、首页发现、JSON 响应与 GBK/Big5 编码；非标准端点按站补充"
              actions={
                <Button variant="secondary" size="sm" onClick={addCustomRule}>
                  {Plus && <Plus className="h-3.5 w-3.5" />}
                  新增规则
                </Button>
              }
            />

            {ruleDrafts.length === 0 ? (
              <InlineNote tone="neutral">
                当前未配置自定义规则；带图形验证码或无签到入口的站点可在「签到看板」关闭「签」并开启「登」保活。
              </InlineNote>
            ) : (
              <div className="space-y-2">
                {ruleDrafts.map((r, idx) => (
                  <Well key={r.uid} padding="xs" className="space-y-2">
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

                    <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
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

                    <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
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

                    <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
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
                      <Label>自定义非敏感请求头（可选，每行一条 Key: Value，自动过滤 Cookie/UA/Host/Authorization/X-API-Key）</Label>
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

      {/* 5. 执行历史页签（高密度紧凑风格） */}
      {tab === 'history' && (
        <Surface padding="none" className="p-3 space-y-2.5">
          <SectionHeader
            title="最近执行记录"
            description="区分展示「签到」「模拟登录」与「需验证码」状态及单站耗时明细"
            actions={
              <div className="flex flex-wrap items-center gap-1.5">
                <div className="flex items-center gap-1">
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
            <div className="space-y-1.5">
              {filteredHistory.map((h, idx) => {
                const isExpanded = expandedRunId ? expandedRunId === h.run_id : idx === 0
                const items = h.results || []
                const loginOkCount = (h.logged_in_count || 0) + (h.visited_count || 0)
                const captchaCount = h.captcha_count || 0
                const hasAttention = (h.failed_count || 0) + (h.expired_count || 0) + captchaCount > 0
                return (
                  <Well key={h.run_id} padding="xs" className="space-y-1.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-1.5">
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
                        <span className="text-[11px] text-[var(--fg-muted)] tabular-nums">耗时 {h.duration_ms}ms</span>
                      </div>
                      <div className="text-xs text-[var(--fg-secondary)] tabular-nums">
                        {h.total_sites} 站 · 新签 {h.signed_count} · 已签 {h.already_count} · 保活 {loginOkCount}
                        {captchaCount > 0 ? ` · 需验证码 ${captchaCount}` : ''} · 跳过 {h.skipped_count} · 失效{' '}
                        {h.expired_count} · 失败 {h.failed_count}
                      </div>
                    </div>

                    {isExpanded && items.length > 0 && (
                      <div className="border-t border-[var(--border-subtle)] pt-1.5 space-y-1">
                        {items.map((r, rIdx) => {
                          const act = inferAction(r)
                          const rowSite = siteById.get(r.site_id)
                          const meta = getStatusMetaForResult(r, rowSite)
                          const actLabel = act === 'login' ? (isAPIKeySiteOrResult(rowSite, r) ? 'API 校验' : '模拟登录') : '签到'
                          return (
                            <div
                              key={`${h.run_id}-${r.site_id}-${act}-${rIdx}`}
                              className="flex flex-wrap items-center justify-between gap-2 text-xs py-0.5"
                            >
                              <div className="flex flex-wrap items-center gap-1.5 min-w-0 flex-1">
                                <Badge tone={act === 'login' ? 'info' : 'accent'}>
                                  {actLabel}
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

      {/* 6. 统一未保存吸底栏（带具体修改项计数） */}
      <UnsavedChangesBar
        visible={isDirty}
        count={dirtyCount}
        saving={saving}
        saveText="保存配置"
        discardText="还原"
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
