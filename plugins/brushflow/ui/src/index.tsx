import { useEffect, useMemo, useRef, useState } from 'react'

interface PluginPanelProps {
  pluginId?: string
  sdk: any
}

const CHECK_FIELDS = [
  'enabled',
  'notify',
  'except_subscribe',
  'del_no_free',
  'proxy_delete',
  'site_ratio_control',
  'strict_admission',
  'site_hr_active',
  'site_skip_tips',
  'rss_support',
]

const STRING_FIELDS = [
  'name',
  'downloader',
  'tag',
  'save_path',
  'qb_category',
  'active_time_range',
  'cron',
  'include',
  'exclude',
  'size',
  'seeder',
  'pubtime',
  'delete_size_range',
  'delete_except_tags',
  'non_hr_label',
  'freeleech',
  'hr',
]

const REQUIRED_NUMBER_FIELDS = ['site_id', 'brush_interval', 'check_interval', 'timezone_offset']

const OPTIONAL_NUMBER_FIELDS = [
  'disksize',
  'maxdlcount',
  'maxupspeed',
  'maxdlspeed',
  'up_speed',
  'dl_speed',
  'seed_time',
  'hr_seed_time',
  'seed_ratio',
  'seed_size',
  'download_time',
  'seed_avgspeed',
  'seed_inactivetime',
  'auto_archive_days',
  'site_ratio_target',
  'min_free_minutes',
]

const STATE_LABELS: Record<string, string> = {
  running: '运行中',
  disabled: '已禁用',
  paused: '已暂停',
  waiting: '等待时段',
  waiting_ratio: '等待分享率',
  ratio_unavailable: '分享率未知',
  error: '异常',
  brush: '刷流中',
  check: '检查中',
  queued: '排队中',
  idle: '空闲',
}

const RESULT_LABELS: Record<string, string> = {
  completed: '完成',
  no_candidates: '无候选',
  precondition_blocked: '前置条件拦截',
  site_ratio_blocked: '分享率拦截',
  outside_active_time: '不在开启时段',
  no_managed_torrents: '无托管种子',
  admission_stopped: '严格准入停止',
  browse_failed: '浏览失败',
  downloader_unavailable: '下载器不可用',
}

function emptyTask(): any {
  return {
    enabled: true,
    notify: true,
    except_subscribe: true,
    del_no_free: false,
    proxy_delete: false,
    site_ratio_control: false,
    strict_admission: false,
    site_hr_active: false,
    site_skip_tips: false,
    rss_support: false,
    name: '',
    downloader: '',
    tag: '',
    save_path: '',
    qb_category: '',
    active_time_range: '',
    cron: '',
    include: '',
    exclude: '',
    size: '',
    seeder: '',
    pubtime: '',
    delete_size_range: '',
    delete_except_tags: '',
    non_hr_label: '',
    freeleech: 'free',
    hr: 'yes',
    site_id: 0,
    brush_interval: 10,
    check_interval: 5,
    timezone_offset: 0,
    disksize: null,
    maxdlcount: null,
    maxupspeed: null,
    maxdlspeed: null,
    up_speed: null,
    dl_speed: null,
    seed_time: null,
    hr_seed_time: null,
    seed_ratio: null,
    seed_size: null,
    download_time: null,
    seed_avgspeed: null,
    seed_inactivetime: null,
    auto_archive_days: null,
    site_ratio_target: null,
    min_free_minutes: null,
  }
}

function normalizeTask(raw: any): any {
  const out = emptyTask()
  if (!raw || typeof raw !== 'object') return out
  for (const key of CHECK_FIELDS) {
    if (key in raw) out[key] = Boolean(raw[key])
  }
  for (const key of STRING_FIELDS) {
    if (raw[key] != null) out[key] = String(raw[key])
  }
  for (const key of REQUIRED_NUMBER_FIELDS) {
    if (raw[key] != null && raw[key] !== '') {
      const n = Number(raw[key])
      if (Number.isFinite(n)) out[key] = n
    }
  }
  for (const key of OPTIONAL_NUMBER_FIELDS) {
    if (raw[key] != null && raw[key] !== '') {
      const n = Number(raw[key])
      out[key] = Number.isFinite(n) ? n : null
    } else {
      out[key] = null
    }
  }
  return out
}

function buildTaskPayload(draft: any): any {
  const payload: any = {}
  for (const key of CHECK_FIELDS) payload[key] = Boolean(draft[key])
  for (const key of STRING_FIELDS) payload[key] = String(draft[key] ?? '').trim()
  for (const key of REQUIRED_NUMBER_FIELDS) {
    const n = Number(draft[key])
    payload[key] = Number.isFinite(n) ? n : 0
  }
  for (const key of OPTIONAL_NUMBER_FIELDS) {
    if (draft[key] == null || draft[key] === '') {
      payload[key] = null
    } else {
      const n = Number(draft[key])
      payload[key] = Number.isFinite(n) ? n : null
    }
  }
  return payload
}

function optionalNumber(value: any): number | null {
  if (value == null || value === '') return null
  const n = Number(value)
  return Number.isFinite(n) ? n : null
}

function normalizeSettings(raw: any): any {
  const s = raw && typeof raw === 'object' ? raw : {}
  return {
    enabled: s.enabled !== false,
    show_sidebar_nav: s.show_sidebar_nav !== false,
    global_disksize: optionalNumber(s.global_disksize),
    global_maxdlcount: optionalNumber(s.global_maxdlcount),
    global_maxupspeed: optionalNumber(s.global_maxupspeed),
    global_maxdlspeed: optionalNumber(s.global_maxdlspeed),
    global_proxy_delete: Boolean(s.global_proxy_delete),
    global_delete_size_range: typeof s.global_delete_size_range === 'string' ? s.global_delete_size_range : '',
  }
}

function fmtBytes(value: any): string {
  const n = Number(value || 0)
  if (!isFinite(n) || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i += 1
  }
  let text = v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)
  text = text.replace(/\.0+$/, '').replace(/(\.\d*[1-9])0+$/, '$1')
  return `${text} ${units[i]}`
}

