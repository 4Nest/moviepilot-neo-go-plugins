import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId?: string
  sdk: any
}

interface DoubanConfig {
  enabled: boolean
  notify: boolean
  use_proxy: boolean
  cron: string
  days: number
  users: string
}

const DEFAULT_CONFIG: DoubanConfig = {
  enabled: false,
  notify: true,
  use_proxy: false,
  cron: '*/30 * * * *',
  days: 7,
  users: '',
}

const ACTION_LABEL: Record<string, string> = {
  subscribe: '已添加订阅',
  exist: '媒体库已有',
  sub_exists: '订阅已存在',
}
const ACTION_TONE: Record<string, string> = {
  subscribe: 'ok',
  exist: 'neutral',
  sub_exists: 'warn',
}

function normalizeConfig(raw: any): DoubanConfig {
  const r = raw && typeof raw === 'object' ? raw : {}
  const n = Number(r.days)
  const days = Number.isFinite(n) && n >= 1 ? Math.min(3650, Math.floor(n)) : DEFAULT_CONFIG.days
  return {
    enabled: r.enabled === true,
    notify: r.notify !== false,
    use_proxy: r.use_proxy === true,
    cron: typeof r.cron === 'string' && r.cron.trim() ? r.cron.trim() : DEFAULT_CONFIG.cron,
    days,
    users: typeof r.users === 'string' ? r.users : '',
  }
}

