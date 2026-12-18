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

function formatTimeShort(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

export default function AutoSignInPanel({ pluginId = 'AutoSignIn', sdk }: PluginPanelProps) {
  const { ui, api, toast, openLogModal } = sdk
  const {
    Surface,
    Button,
    Badge,
    Input,
    NumberInput,
    Select,
    Label,
    Switch,
    InlineNote,
    EmptyState,
    Well,
  } = ui

  const [tab, setTab] = useState<'board' | 'config' | 'history'>('board')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [runningBatch, setRunningBatch] = useState(false)
  const [signingSiteId, setSigningSiteId] = useState<number | null>(null)
  const [overview, setOverview] = useState<OverviewPayload | null>(null)
  const [cfg, setCfg] = useState<AutoSignInConfig>(DEFAULT_CONFIG)
  const [siteQuery, setSiteQuery] = useState('')

  const actionBase = `plugin/${pluginId}/action`

  const loadOverview = useCallback(async () => {
    try {
      const resp = await api.get(`${actionBase}/overview`)
      const data: OverviewPayload | undefined = resp?.data
      if (data) {
        setOverview(data)
        setCfg({
          ...DEFAULT_CONFIG,
          ...(data.config || {}),
          selected_sites: Array.isArray(data.config?.selected_sites) ? data.config.selected_sites : [],
          custom_rules: Array.isArray(data.config?.custom_rules) ? data.config.custom_rules : [],
        })
      }
    } catch (err: any) {
      toast?.error?.(err?.message || '加载站点签到状态失败')
    } finally {
      setLoading(false)
    }
  }, [actionBase, api, toast])

  useEffect(() => {
    loadOverview()
  }, [loadOverview])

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
    try {
      await api.post(`${actionBase}/history/clear`, {})
      toast?.success?.('已清空签到历史记录')
      await loadOverview()
    } catch (err: any) {
      toast?.error?.(err?.message || '清空历史失败')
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

  return (
    <div className="space-y-4">
      {/* 顶部控制条与 KPI 概览 */}
      <Surface className="p-4 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="text-base font-semibold text-[var(--fg-primary)]">站点自动签到</h2>
              <Badge tone={cfg.enabled ? 'ok' : 'neutral'}>
                {cfg.enabled ? `定时开启 · ${cfg.cron}` : '定时未启用'}
              </Badge>
            </div>
            <p className="text-xs text-[var(--fg-muted)] mt-1">
              通过宿主受控 SiteFetch 能力桥复用主程序站点 Cookie、UA 与代理（凭据永不出宿主）。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="primary"
              size="sm"
              disabled={runningBatch || loading}
              onClick={() => handleRunBatch(false)}
            >
              {runningBatch ? '签到中...' : '立即全部签到'}
            </Button>
            <Button
              variant="secondary"
              size="sm"
              disabled={runningBatch || loading}
              onClick={() => handleRunBatch(true)}
            >
              强制重签
            </Button>
            <Button variant="ghost" size="sm" onClick={loadOverview} disabled={loading}>
              刷新
            </Button>
            {typeof openLogModal === 'function' && (
              <Button variant="ghost" size="sm" onClick={() => openLogModal(`plugin:${pluginId}`)}>
                日志
              </Button>
            )}
          </div>
        </div>

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <Well className="p-3">
            <div className="text-xs text-[var(--fg-muted)]">今日正常 / 保活</div>
            <div className="text-xl font-semibold text-[var(--fg-primary)] tabular-nums mt-1">{kpi.today_ok}</div>
          </Well>
          <Well className="p-3">
            <div className="text-xs text-[var(--fg-muted)]">今日异常 / 失效</div>
            <div className="text-xl font-semibold text-[var(--fg-primary)] tabular-nums mt-1">{kpi.today_fail}</div>
          </Well>
          <Well className="p-3">
            <div className="text-xs text-[var(--fg-muted)]">纳入签到站点</div>
            <div className="text-xl font-semibold text-[var(--fg-primary)] tabular-nums mt-1">
              {kpi.targeted_sites}
              <span className="text-xs font-normal text-[var(--fg-muted)] ml-1">/ {kpi.total_private_sites}</span>
            </div>
          </Well>
          <Well className="p-3">
            <div className="text-xs text-[var(--fg-muted)]">自定义规则数</div>
            <div className="text-xl font-semibold text-[var(--fg-primary)] tabular-nums mt-1">{cfg.custom_rules.length}</div>
          </Well>
        </div>

        {overview?.sites_error && (
          <InlineNote tone="warn">
            读取宿主站点列表失败（请确认已授予「读取站点脱敏列表」与「代表站点发起受控请求」权限）：{overview.sites_error}
          </InlineNote>
        )}

        <div className="flex items-center gap-2 border-t border-[var(--border-hairline)] pt-3">
          <Button
            variant={tab === 'board' ? 'primary' : 'ghost'}
            size="sm"
            onClick={() => setTab('board')}
          >
            签到看板
          </Button>
          <Button
            variant={tab === 'config' ? 'primary' : 'ghost'}
            size="sm"
            onClick={() => setTab('config')}
          >
            策略与规则
          </Button>
          <Button
            variant={tab === 'history' ? 'primary' : 'ghost'}
            size="sm"
            onClick={() => setTab('history')}
          >
            签到历史 ({overview?.history?.length || 0})
          </Button>
        </div>
      </Surface>

      {/* Tab 1: 签到看板 */}
      {tab === 'board' && (
        <Surface className="p-4 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-sm font-medium text-[var(--fg-primary)]">
              站点状态（今日：{overview?.today || '—'}）
            </div>
            <div className="w-full max-w-xs">
              <Input
                value={siteQuery}
                onChange={(e: any) => setSiteQuery(e.target.value)}
                placeholder="筛选站点名称或域名..."
              />
            </div>
          </div>

          {loading ? (
            <div className="py-7 text-center text-sm text-[var(--fg-muted)]">加载中...</div>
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
                const meta = latest ? STATUS_META[latest.status] || { label: latest.status, tone: 'neutral' as const } : null
                const busy = signingSiteId === s.id
                return (
                  <div
                    key={s.id}
                    className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-elevated)] px-3 py-2.5"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium text-[var(--fg-primary)] truncate">{s.name}</span>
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
                      <div className="text-xs text-[var(--fg-muted)] mt-1 truncate">
                        {latest
                          ? `${latest.message}${latest.strategy ? ` · ${latest.strategy}` : ''} · ${latest.duration_ms}ms · ${formatTimeShort(latest.updated_at)}`
                          : '尚未执行过签到'}
                      </div>
                    </div>
                    <div className="shrink-0">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={busy || runningBatch}
                        onClick={() => handleSignSingle(s.id, s.name)}
                      >
                        {busy ? '签到中...' : '单站签到'}
                      </Button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </Surface>
      )}

      {/* Tab 2: 策略与自定义规则 */}
      {tab === 'config' && (
        <Surface className="p-4 space-y-5">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Well className="p-3 flex items-center justify-between gap-3">
              <div>
                <div className="text-sm font-medium text-[var(--fg-primary)]">启用每日定时签到</div>
                <div className="text-xs text-[var(--fg-muted)]">按下方 5 段 Cron 表达式由宿主自动调度</div>
              </div>
              <Switch
                checked={cfg.enabled}
                onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, enabled: v }))}
              />
            </Well>

            <Well className="p-3 flex items-center justify-between gap-3">
              <div>
                <div className="text-sm font-medium text-[var(--fg-primary)]">跳过今日已签站点</div>
                <div className="text-xs text-[var(--fg-muted)]">同一天内已成功签到或保活的站点自动跳过</div>
              </div>
              <Switch
                checked={cfg.skip_signed_today}
                onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, skip_signed_today: v }))}
              />
            </Well>

            <Well className="p-3 flex items-center justify-between gap-3">
              <div>
                <div className="text-sm font-medium text-[var(--fg-primary)]">推送签到汇总通知</div>
                <div className="text-xs text-[var(--fg-muted)]">批量签到完成后通过宿主通知渠道推送结果</div>
              </div>
              <Switch
                checked={cfg.notify}
                onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify: v }))}
              />
            </Well>

            <Well className="p-3 flex items-center justify-between gap-3">
              <div>
                <div className="text-sm font-medium text-[var(--fg-primary)]">仅异常/失效时通知</div>
                <div className="text-xs text-[var(--fg-muted)]">全部站点正常时静默，仅失败或 Cookie 失效时告警</div>
              </div>
              <Switch
                checked={cfg.notify_on_failure_only}
                onCheckedChange={(v: boolean) => setCfg(prev => ({ ...prev, notify_on_failure_only: v }))}
              />
            </Well>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <div className="space-y-1.5">
              <Label>定时 Cron（5 段）</Label>
              <Input
                value={cfg.cron}
                onChange={(e: any) => setCfg(prev => ({ ...prev, cron: e.target.value }))}
                placeholder="0 8 * * *"
              />
              <div className="flex flex-wrap gap-1.5 pt-1">
                {CRON_PRESETS.map(p => (
                  <Button
                    key={p.value}
                    variant="ghost"
                    size="sm"
                    onClick={() => setCfg(prev => ({ ...prev, cron: p.value }))}
                  >
                    {p.label}
                  </Button>
                ))}
              </div>
            </div>

            <div className="space-y-1.5">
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

            <div className="space-y-1.5">
              <Label>并发数（1–4）</Label>
              <NumberInput
                value={cfg.concurrency}
                min={1}
                max={4}
                onChange={(v: number) => setCfg(prev => ({ ...prev, concurrency: v }))}
              />
            </div>

            <div className="space-y-1.5">
              <Label>失败重试次数（0–3）</Label>
              <NumberInput
                value={cfg.retry_count}
                min={0}
                max={3}
                onChange={(v: number) => setCfg(prev => ({ ...prev, retry_count: v }))}
              />
            </div>

            <div className="space-y-1.5">
              <Label>站间最小延迟（秒）</Label>
              <NumberInput
                value={cfg.delay_min_sec}
                min={0}
                max={30}
                onChange={(v: number) => setCfg(prev => ({ ...prev, delay_min_sec: v }))}
              />
            </div>

            <div className="space-y-1.5">
              <Label>单站超时（5–30 秒）</Label>
              <NumberInput
                value={cfg.timeout_sec}
                min={5}
                max={30}
                onChange={(v: number) => setCfg(prev => ({ ...prev, timeout_sec: v }))}
              />
            </div>
          </div>

          {cfg.site_mode !== 'all' && (
            <div className="space-y-2 border-t border-[var(--border-hairline)] pt-4">
              <Label>
                {cfg.site_mode === 'include' ? '选择参与签到的站点' : '选择排除签到的站点'}（已选 {cfg.selected_sites.length} 个）
              </Label>
              <div className="flex flex-wrap gap-2">
                {(overview?.sites || []).map(s => {
                  const active = cfg.selected_sites.includes(s.id)
                  return (
                    <Button
                      key={s.id}
                      variant={active ? 'primary' : 'secondary'}
                      size="sm"
                      onClick={() => toggleSiteSelected(s.id)}
                    >
                      {s.name}
                    </Button>
                  )
                })}
              </div>
            </div>
          )}

          {/* 自定义站点签到规则 */}
          <div className="space-y-3 border-t border-[var(--border-hairline)] pt-4">
            <div className="flex items-center justify-between gap-2">
              <div>
                <div className="text-sm font-medium text-[var(--fg-primary)]">自定义站点签到规则（可选）</div>
                <div className="text-xs text-[var(--fg-muted)]">
                  默认自动适配 NexusPHP / signin.php / TTG 与首页保活；小众站点可在此自定义相对路径、POST 表单与关键词。
                </div>
              </div>
              <Button variant="secondary" size="sm" onClick={addCustomRule}>
                新增规则
              </Button>
            </div>

            {cfg.custom_rules.map((r, idx) => (
              <Well key={idx} className="p-3 space-y-3">
                <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
                  <div className="space-y-1">
                    <Label>匹配域名</Label>
                    <Input
                      value={r.domain || ''}
                      onChange={(e: any) => updateCustomRule(idx, { domain: e.target.value })}
                      placeholder="site.example.com"
                    />
                  </div>
                  <div className="space-y-1">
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
                  <div className="space-y-1 md:col-span-2">
                    <Label>相对签到路径（必须以 / 开头）</Label>
                    <Input
                      value={r.path || ''}
                      onChange={(e: any) => updateCustomRule(idx, { path: e.target.value })}
                      placeholder="/attendance.php"
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                  <div className="space-y-1">
                    <Label>POST Body（可选）</Label>
                    <Input
                      value={r.body || ''}
                      onChange={(e: any) => updateCustomRule(idx, { body: e.target.value })}
                      placeholder='action=sign 或 {"ok":true}'
                    />
                  </div>
                  <div className="space-y-1">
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
                    <div className="flex-1 space-y-1">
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

          <div className="flex justify-end pt-2 border-t border-[var(--border-hairline)]">
            <Button variant="primary" disabled={saving} onClick={handleSaveConfig}>
              {saving ? '保存中...' : '保存配置'}
            </Button>
          </div>
        </Surface>
      )}

      {/* Tab 3: 签到历史 */}
      {tab === 'history' && (
        <Surface className="p-4 space-y-3">
          <div className="flex items-center justify-between gap-2">
            <div className="text-sm font-medium text-[var(--fg-primary)]">最近签到记录</div>
            {(overview?.history?.length || 0) > 0 && (
              <Button variant="ghost" size="sm" onClick={handleClearHistory}>
                清空记录
              </Button>
            )}
          </div>

          {!overview?.history?.length ? (
            <EmptyState title="暂无签到历史" description="点击上方「立即全部签到」或等待每日定时任务执行后即可在此查看记录。" />
          ) : (
            <div className="space-y-2">
              {overview.history.map(h => (
                <Well key={h.run_id} className="p-3 space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Badge tone={h.failed_count + h.expired_count > 0 ? 'warn' : 'ok'}>
                        {h.trigger === 'cron' ? '定时任务' : h.trigger === 'single' ? '单站签到' : '手动批量'}
                      </Badge>
                      <span className="text-xs font-mono text-[var(--fg-muted)]">{formatTimeShort(h.started_at)}</span>
                      <span className="text-xs text-[var(--fg-muted)]">耗时 {h.duration_ms}ms</span>
                    </div>
                    <div className="text-xs text-[var(--fg-secondary)]">
                      总计 {h.total_sites} · 首次 {h.signed_count} · 已签 {h.already_count} · 保活 {h.visited_count} · 跳过 {h.skipped_count} · 失效 {h.expired_count} · 失败 {h.failed_count}
                    </div>
                  </div>
                </Well>
              ))}
            </div>
          )}
        </Surface>
      )}
    </div>
  )
}
