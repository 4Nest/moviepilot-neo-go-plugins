import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId?: string
  sdk: any
}

interface UIOption {
  label: string
  value: string
}

interface UIField {
  key: string
  label: string
  type: string
  default?: any
  help?: string
  options?: UIOption[]
  min?: number
}

interface UISection {
  id: string
  title: string
  description?: string
  fields?: UIField[]
}

interface UITab {
  id: string
  label: string
  sections?: UISection[]
}

interface UISchema {
  tabs?: UITab[]
}

type PanelView = 'overview' | 'config' | 'maintenance'

const DEFAULT_PLUGIN_ID = 'SubscribeAssistantEnhanced'

const GUARD_LABELS: Record<string, string> = {
  off: '关闭',
  strict: '严格',
  balanced: '平衡',
  loose: '宽松',
}

const RECOGNITION_LABELS: Record<string, string> = {
  off: '关闭',
  audit: '审计',
  loose: '宽松',
  balanced: '平衡',
  strict: '严格',
}

const BEST_VERSION_LABELS: Record<string, string> = {
  no: '关闭',
  all: '全部',
  movie: '电影',
  tv: '剧集',
  tv_episode: '剧集（分集下载）',
}

function normalizedConfig(raw: any): Record<string, any> {
  const out: Record<string, any> = {}
  if (raw && typeof raw === 'object') {
    for (const key of Object.keys(raw)) {
      out[key] = Array.isArray(raw[key]) ? [...raw[key]] : raw[key]
    }
  }
  return out
}

function labelFor(map: Record<string, string>, value: any, fallback = '未设置'): string {
  const key = String(value ?? '')
  return map[key] || (key || fallback)
}

function toneFor(enabled: boolean, tone = 'ok'): string {
  return enabled ? tone : 'neutral'
}

