import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

interface BotConfig {
  id: string
  name: string
  enabled: boolean
  webhook_url: string
  secret?: string
  has_secret?: boolean
  clear_secret?: boolean
  msg_format: 'interactive' | 'post' | 'text'
  card_template: string
  switches: string[]
  event_types: string[]
  include_regex?: string
  exclude_regex?: string
  at_all: boolean
  at_user_ids?: string
  keyword_hint?: string
  show_link_btn: boolean
  remark?: string
}

interface PluginConfig {
  enabled: boolean
  web_base_url: string
  time_range: string
  intercept_web_subscribe: boolean
  dedup_window_sec: number
  timeout_sec: number
  max_retries: number
  bots: BotConfig[]
}

interface DeliveryRecord {
  id: string
  time: string
  bot_id: string
  bot_name: string
  event_type: string
  mtype?: string
  msg_format: string
  title: string
  text?: string
  kind: string
  success: boolean
  err_msg?: string
  latency_ms: number
}

interface MediaRequestRecord {
  id: string
  status: 'pending' | 'approved' | 'rejected'
  title: string
  year?: string
  media_type: string
  season?: number
  requester_name: string
  created_at: string
  reviewed_by?: string
  subscribe_id?: number
}

interface SimulationMatch {
  bot_id: string
  bot_name: string
  matched: boolean
  reason: string
  msg_format: string
  template: string
}

interface SimulationResult {
  event_type: string
  mtype?: string
  in_time_range: boolean
  matched_count: number
  results: SimulationMatch[]
}

const ALL_SWITCHES = [
  '全部',
  '资源下载',
  '整理入库',
  '订阅',
  '站点',
  '115风控',
  '媒体服务器',
  '系统',
  '求片审批',
]

const FORMAT_OPTIONS = [
  { value: 'interactive', label: '飞书交互卡片（推荐）' },
  { value: 'post', label: '富文本消息 (post)' },
  { value: 'text', label: '纯文本消息 (text)' },
]

const TEMPLATE_OPTIONS = [
  { value: 'auto', label: '按场景自动配色' },
  { value: 'blue', label: '蓝色 (blue)' },
  { value: 'green', label: '绿色 (green)' },
  { value: 'purple', label: '紫色 (purple)' },
  { value: 'indigo', label: '靛青 (indigo)' },
  { value: 'wathet', label: '浅蓝 (wathet)' },
  { value: 'orange', label: '橙色 (orange)' },
  { value: 'red', label: '红色 (red)' },
]

const DEFAULT_CONFIG: PluginConfig = {
  enabled: true,
  web_base_url: '',
  time_range: '',
  intercept_web_subscribe: false,
  dedup_window_sec: 8,
  timeout_sec: 10,
  max_retries: 2,
  bots: [],
}

function maskWebhook(u: string): string {
  const s = String(u || '').trim()
  if (s.length <= 44) return s
  return `${s.slice(0, 36)}...${s.slice(-6)}`
}

function emptyBot(idx: number): BotConfig {
  return {
    id: `feishu-bot-${idx}`,
    name: idx === 1 ? '飞书影视通知群' : `飞书通知群 #${idx}`,
    enabled: true,
    webhook_url: '',
    secret: '',
    has_secret: false,
    clear_secret: false,
    msg_format: 'interactive',
    card_template: 'auto',
    switches: ['全部'],
    event_types: ['notice.message'],
    include_regex: '',
    exclude_regex: '',
    at_all: false,
    at_user_ids: '',
    keyword_hint: '',
    show_link_btn: true,
    remark: '',
  }
}

