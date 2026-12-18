import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

const APPROVAL_STATUS_META: Record<string, { label: string; tone: 'warn' | 'ok' | 'info' | 'err' | 'neutral' }> = {
  pending: { label: '待审批', tone: 'warn' },
  approved: { label: '已通过', tone: 'ok' },
  manual: { label: '已手动入库', tone: 'info' },
  rejected: { label: '已拒绝', tone: 'err' },
}

interface EmbyPolicyForm {
  is_admin: boolean
  is_disabled: boolean
  is_hidden: boolean
  enable_all_folders: boolean
  enabled_folders: string[]
  enable_remote_access: boolean
  enable_downloading: boolean
  enable_video_transcoding: boolean
  enable_audio_transcoding: boolean
  simultaneous_stream_limit: number
}

const DEFAULT_POLICY: EmbyPolicyForm = {
  is_admin: false,
  is_disabled: false,
  is_hidden: false,
  enable_all_folders: true,
  enabled_folders: [],
  enable_remote_access: true,
  enable_downloading: false,
  enable_video_transcoding: true,
  enable_audio_transcoding: true,
  simultaneous_stream_limit: 0,
}

interface AccessConfig {
  enabled: boolean
  allow_mode: string
  allowed_servers: string[]
  allow_emby_admin: boolean
  subscribe_approval_enabled: boolean
  approval_notify_telegram: boolean
  approval_tg_chat_id: string
  [key: string]: any
}

const DEFAULT_ACCESS_CONFIG: AccessConfig = {
  enabled: true,
  allow_mode: 'all',
  allowed_servers: [],
  allow_emby_admin: true,
  subscribe_approval_enabled: false,
  approval_notify_telegram: true,
  approval_tg_chat_id: '',
}