function fmtTime(value: any): string {
  if (!value) return '—'
  const d = new Date(String(value))
  if (isNaN(d.getTime())) return String(value)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtDuration(ms: any): string {
  const n = Number(ms || 0)
  if (!isFinite(n) || n <= 0) return '—'
  return n < 1000 ? `${n} ms` : `${(n / 1000).toFixed(1)} s`
}

/**
 * DoubanSync 豆瓣想看工作台（MoviePilot Neo 官方 ESM 面板）。
 */
export default function DoubanSyncPanel({ pluginId = 'DoubanSync', sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    Well,
    SectionHeader,
    MetricTile,
    SettingRow,
    SegmentedControl,
    Button,
    Badge,
    InlineNote,
    EmptyState,
    Input,
    Label,
    NumberInput,
    Switch,
    ConfirmDialog,
    DangerConfirmDialog,
    UnsavedChangesBar,
  } = ui
  const { Play, RefreshCw, Trash2, Clock, Users, CheckCircle2, Film } = lucide

  const base = `plugin/${encodeURIComponent(pluginId)}/action`
  const Confirm = DangerConfirmDialog || ConfirmDialog

  const [view, setView] = useState<'overview' | 'history'>('overview')
  const [status, setStatus] = useState<any>(null)
  const [config, setConfig] = useState<DoubanConfig>(DEFAULT_CONFIG)
  const [savedKey, setSavedKey] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [onlyOnce, setOnlyOnce] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<{ kind: 'clear' | 'delete'; mediaId?: string; title?: string } | null>(null)

  const applyStatus = (data: any, resetForm: boolean) => {
    const d = data && typeof data === 'object' ? data : {}
    setStatus(d)
    if (resetForm) {
      const next = normalizeConfig(d.settings)
      setConfig(next)
      setSavedKey(JSON.stringify(next))
      setOnlyOnce(false)
    }
    setLoaded(true)
  }

  const loadStatus = async (opts?: { silent?: boolean; resetForm?: boolean }) => {
    const silent = Boolean(opts?.silent)
    if (!silent) setBusy('load')
    try {
      const res = await api.get(`${base}/status`)
      if (res?.success === false) throw new Error(res?.message || '加载失败')
      applyStatus(res?.data, opts?.resetForm !== false)
      return true
    } catch (err: any) {
      if (!silent) toast.error('加载失败', err?.message || String(err))
      return false
    } finally {
      if (!silent) setBusy(null)
    }
  }

  useEffect(() => {
    void loadStatus({ resetForm: true })
  }, [])

  const running = Boolean(status?.running)
  useEffect(() => {
    if (!running) return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | null = null

    const poll = async () => {
      try {
        const res = await api.get(`${base}/status`)
        if (cancelled) return
        const d = res?.data
        if (d) {
          setStatus(d)
          if (!d.running) {
            toast.success('同步完成', d.last_run?.message || '')
            await loadStatus({ silent: true, resetForm: false })
            return
          }
        }
      } catch {
        // 轮询失败时静默等待下一次
      }
      if (!cancelled) {
        timer = setTimeout(() => {
          void poll()
        }, 2000)
      }
    }

    timer = setTimeout(() => {
      void poll()
    }, 2000)
    return () => {
      cancelled = true
      if (timer) clearTimeout(timer)
    }
  }, [running])

  const history: any[] = Array.isArray(status?.history) ? status.history : []
  const stats = status?.stats || {}
  const lastRun = status?.last_run || null
  const dirty = loaded && (onlyOnce || JSON.stringify(config) !== savedKey)

  const discard = () => {
    try {
      setConfig(normalizeConfig(JSON.parse(savedKey || '{}')))
    } catch {
      setConfig(normalizeConfig(status?.settings))
    }
    setOnlyOnce(false)
  }

  const save = async () => {
    if (!loaded) {
      toast.error('暂不能保存', '配置尚未加载完成')
      return
    }
    setBusy('save')
    try {
      const payload = { ...config, onlyonce: onlyOnce }
      const res = await api.post(`${base}/settings`, payload)
      if (res?.success === false) throw new Error(res?.message || '保存失败')
      const next = normalizeConfig(res?.data?.settings || payload)
      setConfig(next)
      setSavedKey(JSON.stringify(next))
      setOnlyOnce(false)
      toast.success(res?.message || '配置已保存')
      await loadStatus({ silent: true, resetForm: true })
    } catch (err: any) {
      toast.error('保存失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const runNow = async () => {
    if (running) {
      toast.info('同步进行中', '请等待当前同步完成')
      return
    }
    setBusy('run')
    try {
      const res = await api.post(`${base}/run`, {})
      if (res?.success === false) throw new Error(res?.message || '触发同步失败')
      const started = Boolean(res?.data?.started)
      toast.success(started ? '已开始同步' : '已有同步任务运行中')
      await loadStatus({ silent: true, resetForm: false })
    } catch (err: any) {
      toast.error('触发同步失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const doConfirm = async () => {
    if (!confirm) return
    const kind = confirm.kind
    setBusy(kind)
    try {
      if (kind === 'clear') {
        const res = await api.delete(`${base}/history`)
        if (res?.success === false) throw new Error(res?.message || '清空失败')
        toast.success('已清空历史记录')
      } else if (confirm.mediaId) {
        const res = await api.post(`${base}/history/delete`, { media_source: 'douban', media_id: confirm.mediaId })
        if (res?.success === false) throw new Error(res?.message || '删除失败')
        toast.success('已删除历史记录')
      }
      setConfirm(null)
      await loadStatus({ silent: true, resetForm: false })
    } catch (err: any) {
      toast.error(kind === 'clear' ? '清空失败' : '删除失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const viewOptions = useMemo(
    () => [
      { value: 'overview' as const, label: '同步概览' },
      { value: 'history' as const, label: '同步历史', badge: history.length || undefined },
    ],
    [history.length],
  )

  const runCells = lastRun
    ? [
        ['用户', lastRun.users],
        ['扫描条目', lastRun.scanned],
        ['跳过过期', lastRun.skipped_old],
        ['历史去重', lastRun.skipped_known],
        ['新增订阅', lastRun.subscribed],
        ['媒体库已有', lastRun.exists],
        ['订阅已存在', lastRun.sub_exists],
        ['未识别', lastRun.unrecognized],
        ['错误', lastRun.errors],
        ['耗时', fmtDuration(lastRun.duration_ms)],
      ]
    : []

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={view}
          onValueChange={(v: 'overview' | 'history') => setView(v)}
          options={viewOptions}
          size="sm"
          roleMode="tab"
          ariaLabel="豆瓣想看视图切换"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button size="sm" variant="secondary" loading={busy === 'run'} disabled={running} onClick={() => void runNow()}>
            <Play className="h-3.5 w-3.5" />
            立即同步
          </Button>
          <Button size="sm" variant="ghost" loading={busy === 'load'} onClick={() => void loadStatus({ resetForm: !dirty })}>
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </Button>
        </div>
      </div>

      {running && <InlineNote tone="info">正在同步豆瓣「想看」列表，完成后会自动刷新本页报告。</InlineNote>}
      {loaded && !config.enabled && (
        <InlineNote tone="warn">插件当前未启用，Cron 自动同步不会运行；勾选「启用插件」并保存后生效。</InlineNote>
      )}

      {!loaded ? (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">正在加载豆瓣想看配置…</div>
        </Surface>
      ) : (
        <>
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            <MetricTile
              label="历史记录"
              value={stats.history_total ?? history.length}
              hint="已处理的豆瓣条目"
              icon={<Clock className="h-4 w-4" />}
            />
            <MetricTile
              label="已添加订阅"
              value={stats.subscribed ?? 0}
              hint="累计新增订阅"
              tone="ok"
              icon={<CheckCircle2 className="h-4 w-4" />}
            />
            <MetricTile
              label="媒体库已有"
              value={stats.exists ?? 0}
              hint="已入库跳过"
              icon={<Film className="h-4 w-4" />}
            />
            <MetricTile
              label="订阅已存在"
              value={stats.sub_exists ?? 0}
              hint="重复订阅跳过"
              icon={<Users className="h-4 w-4" />}
            />
          </div>

          {view === 'overview' && (
            <div className="space-y-4">
              <Surface padding="md" className="space-y-4">
                <SectionHeader
                  title="同步配置"
                  description="填写豆瓣用户 ID，抓取其「想看」列表并添加到 Neo 订阅。"
                  actions={
                    <Badge tone={config.enabled ? 'ok' : 'neutral'}>{config.enabled ? '自动同步中' : '自动同步已关闭'}</Badge>
                  }
                />

                <div className="space-y-2">
                  <SettingRow
                    title="启用插件"
                    description="按 Cron 计划自动抓取并添加订阅；关闭后仅可手动立即同步"
                    control={
                      <Switch checked={config.enabled} onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, enabled: v }))} />
                    }
                  />
                  <SettingRow
                    title="发送同步通知"
                    description="新增订阅时发送站点通知，并在通知中列出本次新增条目"
                    control={
                      <Switch checked={config.notify} onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, notify: v }))} />
                    }
                  />
                  <SettingRow
                    title="通过宿主代理访问豆瓣"
                    description="豆瓣 RSS 直连失败时可开启，使用宿主配置的代理"
                    control={
                      <Switch
                        checked={config.use_proxy}
                        onCheckedChange={(v: boolean) => setConfig(p => ({ ...p, use_proxy: v }))}
                      />
                    }
                  />
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <div>
                    <Label>执行周期（Cron）</Label>
                    <Input
                      value={config.cron}
                      onChange={(e: any) => setConfig(p => ({ ...p, cron: e.target.value }))}
                      placeholder="*/30 * * * *"
                      className="font-mono text-xs"
                    />
                    <div className="mt-1 text-xs text-[var(--fg-muted)]">5 段 Cron（分 时 日 月 周），留空用默认值</div>
                  </div>
                  <div>
                    <Label>同步天数</Label>
                    <NumberInput
                      min={1}
                      max={3650}
                      step={1}
                      unit="天"
                      value={config.days}
                      onValueChange={(v: number) => setConfig(p => ({ ...p, days: Math.max(1, Math.min(3650, Math.floor(Number(v) || 7))) }))}
                    />
                    <div className="mt-1 text-xs text-[var(--fg-muted)]">只处理最近 N 天内加入的「想看」（最小 1 天，默认 7）</div>
                  </div>
                </div>

                <div>
                  <Label>豆瓣用户 ID</Label>
                  <textarea
                    value={config.users}
                    onChange={(e: any) => setConfig(p => ({ ...p, users: e.target.value }))}
                    placeholder="填写豆瓣ID"
                    spellCheck={false}
                    rows={3}
                    className="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--field-bg)] px-3 py-2 text-xs text-[var(--fg-primary)] outline-none focus:border-[var(--accent-primary)]"
                  />
                  <div className="mt-1 text-xs text-[var(--fg-muted)]">支持英文/中文逗号、分号、空格或换行分隔多个用户 ID</div>
                </div>

                <Well padding="sm" className="space-y-2">
                  <SettingRow
                    title="保存后立即运行一次"
                    description="仅本次保存生效，不会持久化到配置"
                    control={<Switch checked={onlyOnce} onCheckedChange={setOnlyOnce} />}
                  />
                </Well>

                <InlineNote tone="info">
                  本插件只负责抓取「想看」并添加订阅；添加成功后由 MoviePilot-Neo 订阅任务自动搜索与下载。
                </InlineNote>
              </Surface>

              <Surface padding="md" className="space-y-3">
                <SectionHeader
                  title="最近一次运行"
                  description={
                    lastRun?.finished_at
                      ? `完成于 ${fmtTime(lastRun.finished_at)} · ${lastRun.message || ''}`
                      : '尚无运行记录'
                  }
                />
                {!lastRun ? (
                  <EmptyState
                    icon={<Clock className="h-6 w-6" />}
                    title="还没有运行记录"
                    description="点击右上角「立即同步」开始抓取豆瓣「想看」列表。"
                  />
                ) : (
                  <>
                    <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-2">
                      {runCells.map(([k, v]) => (
                        <div key={String(k)} className="mp-well rounded-[10px] px-3 py-2">
                          <div className="text-[11px] text-[var(--fg-muted)]">{k}</div>
                          <div className="mt-0.5 text-[15px] font-semibold tabular-nums text-[var(--fg-primary)]">
                            {v == null ? '—' : String(v)}
                          </div>
                        </div>
                      ))}
                    </div>
                    {Array.isArray(lastRun.added_titles) && lastRun.added_titles.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-xs text-[var(--fg-muted)]">本次新增：</span>
                        {lastRun.added_titles.map((t: string, i: number) => (
                          <Badge key={`${t}-${i}`} tone="ok">
                            {t}
                          </Badge>
                        ))}
                      </div>
                    )}
                    {Array.isArray(lastRun.user_reports) && lastRun.user_reports.length > 0 && (
                      <div className="space-y-1">
                        {lastRun.user_reports.map((r: any) => (
                          <div key={r.user_id} className="text-xs text-[var(--fg-muted)]">
                            用户 {r.user_id} · 抓取 {r.fetched ?? 0} · 新增 {r.subscribed ?? 0} · 已有 {r.exists ?? 0} · 重复{' '}
                            {r.sub_exists ?? 0} · 未识别 {r.unrecognized ?? 0}
                            {r.message ? ` · ${r.message}` : ''}
                          </div>
                        ))}
                      </div>
                    )}
                  </>
                )}
              </Surface>
            </div>
          )}

          {view === 'history' && (
            <Surface padding="none" className="overflow-hidden">
              <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
                <SectionHeader
                  title="同步历史"
                  description={history.length > 0 ? `共 ${history.length} 条，用于避免重复订阅` : '暂无同步历史'}
                  actions={
                    history.length > 0 ? (
                      <Button
                        size="sm"
                        variant="danger"
                        loading={busy === 'clear'}
                        onClick={() => setConfirm({ kind: 'clear' })}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                        清空历史
                      </Button>
                    ) : undefined
                  }
                />
              </div>
              {history.length === 0 ? (
                <EmptyState
                  icon={<Film className="h-6 w-6" />}
                  title="暂无同步历史"
                  description="成功处理过的豆瓣「想看」条目会记录在这里，用于避免重复订阅。"
                />
              ) : (
                <div className="divide-y divide-[var(--border-subtle)]">
                  {history.map((h: any, i: number) => (
                    <div key={`${h.media_id}-${i}`} className="px-4 py-3 flex items-start justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-[13px] font-medium text-[var(--fg-primary)] truncate">
                            {h.title || h.media_id}
                          </span>
                          <Badge tone={ACTION_TONE[h.action] || 'neutral'}>
                            {ACTION_LABEL[h.action] || h.action || '已处理'}
                          </Badge>
                        </div>
                        <div className="mt-0.5 text-xs text-[var(--fg-muted)]">
                          {[h.type, h.year, h.time, h.user_id ? `用户 ${h.user_id}` : '', h.tmdbid ? `TMDB ${h.tmdbid}` : '']
                            .filter(Boolean)
                            .join(' · ')}
                        </div>
                        {h.message && h.message !== ACTION_LABEL[h.action] && (
                          <div className="mt-0.5 text-xs text-[var(--fg-muted)] truncate">{h.message}</div>
                        )}
                      </div>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        title="删除这条历史"
                        aria-label="删除这条历史"
                        onClick={() => setConfirm({ kind: 'delete', mediaId: h.media_id, title: h.title || h.media_id })}
                      >
                        <Trash2 className="h-3.5 w-3.5 text-[var(--status-err)]" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </Surface>
          )}

          <UnsavedChangesBar
            visible={dirty}
            saving={busy === 'save'}
            saveText="保存配置"
            discardText="放弃修改"
            onSave={() => void save()}
            onDiscard={discard}
          />

          <Confirm
            open={Boolean(confirm)}
            onOpenChange={(next: boolean) => {
              if (!next && (busy === 'clear' || busy === 'delete')) return
              if (!next) setConfirm(null)
            }}
            title={confirm?.kind === 'clear' ? '确认清空同步历史' : '确认删除历史记录'}
            description={
              confirm?.kind === 'clear'
                ? '清空后已处理过的条目会在下次同步时重新检查（已存在的订阅仍会被跳过）。'
                : `确定删除豆瓣条目「${confirm?.title || confirm?.mediaId || ''}」的同步历史？删除后下次同步会重新检查该条目。`
            }
            confirmText={confirm?.kind === 'clear' ? '确认清空' : '确认删除'}
            loading={busy === 'clear' || busy === 'delete'}
            onConfirm={() => void doConfirm()}
          />
        </>
      )}
    </div>
  )
}