export default function FeishuWebhookPanel({ pluginId = 'FeishuWebhook', sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide, openLogModal } = sdk
  const {
    Surface,
    SectionHeader,
    SegmentedControl,
    Button,
    Badge,
    StatusDot,
    Input,
    NumberInput,
    Select,
    Textarea,
    Label,
    Switch,
    InlineNote,
    ConfirmDialog,
    EmptyState,
    Skeleton,
  } = ui

  // 兼容旧宿主未导出新原语时的同构安全回退
  const MetricTile =
    ui.MetricTile ||
    (({ label, value, hint, tone = 'neutral', icon, className = '' }: any) => {
      const toneCls: Record<string, string> = {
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
            className={`mt-1.5 text-[20px] font-semibold tracking-[-0.02em] leading-7 tabular-nums truncate ${toneCls[tone] || toneCls.neutral}`}
          >
            {value}
          </div>
          {hint && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4 truncate">{hint}</div>}
        </Surface>
      )
    })

  const Well =
    ui.Well ||
    (({ padding = 'sm', interactive = false, className = '', children, ...rest }: any) => {
      const padCls: Record<string, string> = {
        none: 'p-0',
        xs: 'p-2.5',
        sm: 'p-3',
        md: 'p-4',
        lg: 'p-5',
      }
      return (
        <div className={`${interactive ? 'mp-tile' : 'mp-well'} ${padCls[padding] || 'p-3'} ${className}`} {...rest}>
          {children}
        </div>
      )
    })

  const SettingRow =
    ui.SettingRow ||
    (({ title, description, control, disabled = false, className = '', ...rest }: any) => (
      <div
        className={`mp-well flex items-center justify-between gap-3 px-3.5 py-2.5 min-h-[44px] ${disabled ? 'opacity-60' : ''} ${className}`}
        {...rest}
      >
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
          {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
        </div>
        <div className="shrink-0 flex items-center gap-2">{control}</div>
      </div>
    ))

  const ChoiceChip =
    ui.ChoiceChip ||
    (({ selected = false, size = 'md', className = '', children, ...rest }: any) => (
      <button
        type="button"
        aria-pressed={selected}
        className={`mp-touch-target inline-flex items-center justify-center gap-1.5 rounded-lg border text-xs font-medium whitespace-nowrap transition-colors duration-150 cursor-pointer disabled:pointer-events-none disabled:opacity-50 ${
          size === 'sm' ? 'h-7 px-2.5' : 'h-8 px-3'
        } ${
          selected
            ? 'bg-[var(--accent-soft)] text-[var(--accent-text)] border-[color-mix(in_srgb,var(--accent-primary)_42%,transparent)]'
            : 'bg-[var(--tile-bg)] text-[var(--fg-secondary)] border-transparent hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)]'
        } ${className}`}
        {...rest}
      >
        {children}
      </button>
    ))

  const UnsavedChangesBar =
    ui.UnsavedChangesBar ||
    (({ visible, saving = false, onSave, onDiscard, saveText = '保存配置', discardText = '放弃修改' }: any) => {
      if (!visible) return null
      return (
        <div className="sticky bottom-4 z-[var(--z-dropdown)] mt-4 flex items-center justify-between gap-3 rounded-xl border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3.5 py-2.5">
          <p className="flex items-center gap-2 min-w-0 text-[13px] font-medium text-[var(--fg-primary)]">
            <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--status-warn)]" />
            <span className="truncate">有未保存的更改</span>
          </p>
          <div className="flex items-center gap-2 shrink-0">
            <Button variant="ghost" size="sm" disabled={saving} onClick={onDiscard}>
              {discardText}
            </Button>
            <Button variant="primary" size="sm" loading={saving} onClick={() => void onSave()}>
              {saveText}
            </Button>
          </div>
        </div>
      )
    })

  const {
    CheckCircle2,
    Edit3,
    FlaskConical,
    Play,
    Plus,
    RefreshCw,
    Save,
    ScrollText,
    Trash2,
    X,
    XCircle,
  } = lucide
  // 兼容旧宿主 pluginIconRegistry 未导出 Send 时的安全图标回退，防止渲染 undefined 组件崩溃
  const SendIcon = lucide.Send || lucide.ArrowUpRight || lucide.Play

  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [testingId, setTestingId] = useState<string | null>(null)
  const [secretSentinel, setSecretSentinel] = useState('******')
  const [config, setConfig] = useState<PluginConfig>(DEFAULT_CONFIG)
  const [savedConfig, setSavedConfig] = useState<PluginConfig>(DEFAULT_CONFIG)
  const [history, setHistory] = useState<DeliveryRecord[]>([])
  const [requests, setRequests] = useState<MediaRequestRecord[]>([])
  const [activeTab, setActiveTab] = useState('bots')

  // Bot editor state
  const [editingIdx, setEditingIdx] = useState<number | null>(null)
  const [draftBot, setDraftBot] = useState<BotConfig | null>(null)
  const [deleteBotIdx, setDeleteBotIdx] = useState<number | null>(null)
  const [clearHistOpen, setClearHistOpen] = useState(false)

  // Simulator state
  const [simEvent, setSimEvent] = useState('notice.message')
  const [simMType, setSimMType] = useState('整理入库')
  const [simTitle, setSimTitle] = useState('入库完成：沙丘 (2021)')
  const [simText, setSimText] = useState('类型：电影 · 4K HDR 已整理至媒体库')
  const [simResult, setSimResult] = useState<SimulationResult | null>(null)
  const [simRunning, setSimRunning] = useState(false)

  const loadOverview = async () => {
    setLoading(true)
    try {
      const res: any = await api.get(`${base}/overview`)
      const d = res?.data ?? res ?? {}
      if (d.config) {
        const nextCfg: PluginConfig = {
          ...DEFAULT_CONFIG,
          ...d.config,
          bots: Array.isArray(d.config.bots) ? d.config.bots : [],
        }
        setConfig(nextCfg)
        setSavedConfig(nextCfg)
      }
      if (d.secret_sentinel) setSecretSentinel(String(d.secret_sentinel))
      setHistory(Array.isArray(d.history) ? d.history : [])
      setRequests(Array.isArray(d.requests) ? d.requests : [])
    } catch (e: any) {
      toast.error(e?.message || '加载飞书插件状态失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void loadOverview()
  }, [pluginId])

  const stats = useMemo(() => {
    const activeBots = config.bots.filter(b => b.enabled).length
    const sent = history.filter(h => h.success).length
    const failed = history.filter(h => !h.success).length
    const pendingReqs = requests.filter(r => r.status === 'pending').length
    return { totalBots: config.bots.length, activeBots, sent, failed, pendingReqs }
  }, [config.bots, history, requests])

  const globalDirty = useMemo(() => {
    return (
      Boolean(config.enabled) !== Boolean(savedConfig.enabled) ||
      (config.web_base_url || '') !== (savedConfig.web_base_url || '') ||
      (config.time_range || '') !== (savedConfig.time_range || '') ||
      Boolean(config.intercept_web_subscribe) !== Boolean(savedConfig.intercept_web_subscribe) ||
      Number(config.dedup_window_sec) !== Number(savedConfig.dedup_window_sec) ||
      Number(config.timeout_sec) !== Number(savedConfig.timeout_sec) ||
      Number(config.max_retries) !== Number(savedConfig.max_retries)
    )
  }, [config, savedConfig])

  const persistConfig = async (nextCfg: PluginConfig) => {
    setSaving(true)
    try {
      const payload: PluginConfig = {
        ...nextCfg,
        bots: nextCfg.bots.map(b => ({
          ...b,
          secret: b.clear_secret ? '' : b.secret ? b.secret : b.has_secret ? secretSentinel : '',
          clear_secret: Boolean(b.clear_secret),
        })),
      }
      const res: any = await api.post(`${base}/config`, payload)
      if (res && res.success === false) {
        toast.error(res.message || '保存配置失败')
        return false
      }
      toast.success(res?.message || '配置已保存')
      await loadOverview()
      return true
    } catch (e: any) {
      toast.error(e?.message || '保存配置失败')
      return false
    } finally {
      setSaving(false)
    }
  }

  const discardGlobalChanges = () => {
    setConfig(c => ({
      ...c,
      enabled: savedConfig.enabled,
      web_base_url: savedConfig.web_base_url,
      time_range: savedConfig.time_range,
      intercept_web_subscribe: savedConfig.intercept_web_subscribe,
      dedup_window_sec: savedConfig.dedup_window_sec,
      timeout_sec: savedConfig.timeout_sec,
      max_retries: savedConfig.max_retries,
    }))
  }

  const openNewBot = () => {
    setActiveTab('bots')
    setEditingIdx(-1)
    setDraftBot(emptyBot(config.bots.length + 1))
  }

  const openEditBot = (idx: number) => {
    const b = config.bots[idx]
    setEditingIdx(idx)
    setDraftBot({
      ...b,
      secret: '',
      clear_secret: false,
      switches: Array.isArray(b.switches) && b.switches.length ? [...b.switches] : ['全部'],
      event_types: Array.isArray(b.event_types) && b.event_types.length ? [...b.event_types] : ['notice.message'],
    })
  }

  const toggleDraftSwitch = (sw: string) => {
    if (!draftBot) return
    if (sw === '全部') {
      setDraftBot({ ...draftBot, switches: ['全部'] })
      return
    }
    const cur = (draftBot.switches || []).filter(x => x !== '全部')
    const next = cur.includes(sw) ? cur.filter(x => x !== sw) : [...cur, sw]
    setDraftBot({ ...draftBot, switches: next.length ? next : ['全部'] })
  }

  const commitDraftBot = async () => {
    if (!draftBot) return
    const existing = editingIdx !== null && editingIdx >= 0 ? config.bots[editingIdx] : null
    const wantClear = Boolean(draftBot.clear_secret) && !draftBot.secret
    const keepOldSecret = !wantClear && !draftBot.secret && Boolean(existing?.has_secret)
    const botToSave: BotConfig = {
      ...draftBot,
      secret: wantClear ? '' : keepOldSecret ? secretSentinel : draftBot.secret || '',
      has_secret: wantClear ? false : Boolean(draftBot.secret || keepOldSecret),
      clear_secret: wantClear,
    }
    const nextBots = [...config.bots]
    if (editingIdx !== null && editingIdx >= 0) nextBots[editingIdx] = botToSave
    else nextBots.push(botToSave)
    if (await persistConfig({ ...config, bots: nextBots })) {
      setEditingIdx(null)
      setDraftBot(null)
    }
  }

  const confirmDeleteBot = async () => {
    if (deleteBotIdx === null) return
    const nextBots = config.bots.filter((_, i) => i !== deleteBotIdx)
    setDeleteBotIdx(null)
    await persistConfig({ ...config, bots: nextBots })
  }

  const sendTest = async (opts: { bot_id?: string; bot?: BotConfig }) => {
    const key = opts.bot_id || '__draft__'
    setTestingId(key)
    try {
      const res: any = await api.post(`${base}/test`, opts)
      if (res && res.success === false) {
        toast.error(res.message || '发送测试失败')
      } else {
        toast.success(res?.message || '测试消息已发送')
      }
      await loadOverview()
    } catch (e: any) {
      toast.error(e?.message || '发送测试失败')
    } finally {
      setTestingId(null)
    }
  }

  const runSimulate = async () => {
    setSimRunning(true)
    try {
      const res: any = await api.post(`${base}/simulate`, {
        event_type: simEvent,
        mtype: simMType,
        title: simTitle,
        text: simText,
      })
      if (res?.success === false) {
        toast.error(res.message || '推演失败')
      } else {
        setSimResult(res?.data ?? null)
      }
    } catch (e: any) {
      toast.error(e?.message || '推演失败')
    } finally {
      setSimRunning(false)
    }
  }

  const reviewRequest = async (reqId: string, action: 'approve' | 'reject') => {
    try {
      const res: any = await api.post(`${base}/requests/review`, {
        request_id: reqId,
        action,
      })
      if (res?.success === false) {
        toast.error(res.message || '审批失败')
      } else {
        toast.success(res?.message || '审批已处理')
      }
      await loadOverview()
    } catch (e: any) {
      toast.error(e?.message || '审批失败')
    }
  }

  const clearHistory = async () => {
    try {
      await api.post(`${base}/history/clear`, {})
      toast.success('推送历史已清空')
      setClearHistOpen(false)
      await loadOverview()
    } catch (e: any) {
      toast.error(e?.message || '清空失败')
    }
  }

  const mainNavOptions = useMemo(
    () => [
      { value: 'bots', label: '飞书群 Webhook', badge: stats.totalBots },
      { value: 'global', label: '全局设置' },
      { value: 'requests', label: '求片审批', badge: stats.pendingReqs > 0 ? stats.pendingReqs : undefined },
      { value: 'simulate', label: '规则推演' },
      { value: 'history', label: '推送历史', badge: history.length > 0 ? history.length : undefined },
    ],
    [stats.totalBots, stats.pendingReqs, history.length],
  )

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧唯一 SegmentedControl 主视图切换 + 右侧 ≤2 个高频动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={setActiveTab}
          options={mainNavOptions}
          roleMode="tab"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button
            size="sm"
            variant="secondary"
            disabled={testingId !== null || config.bots.length === 0}
            loading={testingId === '__draft__' && !draftBot}
            onClick={() => void sendTest({})}
          >
            <SendIcon className="h-3.5 w-3.5" />
            发送测试
          </Button>
          <Button size="sm" variant="primary" onClick={openNewBot}>
            <Plus className="h-3.5 w-3.5" />
            新增 Webhook
          </Button>
        </div>
      </div>

      {/* 2. 可选状态提示条（转发停用时提示，常态静默） */}
      {!loading && !config.enabled && (
        <InlineNote tone="warn">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>飞书 Webhook 消息转发当前已停用，开启后将按场景开关自动推送通知。</span>
            <Button
              size="xs"
              variant="secondary"
              onClick={() => setConfig(c => ({ ...c, enabled: true }))}
            >
              立即开启
            </Button>
          </div>
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示） */}
      {activeTab === 'bots' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile label="已配置 Webhook" value={stats.totalBots} tone="neutral" />
          <MetricTile label="启用中" value={stats.activeBots} tone="ok" />
          <MetricTile
            label="待审批求片"
            value={stats.pendingReqs}
            tone={stats.pendingReqs > 0 ? 'warn' : 'neutral'}
          />
          <MetricTile
            label="推送成功 / 失败"
            value={
              <span>
                <span className="text-[var(--status-ok)]">{stats.sent}</span>
                <span className="mx-1 text-[var(--fg-muted)]">/</span>
                <span className="text-[var(--status-err)]">{stats.failed}</span>
              </span>
            }
            tone="neutral"
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {activeTab === 'bots' && (
        <div className="space-y-4">
          {draftBot && (
            <Surface padding="md" className="space-y-4">
              <SectionHeader
                title={editingIdx === -1 ? '新增飞书群 Webhook 机器人' : `编辑机器人：${draftBot.name}`}
                description="纯飞书群自定义 Webhook（无需 App ID），支持签名校验与场景独立分流"
                actions={
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label="关闭编辑"
                    onClick={() => {
                      setEditingIdx(null)
                      setDraftBot(null)
                    }}
                  >
                    <X className="h-3.5 w-3.5" />
                  </Button>
                }
              />

              <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                <div>
                  <Label>机器人名称 *</Label>
                  <Input
                    value={draftBot.name}
                    placeholder="例如：公司影视入库群"
                    onChange={(e: any) => setDraftBot({ ...draftBot, name: e.target.value })}
                  />
                </div>
                <div>
                  <Label>唯一 ID（供工作流/MCP指定）</Label>
                  <Input
                    value={draftBot.id}
                    placeholder="例如：feishu-main"
                    onChange={(e: any) => setDraftBot({ ...draftBot, id: e.target.value })}
                  />
                </div>
                <div className="md:col-span-2">
                  <Label>飞书 Webhook URL *</Label>
                  <Input
                    value={draftBot.webhook_url}
                    placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
                    onChange={(e: any) => setDraftBot({ ...draftBot, webhook_url: e.target.value })}
                  />
                </div>
                <div>
                  <div className="flex items-center justify-between gap-2 mb-1.5">
                    <Label className="mb-0">签名校验密钥 Secret（可选）</Label>
                    {editingIdx !== null && editingIdx >= 0 && config.bots[editingIdx]?.has_secret && !draftBot.secret && (
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() =>
                          setDraftBot({
                            ...draftBot,
                            clear_secret: !draftBot.clear_secret,
                            has_secret: draftBot.clear_secret ? true : false,
                          })
                        }
                      >
                        {draftBot.clear_secret ? '取消清空' : '清空已存密钥'}
                      </Button>
                    )}
                  </div>
                  <Input
                    type="password"
                    value={draftBot.secret || ''}
                    placeholder={
                      draftBot.clear_secret
                        ? '保存后将清空已存密钥（切回无验签模式）'
                        : draftBot.has_secret
                          ? '已保存密钥（留空保持不变，可点右上清空）'
                          : '飞书安全设置中的签名校验密钥'
                    }
                    onChange={(e: any) =>
                      setDraftBot({
                        ...draftBot,
                        secret: e.target.value,
                        clear_secret: e.target.value ? false : draftBot.clear_secret,
                      })
                    }
                  />
                </div>
                <div>
                  <Label>自定义关键词兜底（可选）</Label>
                  <Input
                    value={draftBot.keyword_hint || ''}
                    placeholder="若飞书启用关键词验证，未命中时自动附加"
                    onChange={(e: any) => setDraftBot({ ...draftBot, keyword_hint: e.target.value })}
                  />
                </div>
                <div>
                  <Label>消息格式</Label>
                  <Select
                    value={draftBot.msg_format}
                    options={FORMAT_OPTIONS}
                    onValueChange={(v: string) =>
                      setDraftBot({ ...draftBot, msg_format: v as BotConfig['msg_format'] })
                    }
                  />
                </div>
                <div>
                  <Label>交互卡片顶栏配色</Label>
                  <Select
                    value={draftBot.card_template}
                    options={TEMPLATE_OPTIONS}
                    onValueChange={(v: string) => setDraftBot({ ...draftBot, card_template: v })}
                  />
                </div>

                <Well padding="sm" className="space-y-2 md:col-span-2">
                  <div className="text-xs font-medium text-[var(--fg-secondary)]">
                    通知场景开关（对齐内置通知矩阵）
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {ALL_SWITCHES.map(sw => {
                      const active = (draftBot.switches || []).includes(sw)
                      return (
                        <ChoiceChip
                          key={sw}
                          size="sm"
                          selected={active}
                          onClick={() => toggleDraftSwitch(sw)}
                        >
                          {sw}
                        </ChoiceChip>
                      )
                    })}
                  </div>
                </Well>

                <div>
                  <Label>包含正则（可选，命中才发）</Label>
                  <Input
                    value={draftBot.include_regex || ''}
                    placeholder="例如：入库|订阅|电影"
                    onChange={(e: any) => setDraftBot({ ...draftBot, include_regex: e.target.value })}
                  />
                </div>
                <div>
                  <Label>排除正则（可选，命中忽略）</Label>
                  <Input
                    value={draftBot.exclude_regex || ''}
                    placeholder="例如：心跳|签到"
                    onChange={(e: any) => setDraftBot({ ...draftBot, exclude_regex: e.target.value })}
                  />
                </div>
                <div>
                  <Label>@指定成员 open_id / user_id（逗号分隔）</Label>
                  <Input
                    value={draftBot.at_user_ids || ''}
                    placeholder="ou_xxxxx, ou_yyyyy"
                    onChange={(e: any) => setDraftBot({ ...draftBot, at_user_ids: e.target.value })}
                  />
                </div>
                <div>
                  <Label>备注</Label>
                  <Input
                    value={draftBot.remark || ''}
                    placeholder="用途说明"
                    onChange={(e: any) => setDraftBot({ ...draftBot, remark: e.target.value })}
                  />
                </div>
              </div>

              <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                <SettingRow
                  title="启用该机器人"
                  control={
                    <Switch
                      checked={draftBot.enabled}
                      onCheckedChange={(v: boolean) => setDraftBot({ ...draftBot, enabled: v })}
                    />
                  }
                />
                <SettingRow
                  title="卡片显示跳转按钮"
                  control={
                    <Switch
                      checked={draftBot.show_link_btn}
                      onCheckedChange={(v: boolean) => setDraftBot({ ...draftBot, show_link_btn: v })}
                    />
                  }
                />
                <SettingRow
                  title="@所有人"
                  control={
                    <Switch
                      checked={draftBot.at_all}
                      onCheckedChange={(v: boolean) => setDraftBot({ ...draftBot, at_all: v })}
                    />
                  }
                />
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-3">
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={testingId !== null}
                  loading={testingId === '__draft__'}
                  onClick={() => void sendTest({ bot: draftBot })}
                >
                  <SendIcon className="h-3.5 w-3.5" />
                  发送测试卡片
                </Button>
                <div className="flex items-center gap-2">
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setEditingIdx(null)
                      setDraftBot(null)
                    }}
                  >
                    取消
                  </Button>
                  <Button size="sm" variant="primary" loading={saving} onClick={() => void commitDraftBot()}>
                    <Save className="h-3.5 w-3.5" />
                    确定并保存
                  </Button>
                </div>
              </div>
            </Surface>
          )}

          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="飞书群 Webhook 机器人"
              description="支持多群独立配置签名校验、消息格式与 7 大通知场景分流"
              actions={
                <Button size="xs" variant="secondary" loading={loading} onClick={() => void loadOverview()}>
                  <RefreshCw className="h-3 w-3" />
                  刷新
                </Button>
              }
            />

            <InlineNote tone="info">
              在飞书群 → 设置 → 群机器人 → 添加「自定义机器人」即可获取 Webhook 地址（推荐开启签名校验）。支持多个群按不同场景开关独立分流。
            </InlineNote>

            {loading ? (
              <div className="space-y-2">
                <Skeleton className="h-20 w-full rounded-lg" />
                <Skeleton className="h-20 w-full rounded-lg" />
              </div>
            ) : config.bots.length === 0 ? (
              <EmptyState
                title="尚未配置飞书群 Webhook 机器人"
                description="点击右上角「新增 Webhook」，粘贴飞书群自定义机器人的 Webhook 地址即可启用。"
              />
            ) : (
              <div className="space-y-2">
                {config.bots.map((b, idx) => (
                  <Well key={b.id} padding="md" className="space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <StatusDot status={b.enabled ? 'ok' : 'idle'} />
                        <span className="text-[13px] font-semibold text-[var(--fg-primary)]">{b.name}</span>
                        <Badge tone="neutral">{b.id}</Badge>
                        <Badge tone="info">{b.msg_format}</Badge>
                        <Badge tone={b.has_secret ? 'ok' : 'neutral'}>{b.has_secret ? '已加签' : '未加签'}</Badge>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Button
                          size="xs"
                          variant="secondary"
                          disabled={testingId !== null}
                          loading={testingId === b.id}
                          onClick={() => void sendTest({ bot_id: b.id })}
                        >
                          <SendIcon className="h-3 w-3" />
                          测试
                        </Button>
                        <Button size="xs" variant="ghost" onClick={() => openEditBot(idx)}>
                          <Edit3 className="h-3 w-3" />
                          编辑
                        </Button>
                        <Button size="icon-sm" variant="ghost" onClick={() => setDeleteBotIdx(idx)} title="删除机器人">
                          <Trash2 className="h-3.5 w-3.5 text-[var(--status-err)]" />
                        </Button>
                      </div>
                    </div>
                    <div className="mp-privacy font-mono text-xs text-[var(--fg-muted)]">
                      {maskWebhook(b.webhook_url)}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--fg-secondary)]">
                      <span>场景：{(b.switches || ['全部']).join(' / ')}</span>
                      {b.include_regex && <span className="font-mono">· 包含: {b.include_regex}</span>}
                      {b.exclude_regex && <span className="font-mono">· 排除: {b.exclude_regex}</span>}
                    </div>
                  </Well>
                ))}
              </div>
            )}
          </Surface>
        </div>
      )}

      {activeTab === 'global' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="全局设置与求片拦截"
            description="管理全局推送开关、免打扰时段、防重重试策略以及 Web 端求片审批拦截"
          />

          <div className="space-y-2">
            <SettingRow
              title="启用飞书消息转发"
              description="总开关，关闭后暂停所有飞书 Webhook 群消息推送"
              control={
                <Switch
                  checked={config.enabled}
                  onCheckedChange={(v: boolean) => setConfig(c => ({ ...c, enabled: v }))}
                />
              }
            />
            <SettingRow
              title="开启 Web 端普通用户求片审批"
              description="拦截非管理员订阅请求并推飞书 Webhook 审批卡片"
              control={
                <Switch
                  checked={config.intercept_web_subscribe}
                  onCheckedChange={(v: boolean) => setConfig(c => ({ ...c, intercept_web_subscribe: v }))}
                />
              }
            />
          </div>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div>
              <Label>MoviePilot 访问地址（卡片底部跳转链接）</Label>
              <Input
                value={config.web_base_url}
                placeholder="例如：https://mp.example.com"
                onChange={(e: any) => setConfig(c => ({ ...c, web_base_url: e.target.value }))}
              />
            </div>
            <div>
              <Label>允许发送时段（免打扰窗口，留空全天）</Label>
              <Input
                value={config.time_range}
                placeholder="例如：08:00-23:00"
                onChange={(e: any) => setConfig(c => ({ ...c, time_range: e.target.value }))}
              />
            </div>
            <div>
              <Label>同内容防重窗口（秒）</Label>
              <NumberInput
                value={config.dedup_window_sec}
                min={0}
                max={300}
                onValueChange={(v: number) =>
                  setConfig(c => ({ ...c, dedup_window_sec: Number.isFinite(v) ? v : 0 }))
                }
              />
            </div>
            <div>
              <Label>HTTP 超时（秒）</Label>
              <NumberInput
                value={config.timeout_sec}
                min={2}
                max={30}
                onValueChange={(v: number) =>
                  setConfig(c => ({ ...c, timeout_sec: Number.isFinite(v) ? v : 10 }))
                }
              />
            </div>
            <div>
              <Label>5xx / 频控自动重试次数</Label>
              <NumberInput
                value={config.max_retries}
                min={0}
                max={5}
                onValueChange={(v: number) =>
                  setConfig(c => ({ ...c, max_retries: Number.isFinite(v) ? v : 0 }))
                }
              />
            </div>
          </div>

          <InlineNote tone="info">
            工作流节点：<span className="font-mono">plugin.FeishuWebhook.send_message</span> · MCP 工具：
            <span className="font-mono">plugin_FeishuWebhook_send_message</span>
          </InlineNote>
        </Surface>
      )}

      {activeTab === 'requests' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="求片审批队列"
            description="普通用户通过 Web 提交订阅被拦截后进入此队列；批准后自动调用宿主创建订阅并推送飞书结果卡片"
            actions={
              <Button size="xs" variant="secondary" loading={loading} onClick={() => void loadOverview()}>
                <RefreshCw className="h-3 w-3" />
                刷新
              </Button>
            }
          />
          {requests.length === 0 ? (
            <EmptyState
              title="暂无求片审批记录"
              description="在「全局设置」开启求片审批后，同事提交的媒体需求会出现在这里。"
            />
          ) : (
            <div className="space-y-2">
              {requests.map(r => (
                <Well key={r.id} padding="sm" className="flex flex-wrap items-center justify-between gap-3">
                  <div className="space-y-1 min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[13px] font-medium text-[var(--fg-primary)]">
                        {r.title} {r.year}
                      </span>
                      <Badge tone="neutral">
                        {r.media_type}
                        {r.media_type === '电视剧' && r.season && r.season > 0 ? ` · 第 ${r.season} 季` : ''}
                      </Badge>
                      <Badge tone={r.status === 'approved' ? 'ok' : r.status === 'rejected' ? 'err' : 'warn'}>
                        {r.status === 'approved' ? '已批准' : r.status === 'rejected' ? '已拒绝' : '待审批'}
                      </Badge>
                    </div>
                    <div className="text-xs tabular-nums text-[var(--fg-muted)]">
                      单号 <span className="font-mono">{r.id}</span> · 提交人{' '}
                      <span className="mp-privacy">{r.requester_name}</span> · {r.created_at}
                      {r.subscribe_id ? ` · 订阅 #${r.subscribe_id}` : ''}
                    </div>
                  </div>
                  {r.status === 'pending' && (
                    <div className="flex items-center gap-1.5 shrink-0">
                      <Button size="xs" variant="primary" onClick={() => void reviewRequest(r.id, 'approve')}>
                        <CheckCircle2 className="h-3 w-3" />
                        批准并建订
                      </Button>
                      <Button size="xs" variant="danger" onClick={() => void reviewRequest(r.id, 'reject')}>
                        <XCircle className="h-3 w-3" />
                        拒绝
                      </Button>
                    </div>
                  )}
                </Well>
              ))}
            </div>
          )}
        </Surface>
      )}

      {activeTab === 'simulate' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="规则推演"
            description="模拟通知事件，验证免打扰窗口与各机器人的场景/正则匹配结果（不实际发送）"
            actions={
              <Button size="sm" variant="primary" loading={simRunning} onClick={() => void runSimulate()}>
                <Play className="h-3.5 w-3.5" />
                运行规则推演
              </Button>
            }
          />

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div>
              <Label>通知场景分类</Label>
              <Select
                value={simMType}
                options={ALL_SWITCHES.filter(s => s !== '全部').map(s => ({ value: s, label: s }))}
                onValueChange={(v: string) => setSimMType(v)}
              />
            </div>
            <div>
              <Label>事件类型</Label>
              <Select
                value={simEvent}
                options={[
                  { value: 'notice.message', label: 'notice.message（系统通知）' },
                  { value: 'transfer.complete', label: 'transfer.complete（整理入库）' },
                  { value: 'download.added', label: 'download.added（新增下载）' },
                  { value: 'subscribe.matched', label: 'subscribe.matched（订阅命中）' },
                ]}
                onValueChange={(v: string) => setSimEvent(v)}
              />
            </div>
            <div className="md:col-span-2">
              <Label>模拟标题</Label>
              <Input value={simTitle} onChange={(e: any) => setSimTitle(e.target.value)} />
            </div>
            <div className="md:col-span-2">
              <Label>模拟正文</Label>
              <Textarea value={simText} onChange={(e: any) => setSimText(e.target.value)} />
            </div>
          </div>

          {simResult && (
            <div className="space-y-2 pt-2 border-t border-[var(--border-subtle)]">
              <div className="flex items-center gap-2 text-xs tabular-nums text-[var(--fg-secondary)]">
                <FlaskConical className="h-3.5 w-3.5 text-[var(--accent-text)]" />
                <span>
                  场景：{simResult.mtype} · 时段内：{simResult.in_time_range ? '是' : '否（免打扰）'} · 命中{' '}
                  {simResult.matched_count} / {simResult.results.length} 个机器人
                </span>
              </div>
              {simResult.results.map(r => (
                <Well key={r.bot_id} padding="sm" className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="font-medium text-[var(--fg-primary)]">{r.bot_name}</span>
                    <Badge tone={r.matched ? 'ok' : 'neutral'}>{r.matched ? '将发送' : '跳过'}</Badge>
                    <Badge tone="info">
                      {r.msg_format} / {r.template}
                    </Badge>
                  </div>
                  <span className="text-[var(--fg-muted)]">{r.reason}</span>
                </Well>
              ))}
            </div>
          )}
        </Surface>
      )}

      {activeTab === 'history' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
            <SectionHeader
              title="推送历史"
              description="最近 100 条飞书 Webhook 推送与诊断记录"
              actions={
                <div className="flex items-center gap-2">
                  {openLogModal && (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => openLogModal?.({ scope: `plugin:${pluginId}` })}
                    >
                      <ScrollText className="h-3 w-3" />
                      插件日志
                    </Button>
                  )}
                  <Button size="xs" variant="secondary" loading={loading} onClick={() => void loadOverview()}>
                    <RefreshCw className="h-3 w-3" />
                    刷新
                  </Button>
                  <Button
                    size="xs"
                    variant="danger"
                    disabled={history.length === 0}
                    onClick={() => setClearHistOpen(true)}
                  >
                    <Trash2 className="h-3 w-3" />
                    清空
                  </Button>
                </div>
              }
            />
          </div>

          {history.length === 0 ? (
            <EmptyState title="暂无推送历史" description="配置 Webhook 并点击「发送测试」后，投递明细会记录在此。" />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[540px] border-collapse text-left text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[var(--fg-muted)] mp-text-ui">
                    <th className="px-4 py-2 font-medium">时间</th>
                    <th className="px-3 py-2 font-medium">机器人</th>
                    <th className="px-3 py-2 font-medium">场景</th>
                    <th className="px-3 py-2 font-medium">标题 / 诊断</th>
                    <th className="px-4 py-2 font-medium text-right">状态</th>
                  </tr>
                </thead>
                <tbody>
                  {history.map(h => (
                    <tr
                      key={h.id}
                      className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors"
                    >
                      <td className="whitespace-nowrap px-4 py-2.5 font-mono tabular-nums text-[var(--fg-muted)]">
                        {h.time}
                      </td>
                      <td className="px-3 py-2.5 text-[var(--fg-primary)]">{h.bot_name}</td>
                      <td className="px-3 py-2.5">
                        <Badge tone="neutral">{h.mtype || h.event_type}</Badge>
                      </td>
                      <td className="px-3 py-2.5">
                        <div className="font-medium text-[var(--fg-primary)]">{h.title}</div>
                        {h.err_msg && <div className="mt-0.5 text-[var(--status-err)]">{h.err_msg}</div>}
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5 text-right">
                        <Badge tone={h.success ? 'ok' : 'err'}>{h.success ? '成功' : '失败'}</Badge>
                        <span className="ml-1.5 font-mono tabular-nums text-[var(--fg-muted)]">{h.latency_ms}ms</span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Surface>
      )}

      {/* 5. 统一未保存吸底栏 */}
      <UnsavedChangesBar
        visible={globalDirty}
        saving={saving}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void persistConfig(config)}
        onDiscard={discardGlobalChanges}
      />

      <ConfirmDialog
        open={deleteBotIdx !== null}
        onOpenChange={(open: boolean) => {
          if (!open) setDeleteBotIdx(null)
        }}
        title="删除飞书 Webhook 机器人"
        description={`确认删除机器人「${deleteBotIdx !== null ? config.bots[deleteBotIdx]?.name || '' : ''}」？删除后将不再向该群推送通知。`}
        confirmText="确认删除"
        tone="danger"
        loading={saving}
        onConfirm={() => void confirmDeleteBot()}
      />

      <ConfirmDialog
        open={clearHistOpen}
        onOpenChange={setClearHistOpen}
        title="清空推送历史"
        description="确认清空全部飞书 Webhook 推送历史记录？"
        confirmText="确认清空"
        tone="danger"
        onConfirm={() => void clearHistory()}
      />
    </div>
  )
}