function formatShortTime(raw?: string | null): string {
  if (!raw) return ''
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return String(raw).slice(0, 16)
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const mi = String(d.getMinutes()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}`
}

async function copyTextSafe(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // HTTP 非安全上下文或权限受限时自动降级 execCommand
    }
  }
  if (typeof document === 'undefined') return false
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.top = '-9999px'
    ta.style.left = '-9999px'
    document.body.appendChild(ta)
    ta.focus()
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

/**
 * EmbyUserManager 统一工作台面板（零独立 React 打包，对齐主站 Quiet Workbench 原语）。
 */
export default function EmbyUserManagerPanel({ pluginId = 'EmbyUserManager', sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide } = sdk
  const {
    Surface,
    SectionHeader,
    SegmentedControl,
    InlineNote,
    EmptyState,
    Button,
    Badge,
    StatusDot,
    Input,
    SearchInput,
    NumberInput,
    Label,
    Select,
    Switch,
    Checkbox,
    ConfirmDialog,
    Skeleton,
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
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
    UserPlus,
    RefreshCw,
    Check,
    X,
    Trash2,
    Shield,
    Save,
    Users,
    Edit3,
    Copy,
    Folder,
    Film,
    KeyRound,
  } = lucide

  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [servers, setServers] = useState<any[]>([])
  const [users, setUsers] = useState<any[]>([])
  const [approvals, setApprovals] = useState<any[]>([])
  const [userSearch, setUserSearch] = useState('')
  const [userAccessFilter, setUserAccessFilter] = useState<'all' | 'allowed' | 'blocked'>('all')
  const [approvalFilter, setApprovalFilter] = useState<'all' | 'pending' | 'done'>('all')
  const [activeTab, setActiveTab] = useState<'users' | 'approvals' | 'policy'>('users')
  const [confirmClearApprovalsOpen, setConfirmClearApprovalsOpen] = useState(false)
  const [config, setConfig] = useState<AccessConfig>(DEFAULT_ACCESS_CONFIG)
  const [savedConfig, setSavedConfig] = useState<AccessConfig>(DEFAULT_ACCESS_CONFIG)
  const [busy, setBusy] = useState<string | null>(null)

  // 新建用户弹窗与生成密码结果横幅
  const [createOpen, setCreateOpen] = useState(false)
  const [newUser, setNewUser] = useState({
    server: '',
    username: '',
    password: '',
    copy_from_user_id: '',
    add_to_whitelist: false,
    add_to_approval_bypass: false,
  })
  const [createdBanner, setCreatedBanner] = useState<{ server: string; username: string; password: string } | null>(null)

  // 管理用户弹窗（完整 Emby Policy / 媒体库 / 改名 / 改密 / MP 状态 / 用户订阅）
  const [manageUser, setManageUser] = useState<any | null>(null)
  const [manageTab, setManageTab] = useState<'account' | 'subscribes'>('account')
  const [manageServer, setManageServer] = useState('')
  const [manageLoading, setManageLoading] = useState(false)
  const [manageUserId, setManageUserId] = useState('')
  const [manageNewName, setManageNewName] = useState('')
  const [manageNewPassword, setManageNewPassword] = useState('')
  const [manageMpActive, setManageMpActive] = useState(true)
  const [manageFolders, setManageFolders] = useState<Array<{ id: string; name: string }>>([])
  const [managePolicy, setManagePolicy] = useState<EmbyPolicyForm>(DEFAULT_POLICY)
  const [manageSubs, setManageSubs] = useState<any[]>([])
  const [manageSubsLoading, setManageSubsLoading] = useState(false)

  // 可选范围删除弹窗
  const [deleteTarget, setDeleteTarget] = useState<any | null>(null)
  const [deleteOpts, setDeleteOpts] = useState({
    delete_from_emby: true,
    delete_mp_user: true,
    delete_subscribes: false,
  })

  const loadAll = async () => {
    setBusy('load')
    try {
      const [ov, appr] = await Promise.all([
        api.get(`${base}/overview`).catch(() => ({ data: {} })),
        api.get(`${base}/approvals`).catch(() => ({ data: [] })),
      ])
      const d = ov?.data || {}
      const srvList = Array.isArray(d.servers) ? d.servers : []
      setServers(srvList)
      setUsers(Array.isArray(d.users) ? d.users : [])
      if (d.config) {
        const nextCfg: AccessConfig = {
          ...DEFAULT_ACCESS_CONFIG,
          ...d.config,
          allowed_servers: Array.isArray(d.config.allowed_servers) ? d.config.allowed_servers : [],
        }
        setConfig(nextCfg)
        setSavedConfig(nextCfg)
      }
      if (srvList.length > 0) {
        setNewUser(p => (p.server ? p : { ...p, server: srvList[0].name }))
      }
      const apprRaw = Array.isArray(appr?.data) ? appr.data : appr?.data?.items || []
      setApprovals(apprRaw.length > 0 ? apprRaw : Array.isArray(d.approvals) ? d.approvals : [])
    } finally {
      setBusy(null)
    }
  }

  useEffect(() => {
    void loadAll()
  }, [])

  // 加载单个 Emby 用户的实时策略与媒体库列表
  const loadEmbyDetail = async (userRow: any, targetServer: string) => {
    const acc = userRow?.server_accounts?.[targetServer]
    const uid = acc?.user_id || userRow?.emby_id || ''
    setManageServer(targetServer)
    setManageUserId(uid)
    if (!uid) {
      setManageFolders([])
      setManagePolicy(DEFAULT_POLICY)
      return
    }
    setManageLoading(true)
    try {
      const res = await api.get(`${base}/emby/user`, { server: targetServer, user_id: uid })
      const d = res?.data || {}
      if (res?.success === false) {
        toast.error(res?.message || '读取 Emby 用户策略失败')
      }
      const pol = d.policy || {}
      setManagePolicy({
        is_admin: Boolean(pol.is_admin),
        is_disabled: Boolean(pol.is_disabled),
        is_hidden: Boolean(pol.is_hidden),
        enable_all_folders: pol.enable_all_folders !== false,
        enabled_folders: Array.isArray(pol.enabled_folders) ? pol.enabled_folders.map(String) : [],
        enable_remote_access: pol.enable_remote_access !== false,
        enable_downloading: Boolean(pol.enable_downloading),
        enable_video_transcoding: pol.enable_video_transcoding !== false,
        enable_audio_transcoding: pol.enable_audio_transcoding !== false,
        simultaneous_stream_limit: Number(pol.simultaneous_stream_limit) || 0,
      })
      const fList = Array.isArray(d.folders)
        ? d.folders
        : servers.find(s => s.name === targetServer)?.folders || []
      setManageFolders(
        fList
          .map((f: any) => ({ id: String(f.id ?? f.Id ?? ''), name: String(f.name ?? f.Name ?? '') }))
          .filter((f: any) => f.id && f.name),
      )
    } catch (err: any) {
      toast.error(err?.message || '加载用户策略失败')
    } finally {
      setManageLoading(false)
    }
  }

  const loadUserSubscribes = async (username: string) => {
    setManageSubsLoading(true)
    try {
      const res = await api.get(`${base}/user/subscribes`, { username })
      setManageSubs(Array.isArray(res?.data) ? res.data : [])
    } catch {
      setManageSubs([])
    } finally {
      setManageSubsLoading(false)
    }
  }

  const openManageDialog = (userRow: any, initialTab: 'account' | 'subscribes' = 'account') => {
    const firstSrv = (userRow.emby_servers && userRow.emby_servers[0]) || ''
    setManageUser(userRow)
    setManageTab(initialTab)
    setManageNewName(userRow.username || '')
    setManageNewPassword('')
    setManageMpActive(userRow.is_active !== false)
    setManageSubs([])
    if (firstSrv) {
      void loadEmbyDetail(userRow, firstSrv)
    } else {
      setManageServer('')
      setManageUserId('')
      setManageFolders([])
      setManagePolicy(DEFAULT_POLICY)
    }
    void loadUserSubscribes(userRow.username)
  }

  const saveManagedUser = async () => {
    if (!manageUser) return
    setBusy('save-user')
    try {
      if (manageUserId) {
        const nextName = manageNewName.trim()
        const payload: Record<string, any> = {
          server: manageServer,
          user_id: manageUserId,
          username: manageUser.username,
          new_username: nextName || manageUser.username,
          policy: managePolicy,
        }
        if (manageNewPassword.trim()) {
          payload.change_password = true
          payload.new_password = manageNewPassword.trim()
        }
        if (manageUser.registered_in_mp) {
          payload.mp_is_active = manageMpActive
        }
        const res = await api.post(`${base}/emby/user/update`, payload)
        if (res?.success === false) {
          toast.error(res?.message || '保存用户信息失败')
          return
        }
        toast.success(res?.message || '用户信息已更新')
      } else if (manageUser.registered_in_mp) {
        const res = await api.post(`${base}/user/status`, {
          username: manageUser.username,
          is_active: manageMpActive,
        })
        if (res?.success === false) {
          toast.error(res?.message || '更新状态失败')
          return
        }
        toast.success(res?.message || '本地账号状态已更新')
      }
      setManageUser(null)
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '保存失败')
    } finally {
      setBusy(null)
    }
  }

  const createUser = async () => {
    if (!newUser.username.trim()) {
      toast.error('请输入用户名')
      return
    }
    setBusy('create')
    try {
      const res = await api.post(`${base}/emby/user/create`, {
        server: newUser.server || servers[0]?.name || '',
        username: newUser.username.trim(),
        password: newUser.password.trim(),
        copy_from_user_id: newUser.copy_from_user_id,
        add_to_whitelist: newUser.add_to_whitelist,
        add_to_approval_bypass: newUser.add_to_approval_bypass,
      })
      if (res?.success === false) {
        toast.error(res.message || '新建用户失败')
      } else {
        toast.success(res?.message || `已创建用户 ${newUser.username}`)
        if (res?.data?.password) {
          setCreatedBanner({
            server: res.data.server || newUser.server || '',
            username: res.data.username || newUser.username.trim(),
            password: res.data.password,
          })
        }
        setCreateOpen(false)
        setNewUser(p => ({
          ...p,
          username: '',
          password: '',
          add_to_whitelist: false,
          add_to_approval_bypass: false,
        }))
        void loadAll()
      }
    } catch (err: any) {
      toast.error(err?.message || '新建用户失败')
    } finally {
      setBusy(null)
    }
  }

  const toggleAccessList = async (username: string, listType: 'whitelist' | 'blacklist' | 'approval_bypass', add: boolean) => {
    const lockKey = `access-${username}`
    if (busy === lockKey) return
    setBusy(lockKey)
    try {
      const res = await api.post(`${base}/user/access-list`, { username, list_type: listType, action: add ? 'add' : 'remove' })
      if (res?.success === false) {
        toast.error(res?.message || '操作失败')
        return
      }
      toast.success(res?.message || '权限已更新')
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '操作失败')
    } finally {
      setBusy(null)
    }
  }

  const clearProcessedApprovals = async () => {
    if (busy === 'clear-approvals') return
    setBusy('clear-approvals')
    try {
      const res = await api.post(`${base}/approval/clear`, {})
      if (res?.success === false) {
        toast.error(res?.message || '清理已处理记录失败')
        return
      }
      setConfirmClearApprovalsOpen(false)
      toast.success(res?.message || '已清理历史记录')
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '清理已处理记录失败')
    } finally {
      setBusy(null)
    }
  }

  const openDeleteDialog = (u: any) => {
    const hasEmby = Array.isArray(u.emby_servers) && u.emby_servers.length > 0
    setDeleteTarget(u)
    setDeleteOpts({
      delete_from_emby: hasEmby,
      delete_mp_user: Boolean(u.registered_in_mp ?? true),
      delete_subscribes: false,
    })
  }

  const confirmDeleteUser = async () => {
    if (!deleteTarget) return
    if (!deleteOpts.delete_from_emby && !deleteOpts.delete_mp_user && !deleteOpts.delete_subscribes) {
      toast.error('请至少选择一项要清理的内容')
      return
    }
    setBusy('delete')
    try {
      const res = await api.post(`${base}/user/delete`, {
        username: deleteTarget.username,
        emby_servers: deleteTarget.emby_servers || [],
        delete_from_emby: deleteOpts.delete_from_emby,
        delete_mp_user: deleteOpts.delete_mp_user,
        delete_subscribes: deleteOpts.delete_subscribes,
      })
      if (res?.success === false) {
        toast.error(res?.message || '删除用户失败')
        return
      }
      toast.success(res?.message || `已处理用户 ${deleteTarget.username}`)
      setDeleteTarget(null)
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '删除用户失败')
    } finally {
      setBusy(null)
    }
  }

  const handleApproval = async (requestId: string, decision: 'approve' | 'manual' | 'reject') => {
    setBusy(`appr-${requestId}`)
    try {
      const res = await api.post(`${base}/approval/action`, { request_id: requestId, action: decision })
      if (res?.success === false) {
        toast.error(res?.message || '审批失败')
        return
      }
      toast.success(res?.message || '审批已处理')
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '审批失败')
    } finally {
      setBusy(null)
    }
  }

  const saveConfig = async () => {
    setBusy('cfg')
    try {
      const res = await api.post(`${base}/config`, config)
      if (res?.success === false) {
        toast.error(res?.message || '保存失败')
        return
      }
      toast.success(res?.message || '准入设置已保存')
      setSavedConfig(config)
      void loadAll()
    } catch (err: any) {
      toast.error(err?.message || '保存失败')
    } finally {
      setBusy(null)
    }
  }

  const discardConfig = () => {
    setConfig(savedConfig)
  }

  const toggleAllowedServer = (name: string) => {
    setConfig((p: AccessConfig) => {
      const cur: string[] = Array.isArray(p.allowed_servers) ? p.allowed_servers : []
      const next = cur.includes(name) ? cur.filter(s => s !== name) : [...cur, name]
      return { ...p, allowed_servers: next }
    })
  }

  const toggleManageFolder = (id: string) => {
    setManagePolicy(p => ({
      ...p,
      enabled_folders: p.enabled_folders.includes(id)
        ? p.enabled_folders.filter(x => x !== id)
        : [...p.enabled_folders, id],
    }))
  }

  const pendingApprovals = useMemo(() => approvals.filter((a: any) => a.status === 'pending'), [approvals])
  const totalSubs = useMemo(
    () => users.reduce((acc, u) => acc + (Number(u.total_sub_count ?? u.subscribe_count) || 0), 0),
    [users],
  )

  const configDirty = useMemo(() => {
    return (
      config.allow_mode !== savedConfig.allow_mode ||
      (config.approval_tg_chat_id || '') !== (savedConfig.approval_tg_chat_id || '') ||
      Boolean(config.allow_emby_admin !== false) !== Boolean(savedConfig.allow_emby_admin !== false) ||
      Boolean(config.subscribe_approval_enabled) !== Boolean(savedConfig.subscribe_approval_enabled) ||
      Boolean(config.approval_notify_telegram) !== Boolean(savedConfig.approval_notify_telegram) ||
      JSON.stringify([...(config.allowed_servers || [])].sort()) !==
        JSON.stringify([...(savedConfig.allowed_servers || [])].sort())
    )
  }, [config, savedConfig])

  const filteredUsers = useMemo(() => {
    const q = userSearch.trim().toLowerCase()
    return users.filter((u: any) => {
      if (userAccessFilter === 'allowed' && u.access_status === 'blocked') return false
      if (userAccessFilter === 'blocked' && u.access_status !== 'blocked') return false
      if (!q) return true
      return `${u.username || ''} ${(u.emby_servers || []).join(' ')}`.toLowerCase().includes(q)
    })
  }, [users, userSearch, userAccessFilter])

  const filteredApprovals = useMemo(() => {
    if (approvalFilter === 'pending') return approvals.filter((a: any) => a.status === 'pending')
    if (approvalFilter === 'done') return approvals.filter((a: any) => a.status !== 'pending')
    return approvals
  }, [approvals, approvalFilter])

  const mainNavOptions = useMemo(
    () => [
      { value: 'users', label: '成员', badge: users.length },
      {
        value: 'approvals',
        label: '求片审批',
        badge: pendingApprovals.length > 0 ? pendingApprovals.length : undefined,
      },
      { value: 'policy', label: '准入设置' },
    ],
    [users.length, pendingApprovals.length],
  )

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧唯一 SegmentedControl 主视图切换 + 右侧 ≤2 个高频动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={(v: string) => setActiveTab(v as 'users' | 'approvals' | 'policy')}
          options={mainNavOptions}
          roleMode="tab"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button size="sm" variant="secondary" loading={busy === 'load'} onClick={() => void loadAll()}>
            <RefreshCw className="h-3.5 w-3.5" /> 刷新
          </Button>
          <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)}>
            <UserPlus className="h-3.5 w-3.5" /> 新建用户
          </Button>
        </div>
      </div>

      {/* 2. 可选状态提示条：新建用户密码凭据横幅（可一键复制） */}
      {createdBanner && (
        <InlineNote tone="ok">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0 flex-wrap">
              <span className="font-medium text-[var(--fg-primary)]">
                已创建账号（{createdBanner.server}）：
              </span>
              <span className="font-mono text-[var(--fg-primary)] mp-privacy">
                {createdBanner.username} / {createdBanner.password}
              </span>
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <Button
                size="xs"
                variant="secondary"
                onClick={async () => {
                  const ok = await copyTextSafe(
                    `服务器：${createdBanner.server}\n账号：${createdBanner.username}\n密码：${createdBanner.password}`,
                  )
                  if (ok) toast.info('已复制账号与密码')
                  else toast.error('复制失败，请手动选中账号与密码复制')
                }}
              >
                <Copy className="h-3 w-3" /> 复制凭据
              </Button>
              <Button
                size="icon-xs"
                variant="ghost"
                aria-label="关闭提示"
                onClick={() => setCreatedBanner(null)}
              >
                <X className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示） */}
      {activeTab === 'users' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile label="Emby 服务器" value={servers.length} tone="accent" icon={<Users className="h-4 w-4" />} />
          <MetricTile label="成员总数" value={users.length} tone="neutral" />
          <MetricTile label="名下订阅" value={totalSubs} tone="info" />
          <MetricTile
            label="待审批求片"
            value={pendingApprovals.length}
            tone={pendingApprovals.length > 0 ? 'warn' : 'neutral'}
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {activeTab === 'users' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
            <SectionHeader
              title="Emby 成员列表"
              description="管理多服务器 Emby 账号策略、登录准入与求片免审权限"
              actions={
                <div className="flex items-center gap-2 flex-wrap">
                  {users.length > 0 && (
                    <SegmentedControl
                      value={userAccessFilter}
                      onValueChange={(v: string) => setUserAccessFilter(v as 'all' | 'allowed' | 'blocked')}
                      options={[
                        { value: 'all', label: '全部' },
                        { value: 'allowed', label: '可登录' },
                        { value: 'blocked', label: '已拦截' },
                      ]}
                    />
                  )}
                  {users.length > 3 && (
                    <SearchInput
                      size="sm"
                      value={userSearch}
                      onValueChange={setUserSearch}
                      placeholder="搜索成员..."
                      className="w-40 sm:w-48"
                    />
                  )}
                </div>
              }
            />
          </div>

          <div className="overflow-x-auto">
            <table className="w-full text-left border-collapse text-xs">
              <thead>
                <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[var(--fg-muted)] mp-text-ui">
                  <th className="px-4 py-2 font-medium">成员</th>
                  <th className="px-3 py-2 font-medium">服务器</th>
                  <th className="px-3 py-2 font-medium">权限与准入</th>
                  <th className="px-3 py-2 font-medium">订阅</th>
                  <th className="px-4 py-2 font-medium text-right">管理操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredUsers.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-4 py-10 text-center text-[var(--fg-muted)]">
                      {users.length === 0 ? '暂无 Emby 成员' : '没有匹配的成员'}
                    </td>
                  </tr>
                ) : (
                  filteredUsers.map((u: any) => {
                    const exempt = Boolean(u.in_approval_bypass ?? u.is_approval_bypass ?? u.is_exempt)
                    const inBlacklist = Boolean(u.in_blacklist ?? u.is_blacklisted)
                    const inWhitelist = Boolean(u.in_whitelist ?? u.is_whitelisted)
                    const subCount = Number(u.total_sub_count ?? u.subscribe_count ?? 0)
                    const isBlocked =
                      u.access_status === 'blocked' || u.emby_is_disabled || inBlacklist || u.is_active === false
                    const lastActive = formatShortTime(u.last_activity_date || u.last_login_date)

                    return (
                      <tr
                        key={u.username}
                        className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors"
                      >
                        <td className="px-4 py-2.5">
                          <div className="flex items-center gap-2">
                            <StatusDot status={isBlocked ? 'err' : 'ok'} />
                            <span className="font-medium text-[var(--fg-primary)] mp-privacy">{u.username}</span>
                            {u.emby_is_admin && <Badge tone="info">管理员</Badge>}
                            {u.emby_is_disabled && <Badge tone="err">Emby 禁用</Badge>}
                            {u.registered_in_mp && u.is_active === false && <Badge tone="warn">MP 停用</Badge>}
                          </div>
                          {lastActive && (
                            <div className="mp-text-ui text-[var(--fg-muted)] pl-4 mt-0.5 font-mono tabular-nums">
                              活跃 {lastActive}
                            </div>
                          )}
                        </td>
                        <td className="px-3 py-2.5">
                          <div className="flex flex-wrap gap-1.5">
                            {(u.emby_servers || []).length > 0 ? (
                              (u.emby_servers || []).map((s: string) => (
                                <Badge key={s} tone="neutral">
                                  {s}
                                </Badge>
                              ))
                            ) : (
                              <span className="text-[var(--fg-muted)]">仅本地</span>
                            )}
                          </div>
                        </td>
                        <td className="px-3 py-2.5">
                          <div className="flex flex-wrap gap-1.5" title={u.access_reason || ''}>
                            {inWhitelist && <Badge tone="info">白名单</Badge>}
                            {exempt && <Badge tone="ok">求片免审</Badge>}
                            {inBlacklist && <Badge tone="err">黑名单</Badge>}
                            {u.access_status === 'blocked' && !inBlacklist && (
                              <Badge tone="warn">{u.access_reason || '受限'}</Badge>
                            )}
                            {!inWhitelist && !exempt && !inBlacklist && u.access_status !== 'blocked' && (
                              <Badge tone="neutral">普通成员</Badge>
                            )}
                          </div>
                        </td>
                        <td className="px-3 py-2.5">
                          <Button
                            size="xs"
                            variant="secondary"
                            className="font-mono tabular-nums"
                            onClick={() => openManageDialog(u, 'subscribes')}
                            title="查看该用户的订阅"
                          >
                            <Film className="h-3 w-3 opacity-70" />
                            {subCount}
                          </Button>
                        </td>
                        <td className="px-4 py-2.5">
                          <div className="flex items-center justify-end gap-1.5 flex-wrap">
                            <Button size="xs" variant="tonal" onClick={() => openManageDialog(u, 'account')}>
                              <Edit3 className="h-3 w-3" /> 管理
                            </Button>
                            {config.allow_mode === 'whitelist' && (
                              <Button
                                size="xs"
                                variant={inWhitelist ? 'tonal' : 'secondary'}
                                disabled={busy === `access-${u.username}`}
                                onClick={() => void toggleAccessList(u.username, 'whitelist', !inWhitelist)}
                              >
                                {inWhitelist ? '移出白名单' : '白名单'}
                              </Button>
                            )}
                            <Button
                              size="xs"
                              variant={exempt ? 'tonal' : 'secondary'}
                              disabled={busy === `access-${u.username}`}
                              onClick={() => void toggleAccessList(u.username, 'approval_bypass', !exempt)}
                            >
                              {exempt ? '取消免审' : '免审'}
                            </Button>
                            <Button
                              size="xs"
                              variant="ghost"
                              disabled={busy === `access-${u.username}`}
                              onClick={() => void toggleAccessList(u.username, 'blacklist', !inBlacklist)}
                            >
                              <Shield className="h-3 w-3" /> {inBlacklist ? '解封' : '拉黑'}
                            </Button>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              onClick={() => openDeleteDialog(u)}
                              title="删除成员"
                            >
                              <Trash2 className="h-3.5 w-3.5 text-[var(--status-err)]" />
                            </Button>
                          </div>
                        </td>
                      </tr>
                    )
                  })
                )}
              </tbody>
            </table>
          </div>
        </Surface>
      )}

      {activeTab === 'approvals' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)]">
            <SectionHeader
              title="求片审批队列"
              description="审核普通成员发起的媒体订阅申请，支持自动通过、标记手动入库或拒绝"
              actions={
                <div className="flex items-center gap-2 flex-wrap">
                  <SegmentedControl
                    value={approvalFilter}
                    onValueChange={(v: string) => setApprovalFilter(v as 'all' | 'pending' | 'done')}
                    options={[
                      { value: 'all', label: '全部', badge: approvals.length },
                      { value: 'pending', label: '待审批', badge: pendingApprovals.length },
                      { value: 'done', label: '已处理', badge: approvals.length - pendingApprovals.length },
                    ]}
                  />
                  {approvals.some((a: any) => a.status !== 'pending') && (
                    <Button
                      size="xs"
                      variant="ghost"
                      loading={busy === 'clear-approvals'}
                      disabled={busy === 'clear-approvals'}
                      onClick={() => setConfirmClearApprovalsOpen(true)}
                    >
                      清理已处理
                    </Button>
                  )}
                </div>
              }
            />
          </div>

          <div className="divide-y divide-[var(--border-subtle)]">
            {filteredApprovals.length === 0 ? (
              <EmptyState title="暂无求片审批" description="开启普通成员求片审批后，待处理申请会展示在这里。" />
            ) : (
              filteredApprovals.map((a: any) => {
                const st = APPROVAL_STATUS_META[a.status] || { label: a.status, tone: 'neutral' as const }
                const reqId = a.request_id || a.id
                const title = a.title || a.name || '未命名求片'
                const seasonText = a.season != null ? `第 ${a.season} 季` : ''
                return (
                  <div
                    key={a.id || reqId}
                    className="px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 hover:bg-[var(--tile-bg)] transition-colors"
                  >
                    <div className="min-w-0 space-y-1">
                      <div className="flex items-center gap-2 flex-wrap">
                        <Badge tone={st.tone}>{st.label}</Badge>
                        <span className="text-[13px] font-semibold text-[var(--fg-primary)] mp-privacy">{title}</span>
                        {seasonText && <Badge tone="neutral">{seasonText}</Badge>}
                        {a.year && <span className="text-xs font-mono tabular-nums text-[var(--fg-muted)]">({a.year})</span>}
                        <span className="text-xs text-[var(--fg-muted)] mp-privacy">· {a.username}</span>
                        {a.created_at && (
                          <span className="mp-text-ui font-mono tabular-nums text-[var(--fg-muted)]">{a.created_at}</span>
                        )}
                      </div>
                      {(a.note || a.overview) && (
                        <div className="text-xs text-[var(--fg-secondary)] line-clamp-1">{a.note || a.overview}</div>
                      )}
                    </div>
                    {a.status === 'pending' && (
                      <div className="flex items-center gap-1.5 shrink-0">
                        <Button
                          size="xs"
                          variant="primary"
                          loading={busy === `appr-${reqId}`}
                          onClick={() => void handleApproval(reqId, 'approve')}
                        >
                          <Check className="h-3 w-3" /> 通过
                        </Button>
                        <Button
                          size="xs"
                          variant="secondary"
                          loading={busy === `appr-${reqId}`}
                          onClick={() => void handleApproval(reqId, 'manual')}
                        >
                          手动入库
                        </Button>
                        <Button
                          size="xs"
                          variant="danger"
                          loading={busy === `appr-${reqId}`}
                          onClick={() => void handleApproval(reqId, 'reject')}
                        >
                          <X className="h-3 w-3" /> 拒绝
                        </Button>
                      </div>
                    )}
                  </div>
                )
              })
            )}
          </div>
        </Surface>
      )}

      {activeTab === 'policy' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="准入与审批设置"
            description="配置登录准入模式、允许登录的 Emby 服务器范围及求片审批推送策略"
          />

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <Label>登录准入模式</Label>
              <Select
                value={config.allow_mode || 'all'}
                onValueChange={(v: string) => setConfig((p: AccessConfig) => ({ ...p, allow_mode: v }))}
                options={[
                  { value: 'all', label: '全部允许' },
                  { value: 'blacklist', label: '黑名单拦截' },
                  { value: 'whitelist', label: '仅白名单允许' },
                ]}
              />
            </div>
            <div>
              <Label>审批通知 Telegram Chat ID（可选）</Label>
              <Input
                value={config.approval_tg_chat_id || ''}
                onChange={(e: any) => setConfig((p: AccessConfig) => ({ ...p, approval_tg_chat_id: e.target.value }))}
                placeholder="留空走系统默认通知渠道"
                className="font-mono text-xs mp-privacy"
              />
            </div>
          </div>

          {servers.length > 0 && (
            <Well padding="sm" className="space-y-2">
              <div className="text-xs font-medium text-[var(--fg-secondary)]">
                允许登录的 Emby 服务器（不选表示全部允许）
              </div>
              <div className="flex flex-wrap gap-1.5">
                {servers.map(s => {
                  const active = (config.allowed_servers || []).includes(s.name)
                  return (
                    <ChoiceChip
                      key={s.name}
                      size="sm"
                      selected={active}
                      onClick={() => toggleAllowedServer(s.name)}
                    >
                      {s.name}
                    </ChoiceChip>
                  )
                })}
              </div>
            </Well>
          )}

          <div className="space-y-2">
            <SettingRow
              title="允许 Emby 管理员登录"
              description="Emby 管理员账号默认放行登录 MoviePilot"
              control={
                <Switch
                  checked={config.allow_emby_admin !== false}
                  onCheckedChange={(v: boolean) => setConfig((p: AccessConfig) => ({ ...p, allow_emby_admin: v }))}
                />
              }
            />
            <SettingRow
              title="普通成员求片需审批"
              description="开启后非免审普通成员发起订阅将进入审批队列"
              control={
                <Switch
                  checked={Boolean(config.subscribe_approval_enabled)}
                  onCheckedChange={(v: boolean) =>
                    setConfig((p: AccessConfig) => ({ ...p, subscribe_approval_enabled: v }))
                  }
                />
              }
            />
            <SettingRow
              title="审批推送至 Telegram"
              description="有新的求片审批申请时推送提醒消息至 Telegram"
              control={
                <Switch
                  checked={Boolean(config.approval_notify_telegram)}
                  onCheckedChange={(v: boolean) =>
                    setConfig((p: AccessConfig) => ({ ...p, approval_notify_telegram: v }))
                  }
                />
              }
            />
          </div>
        </Surface>
      )}

      {/* 5. 统一未保存吸底栏 */}
      <UnsavedChangesBar
        visible={configDirty}
        saving={busy === 'cfg'}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void saveConfig()}
        onDiscard={discardConfig}
      />

      {/* ==================== 管理用户弹窗（核心 Emby 账号与权限 CRUD） ==================== */}
      <Dialog
        open={Boolean(manageUser)}
        onOpenChange={(open: boolean) => {
          if (!open && busy === 'save-user') return
          if (!open) setManageUser(null)
        }}
      >
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <span>管理用户</span>
              <span className="font-mono text-[var(--accent-text)] mp-privacy">{manageUser?.username}</span>
            </DialogTitle>
            <DialogDescription>调整 Emby 账号密码、播放与媒体库权限，或查看名下订阅</DialogDescription>
          </DialogHeader>

          <DialogBody className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <SegmentedControl
                value={manageTab}
                onValueChange={(v: string) => setManageTab(v as 'account' | 'subscribes')}
                options={[
                  { value: 'account', label: '账号与权限' },
                  { value: 'subscribes', label: '名下订阅', badge: manageSubs.length },
                ]}
                roleMode="tab"
              />

              {manageTab === 'account' && (manageUser?.emby_servers || []).length > 1 && (
                <div className="flex items-center gap-2 text-xs">
                  <span className="text-[var(--fg-muted)]">服务器</span>
                  <Select
                    value={manageServer}
                    onValueChange={(v: string) => manageUser && void loadEmbyDetail(manageUser, v)}
                    options={(manageUser?.emby_servers || []).map((s: string) => ({ value: s, label: s }))}
                    className="w-36"
                  />
                </div>
              )}
            </div>

            {manageTab === 'account' ? (
              manageLoading ? (
                <div className="space-y-3 py-2">
                  <Skeleton className="h-10 w-full rounded-lg" />
                  <Skeleton className="h-24 w-full rounded-lg" />
                  <Skeleton className="h-20 w-full rounded-lg" />
                </div>
              ) : manageUserId ? (
                <div className="space-y-4">
                  {/* 基本账号信息与改密 */}
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                    <div>
                      <Label>用户名（改名将自动迁移订阅与名单）</Label>
                      <Input
                        value={manageNewName}
                        onChange={(e: any) => setManageNewName(e.target.value)}
                        className="font-mono text-xs mp-privacy"
                      />
                    </div>
                    <div>
                      <Label>重置 Emby 密码（留空不修改）</Label>
                      <div className="relative">
                        <KeyRound className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--fg-muted)]" />
                        <Input
                          type="text"
                          value={manageNewPassword}
                          onChange={(e: any) => setManageNewPassword(e.target.value)}
                          placeholder="输入新密码以重置"
                          className="pl-8 font-mono text-xs mp-privacy"
                        />
                      </div>
                    </div>
                  </div>

                  {/* 账号状态与播放策略 */}
                  <div className="space-y-3">
                    <div className="text-xs font-medium text-[var(--fg-secondary)]">账号状态与播放策略</div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                      {manageUser?.registered_in_mp && (
                        <SettingRow
                          title="允许登录 MoviePilot"
                          control={<Switch checked={manageMpActive} onCheckedChange={setManageMpActive} />}
                        />
                      )}
                      <SettingRow
                        title="禁用 Emby 账号"
                        control={
                          <Switch
                            checked={managePolicy.is_disabled}
                            onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, is_disabled: v }))}
                          />
                        }
                      />
                      <SettingRow
                        title="Emby 管理员权限"
                        control={
                          <Switch
                            checked={managePolicy.is_admin}
                            onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, is_admin: v }))}
                          />
                        }
                      />
                      <SettingRow
                        title="在 Emby 登录页隐藏"
                        control={
                          <Switch
                            checked={managePolicy.is_hidden}
                            onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, is_hidden: v }))}
                          />
                        }
                      />
                      <SettingRow
                        title="允许远程访问"
                        control={
                          <Switch
                            checked={managePolicy.enable_remote_access}
                            onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, enable_remote_access: v }))}
                          />
                        }
                      />
                      <SettingRow
                        title="允许下载媒体"
                        control={
                          <Switch
                            checked={managePolicy.enable_downloading}
                            onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, enable_downloading: v }))}
                          />
                        }
                      />
                      <SettingRow
                        title="允许视频转码"
                        control={
                          <Switch
                            checked={managePolicy.enable_video_transcoding}
                            onCheckedChange={(v: boolean) =>
                              setManagePolicy(p => ({ ...p, enable_video_transcoding: v }))
                            }
                          />
                        }
                      />
                      <SettingRow
                        title="允许音频转码"
                        control={
                          <Switch
                            checked={managePolicy.enable_audio_transcoding}
                            onCheckedChange={(v: boolean) =>
                              setManagePolicy(p => ({ ...p, enable_audio_transcoding: v }))
                            }
                          />
                        }
                      />
                    </div>

                    <div className="max-w-xs">
                      <Label>同时播放流上限（0 表示不限）</Label>
                      <NumberInput
                        min={0}
                        max={20}
                        value={managePolicy.simultaneous_stream_limit}
                        onValueChange={(v: number) =>
                          setManagePolicy(p => ({ ...p, simultaneous_stream_limit: Math.max(0, v) }))
                        }
                      />
                    </div>
                  </div>

                  {/* 媒体库访问权限 */}
                  <div className="pt-3 border-t border-[var(--border-subtle)] space-y-3">
                    <SettingRow
                      title={
                        <span className="inline-flex items-center gap-1.5">
                          <Folder className="h-3.5 w-3.5 text-[var(--accent-text)]" />
                          <span>允许访问全部媒体库</span>
                        </span>
                      }
                      description="关闭后可按需勾选该成员可见的独立媒体库"
                      control={
                        <Switch
                          checked={managePolicy.enable_all_folders}
                          onCheckedChange={(v: boolean) => setManagePolicy(p => ({ ...p, enable_all_folders: v }))}
                        />
                      }
                    />

                    {!managePolicy.enable_all_folders && (
                      <Well padding="sm" className="space-y-2">
                        <div className="flex items-center justify-between gap-2 mp-text-ui text-[var(--fg-muted)]">
                          <span className="tabular-nums">
                            已选 {managePolicy.enabled_folders.length} / {manageFolders.length} 个媒体库
                          </span>
                          <div className="flex items-center gap-1.5">
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() =>
                                setManagePolicy(p => ({ ...p, enabled_folders: manageFolders.map(f => f.id) }))
                              }
                            >
                              全选
                            </Button>
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() => setManagePolicy(p => ({ ...p, enabled_folders: [] }))}
                            >
                              清空
                            </Button>
                          </div>
                        </div>
                        {manageFolders.length === 0 ? (
                          <div className="text-xs text-[var(--fg-muted)] py-2 text-center">未获取到媒体库列表</div>
                        ) : (
                          <div className="flex flex-wrap gap-1.5">
                            {manageFolders.map(f => {
                              const checked = managePolicy.enabled_folders.includes(f.id)
                              return (
                                <ChoiceChip
                                  key={f.id}
                                  size="sm"
                                  selected={checked}
                                  onClick={() => toggleManageFolder(f.id)}
                                >
                                  {f.name}
                                </ChoiceChip>
                              )
                            })}
                          </div>
                        )}
                      </Well>
                    )}
                  </div>
                </div>
              ) : (
                <div className="space-y-3">
                  <InlineNote tone="info">
                    该成员未关联 Emby 账号，仅可管理其 MoviePilot 本地登录状态。
                  </InlineNote>
                  <SettingRow
                    title="允许登录 MoviePilot"
                    control={<Switch checked={manageMpActive} onCheckedChange={setManageMpActive} />}
                  />
                </div>
              )
            ) : (
              /* 用户订阅列表 */
              <Well padding="none" className="overflow-hidden divide-y divide-[var(--border-subtle)] max-h-80 overflow-y-auto">
                {manageSubsLoading ? (
                  <div className="p-4">
                    <Skeleton className="h-16 w-full rounded-lg" />
                  </div>
                ) : manageSubs.length === 0 ? (
                  <EmptyState title="该成员暂无订阅" />
                ) : (
                  manageSubs.map((sub: any, idx: number) => (
                    <div key={sub.id || idx} className="px-4 py-2.5 flex items-center justify-between gap-3 text-xs">
                      <div className="min-w-0 flex items-center gap-2 flex-wrap">
                        <Badge tone="neutral">{sub.type || '影视'}</Badge>
                        <span className="font-medium text-[var(--fg-primary)] truncate mp-privacy">{sub.name}</span>
                        {sub.season != null && sub.season > 0 && (
                          <span className="font-mono tabular-nums mp-text-ui text-[var(--fg-muted)]">
                            S{String(sub.season).padStart(2, '0')}
                          </span>
                        )}
                        {sub.year && (
                          <span className="font-mono tabular-nums mp-text-ui text-[var(--fg-muted)]">({sub.year})</span>
                        )}
                      </div>
                      <Badge tone={sub.state === 'R' ? 'ok' : 'neutral'}>
                        {sub.state === 'R' ? '订阅中' : sub.state === 'S' ? '已暂停' : sub.state || '活跃'}
                      </Badge>
                    </div>
                  ))
                )}
              </Well>
            )}
          </DialogBody>

          <DialogFooter>
            <Button variant="ghost" size="sm" disabled={busy === 'save-user'} onClick={() => setManageUser(null)}>
              关闭
            </Button>
            {manageTab === 'account' && (
              <Button variant="primary" size="sm" loading={busy === 'save-user'} onClick={() => void saveManagedUser()}>
                <Save className="h-3.5 w-3.5" /> 保存更改
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* ==================== 新建用户弹窗 ==================== */}
      <Dialog
        open={createOpen}
        onOpenChange={(next: boolean) => {
          if (!next && busy === 'create') return
          setCreateOpen(next)
        }}
      >
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>新建 Emby 用户</DialogTitle>
          </DialogHeader>
          <DialogBody className="space-y-3">
            <div>
              <Label>目标服务器</Label>
              {servers.length > 0 ? (
                <Select
                  value={newUser.server || servers[0].name}
                  onValueChange={(v: string) => setNewUser(p => ({ ...p, server: v, copy_from_user_id: '' }))}
                  options={servers.map(s => ({ value: s.name, label: s.name }))}
                />
              ) : (
                <Input
                  value={newUser.server}
                  onChange={(e: any) => setNewUser(p => ({ ...p, server: e.target.value }))}
                  placeholder="服务器名称"
                />
              )}
            </div>
            <div>
              <Label>用户名</Label>
              <Input
                value={newUser.username}
                onChange={(e: any) => setNewUser(p => ({ ...p, username: e.target.value }))}
                placeholder="输入登录名"
                className="mp-privacy"
              />
            </div>
            <div>
              <Label>初始密码</Label>
              <Input
                type="text"
                value={newUser.password}
                onChange={(e: any) => setNewUser(p => ({ ...p, password: e.target.value }))}
                placeholder="留空自动生成随机密码"
                className="font-mono text-xs mp-privacy"
              />
            </div>
            <div>
              <Label>复制权限模板（可选）</Label>
              {(() => {
                const currentSrv = servers.find(s => s.name === (newUser.server || servers[0]?.name))
                const tplUsers = Array.isArray(currentSrv?.users) ? currentSrv.users : []
                if (tplUsers.length > 0) {
                  return (
                    <Select
                      value={newUser.copy_from_user_id || '__default__'}
                      onValueChange={(v: string) =>
                        setNewUser(p => ({ ...p, copy_from_user_id: v === '__default__' ? '' : v }))
                      }
                      options={[
                        { value: '__default__', label: '使用默认权限' },
                        ...tplUsers.map((u: any) => ({ value: u.id, label: u.name })),
                      ]}
                    />
                  )
                }
                return (
                  <Input
                    value={newUser.copy_from_user_id}
                    onChange={(e: any) => setNewUser(p => ({ ...p, copy_from_user_id: e.target.value }))}
                    placeholder="留空使用默认权限"
                  />
                )
              })()}
            </div>
            <div className="space-y-2">
              <SettingRow
                title="同时加入登录白名单"
                control={
                  <Switch
                    checked={newUser.add_to_whitelist}
                    onCheckedChange={(v: boolean) => setNewUser(p => ({ ...p, add_to_whitelist: v }))}
                  />
                }
              />
              <SettingRow
                title="同时设为求片免审"
                control={
                  <Switch
                    checked={newUser.add_to_approval_bypass}
                    onCheckedChange={(v: boolean) => setNewUser(p => ({ ...p, add_to_approval_bypass: v }))}
                  />
                }
              />
            </div>
          </DialogBody>
          <DialogFooter>
            <Button variant="ghost" size="sm" disabled={busy === 'create'} onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={busy === 'create'} onClick={() => void createUser()}>
              确认创建
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* ==================== 可选范围删除成员弹窗 ==================== */}
      <Dialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open: boolean) => {
          if (!open && busy === 'delete') return
          if (!open) setDeleteTarget(null)
        }}
      >
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>
              删除成员「<span className="mp-privacy">{deleteTarget?.username}</span>」
            </DialogTitle>
            <DialogDescription>勾选需要同步清理的账号与数据范围</DialogDescription>
          </DialogHeader>
          <DialogBody className="space-y-2">
            {(deleteTarget?.emby_servers || []).length > 0 && (
              <Well padding="sm">
                <label className="flex items-center gap-2 cursor-pointer select-none">
                  <Checkbox
                    checked={deleteOpts.delete_from_emby}
                    onCheckedChange={(v: boolean) => setDeleteOpts(p => ({ ...p, delete_from_emby: Boolean(v) }))}
                  />
                  <span className="text-xs text-[var(--fg-primary)]">
                    同步删除 Emby 账号（{(deleteTarget?.emby_servers || []).join('、')}）
                  </span>
                </label>
              </Well>
            )}
            <Well padding="sm">
              <label className="flex items-center gap-2 cursor-pointer select-none">
                <Checkbox
                  checked={deleteOpts.delete_mp_user}
                  onCheckedChange={(v: boolean) => setDeleteOpts(p => ({ ...p, delete_mp_user: Boolean(v) }))}
                />
                <span className="text-xs text-[var(--fg-primary)]">移除本地 MoviePilot 账号与名单记录</span>
              </label>
            </Well>
            <Well padding="sm">
              <label className="flex items-center gap-2 cursor-pointer select-none">
                <Checkbox
                  checked={deleteOpts.delete_subscribes}
                  onCheckedChange={(v: boolean) => setDeleteOpts(p => ({ ...p, delete_subscribes: Boolean(v) }))}
                />
                <span className="text-xs text-[var(--fg-primary)] tabular-nums">
                  同时删除该用户的全部订阅（{Number(deleteTarget?.total_sub_count ?? 0)} 条）
                </span>
              </label>
            </Well>
          </DialogBody>
          <DialogFooter>
            <Button variant="ghost" size="sm" disabled={busy === 'delete'} onClick={() => setDeleteTarget(null)}>
              取消
            </Button>
            <Button variant="danger" size="sm" loading={busy === 'delete'} onClick={() => void confirmDeleteUser()}>
              确认删除
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={confirmClearApprovalsOpen}
        onOpenChange={(next: boolean) => {
          if (!next && busy === 'clear-approvals') return
          setConfirmClearApprovalsOpen(next)
        }}
        title="确认清理已处理审批记录"
        description="将清空所有已通过、已手动入库与已拒绝的历史求片记录（待审批项不受影响）。"
        confirmText="确认清理"
        tone="danger"
        loading={busy === 'clear-approvals'}
        onConfirm={() => void clearProcessedApprovals()}
      />
    </div>
  )
}