function fmtTime(value: any): string {
  if (!value) return '—'
  const d = new Date(String(value))
  if (isNaN(d.getTime())) return String(value)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtHours(value: any): string {
  const seconds = Number(value || 0)
  if (!isFinite(seconds) || seconds <= 0) return '—'
  const h = seconds / 3600
  return h >= 100 ? `${h.toFixed(0)}h` : `${h.toFixed(1)}h`
}

function fmtRatio(value: any): string {
  const n = Number(value || 0)
  if (!isFinite(n)) return '∞'
  return n.toFixed(2)
}

function stateTone(state: string): string {
  switch (state) {
    case 'running':
    case 'brush':
    case 'check':
    case 'queued':
      return 'info'
    case 'error':
    case 'ratio_unavailable':
      return 'err'
    case 'waiting':
    case 'waiting_ratio':
      return 'warn'
    default:
      return 'neutral'
  }
}

function runTone(run: any): string {
  if (run?.success === true) return 'ok'
  if (run?.success === false) return 'err'
  return 'neutral'
}

function runResult(run: any): string {
  if (run?.result && RESULT_LABELS[run.result]) return RESULT_LABELS[run.result]
  if (run?.success === true) return '成功'
  if (run?.success === false) return '失败'
  return '进行中'
}

function safeHttpUrl(raw: any): string {
  if (typeof raw !== 'string') return ''
  const s = raw.trim()
  if (!s || !/^https?:\/\//i.test(s)) return ''
  try {
    const u = new URL(s)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return ''
    return u.toString()
  } catch {
    return ''
  }
}

function ratioText(ratio: any): string {
  if (!ratio || !ratio.enabled) return '未启用'
  const cur = ratio.unlimited ? '无限' : ratio.current == null ? '未知' : Number(ratio.current).toFixed(2)
  const target = ratio.target == null ? '—' : ratio.target
  return ratio.available ? `${cur} / 目标 ${target}` : `暂无数据 / 目标 ${target}`
}

/**
 * BrushFlow 站点刷流工作台（MoviePilot Neo 官方 ESM 面板）。
 */
export default function BrushFlowPanel({ pluginId = 'BrushFlow', sdk }: PluginPanelProps) {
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
  } = ui
  const {
    Activity,
    AlertTriangle,
    ArrowLeft,
    CheckCircle2,
    ChevronRight,
    Edit3,
    File,
    HardDrive,
    Play,
    Plus,
    RefreshCw,
    Save,
    Trash2,
    Upload,
    Zap,
  } = lucide

  const base = `plugin/${encodeURIComponent(pluginId)}/action`
  const Confirm = DangerConfirmDialog || ConfirmDialog

  const [view, setView] = useState<'overview' | 'tasks' | 'settings'>('overview')
  const [status, setStatus] = useState<any>(null)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  const [statusError, setStatusError] = useState('')
  const [selectedId, setSelectedId] = useState('')
  const [detail, setDetail] = useState<any>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [torrentState, setTorrentState] = useState<'active' | 'deleted' | 'all'>('active')
  const [page, setPage] = useState(1)
  const [pageSize] = useState(50)
  const [settingsDraft, setSettingsDraft] = useState<any>(() => normalizeSettings(null))
  const [settingsSavedKey, setSettingsSavedKey] = useState('')
  const [editorOpen, setEditorOpen] = useState(false)
  const [editorTab, setEditorTab] = useState<'base' | 'select' | 'delete' | 'ratio'>('base')
  const [editingId, setEditingId] = useState('')
  const [taskDraft, setTaskDraft] = useState<any>(() => emptyTask())
  const [taskSaving, setTaskSaving] = useState(false)
  const [confirm, setConfirm] = useState<{ kind: 'delete' | 'clear'; id: string; name: string } | null>(null)
  const selectedIdRef = useRef('')
  selectedIdRef.current = selectedId
  const detailReqSeqRef = useRef(0)
  const runTimersRef = useRef<ReturnType<typeof setTimeout>[]>([])

  useEffect(() => {
    return () => {
      for (const timer of runTimersRef.current) {
        clearTimeout(timer)
      }
      runTimersRef.current = []
    }
  }, [])

  const applyStatus = (data: any, resetSettings: boolean) => {
    const d = data && typeof data === 'object' ? data : {}
    setStatus(d)
    if (resetSettings) {
      const next = normalizeSettings(d)
      setSettingsDraft(next)
      setSettingsSavedKey(JSON.stringify(next))
    }
    setLoaded(true)
    const tasks = Array.isArray(d.tasks) ? d.tasks : []
    setSelectedId((prev: string) => {
      if (prev && tasks.some((t: any) => t && t.id === prev)) return prev
      return tasks.length > 0 && tasks[0] ? String(tasks[0].id) : ''
    })
  }

  const loadStatus = async (opts?: { silent?: boolean; resetSettings?: boolean }) => {
    const silent = Boolean(opts?.silent)
    if (!silent) setBusy('load')
    try {
      const res = await api.get(`${base}/status`)
      if (res?.success === false) throw new Error(res?.message || '加载失败')
      applyStatus(res?.data, opts?.resetSettings !== false)
      setStatusError('')
      return true
    } catch (err: any) {
      const message = err?.message || String(err)
      setStatusError(message)
      if (!silent) toast.error('加载失败', message)
      return false
    } finally {
      if (!silent) setBusy(null)
    }
  }

  const loadDetail = async (id: string, opts?: { silent?: boolean }) => {
    if (!id) {
      detailReqSeqRef.current += 1
      setDetail(null)
      setDetailError('')
      return
    }
    const seq = ++detailReqSeqRef.current
    const silent = Boolean(opts?.silent)
    if (!silent) setDetailLoading(true)
    try {
      const res = await api.get(`${base}/tasks/${encodeURIComponent(id)}`, {
        state: torrentState,
        page,
        page_size: pageSize,
      })
      if (seq !== detailReqSeqRef.current || selectedIdRef.current !== id) return
      if (res?.success === false) throw new Error(res?.message || '读取任务失败')
      setDetail(res?.data || null)
      setDetailError('')
    } catch (err: any) {
      if (seq !== detailReqSeqRef.current || selectedIdRef.current !== id) return
      const message = err?.message || String(err)
      setDetailError(message)
      if (!silent) toast.error('读取任务失败', message)
    } finally {
      if (!silent && seq === detailReqSeqRef.current) setDetailLoading(false)
    }
  }

  useEffect(() => {
    void loadStatus({ resetSettings: true })
  }, [])

  useEffect(() => {
    if (!selectedId) {
      setDetail(null)
      return
    }
    void loadDetail(selectedId)
  }, [selectedId, torrentState, page])

  const summary = status?.summary || {}
  const tasks: any[] = useMemo(() => (Array.isArray(status?.tasks) ? status.tasks : []), [status])
  const runningCount = Number(summary.running_count || 0)

  useEffect(() => {
    if (runningCount <= 0) return
    const timer = setInterval(() => {
      void loadStatus({ silent: true, resetSettings: false })
      if (selectedId) void loadDetail(selectedId, { silent: true })
    }, 4000)
    return () => clearInterval(timer)
  }, [runningCount, selectedId, torrentState, page])

  const options = status?.options || {}
  const settingsDirty = loaded && JSON.stringify(settingsDraft) !== settingsSavedKey

  const siteOptions = useMemo(() => {
    const list = Array.isArray(options.sites) ? options.sites : []
    const opts = list.map((s: any) => ({
      value: String(s.id ?? s.value ?? ''),
      label: s.name || s.title || `站点 ${s.id ?? s.value ?? ''}`,
    }))
    const current = Number(taskDraft.site_id || 0)
    if (current > 0 && !opts.some((o: any) => o.value === String(current))) {
      opts.push({ value: String(current), label: `站点 ${current}` })
    }
    return [{ value: '', label: '请选择站点' }, ...opts]
  }, [options, taskDraft.site_id])

  const downloaderOptions = useMemo(() => {
    const list = Array.isArray(options.downloaders) ? options.downloaders : []
    const opts = list.map((d: any) => ({
      value: String(d.value ?? d.name ?? ''),
      label: d.name || d.title || d.value || '下载器',
    }))
    const current = String(taskDraft.downloader || '')
    if (current && !opts.some((o: any) => o.value === current)) {
      opts.push({ value: current, label: current })
    }
    return [{ value: '', label: '请选择下载器' }, ...opts]
  }, [options, taskDraft.downloader])

  const viewOptions = [
    { value: 'overview', label: '总览' },
    { value: 'tasks', label: '任务' },
    { value: 'settings', label: '全局设置' },
  ]

  const editorTabOptions = [
    { value: 'base', label: '基础' },
    { value: 'select', label: '选种与限额' },
    { value: 'delete', label: '删种条件' },
    { value: 'ratio', label: '分享率与准入' },
  ]

  const torrentFilterOptions = [
    { value: 'active', label: '托管中' },
    { value: 'deleted', label: '已删除' },
    { value: 'all', label: '全部' },
  ]

  const updateTask = (key: string, value: any) => {
    setTaskDraft((prev: any) => ({ ...prev, [key]: value }))
  }

  const selectTask = (id: string) => {
    if (!id || id === selectedId) return
    setSelectedId(id)
    setPage(1)
    setTorrentState('active')
    setDetail(null)
    setDetailError('')
  }

  const openCreate = () => {
    setEditingId('')
    setTaskDraft(emptyTask())
    setEditorTab('base')
    setEditorOpen(true)
  }

  const openEdit = async (id: string) => {
    setBusy('load-task')
    try {
      const res = await api.get(`${base}/tasks/${encodeURIComponent(id)}`, { state: 'active', page: 1, page_size: 1 })
      if (res?.success === false) throw new Error(res?.message || '读取任务失败')
      const task = res?.data?.task
      if (!task) throw new Error('任务不存在')
      setEditingId(id)
      setTaskDraft(normalizeTask(task))
      setEditorTab('base')
      setEditorOpen(true)
    } catch (err: any) {
      toast.error('读取任务失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const saveTask = async () => {
    if (taskSaving) return
    const payload = buildTaskPayload(taskDraft)
    if (!payload.name) {
      toast.error('请填写任务名称')
      return
    }
    if (!payload.site_id) {
      toast.error('请选择站点')
      return
    }
    if (!payload.downloader) {
      toast.error('请选择下载器')
      return
    }
    if (!(payload.brush_interval > 0)) {
      toast.error('刷流间隔需大于 0')
      return
    }
    if (!(payload.check_interval > 0)) {
      toast.error('检查间隔需大于 0')
      return
    }
    if (payload.site_ratio_control && !(Number(payload.site_ratio_target) > 0)) {
      toast.error('启用站点分享率控制时必须设置目标分享率')
      return
    }
    setTaskSaving(true)
    try {
      const res = editingId
        ? await api.put(`${base}/tasks/${encodeURIComponent(editingId)}`, payload)
        : await api.post(`${base}/tasks`, payload)
      if (res?.success === false) throw new Error(res?.message || '保存失败')
      const id = String(res?.data?.id || editingId || '')
      toast.success(res?.message || (editingId ? '任务已保存' : '任务已创建'))
      setEditorOpen(false)
      setView('tasks')
      if (id) {
        setSelectedId(id)
        setPage(1)
        setTorrentState('active')
      }
      await loadStatus({ silent: true, resetSettings: false })
      if (id) await loadDetail(id, { silent: true })
    } catch (err: any) {
      toast.error('保存失败', err?.message || String(err))
    } finally {
      setTaskSaving(false)
    }
  }

  const scheduleRunRefresh = (id: string, delayMs: number) => {
    const timer = setTimeout(() => {
      runTimersRef.current = runTimersRef.current.filter((t) => t !== timer)
      void loadStatus({ silent: true, resetSettings: false })
      if (selectedIdRef.current === id) void loadDetail(id, { silent: true })
    }, delayMs)
    runTimersRef.current.push(timer)
  }

  const runTask = async (id: string, op: 'run' | 'check') => {
    setBusy(`${op}:${id}`)
    try {
      const res = await api.post(`${base}/tasks/${encodeURIComponent(id)}/${op}`, {})
      if (res?.success === false) throw new Error(res?.message || '提交失败')
      toast.info(op === 'run' ? '已提交刷流' : '已提交检查', '稍后将自动刷新结果')
      scheduleRunRefresh(id, 1500)
      scheduleRunRefresh(id, 5000)
    } catch (err: any) {
      toast.error('提交失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const doConfirm = async () => {
    if (!confirm) return
    const { kind, id } = confirm
    setBusy(kind === 'delete' ? 'delete' : 'clear')
    try {
      const res = kind === 'delete'
        ? await api.delete(`${base}/tasks/${encodeURIComponent(id)}`)
        : await api.post(`${base}/tasks/${encodeURIComponent(id)}/clear`, {})
      if (res?.success === false) throw new Error(res?.message || '操作失败')
      toast.success(kind === 'delete' ? '任务已删除' : '任务数据已清除')
      setConfirm(null)
      if (kind === 'delete' && selectedId === id) {
        setSelectedId('')
        setDetail(null)
      }
      await loadStatus({ silent: true, resetSettings: false })
      if (kind === 'clear' && selectedId === id) await loadDetail(id, { silent: true })
    } catch (err: any) {
      toast.error('操作失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const saveSettings = async () => {
    if (!loaded) {
      toast.error('暂不能保存', '配置尚未加载完成')
      return
    }
    setBusy('save-settings')
    try {
      const res = await api.post(`${base}/settings`, settingsDraft)
      if (res?.success === false) throw new Error(res?.message || '保存失败')
      toast.success(res?.message || '全局设置已保存')
      await loadStatus({ silent: true, resetSettings: true })
    } catch (err: any) {
      toast.error('保存失败', err?.message || String(err))
    } finally {
      setBusy(null)
    }
  }

  const discardSettings = () => {
    const next = normalizeSettings(status || {})
    setSettingsDraft(next)
    setSettingsSavedKey(JSON.stringify(next))
  }

  const field = (label: string, control: any, hint?: string) => (
    <div className="space-y-1.5">
      <Label>{label}</Label>
      {control}
      {hint && <div className="text-xs text-[var(--fg-muted)] leading-4">{hint}</div>}
    </div>
  )

  const stringField = (label: string, key: string, opts?: { placeholder?: string; hint?: string }) =>
    field(
      label,
      <Input
        value={taskDraft[key] ?? ''}
        placeholder={opts?.placeholder || ''}
        onChange={(e: any) => updateTask(key, e.target.value)}
      />,
      opts?.hint,
    )

  const numberField = (label: string, key: string, opts?: { min?: number; step?: number; placeholder?: string; hint?: string }) =>
    field(
      label,
      <Input
        type="number"
        min={opts?.min}
        step={opts?.step ?? 1}
        placeholder={opts?.placeholder || '不限'}
        value={taskDraft[key] == null ? '' : String(taskDraft[key])}
        onChange={(e: any) => {
          const raw = e.target.value
          if (raw === '') {
            updateTask(key, null)
            return
          }
          const n = Number(raw)
          updateTask(key, Number.isFinite(n) ? n : null)
        }}
      />,
      opts?.hint,
    )

  const summaryCell = (label: string, value: any) => (
    <Well padding="sm" className="min-w-0">
      <div className="text-[11px] font-medium text-[var(--fg-muted)] truncate">{label}</div>
      <div className="mt-1 text-[13px] font-semibold text-[var(--fg-primary)] tabular-nums truncate">{value}</div>
    </Well>
  )

  const renderOverview = () => (
    <div className="space-y-4">
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <MetricTile
          label="任务"
          value={summary.task_count ?? tasks.length}
          hint={`${summary.enabled_count ?? 0} 个启用 · ${summary.running_count ?? 0} 个运行中`}
          tone="neutral"
          icon={<Activity className="h-4 w-4" />}
        />
        <MetricTile
          label="活跃种子"
          value={summary.active_count ?? 0}
          hint="托管且未删除"
          tone="accent"
          icon={<Zap className="h-4 w-4" />}
        />
        <MetricTile
          label="做种体积"
          value={fmtBytes(summary.seeding_size)}
          hint="托管种子体积合计"
          tone="info"
          icon={<HardDrive className="h-4 w-4" />}
        />
        <MetricTile
          label="累计上传"
          value={fmtBytes(summary.uploaded)}
          hint={`累计下载 ${fmtBytes(summary.downloaded)}`}
          tone="ok"
          icon={<Upload className="h-4 w-4" />}
        />
      </div>

      <Surface padding="none" className="overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-subtle)] flex items-center justify-between gap-2">
          <SectionHeader
            title="任务概览"
            description={`${tasks.length} 个任务 · ${summary.enabled_count ?? 0} 个启用`}
          />
          <Button size="xs" variant="ghost" onClick={() => setView('tasks')}>
            查看全部
            <ChevronRight className="h-3.5 w-3.5" />
          </Button>
        </div>
        {tasks.length === 0 ? (
          <EmptyState
            icon={<File className="h-6 w-6" />}
            title="还没有刷流任务"
            description="新建任务后，将按站点浏览最新种子并自动筛选加种。"
          />
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[760px] text-left border-collapse text-xs">
              <thead>
                <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                  <th className="px-4 py-2 font-medium whitespace-nowrap">任务</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">站点 / 下载器</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">托管种子</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">做种体积</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">累计上传</th>
                  <th className="px-4 py-2 font-medium whitespace-nowrap text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {tasks.map((t: any) => {
                  const stat = t.statistic || {}
                  return (
                    <tr key={t.id} className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors">
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2 min-w-0">
                          <span className="font-medium text-[var(--fg-primary)] truncate">{t.name}</span>
                          <Badge tone={stateTone(t.state)}>{STATE_LABELS[t.state] || t.state || '未知'}</Badge>
                        </div>
                        <div className="text-[11px] text-[var(--fg-muted)] mt-0.5 truncate">
                          {t.tag || `刷流-${t.site_name || '站点'}`}
                        </div>
                      </td>
                      <td className="px-3 py-3 text-[var(--fg-secondary)] whitespace-nowrap">
                        {t.site_name || '站点已删除'}
                        <div className="text-[11px] text-[var(--fg-muted)]">{t.downloader || '-'}</div>
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {stat.active || 0} / {stat.count || 0}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {fmtBytes(t.seeding_size)}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {fmtBytes(stat.uploaded)}
                      </td>
                      <td className="px-4 py-3 text-right">
                        <Button
                          size="xs"
                          variant="ghost"
                          onClick={() => {
                            selectTask(t.id)
                            setView('tasks')
                          }}
                        >
                          查看
                          <ChevronRight className="h-3.5 w-3.5" />
                        </Button>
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
  )

  const renderDetail = () => {
    if (detailLoading && !detail) {
      return (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">正在读取任务详情…</div>
        </Surface>
      )
    }
    if (detailError && !detail) {
      return <InlineNote tone="err">读取任务失败：{detailError}</InlineNote>
    }
    if (!detail || !detail.task) return null
    const t = detail.task
    const sum = detail.summary || {}
    const stat = sum.statistic || {}
    const tr = detail.torrents || {}
    const items: any[] = Array.isArray(tr.items) ? tr.items : []
    const total = Number(tr.total || 0)
    const totalPages = Math.max(1, Math.ceil(total / pageSize))
    const runs: any[] = Array.isArray(detail.runs) ? detail.runs : []
    const meta = [
      `站点 ${sum.site_name || '已删除'}`,
      `下载器 ${t.downloader || '-'}`,
      `标签 ${t.tag || `刷流-${sum.site_name || '站点'}`}`,
      `路径 ${t.save_path || '默认'}`,
    ].join(' · ')

    return (
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title={t.name || '未命名任务'}
          description={meta}
          actions={<Badge tone={stateTone(sum.state || 'idle')}>{STATE_LABELS[sum.state] || sum.state || '空闲'}</Badge>}
        />

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            loading={busy === `run:${t.id}`}
            disabled={busy !== null}
            onClick={() => void runTask(t.id, 'run')}
          >
            <Play className="h-3.5 w-3.5" />
            立即刷流
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={busy === `check:${t.id}`}
            disabled={busy !== null}
            onClick={() => void runTask(t.id, 'check')}
          >
            <CheckCircle2 className="h-3.5 w-3.5" />
            立即检查
          </Button>
          <Button size="sm" variant="secondary" disabled={busy !== null} onClick={() => void openEdit(t.id)}>
            <Edit3 className="h-3.5 w-3.5" />
            编辑
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={busy !== null}
            onClick={() => setConfirm({ kind: 'clear', id: t.id, name: t.name || t.id })}
          >
            <Trash2 className="h-3.5 w-3.5" />
            清除数据
          </Button>
          <Button
            size="sm"
            variant="danger"
            disabled={busy !== null}
            onClick={() => setConfirm({ kind: 'delete', id: t.id, name: t.name || t.id })}
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除任务
          </Button>
        </div>

        {sum.last_error && (
          <InlineNote tone="err">
            <span className="inline-flex items-center gap-1.5">
              <AlertTriangle className="h-3.5 w-3.5" />
              最近错误：{sum.last_error}
            </span>
          </InlineNote>
        )}

        <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
          {summaryCell('托管种子', `${stat.active || 0} / ${stat.count || 0}`)}
          {summaryCell('已删除', stat.deleted || 0)}
          {summaryCell('做种体积', fmtBytes(sum.seeding_size))}
          {summaryCell('累计上传', fmtBytes(stat.uploaded))}
          {summaryCell('累计下载', fmtBytes(stat.downloaded))}
          {summaryCell('站点分享率', ratioText(sum.site_ratio))}
          {summaryCell('刷流 / 检查', `${t.brush_interval ?? '-'} / ${t.check_interval ?? '-'} 分钟`)}
          {summaryCell('下次刷流', fmtTime(sum.next_run_at))}
        </div>

        <Well padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)] flex flex-wrap items-center justify-between gap-2">
            <SectionHeader
              title="托管种子"
              description={total > 0 ? `共 ${total} 条 · 第 ${tr.page || page} / ${totalPages} 页` : '暂无记录'}
            />
            <SegmentedControl
              value={torrentState}
              onValueChange={(v: any) => {
                setTorrentState(v)
                setPage(1)
              }}
              options={torrentFilterOptions}
              size="sm"
              ariaLabel="种子状态筛选"
            />
          </div>

          {items.length === 0 ? (
            <EmptyState
              icon={<File className="h-6 w-6" />}
              title="暂无可显示的种子"
              description="当前筛选条件下没有托管种子记录。"
            />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[860px] text-left border-collapse text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">种子</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">大小</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">进度</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">分享率</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">上传 / 下载</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">做种</th>
                    <th className="px-4 py-2 font-medium whitespace-nowrap">状态</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((r: any, index: number) => {
                    const pct = Math.max(0, Math.min(100, Math.round(Number(r.progress || 0) * 100)))
                    const title = r.title || '(无标题)'
                    const statusBadge = r.deleted ? (
                      <Badge tone="neutral">已删除</Badge>
                    ) : pct >= 100 ? (
                      <Badge tone="ok">做种中</Badge>
                    ) : (
                      <Badge tone="info">下载中</Badge>
                    )
                    const safePageUrl = safeHttpUrl(r.page_url)
                    return (
                      <tr key={r.hash || index} className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors">
                        <td className="px-4 py-3 max-w-md">
                          <div className="font-medium text-[var(--fg-primary)] truncate" title={title}>{title}</div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--fg-muted)]">
                            {r.site_name && <span>{r.site_name}</span>}
                            {r.hit_and_run && <Badge tone="warn">H&amp;R</Badge>}
                            {safePageUrl && (
                              <a href={safePageUrl} target="_blank" rel="noopener noreferrer" className="text-[var(--accent-text)] hover:underline">
                                详情页
                              </a>
                            )}
                          </div>
                        </td>
                        <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">{fmtBytes(r.size)}</td>
                        <td className="px-3 py-3">
                          <span className="inline-flex items-center gap-2">
                            <span className="inline-block h-1.5 w-16 rounded-full bg-[var(--surface-recessed)] overflow-hidden">
                              <span className="block h-full bg-[var(--accent-primary)]" style={{ width: `${pct}%` }} />
                            </span>
                            <span className="font-mono tabular-nums text-[var(--fg-secondary)]">{pct}%</span>
                          </span>
                        </td>
                        <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-secondary)]">{fmtRatio(r.ratio)}</td>
                        <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-secondary)]">
                          {fmtBytes(r.uploaded)} / {fmtBytes(r.downloaded)}
                        </td>
                        <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-secondary)]">{fmtHours(r.seeding_time)}</td>
                        <td className="px-4 py-3 whitespace-nowrap">{statusBadge}</td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}

          {totalPages > 1 && (
            <div className="flex items-center justify-between gap-2 px-4 py-3 border-t border-[var(--border-subtle)]">
              <span className="text-xs text-[var(--fg-muted)]">第 {page} / {totalPages} 页 · 共 {total} 条</span>
              <div className="flex items-center gap-2">
                <Button size="xs" variant="secondary" disabled={page <= 1} onClick={() => setPage((p: number) => Math.max(1, p - 1))}>
                  <ArrowLeft className="h-3.5 w-3.5" />
                  上一页
                </Button>
                <Button size="xs" variant="secondary" disabled={page >= totalPages} onClick={() => setPage((p: number) => Math.min(totalPages, p + 1))}>
                  下一页
                  <ChevronRight className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>
          )}
        </Well>

        <Well padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
            <SectionHeader title="运行记录" description={`最近 ${runs.length} 条`} />
          </div>
          {runs.length === 0 ? (
            <EmptyState
              icon={<File className="h-6 w-6" />}
              title="暂无运行记录"
              description="任务执行刷流或检查后，这里会显示诊断结果。"
            />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[820px] text-left border-collapse text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">时间</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">类型</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">结果</th>
                    <th className="px-3 py-2 font-medium whitespace-nowrap">数量</th>
                    <th className="px-4 py-2 font-medium whitespace-nowrap">过滤原因</th>
                  </tr>
                </thead>
                <tbody>
                  {runs.map((r: any, index: number) => {
                    const reasons = r.reason_counts
                      ? Object.entries(r.reason_counts).map(([k, v]) => `${k}: ${v}`).join('；')
                      : ''
                    const counts = r.kind === 'brush'
                      ? `候选 ${r.candidate_count || 0} · 新增 ${r.added_count || 0}`
                      : `删除 ${r.deleted_count || 0} · 活跃 ${r.active_count || 0}${r.global_deleted_count ? ` · 全局删 ${r.global_deleted_count}` : ''}`
                    return (
                      <tr key={r.id || index} className="border-b border-[var(--border-subtle)] last:border-b-0">
                        <td className="px-4 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-secondary)]">{fmtTime(r.started_at)}</td>
                        <td className="px-3 py-3 whitespace-nowrap text-[var(--fg-secondary)]">{r.kind === 'brush' ? '刷流' : '检查'}</td>
                        <td className="px-3 py-3">
                          <Badge tone={runTone(r)}>{runResult(r)}</Badge>
                          {r.error && <div className="mt-1 text-[11px] text-[var(--status-err)] whitespace-normal">{r.error}</div>}
                        </td>
                        <td className="px-3 py-3 whitespace-nowrap text-[var(--fg-secondary)]">{counts}</td>
                        <td className="px-4 py-3 text-[var(--fg-muted)] max-w-md truncate" title={reasons}>{reasons || '—'}</td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
        </Well>
      </Surface>
    )
  }

  const renderTasks = () => (
    <div className="space-y-4">
      <Surface padding="none" className="overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
          <SectionHeader
            title="任务列表"
            description={`共 ${tasks.length} 个任务 · ${summary.enabled_count ?? 0} 个启用 · ${summary.running_count ?? 0} 个运行中`}
          />
        </div>
        {tasks.length === 0 ? (
          <EmptyState
            icon={<File className="h-6 w-6" />}
            title="还没有刷流任务"
            description="点击右上角「新建任务」，绑定站点与下载器后开始自动刷流。"
          />
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[860px] text-left border-collapse text-xs">
              <thead>
                <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                  <th className="px-4 py-2 font-medium whitespace-nowrap">任务</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">站点 / 下载器</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">托管种子</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">做种体积</th>
                  <th className="px-3 py-2 font-medium whitespace-nowrap">累计上传</th>
                  <th className="px-4 py-2 font-medium whitespace-nowrap text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {tasks.map((t: any) => {
                  const stat = t.statistic || {}
                  const selected = t.id === selectedId
                  return (
                    <tr
                      key={t.id}
                      onClick={() => selectTask(t.id)}
                      className={`border-b border-[var(--border-subtle)] last:border-b-0 cursor-pointer transition-colors ${
                        selected ? 'bg-[var(--tile-selected-bg)]' : 'hover:bg-[var(--tile-bg)]'
                      }`}
                    >
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2 min-w-0">
                          <span className="font-medium text-[var(--fg-primary)] truncate">{t.name}</span>
                          <Badge tone={stateTone(t.state)}>{STATE_LABELS[t.state] || t.state || '未知'}</Badge>
                        </div>
                        <div className="text-[11px] text-[var(--fg-muted)] mt-0.5 truncate">
                          {t.tag || `刷流-${t.site_name || '站点'}`}
                        </div>
                      </td>
                      <td className="px-3 py-3 text-[var(--fg-secondary)] whitespace-nowrap">
                        {t.site_name || '站点已删除'}
                        <div className="text-[11px] text-[var(--fg-muted)]">{t.downloader || '-'}</div>
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {stat.active || 0} / {stat.count || 0}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {fmtBytes(t.seeding_size)}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums whitespace-nowrap text-[var(--fg-primary)]">
                        {fmtBytes(stat.uploaded)}
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex items-center justify-end gap-1">
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            title="立即刷流"
                            aria-label="立即刷流"
                            disabled={busy !== null}
                            onClick={(e: any) => {
                              e.stopPropagation()
                              void runTask(t.id, 'run')
                            }}
                          >
                            <Play className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            title="立即检查"
                            aria-label="立即检查"
                            disabled={busy !== null}
                            onClick={(e: any) => {
                              e.stopPropagation()
                              void runTask(t.id, 'check')
                            }}
                          >
                            <CheckCircle2 className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            title="编辑任务"
                            aria-label="编辑任务"
                            disabled={busy !== null}
                            onClick={(e: any) => {
                              e.stopPropagation()
                              void openEdit(t.id)
                            }}
                          >
                            <Edit3 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </Surface>
      {selectedId ? renderDetail() : null}
    </div>
  )

  const renderSettings = () => (
    <div className="space-y-4">
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title="全局设置"
          description="对所有刷流任务生效的默认开关与限额"
          actions={<Badge tone={settingsDraft.enabled ? 'ok' : 'neutral'}>{settingsDraft.enabled ? '插件已启用' : '插件已禁用'}</Badge>}
        />

        <div className="space-y-2">
          <SettingRow
            title="启用插件"
            description="按任务计划自动刷流与检查；关闭后仅保留手动操作"
            control={<Switch checked={Boolean(settingsDraft.enabled)} onCheckedChange={(v: boolean) => setSettingsDraft((p: any) => ({ ...p, enabled: v }))} />}
          />
          <SettingRow
            title="在侧栏显示入口"
            description="控制导航栏中的「站点刷流」入口"
            control={<Switch checked={Boolean(settingsDraft.show_sidebar_nav)} onCheckedChange={(v: boolean) => setSettingsDraft((p: any) => ({ ...p, show_sidebar_nav: v }))} />}
          />
          <SettingRow
            title="启用全局动态删种"
            description="跨任务、跨下载器汇总做种体积，按预删/条件/兜底优先级降到区间下限"
            control={<Switch checked={Boolean(settingsDraft.global_proxy_delete)} onCheckedChange={(v: boolean) => setSettingsDraft((p: any) => ({ ...p, global_proxy_delete: v }))} />}
          />
        </div>

        <InlineNote tone="info">
          留空表示不限；任务级设置更严格时以任务级为准。全局动态删种阈值支持单值（如 100）或区间（如 50-100）。
        </InlineNote>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          {field(
            '全局保种上限（GB）',
            <Input
              type="number"
              min={0}
              step={0.1}
              placeholder="不限"
              value={settingsDraft.global_disksize == null ? '' : String(settingsDraft.global_disksize)}
              onChange={(e: any) => {
                const raw = e.target.value
                setSettingsDraft((p: any) => ({ ...p, global_disksize: raw === '' ? null : Number(raw) }))
              }}
            />,
          )}
          {field(
            '全局同时下载数',
            <Input
              type="number"
              min={0}
              step={1}
              placeholder="不限"
              value={settingsDraft.global_maxdlcount == null ? '' : String(settingsDraft.global_maxdlcount)}
              onChange={(e: any) => {
                const raw = e.target.value
                setSettingsDraft((p: any) => ({ ...p, global_maxdlcount: raw === '' ? null : Number(raw) }))
              }}
            />,
          )}
          {field(
            '全局总上传上限（KB/s）',
            <Input
              type="number"
              min={0}
              step={0.1}
              placeholder="不限"
              value={settingsDraft.global_maxupspeed == null ? '' : String(settingsDraft.global_maxupspeed)}
              onChange={(e: any) => {
                const raw = e.target.value
                setSettingsDraft((p: any) => ({ ...p, global_maxupspeed: raw === '' ? null : Number(raw) }))
              }}
            />,
          )}
          {field(
            '全局总下载上限（KB/s）',
            <Input
              type="number"
              min={0}
              step={0.1}
              placeholder="不限"
              value={settingsDraft.global_maxdlspeed == null ? '' : String(settingsDraft.global_maxdlspeed)}
              onChange={(e: any) => {
                const raw = e.target.value
                setSettingsDraft((p: any) => ({ ...p, global_maxdlspeed: raw === '' ? null : Number(raw) }))
              }}
            />,
          )}
          {field(
            '全局动态删种阈值（GB）',
            <Input
              value={settingsDraft.global_delete_size_range ?? ''}
              placeholder="100 或 50-100"
              onChange={(e: any) => setSettingsDraft((p: any) => ({ ...p, global_delete_size_range: e.target.value }))}
            />,
            '单值到达后删到该值；区间到达上限后删到下限。',
          )}
        </div>

        <UnsavedChangesBar
          visible={settingsDirty}
          saving={busy === 'save-settings'}
          saveText="保存设置"
          discardText="放弃修改"
          onSave={() => void saveSettings()}
          onDiscard={discardSettings}
        />
      </Surface>
    </div>
  )

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={view}
          onValueChange={(v: any) => setView(v)}
          options={viewOptions}
          size="sm"
          roleMode="tab"
          ariaLabel="刷流工作台视图切换"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button size="sm" variant="secondary" loading={busy === 'load'} disabled={busy !== null} onClick={() => void loadStatus({ resetSettings: true })}>
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </Button>
          {view !== 'settings' && (
            <Button size="sm" variant="primary" disabled={busy !== null} onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              新建任务
            </Button>
          )}
        </div>
      </div>

      {statusError && <InlineNote tone="warn">刷新失败，显示上次数据：{statusError}</InlineNote>}
      {loaded && status && status.enabled === false && (
        <InlineNote tone="warn">插件当前未启用，刷流与检查不会自动运行；在「全局设置」中启用并保存后生效。</InlineNote>
      )}

      {!loaded ? (
        <Surface padding="md">
          <div className="text-xs text-[var(--fg-muted)]">正在加载刷流配置…</div>
        </Surface>
      ) : (
        <>
          {view === 'overview' && renderOverview()}
          {view === 'tasks' && renderTasks()}
          {view === 'settings' && renderSettings()}
        </>
      )}

      <div className="pt-1 text-[11px] text-[var(--fg-muted)]">
        站点刷流 BrushFlow · 致谢原作者 jxxghp、InfinityPacer、Seed680
      </div>

      <Dialog
        open={editorOpen}
        onOpenChange={(open: boolean) => {
          if (taskSaving) return
          setEditorOpen(open)
        }}
      >
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{editingId ? '编辑刷流任务' : '新建刷流任务'}</DialogTitle>
            <DialogDescription>
              {editingId ? '修改后保存，将影响下一次调度与检查。' : '绑定站点与下载器，按条件自动选种并加种。'}
            </DialogDescription>
          </DialogHeader>
          <DialogBody className="space-y-4">
            <SegmentedControl
              value={editorTab}
              onValueChange={(v: any) => setEditorTab(v)}
              options={editorTabOptions}
              size="sm"
              roleMode="tab"
              ariaLabel="任务设置分组"
            />

            {editorTab === 'base' && (
              <div className="space-y-4">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {stringField('任务名称', 'name', { placeholder: '例如：站点刷流-免费种' })}
                  {stringField('下载器标签', 'tag', { placeholder: '留空使用 刷流-站点名' })}
                  {field(
                    '站点',
                    <Select
                      value={String(taskDraft.site_id || '')}
                      onValueChange={(v: string) => updateTask('site_id', Number(v) || 0)}
                      options={siteOptions}
                    />,
                  )}
                  {field(
                    '下载器',
                    <Select
                      value={taskDraft.downloader || ''}
                      onValueChange={(v: string) => updateTask('downloader', v)}
                      options={downloaderOptions}
                    />,
                  )}
                  {stringField('保存路径', 'save_path', { placeholder: '/downloads/brushflow' })}
                  {stringField('下载器分类', 'qb_category', { placeholder: '可选' })}
                  {numberField('刷流间隔（分钟）', 'brush_interval', { min: 1, step: 1, placeholder: '10' })}
                  {numberField('检查间隔（分钟）', 'check_interval', { min: 1, step: 1, placeholder: '5' })}
                  {stringField('每日开启时间段', 'active_time_range', { placeholder: 'HH:MM-HH:MM，可跨午夜' })}
                  {stringField('Cron 表达式（可选）', 'cron', { placeholder: '留空使用刷流间隔，标准 5 段' })}
                </div>
                <div className="space-y-2">
                  <SettingRow
                    title="启用任务"
                    description="关闭后不再自动刷流与检查"
                    control={<Switch checked={Boolean(taskDraft.enabled)} onCheckedChange={(v: boolean) => updateTask('enabled', v)} />}
                  />
                  <SettingRow
                    title="发送加种/删种通知"
                    description="通过宿主通知渠道发送任务事件"
                    control={<Switch checked={Boolean(taskDraft.notify)} onCheckedChange={(v: boolean) => updateTask('notify', v)} />}
                  />
                </div>
              </div>
            )}

            {editorTab === 'select' && (
              <div className="space-y-4">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {field(
                    '促销要求',
                    <Select
                      value={taskDraft.freeleech || ''}
                      onValueChange={(v: string) => updateTask('freeleech', v)}
                      options={[
                        { value: 'free', label: '免费（下载倍率 0）' },
                        { value: '2xfree', label: '免费 + 双倍上传' },
                        { value: '', label: '不限促销' },
                      ]}
                    />,
                  )}
                  {field(
                    'H&R 过滤',
                    <Select
                      value={taskDraft.hr || 'yes'}
                      onValueChange={(v: string) => updateTask('hr', v)}
                      options={[
                        { value: 'yes', label: '排除 H&R' },
                        { value: 'no', label: '不排除 H&R' },
                      ]}
                    />,
                  )}
                  {stringField('包含正则（标题/描述）', 'include', { placeholder: 'Go RE2，例如 4K|2160p' })}
                  {stringField('排除正则', 'exclude', { placeholder: '例如 CAM|TS' })}
                  {stringField('种子大小（GB）', 'size', { placeholder: '单值=下限；区间如 10-80' })}
                  {stringField('做种人数', 'seeder', { placeholder: '单值=上限；区间如 1-50' })}
                  {stringField('发布时间（分钟）', 'pubtime', { placeholder: '单值=上限；区间如 0-120' })}
                  {numberField('站点时区偏移（小时）', 'timezone_offset', { step: 0.5, placeholder: '0' })}
                  {numberField('任务保种上限（GB）', 'disksize', { min: 0, step: 0.1 })}
                  {numberField('同时下载数', 'maxdlcount', { min: 0, step: 1 })}
                  {numberField('任务总上传上限（KB/s）', 'maxupspeed', { min: 0, step: 0.1 })}
                  {numberField('任务总下载上限（KB/s）', 'maxdlspeed', { min: 0, step: 0.1 })}
                  {numberField('单种上传限速（KB/s）', 'up_speed', { min: 0, step: 0.1 })}
                  {numberField('单种下载限速（KB/s）', 'dl_speed', { min: 0, step: 0.1 })}
                  {stringField('动态删种阈值（GB）', 'delete_size_range', { placeholder: '单值 500 或区间 300-500', hint: '启用动态体积删种后生效' })}
                  {field(
                    '选种来源',
                    <Select
                      value={taskDraft.rss_support ? 'true' : 'false'}
                      onValueChange={(v: string) => updateTask('rss_support', v === 'true')}
                      options={[
                        { value: 'false', label: '站点浏览（推荐）' },
                        { value: 'true', label: 'RSS（当前版本仍走站点浏览）' },
                      ]}
                    />,
                    '当前版本 RSS 模式仍使用站点浏览。',
                  )}
                </div>
                <div className="space-y-2">
                  <SettingRow
                    title="排除订阅内容"
                    description="含 TMDB 中英文标题别名缓存，避免刷流与订阅重复"
                    control={<Switch checked={Boolean(taskDraft.except_subscribe)} onCheckedChange={(v: boolean) => updateTask('except_subscribe', v)} />}
                  />
                  <SettingRow
                    title="促销到期即删未完成下载"
                    description="仅 free / 2xfree 生效"
                    control={<Switch checked={Boolean(taskDraft.del_no_free)} onCheckedChange={(v: boolean) => updateTask('del_no_free', v)} />}
                  />
                  <SettingRow
                    title="启用动态体积删种"
                    description="任务保种体积超过阈值时，按预删/条件/兜底优先级清理"
                    control={<Switch checked={Boolean(taskDraft.proxy_delete)} onCheckedChange={(v: boolean) => updateTask('proxy_delete', v)} />}
                  />
                </div>
              </div>
            )}

            {editorTab === 'delete' && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                {numberField('做种时间（小时）', 'seed_time', { min: 0, step: 0.1 })}
                {numberField('H&R 做种时间（小时）', 'hr_seed_time', { min: 0, step: 0.1 })}
                {numberField('分享率阈值', 'seed_ratio', { min: 0, step: 0.01, hint: 'H&R 种子仅在分享率阈值 ≥ 1.0 时才按分享率豁免删除' })}
                {numberField('上传量阈值（GB）', 'seed_size', { min: 0, step: 0.1 })}
                {numberField('下载超时（小时）', 'download_time', { min: 0, step: 0.1 })}
                {numberField('平均上传速度低于（KB/s）', 'seed_avgspeed', { min: 0, step: 0.1, placeholder: '做种满 30 分钟后生效' })}
                {numberField('无活动时间（分钟）', 'seed_inactivetime', { min: 0, step: 1 })}
                {numberField('已删除记录归档（天）', 'auto_archive_days', { min: 0, step: 0.5, placeholder: '不自动归档' })}
                <div className="sm:col-span-2">
                  {stringField('删种排除标签（逗号分隔）', 'delete_except_tags', { placeholder: '含这些标签的种子永不删除' })}
                </div>
              </div>
            )}

            {editorTab === 'ratio' && (
              <div className="space-y-4">
                <div className="space-y-2">
                  <SettingRow
                    title="启用站点账号分享率控制"
                    description="读取站点最新用户统计；达到目标后暂停新增下载"
                    control={<Switch checked={Boolean(taskDraft.site_ratio_control)} onCheckedChange={(v: boolean) => updateTask('site_ratio_control', v)} />}
                  />
                </div>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {numberField('目标分享率', 'site_ratio_target', { min: 0, step: 0.01, placeholder: '启用控制时必填' })}
                </div>

                <div className="space-y-2">
                  <SettingRow
                    title="严格准入"
                    description="仅免费、排除订阅、最短免费时长；严格准入任务不会自动删种"
                    control={<Switch checked={Boolean(taskDraft.strict_admission)} onCheckedChange={(v: boolean) => updateTask('strict_admission', v)} />}
                  />
                  <SettingRow
                    title="站点全站考核"
                    description="所有种子按 H&R 保护"
                    control={<Switch checked={Boolean(taskDraft.site_hr_active)} onCheckedChange={(v: boolean) => updateTask('site_hr_active', v)} />}
                  />
                  <SettingRow
                    title="跳过站点下载确认提示"
                    description="Neo 取种链不需要跳过站点提示页"
                    control={<Switch checked={Boolean(taskDraft.site_skip_tips)} onCheckedChange={(v: boolean) => updateTask('site_skip_tips', v)} />}
                  />
                </div>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {numberField('最短免费剩余（分钟）', 'min_free_minutes', { min: 0, step: 1, placeholder: '严格准入使用' })}
                  {stringField('免考核标签', 'non_hr_label', { placeholder: '站点明确表示免考核的标签' })}
                </div>
                <InlineNote tone="info">
                  严格准入门槛下，候选需满足：排除订阅、仅选免费、H&amp;R 策略可核对、免考核标签匹配、免费剩余时间覆盖下载所需时间。
                </InlineNote>
              </div>
            )}
          </DialogBody>
          <DialogFooter>
            <Button variant="ghost" size="sm" disabled={taskSaving} onClick={() => setEditorOpen(false)}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={taskSaving} onClick={() => void saveTask()}>
              <Save className="h-3.5 w-3.5" />
              保存任务
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Confirm
        open={Boolean(confirm)}
        onOpenChange={(next: boolean) => {
          if (!next && (busy === 'delete' || busy === 'clear')) return
          if (!next) setConfirm(null)
        }}
        title={confirm?.kind === 'delete' ? '确认删除刷流任务' : '确认清除任务数据'}
        description={
          confirm?.kind === 'delete'
            ? `将删除任务「${confirm?.name || ''}」及托管记录；下载器中的种子不会删除。此操作不可撤销。`
            : `将清除任务「${confirm?.name || ''}」的种子记录、归档与运行记录；下载器中的种子不会删除。`
        }
        confirmText={confirm?.kind === 'delete' ? '删除任务' : '清除数据'}
        tone="danger"
        loading={busy === 'delete' || busy === 'clear'}
        onConfirm={() => void doConfirm()}
      />
    </div>
  )
}