export default function SubscribeAssistantPanel({
  pluginId = DEFAULT_PLUGIN_ID,
  sdk,
}: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    Button,
    Badge,
    Input,
    NumberInput,
    Select,
    Textarea,
    Switch,
    InlineNote,
    SegmentedControl,
    SectionHeader,
    MetricTile,
    Well,
    SettingRow,
    ChoiceChip,
    UnsavedChangesBar,
    ConfirmDialog,
    DangerConfirmDialog,
  } = ui

  const { RefreshCw, Play, Download, Trash2 } = lucide

  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [view, setView] = useState<PanelView>('overview')
  const [schema, setSchema] = useState<UISchema | null>(null)
  const [sectionId, setSectionId] = useState('')
  const [config, setConfig] = useState<Record<string, any>>({})
  const [savedConfig, setSavedConfig] = useState<Record<string, any>>({})
  const [summary, setSummary] = useState<any | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [confirmReset, setConfirmReset] = useState(false)
  const [confirmResetOnSave, setConfirmResetOnSave] = useState(false)
  const [confirmRefresh, setConfirmRefresh] = useState(false)

  const refreshSummary = async () => {
    try {
      const res = await api.get(`${base}/summary`)
      if (res?.data) setSummary(res.data)
    } catch {
      // 概览轮询失败时保留上一次数据，避免页面闪空。
    }
  }

  const load = async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const [configRes, schemaRes, summaryRes] = await Promise.all([
        api.get(`${base}/config`),
        api.get(`${base}/schema`),
        api.get(`${base}/summary`),
      ])
      const nextConfig = normalizedConfig(configRes?.data)
      setConfig(nextConfig)
      setSavedConfig(nextConfig)

      const nextSchema: UISchema | null = schemaRes?.data || null
      setSchema(nextSchema)
      if (nextSchema?.tabs?.length) {
        setSectionId(prev =>
          nextSchema.tabs?.some(tab => tab.id === prev) ? prev : nextSchema.tabs?.[0]?.id || '',
        )
      }
      setSummary(summaryRes?.data || {})
      setError(null)
    } catch (err: any) {
      if (!silent) {
        const message = err?.message || '加载订阅助手数据失败'
        setError(message)
        toast.error(message)
      }
    } finally {
      if (!silent) setLoading(false)
    }
  }

  useEffect(() => {
    void load(false)
  }, [])

  useEffect(() => {
    if (view !== 'overview') return
    const timer = window.setInterval(() => {
      void refreshSummary()
    }, 15000)
    return () => window.clearInterval(timer)
  }, [view])

  const currentTab = useMemo(() => {
    const tabs = schema?.tabs || []
    return tabs.find(tab => tab.id === sectionId) || tabs[0] || null
  }, [schema, sectionId])

  const dirtyCount = useMemo(() => {
    const keys = new Set([...Object.keys(config), ...Object.keys(savedConfig)])
    let count = 0
    for (const key of keys) {
      if (JSON.stringify(config[key]) !== JSON.stringify(savedConfig[key])) count += 1
    }
    return count
  }, [config, savedConfig])

  const isDirty = dirtyCount > 0

  const updateField = (key: string, value: any) => {
    setConfig(prev => ({ ...prev, [key]: value }))
  }

  const toggleMulti = (field: UIField, value: string) => {
    const current = Array.isArray(config[field.key]) ? config[field.key].map((item: any) => String(item)) : []
    const selected = new Set<string>(current)
    if (selected.has(value)) selected.delete(value)
    else selected.add(value)
    const options = field.options || []
    const ordered = options.map(option => option.value).filter(item => selected.has(item))
    const known = new Set(options.map(option => option.value))
    const extras = current.filter(item => !known.has(item) && selected.has(item))
    updateField(field.key, [...ordered, ...extras])
  }

  const saveConfig = async () => {
    if (busy) return
    setBusy('save')
    try {
      const res = await api.post(`${base}/save`, config)
      if (res?.success === false) {
        toast.error(res?.message || '保存配置失败')
        return
      }
      const nextConfig = normalizedConfig({ ...config, ...(res?.data || {}) })
      for (const key of ['onlyonce', 'reset_task', 'backfill_best_version_now']) {
        if (Object.prototype.hasOwnProperty.call(nextConfig, key)) nextConfig[key] = false
      }
      setConfig(nextConfig)
      setSavedConfig(nextConfig)
      toast.success(res?.message || '配置已保存')
      window.setTimeout(() => {
        void refreshSummary()
      }, 600)
    } catch (err: any) {
      toast.error(err?.message || '保存配置失败')
    } finally {
      setBusy(null)
    }
  }

  const requestSave = () => {
    if (Boolean(config.reset_task) && !Boolean(savedConfig.reset_task)) {
      setConfirmResetOnSave(true)
      return
    }
    void saveConfig()
  }

  const requestRefresh = () => {
    if (isDirty) {
      setConfirmRefresh(true)
      return
    }
    void load(false)
  }

  const runAction = async (name: string, successText: string) => {
    if (busy) return
    setBusy(name)
    try {
      const res = await api.post(`${base}/${name}`, {})
      if (res?.success === false) {
        toast.error(res?.message || '操作失败')
        return
      }
      toast.success(res?.message || successText)
      window.setTimeout(() => {
        void refreshSummary()
      }, name === 'reset' ? 300 : 1200)
    } catch (err: any) {
      toast.error(err?.message || '操作失败')
    } finally {
      setBusy(null)
    }
  }

  const renderField = (field: UIField) => {
    const rawValue = config[field.key] ?? field.default

    if (field.type === 'boolean') {
      return (
        <SettingRow
          key={field.key}
          title={field.label}
          description={field.help}
          control={
            <Switch
              aria-label={field.label}
              checked={Boolean(rawValue)}
              onCheckedChange={(checked: boolean) => updateField(field.key, checked)}
            />
          }
        />
      )
    }

    if (field.type === 'number') {
      return (
        <SettingRow
          key={field.key}
          title={field.label}
          description={field.help}
          control={
            <div className="w-36">
              <NumberInput
                aria-label={field.label}
                value={Number.isFinite(Number(rawValue)) ? Number(rawValue) : 0}
                onValueChange={(value: number) => updateField(field.key, value)}
                min={typeof field.min === 'number' ? field.min : 0}
                step={field.key === 'cadence_multiplier' ? 0.05 : 1}
                size="sm"
                controls="none"
              />
            </div>
          }
        />
      )
    }

    if (field.type === 'select') {
      return (
        <SettingRow
          key={field.key}
          title={field.label}
          description={field.help}
          control={
            <div className="w-48">
              <Select
                aria-label={field.label}
                value={rawValue == null ? '' : String(rawValue)}
                onValueChange={(value: string) => updateField(field.key, value)}
                options={field.options || []}
                size="sm"
              />
            </div>
          }
        />
      )
    }

    if (field.type === 'multiselect') {
      const selected = new Set(
        Array.isArray(rawValue) ? rawValue.map((item: any) => String(item)) : [],
      )
      return (
        <Well key={field.key} padding="sm" className="space-y-2">
          <div>
            <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{field.label}</div>
            {field.help && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{field.help}</div>}
          </div>
          <div className="flex flex-wrap gap-2">
            {(field.options || []).map(option => (
              <ChoiceChip
                key={option.value}
                size="sm"
                selected={selected.has(option.value)}
                onClick={() => toggleMulti(field, option.value)}
              >
                {option.label}
              </ChoiceChip>
            ))}
          </div>
        </Well>
      )
    }

    if (field.type === 'textarea') {
      return (
        <Well key={field.key} padding="sm" className="space-y-2">
          <div>
            <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{field.label}</div>
            {field.help && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{field.help}</div>}
          </div>
          <Textarea
            aria-label={field.label}
            rows={field.key === 'recognition_guard_custom_config' ? 6 : 4}
            value={rawValue == null ? '' : String(rawValue)}
            onChange={(event: any) => updateField(field.key, event.target.value)}
            className="font-mono"
          />
        </Well>
      )
    }

    return (
      <Well key={field.key} padding="sm" className="space-y-2">
        <div>
          <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{field.label}</div>
          {field.help && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{field.help}</div>}
        </div>
        <Input
          aria-label={field.label}
          value={rawValue == null ? '' : String(rawValue)}
          placeholder={field.type === 'cron' ? '分 时 日 月 周' : ''}
          onChange={(event: any) => updateField(field.key, event.target.value)}
          className={field.type === 'cron' ? 'font-mono' : ''}
        />
      </Well>
    )
  }

  const enabled = Boolean(summary ? summary.enabled : config.enabled)
  const notifyEnabled = Boolean(summary ? summary.notify : config.notify)
  const pendingCount = Number(summary?.pending_count) || 0
  const pausedCount = Number(summary?.paused_count) || 0
  const downloadPendingCount = Number(summary?.download_pending_count) || 0
  const snapshotCount = Number(summary?.snapshot_count) || 0
  const auditCount = Number(summary?.recognition_audit_count) || 0
  const guardMode = String(summary?.completion_guard_mode ?? config.completion_guard_mode ?? '')
  const recognitionMode = String(summary?.recognition_guard_mode ?? config.recognition_guard_mode ?? '')
  const bestVersionType = String(summary?.best_version_type ?? config.best_version_type ?? '')
  const verifyEnabled = Boolean(summary?.verify_enabled ?? config.verify_enabled)
  const siteProbeEnabled = Boolean(summary?.site_total_probe_enabled ?? config.site_total_probe_enabled)

  const strategyRows = [
    {
      label: '插件总开关',
      value: enabled ? '已启用' : '已停用',
      tone: enabled ? 'ok' : 'warn',
    },
    {
      label: '完结守卫',
      value: labelFor(GUARD_LABELS, guardMode),
      tone: guardMode && guardMode !== 'off' ? 'ok' : 'neutral',
    },
    {
      label: '识别增强',
      value: labelFor(RECOGNITION_LABELS, recognitionMode),
      tone: recognitionMode && recognitionMode !== 'off' ? 'info' : 'neutral',
    },
    {
      label: '洗版',
      value: labelFor(BEST_VERSION_LABELS, bestVersionType),
      tone: bestVersionType && bestVersionType !== 'no' ? 'ok' : 'neutral',
    },
    {
      label: '自动纠错',
      value: verifyEnabled ? '开启' : '关闭',
      tone: toneFor(verifyEnabled, 'ok'),
    },
    {
      label: '站点集数探测',
      value: siteProbeEnabled ? '开启' : '关闭',
      tone: toneFor(siteProbeEnabled, 'ok'),
    },
    {
      label: '通知',
      value: notifyEnabled ? '开启' : '关闭',
      tone: toneFor(notifyEnabled, 'info'),
    },
    {
      label: '识别审计记录',
      value: `${auditCount} 条`,
      tone: auditCount > 0 ? 'info' : 'neutral',
    },
  ]

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <SegmentedControl
            options={[
              { value: 'overview', label: '概览' },
              { value: 'config', label: '配置' },
              { value: 'maintenance', label: '维护' },
            ]}
            value={view}
            onValueChange={(value: PanelView) => setView(value)}
            size="sm"
          />
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="secondary" loading={loading} onClick={requestRefresh}>
            <RefreshCw className="h-3.5 w-3.5" /> 刷新
          </Button>
          {view === 'overview' && (
            <Button
              size="sm"
              variant="primary"
              loading={busy === 'run'}
              disabled={busy !== null}
              onClick={() => void runAction('run', '已开始全量巡检')}
            >
              <Play className="h-3.5 w-3.5" /> 立即巡检
            </Button>
          )}
        </div>
      </div>

      {error && <InlineNote tone="err">{error}</InlineNote>}

      {view === 'overview' && !summary && (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">正在加载插件运行概览…</div>
        </Surface>
      )}

      {view === 'overview' && summary && (
        <>
          {!enabled && (
            <InlineNote tone="warn">插件当前已停用，自动任务、事件与 Hook 不会执行；可在「配置」中开启。</InlineNote>
          )}
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            <MetricTile
              label="待定订阅"
              value={pendingCount}
              hint="待定来源或 P 状态"
              tone={pendingCount > 0 ? 'warn' : 'neutral'}
            />
            <MetricTile
              label="暂停订阅"
              value={pausedCount}
              hint="当前处于暂停状态"
              tone={pausedCount > 0 ? 'info' : 'neutral'}
            />
            <MetricTile
              label="下载待定"
              value={downloadPendingCount}
              hint="等待下载或整理"
              tone={downloadPendingCount > 0 ? 'accent' : 'neutral'}
            />
            <MetricTile
              label="完成快照"
              value={snapshotCount}
              hint="用于自动纠错复查"
              tone={snapshotCount > 0 ? 'ok' : 'neutral'}
            />
          </div>
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="当前策略"
              description="展示插件已生效的关键守护、识别与洗版策略。"
            />
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              {strategyRows.map(row => (
                <Well key={row.label} padding="sm" className="flex items-center justify-between gap-3">
                  <span className="min-w-0 text-xs text-[var(--fg-secondary)]">{row.label}</span>
                  <Badge tone={row.tone}>{row.value}</Badge>
                </Well>
              ))}
            </div>
          </Surface>
        </>
      )}

      {view === 'config' && !schema && (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">
            {loading ? '正在加载配置结构…' : '尚未读取到配置结构，请点击刷新重试。'}
          </div>
        </Surface>
      )}

      {view === 'config' && schema && currentTab && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title={currentTab.sections?.[0]?.title || currentTab.label}
            description={currentTab.sections?.[0]?.description}
            actions={
              <div className="w-44">
                <Select
                  aria-label="配置分组"
                  value={currentTab.id}
                  onValueChange={(value: string) => setSectionId(value)}
                  options={(schema.tabs || []).map(tab => ({ label: tab.label, value: tab.id }))}
                  size="sm"
                />
              </div>
            }
          />
          {(currentTab.sections || []).map(section => (
            <div key={section.id} className="space-y-2">
              {(section.fields || []).map(field => renderField(field))}
            </div>
          ))}
        </Surface>
      )}

      {view === 'config' && schema && !currentTab && (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">配置结构为空，请刷新重试。</div>
        </Surface>
      )}

      {view === 'maintenance' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="维护操作"
            description="立即触发巡检、回填或重置插件持有的数据。"
          />
          <SettingRow
            title="立即全量巡检"
            description="执行元数据检查、下载检查、自动纠错与通用巡检，不会修改订阅配置。"
            control={
              <Button
                size="sm"
                variant="primary"
                loading={busy === 'run'}
                disabled={busy !== null}
                onClick={() => void runAction('run', '已开始全量巡检')}
              >
                <Play className="h-3.5 w-3.5" /> 立即巡检
              </Button>
            }
          />
          <SettingRow
            title="扫描并回填洗版订阅"
            description="扫描现有洗版订阅，按已入库的集数回填洗版下载事实。"
            control={
              <Button
                size="sm"
                variant="secondary"
                loading={busy === 'backfill'}
                disabled={busy !== null}
                onClick={() => void runAction('backfill', '已开始扫描并回填洗版订阅')}
              >
                <Download className="h-3.5 w-3.5" /> 开始回填
              </Button>
            }
          />
          <SettingRow
            title="重置插件数据"
            description="恢复由插件接管状态的订阅，并清空插件任务数据；需要二次确认。"
            control={
              <Button
                size="sm"
                variant="danger"
                loading={busy === 'reset'}
                disabled={busy !== null}
                onClick={() => setConfirmReset(true)}
              >
                <Trash2 className="h-3.5 w-3.5" /> 重置数据
              </Button>
            }
          />
          <InlineNote tone="info">
            重置会清空待定与暂停记录、下载待定、删除指纹、完成快照、审计记录与站点证据。请确认后再执行。
          </InlineNote>
        </Surface>
      )}

      <UnsavedChangesBar
        visible={isDirty}
        count={dirtyCount}
        saving={busy === 'save'}
        onSave={requestSave}
        onDiscard={() => setConfig(savedConfig)}
      />

      <DangerConfirmDialog
        open={confirmReset}
        onOpenChange={setConfirmReset}
        title="确认重置插件数据？"
        description="将先恢复由插件接管状态的订阅，然后清空插件自身持有的全部任务数据。"
        impacts={[
          '待定、暂停与下载待定记录将被清空',
          '删除指纹、完成快照、识别审计记录与站点证据将被清空',
          '需要重新运行巡检才会重新建立站点证据与快照',
        ]}
        confirmText="确认重置"
        loading={busy === 'reset'}
        onConfirm={() => {
          void runAction('reset', '已重置插件数据')
          setConfirmReset(false)
        }}
      />

      <ConfirmDialog
        open={confirmResetOnSave}
        onOpenChange={setConfirmResetOnSave}
        title="确认重置并保存配置？"
        description="当前配置中的「重置数据」已开启。保存后会恢复插件接管状态的订阅，并清空插件任务数据。"
        confirmText="重置并保存"
        tone="danger"
        loading={busy === 'save'}
        onConfirm={() => {
          setConfirmResetOnSave(false)
          void saveConfig()
        }}
      />

      <ConfirmDialog
        open={confirmRefresh}
        onOpenChange={setConfirmRefresh}
        title="放弃未保存的更改并刷新？"
        description="刷新会重新读取插件配置与运行概览，当前尚未保存的修改将丢失。"
        confirmText="放弃并刷新"
        tone="danger"
        loading={loading}
        onConfirm={() => {
          setConfirmRefresh(false)
          void load(false)
        }}
      />
    </div>
  )
}
