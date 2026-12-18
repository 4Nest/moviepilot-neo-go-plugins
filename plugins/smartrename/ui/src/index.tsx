import { useEffect, useMemo, useState } from 'react'

interface PluginPanelProps {
  pluginId: string
  sdk: any
}

interface FieldOption {
  value: string
  label: string
  desc: string
}

interface SmartRenameConfig {
  enabled: boolean
  separator: string
  separator_types: string[]
  custom_separator: string
  word_replacements: string
  template_groups: string
}

interface RenameStats {
  total_calls: number
  updated_calls: number
  last_hit_at?: string
}

interface RenameHistoryRecord {
  id: string
  time: string
  category?: string
  tmdb_id?: number
  before: string
  after: string
  template_matched_by?: string
  changed_fields?: Record<string, string>
  applied_words?: string[]
}

interface ApplyTrace {
  base_str: string
  final_str: string
  updated: boolean
  template_matched_by?: string
  used_template?: string
  changed_fields?: Record<string, string>
  applied_words?: string[]
  warning?: string
}

const DEFAULT_WORD_REPLACEMENTS = `(?i)(?<=[\\W_])BluRay.REMUX(?=[\\W_]) => REMUX
(?i)(?<=[\\W_])HDR.DV(?=[\\W_]) => DoVi.HDR
(?i)(?<=[\\W_])DV(?=[\\W_]) => DoVi
(?i)(?<=[\\W_])H264(?=[\\W_]) => x264
(?i)(?<=[\\W_])h265(?=[\\W_]) => x265
(?i)(?<=[\\W_])NF(?=[\\W_]) => Netflix
(?i)(?<=[\\W_])AMZN(?=[\\W_]) => Amazon
(?i)\\.Atmos(?=\\W) => `

const DEFAULT_FIELD_OPTIONS: FieldOption[] = [
  { value: 'title', label: 'title', desc: '媒体中文/标准标题' },
  { value: 'en_title', label: 'en_title', desc: '媒体英文标题' },
  { value: 'original_title', label: 'original_title', desc: '媒体原始标题' },
  { value: 'name', label: 'name', desc: '识别名称' },
  { value: 'en_name', label: 'en_name', desc: '识别英文名称' },
  { value: 'original_name', label: 'original_name', desc: '原始名称' },
  { value: 'resourceType', label: 'resourceType', desc: '资源类型（如 BluRay / WEB-DL）' },
  { value: 'effect', label: 'effect', desc: '动态范围/特效（如 DV HDR）' },
  { value: 'edition', label: 'edition', desc: '版本组合（如 BluRay REMUX）' },
  { value: 'videoFormat', label: 'videoFormat', desc: '分辨率（如 2160p）' },
  { value: 'videoCodec', label: 'videoCodec', desc: '视频编码（如 H265 / x265）' },
  { value: 'audioCodec', label: 'audioCodec', desc: '音频编码（如 Atmos TrueHD 7.1）' },
]

const DEFAULT_SEPARATOR_TYPES = [
  'audioCodec',
  'videoCodec',
  'videoFormat',
  'edition',
  'effect',
  'resourceType',
]

const DEFAULT_CONFIG: SmartRenameConfig = {
  enabled: false,
  separator: '.',
  separator_types: [...DEFAULT_SEPARATOR_TYPES],
  custom_separator: '@',
  word_replacements: DEFAULT_WORD_REPLACEMENTS,
  template_groups: '',
}

const SEPARATOR_PRESETS = [
  { label: '点 (.)', value: '.' },
  { label: '横杠 (-)', value: '-' },
  { label: '下划线 (_)', value: '_' },
  { label: '空格', value: ' ' },
  { label: '不替换', value: '' },
]

interface SimPreset {
  id: string
  label: string
  category: string
  tmdb_id: string
  media_type: string
  template_string: string
  title: string
  year: string
  season_episode: string
  videoFormat: string
  edition: string
  effect: string
  videoCodec: string
  audioCodec: string
  customization: string
  fileExt: string
}

const DEFAULT_MOVIE_TEMPLATE =
  '{{title}}{% if year %} ({{year}}){% endif %}/{{title}}{% if year %} ({{year}}){% endif %}{% if videoFormat %} - {{videoFormat}}{% endif %}{% if edition %}.{{edition}}{% endif %}{% if effect %}.{{effect}}{% endif %}{% if videoCodec %}.{{videoCodec}}{% endif %}{% if audioCodec %}.{{audioCodec}}{% endif %}{% if customization %}.{{customization}}{% endif %}{{fileExt}}'

const DEFAULT_TV_TEMPLATE =
  '{{title}}{% if year %} ({{year}}){% endif %}/Season {{season}}/{{title}} - {{season_episode}}{% if videoFormat %} - {{videoFormat}}{% endif %}{% if edition %}.{{edition}}{% endif %}{% if effect %}.{{effect}}{% endif %}{% if videoCodec %}.{{videoCodec}}{% endif %}{% if audioCodec %}.{{audioCodec}}{% endif %}{% if customization %}.{{customization}}{% endif %}{{fileExt}}'

const SIM_PRESETS: SimPreset[] = [
  {
    id: 'movie-4k',
    label: '4K HDR DV REMUX 电影',
    category: '欧美电影',
    tmdb_id: '693134',
    media_type: '电影',
    template_string: DEFAULT_MOVIE_TEMPLATE,
    title: '沙丘2',
    year: '2024',
    season_episode: '',
    videoFormat: '2160p',
    edition: 'BluRay REMUX',
    effect: 'HDR DV',
    videoCodec: 'H265',
    audioCodec: 'TrueHD 7.1 Atmos',
    customization: 'HQ.中字',
    fileExt: '.mkv',
  },
  {
    id: 'tv-nf',
    label: '流媒体剧集 (NF/AMZN)',
    category: '欧美剧',
    tmdb_id: '94605',
    media_type: '电视剧',
    template_string: DEFAULT_TV_TEMPLATE,
    title: '双城之战',
    year: '2021',
    season_episode: 'S02E05',
    videoFormat: '2160p',
    edition: 'NF WEB-DL',
    effect: 'DV',
    videoCodec: 'H264',
    audioCodec: 'DDP 5.1 Atmos',
    customization: '中字.特效字幕',
    fileExt: '.mkv',
  },
  {
    id: 'anime-cat',
    label: '日番分类 / TMDB 模板测试',
    category: '日番',
    tmdb_id: '220542',
    media_type: '电视剧',
    template_string: DEFAULT_TV_TEMPLATE,
    title: '药屋少女的呢喃',
    year: '2023',
    season_episode: 'S01E24',
    videoFormat: '1080p',
    edition: 'AMZN WEB-DL',
    effect: '',
    videoCodec: 'h265',
    audioCodec: 'AAC',
    customization: '简繁日内封',
    fileExt: '.mkv',
  },
]

function normalizeConfig(raw: any): SmartRenameConfig {
  if (!raw || typeof raw !== 'object') {
    return { ...DEFAULT_CONFIG, separator_types: [...DEFAULT_SEPARATOR_TYPES] }
  }
  return {
    enabled: Boolean(raw.enabled),
    separator: typeof raw.separator === 'string' ? raw.separator : '.',
    separator_types: Array.isArray(raw.separator_types)
      ? raw.separator_types.map((v: any) => String(v || '').trim()).filter(Boolean)
      : [...DEFAULT_SEPARATOR_TYPES],
    custom_separator: typeof raw.custom_separator === 'string' && raw.custom_separator ? raw.custom_separator : '@',
    word_replacements: typeof raw.word_replacements === 'string' ? raw.word_replacements : '',
    template_groups: typeof raw.template_groups === 'string' ? raw.template_groups : '',
  }
}

function serializeComparable(cfg: SmartRenameConfig): string {
  return JSON.stringify({
    enabled: cfg.enabled,
    separator: cfg.separator,
    separator_types: [...cfg.separator_types].sort(),
    custom_separator: cfg.custom_separator,
    word_replacements: cfg.word_replacements,
    template_groups: cfg.template_groups,
  })
}

function countEffectiveLines(raw: string): number {
  return raw
    .split(/\r?\n/)
    .map(l => l.trim())
    .filter(l => l.length > 0 && !l.startsWith('#')).length
}

function formatTemplateSource(matchedBy?: string): string {
  if (!matchedBy) return '系统默认模板'
  if (matchedBy.startsWith('tmdbid:')) return `TMDB ID 覆盖 (${matchedBy.slice(7)})`
  if (matchedBy.startsWith('category:')) return `二级分类覆盖 (${matchedBy.slice(9)})`
  return matchedBy
}

function parseSeasonNum(seasonEpisode: string): number {
  const m = /S(\d{1,2})/i.exec(seasonEpisode || '')
  return m ? Number(m[1]) || 1 : 1
}

/**
 * SmartRename 智能重命名插件面板（严格遵循统一 5 层插件 UI 规范）。
 */
export default function SmartRenamePanel({ pluginId, sdk }: PluginPanelProps) {
  const { ui, api, toast, lucide, openLogModal } = sdk
  const {
    Surface,
    Well: HostWell,
    SectionHeader: HostSectionHeader,
    MetricTile: HostMetricTile,
    SettingRow: HostSettingRow,
    ChoiceChip: HostChoiceChip,
    SegmentedControl,
    Button,
    Badge,
    Input,
    Textarea,
    Label,
    Switch,
    InlineNote,
    ConfirmDialog,
    DangerConfirmDialog,
    UnsavedChangesBar,
    EmptyState,
  } = ui
  const {
    Check,
    CheckCircle2,
    Copy,
    FlaskConical,
    Info,
    Play,
    RefreshCw,
    RotateCcw,
    ScrollText,
    Sparkles,
    Trash2,
  } = lucide

  // 旧宿主兼容同构原语回退
  const Well =
    HostWell ||
    function FallbackWell({ padding = 'sm', interactive = false, selected = false, className = '', children, ...props }: any) {
      const padCls = padding === 'none' ? 'p-0' : padding === 'md' ? 'p-4' : padding === 'lg' ? 'p-5' : 'p-3'
      return (
        <div
          className={`${interactive ? 'mp-tile' : 'mp-well'} ${selected ? 'is-selected' : ''} ${padCls} ${className}`}
          {...props}
        >
          {children}
        </div>
      )
    }

  const SectionHeader =
    HostSectionHeader ||
    function FallbackSectionHeader({ title, description, actions, className = '' }: any) {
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

  const MetricTile =
    HostMetricTile ||
    function FallbackMetricTile({ label, value, hint, tone = 'neutral', icon, className = '' }: any) {
      const toneMap: Record<string, string> = {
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
            className={`mt-1.5 text-[20px] font-semibold tracking-[-0.02em] leading-7 tabular-nums truncate ${
              toneMap[tone] || toneMap.neutral
            }`}
          >
            {value}
          </div>
          {hint && <div className="mt-1 text-xs text-[var(--fg-muted)] leading-4 truncate">{hint}</div>}
        </Surface>
      )
    }

  const SettingRow =
    HostSettingRow ||
    function FallbackSettingRow({ title, description, control, disabled = false, className = '', ...props }: any) {
      return (
        <div
          className={`mp-well flex items-center justify-between gap-3 px-4 py-3 min-h-[44px] ${
            disabled ? 'opacity-60' : ''
          } ${className}`}
          {...props}
        >
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
            {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
          </div>
          <div className="shrink-0 flex items-center gap-2">{control}</div>
        </div>
      )
    }

  const ChoiceChip =
    HostChoiceChip ||
    function FallbackChoiceChip({ selected = false, size = 'md', className = '', type = 'button', children, ...props }: any) {
      return (
        <button
          type={type}
          aria-pressed={selected}
          className={`inline-flex items-center justify-center gap-1.5 rounded-lg border text-xs font-medium whitespace-nowrap transition-colors cursor-pointer disabled:pointer-events-none disabled:opacity-50 ${
            size === 'sm' ? 'h-7 px-2.5' : 'h-8 px-3'
          } ${
            selected
              ? 'bg-[var(--accent-soft)] text-[var(--accent-text)] border-[color-mix(in_srgb,var(--accent-primary)_42%,transparent)]'
              : 'bg-[var(--tile-bg)] text-[var(--fg-secondary)] border-transparent hover:bg-[var(--tile-hover-bg)] hover:text-[var(--fg-primary)]'
          } ${className}`}
          {...props}
        >
          {children}
        </button>
      )
    }

  const base = `plugin/${encodeURIComponent(pluginId)}/action`

  const [activeTab, setActiveTab] = useState<'config' | 'simulate' | 'history'>('config')
  const [config, setConfig] = useState<SmartRenameConfig>(() => normalizeConfig(DEFAULT_CONFIG))
  const [savedConfig, setSavedConfig] = useState<SmartRenameConfig | null>(null)
  const [fieldOptions, setFieldOptions] = useState<FieldOption[]>(DEFAULT_FIELD_OPTIONS)
  const [stats, setStats] = useState<RenameStats>({ total_calls: 0, updated_calls: 0 })
  const [history, setHistory] = useState<RenameHistoryRecord[]>([])
  const [busy, setBusy] = useState<string | null>(null)
  const [confirmReset, setConfirmReset] = useState<boolean>(false)
  const [confirmClearHistory, setConfirmClearHistory] = useState<boolean>(false)

  // 沙盒推演表单状态
  const [simForm, setSimForm] = useState<SimPreset>(SIM_PRESETS[0])
  const [simResult, setSimResult] = useState<ApplyTrace | null>(null)

  const isDirty = useMemo(() => {
    if (!savedConfig) return false
    return serializeComparable(config) !== serializeComparable(savedConfig)
  }, [config, savedConfig])

  const activeEnabled = savedConfig ? savedConfig.enabled : config.enabled
  const enabledPendingSave = Boolean(savedConfig && config.enabled !== savedConfig.enabled)

  const draftReplCount = useMemo(() => countEffectiveLines(config.word_replacements), [config.word_replacements])
  const draftTplCount = useMemo(() => countEffectiveLines(config.template_groups), [config.template_groups])

  const loadOverview = async (silent = false) => {
    if (!silent) setBusy('load')
    try {
      const res = await api.get(`${base}/overview`)
      if (res?.success === false) {
        if (!silent) toast.error(res?.message || '加载智能重命名配置失败')
        return
      }
      const data = res?.data || {}
      if (!silent && data.config) {
        const next = normalizeConfig(data.config)
        setConfig(next)
        setSavedConfig(next)
      }
      if (Array.isArray(data.field_options) && data.field_options.length > 0) {
        setFieldOptions(data.field_options)
      }
      if (data.stats && typeof data.stats === 'object') {
        setStats(data.stats)
      }
      if (Array.isArray(data.history)) {
        setHistory(data.history)
      }
    } catch (err: any) {
      if (!silent) toast.error(err?.message || '加载智能重命名数据失败')
    } finally {
      if (!silent) setBusy(null)
    }
  }

  useEffect(() => {
    void loadOverview(false)
  }, [pluginId])

  const saveConfig = async (overrideCfg?: SmartRenameConfig) => {
    const payload = overrideCfg ?? config
    setBusy('save')
    try {
      const res = await api.post(`${base}/config`, payload)
      if (res?.success === false) {
        toast.error(res?.message || '保存智能重命名配置失败')
        return
      }
      const next = normalizeConfig(res?.data?.config ?? payload)
      setConfig(next)
      setSavedConfig(next)
      toast.success(res?.message || '智能重命名配置已保存并即时生效')
      await loadOverview(true)
    } catch (err: any) {
      toast.error(err?.message || '保存配置失败')
    } finally {
      setBusy(null)
    }
  }

  const resetDefaults = async () => {
    setBusy('reset')
    try {
      const res = await api.post(`${base}/reset-defaults`, {})
      if (res?.success === false) {
        toast.error(res?.message || '恢复默认示例失败')
        return
      }
      const next = normalizeConfig(res?.data?.config ?? DEFAULT_CONFIG)
      setConfig(next)
      setSavedConfig(next)
      setConfirmReset(false)
      toast.success(res?.message || '已恢复原版默认示例配置')
    } catch (err: any) {
      toast.error(err?.message || '恢复默认示例失败')
    } finally {
      setBusy(null)
    }
  }

  const clearHistory = async () => {
    setBusy('clear')
    try {
      const res = await api.post(`${base}/history/clear`, {})
      if (res?.success === false) {
        toast.error(res?.message || '清空记录失败')
        return
      }
      setHistory([])
      setConfirmClearHistory(false)
      toast.success(res?.message || '已清空重命名命中记录')
    } catch (err: any) {
      toast.error(err?.message || '清空记录失败')
    } finally {
      setBusy(null)
    }
  }

  const toggleSeparatorType = (val: string) => {
    setConfig(prev => {
      const exists = prev.separator_types.includes(val)
      return {
        ...prev,
        separator_types: exists
          ? prev.separator_types.filter(item => item !== val)
          : [...prev.separator_types, val],
      }
    })
  }

  const appendTemplateExample = (line: string) => {
    setConfig(prev => {
      const trimmed = prev.template_groups.trimEnd()
      return {
        ...prev,
        template_groups: trimmed ? `${trimmed}\n${line}` : line,
      }
    })
  }

  const runSimulation = async () => {
    setBusy('sim')
    try {
      const tmdbNum = Number(simForm.tmdb_id) || 0
      const renameDict: Record<string, any> = {
        title: simForm.title,
        name: simForm.title,
        year: simForm.year,
        season: parseSeasonNum(simForm.season_episode),
        season_episode: simForm.season_episode,
        videoFormat: simForm.videoFormat,
        edition: simForm.edition,
        resourceType: simForm.edition,
        effect: simForm.effect,
        videoCodec: simForm.videoCodec,
        audioCodec: simForm.audioCodec,
        customization: simForm.customization,
        fileExt: simForm.fileExt || '.mkv',
        category: simForm.category,
        tmdbid: tmdbNum,
      }
      const res = await api.post(`${base}/simulate`, {
        config,
        template_string: simForm.template_string,
        rename_dict: renameDict,
        category: simForm.category,
        tmdb_id: tmdbNum,
        media_type: simForm.media_type,
      })
      if (res?.success === false) {
        toast.error(res?.message || '沙盒推演失败')
        return
      }
      setSimResult(res?.data || null)
    } catch (err: any) {
      toast.error(err?.message || '沙盒推演失败')
    } finally {
      setBusy(null)
    }
  }

  const copyText = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      toast.success('已复制到剪贴板')
    } catch {
      toast.warning('剪贴板写入受限，请手动复制')
    }
  }

  const changedFieldEntries = simResult?.changed_fields ? Object.entries(simResult.changed_fields) : []

  const tabOptions = useMemo(
    () => [
      {
        value: 'config' as const,
        label: isDirty ? '规则配置 *' : '规则配置',
      },
      {
        value: 'simulate' as const,
        label: '沙盒试跑',
      },
      {
        value: 'history' as const,
        label: '命中记录',
        badge: history.length,
      },
    ],
    [isDirty, history.length],
  )

  const ConfirmModal = DangerConfirmDialog || ConfirmDialog

  return (
    <div className="space-y-4">
      {/* 1. 单行顶部工作条：左侧 SegmentedControl 主导航 + 右侧 ≤2 个核心动作 */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SegmentedControl
          value={activeTab}
          onValueChange={(v: 'config' | 'simulate' | 'history') => setActiveTab(v)}
          options={tabOptions}
          size="sm"
          roleMode="tab"
          ariaLabel="智能重命名视图切换"
        />
        <div className="flex items-center gap-2 shrink-0">
          <Button
            size="sm"
            variant="secondary"
            disabled={busy !== null}
            loading={busy === 'load'}
            onClick={() => void loadOverview(false)}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </Button>
          {openLogModal && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => openLogModal({ scope: `plugin:${pluginId}` })}
              title="查看插件日志"
            >
              <ScrollText className="h-3.5 w-3.5" />
              日志
            </Button>
          )}
        </div>
      </div>

      {/* 2. 可选状态提示条（开关待保存时提示，常态隐藏） */}
      {enabledPendingSave && (
        <InlineNote tone="warn">
          {config.enabled
            ? '已开启智能重命名 Hook，请点击底部「保存配置」使其立即生效。'
            : '已关闭智能重命名 Hook，请点击底部「保存配置」使其立即生效。'}
        </InlineNote>
      )}

      {/* 3. KPI 概览条（仅主视图展示） */}
      {activeTab === 'config' && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <MetricTile
            label="Hook 运行状态"
            value={activeEnabled ? '已启用' : '未启用'}
            hint={enabledPendingSave ? (config.enabled ? '待保存启用' : '待保存停用') : '整理入库重命名拦截'}
            tone={activeEnabled ? 'ok' : 'neutral'}
            icon={<Sparkles className="h-4 w-4" />}
          />
          <MetricTile
            label="自定义替换词"
            value={draftReplCount}
            hint={`分隔符覆盖 ${config.separator_types.length} / ${fieldOptions.length} 字段`}
            tone="accent"
          />
          <MetricTile
            label="自定义模板分组"
            value={draftTplCount}
            hint="TMDB ID 优先于二级分类"
            tone="info"
          />
          <MetricTile
            label="整理生效次数"
            value={`${stats.updated_calls ?? 0} / ${stats.total_calls ?? 0}`}
            hint={stats.last_hit_at ? `最近生效 ${stats.last_hit_at}` : '试跑不计入统计'}
            tone="neutral"
          />
        </div>
      )}

      {/* 4. 主内容分区 */}
      {activeTab === 'config' && (
        <div className="space-y-4">
          {/* 分隔符与适用字段 */}
          <Surface padding="md" className="space-y-4">
            <SectionHeader
              title="基础开关与分隔符策略"
              description="统一选中字段内部的空白字符，并定制 customization 自定义占位符多词连接符"
              actions={
                <Button size="xs" variant="outline" disabled={busy !== null} onClick={() => setConfirmReset(true)}>
                  <RotateCcw className="h-3.5 w-3.5" />
                  恢复默认示例
                </Button>
              }
            />

            <SettingRow
              title="启用智能重命名 Hook"
              description="开启并保存后，在媒体整理入库阶段自动应用分隔符、替换词与分组模板"
              control={
                <Switch
                  checked={config.enabled}
                  onCheckedChange={(checked: boolean) => setConfig(prev => ({ ...prev, enabled: checked }))}
                  aria-label="启用智能重命名"
                />
              }
            />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <div className="space-y-2">
                <Label htmlFor="sr-separator">字段内分隔符</Label>
                <Input
                  id="sr-separator"
                  value={config.separator}
                  onChange={(e: any) => setConfig(prev => ({ ...prev, separator: e.target.value }))}
                  placeholder="例如 . 或 - 或单个空格（留空表示不替换）"
                  className="font-mono"
                />
                <div className="flex flex-wrap items-center gap-1.5">
                  {SEPARATOR_PRESETS.map(p => (
                    <ChoiceChip
                      key={p.label}
                      size="sm"
                      selected={config.separator === p.value}
                      onClick={() => setConfig(prev => ({ ...prev, separator: p.value }))}
                    >
                      {p.label}
                    </ChoiceChip>
                  ))}
                </div>
              </div>

              <div className="space-y-2">
                <Label htmlFor="sr-custom-sep">自定义占位符分隔符 (customization)</Label>
                <Input
                  id="sr-custom-sep"
                  value={config.custom_separator}
                  onChange={(e: any) => setConfig(prev => ({ ...prev, custom_separator: e.target.value }))}
                  placeholder="默认 @"
                  className="font-mono"
                />
                <p className="text-xs text-[var(--fg-muted)]">
                  NeoLex 将多条自定义占位符默认以点号相连（如 <code className="font-mono">HQ.中字</code>），启用后会改写为{' '}
                  <code className="font-mono">HQ{config.custom_separator || '@'}中字</code>。
                </p>
              </div>
            </div>

            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <Label>
                  分隔符适用范围（已选 {config.separator_types.length} / {fieldOptions.length}）
                </Label>
                <div className="flex items-center gap-1.5">
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() => setConfig(prev => ({ ...prev, separator_types: [...DEFAULT_SEPARATOR_TYPES] }))}
                  >
                    默认 6 项
                  </Button>
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() =>
                      setConfig(prev => ({ ...prev, separator_types: fieldOptions.map(opt => opt.value) }))
                    }
                  >
                    全选
                  </Button>
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() => setConfig(prev => ({ ...prev, separator_types: [] }))}
                  >
                    清空
                  </Button>
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                {fieldOptions.map(opt => {
                  const selected = config.separator_types.includes(opt.value)
                  return (
                    <ChoiceChip
                      key={opt.value}
                      selected={selected}
                      onClick={() => toggleSeparatorType(opt.value)}
                      title={opt.desc}
                      className="w-full h-12 px-3 justify-between text-left"
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block text-xs font-mono font-medium truncate">{opt.label}</span>
                        <span className="block mt-0.5 text-[11px] font-normal text-[var(--fg-muted)] truncate">
                          {opt.desc}
                        </span>
                      </span>
                      {selected && <Check className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" />}
                    </ChoiceChip>
                  )
                })}
              </div>
            </div>
          </Surface>

          {/* 自定义替换词 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title="自定义替换词（正则前后瞻）"
              description="按行顺序在重命名结果上执行替换，兼容原版 Python/PCRE 正则语法（(?i)、(?<=...)、(?=...)）"
              actions={<Badge tone="neutral">{draftReplCount} 条规则</Badge>}
            />

            <Textarea
              rows={9}
              value={config.word_replacements}
              onChange={(e: any) => setConfig(prev => ({ ...prev, word_replacements: e.target.value }))}
              placeholder={'(?i)(?<=[\\W_])BluRay.REMUX(?=[\\W_]) => REMUX\n(?i)\\.Atmos(?=\\W) => '}
              className="font-mono text-xs leading-relaxed"
            />

            <InlineNote tone="info" icon={<Info className="h-4 w-4 shrink-0 mt-0.5" />}>
              每行一条规则：<code className="font-mono">被替换词 =&gt; 替换词</code>（右侧留空或省略{' '}
              <code className="font-mono">=&gt;</code> 表示删除匹配词），以 <code className="font-mono">#</code>{' '}
              开头为注释。保存时会即时校验全部正则并内置 50ms 防 ReDoS 超时保护。
            </InlineNote>
          </Surface>

          {/* 自定义重命名模板分组 */}
          <Surface padding="md" className="space-y-3">
            <SectionHeader
              title="自定义重命名模板分组"
              description="按二级分类名称或 TMDB ID 为特定影视指定独立重命名模板；同时命中时 TMDB ID 优先于二级分类"
              actions={
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() =>
                      appendTemplateExample(
                        '日番:{{title}} ({{year}})/Season {{season}}/{{title}} - {{season_episode}}{% if videoFormat %} [{{videoFormat}}]{% endif %}{% if videoCodec %} [{{videoCodec}}]{% endif %}{{fileExt}}',
                      )
                    }
                  >
                    + 日番示例
                  </Button>
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() =>
                      appendTemplateExample(
                        '220542:{{title}} ({{year}})/Season {{season}}/{{title}} {{season_episode}} [{{videoFormat}} {{videoCodec}}]{{fileExt}}',
                      )
                    }
                  >
                    + TMDB 示例
                  </Button>
                  <Badge tone="neutral">{draftTplCount} 组模板</Badge>
                </div>
              }
            />

            <Textarea
              rows={6}
              value={config.template_groups}
              onChange={(e: any) => setConfig(prev => ({ ...prev, template_groups: e.target.value }))}
              placeholder={
                '二级分类名称:重命名模板\nTMDBID:重命名模板\n# 示例：日番:{{title}} ({{year}})/Season {{season}}/{{title}} - {{season_episode}}{{fileExt}}'
              }
              className="font-mono text-xs leading-relaxed"
            />
          </Surface>
        </div>
      )}

      {activeTab === 'simulate' && (
        <Surface padding="md" className="space-y-4">
          <SectionHeader
            title="实时重命名沙盒"
            description="直接基于当前编辑区草稿规则即时推演（无需先保存，也不影响真实文件）"
            actions={
              <Button
                size="sm"
                variant="primary"
                loading={busy === 'sim'}
                disabled={busy !== null}
                onClick={() => void runSimulation()}
              >
                <Play className="h-3.5 w-3.5" />
                运行沙盒推演
              </Button>
            }
          />

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-[var(--fg-muted)]">快捷场景预设：</span>
            {SIM_PRESETS.map(preset => (
              <ChoiceChip
                key={preset.id}
                size="sm"
                selected={simForm.id === preset.id}
                onClick={() => {
                  setSimForm(preset)
                  setSimResult(null)
                }}
              >
                {preset.label}
              </ChoiceChip>
            ))}
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <Label htmlFor="sim-title">标题 (title)</Label>
              <Input
                id="sim-title"
                value={simForm.title}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, title: e.target.value }))}
              />
            </div>
            <div>
              <Label htmlFor="sim-cat">二级分类 (category)</Label>
              <Input
                id="sim-cat"
                value={simForm.category}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, category: e.target.value }))}
                placeholder="如 日番 / 欧美电影"
              />
            </div>
            <div>
              <Label htmlFor="sim-tmdb">TMDB ID</Label>
              <Input
                id="sim-tmdb"
                value={simForm.tmdb_id}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, tmdb_id: e.target.value }))}
                className="font-mono"
              />
            </div>
          </div>

          <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
            <div>
              <Label htmlFor="sim-year">年份 (year)</Label>
              <Input
                id="sim-year"
                value={simForm.year}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, year: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-se">季集 (season_episode)</Label>
              <Input
                id="sim-se"
                value={simForm.season_episode}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, season_episode: e.target.value }))}
                placeholder="留空为电影"
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-vf">分辨率 (videoFormat)</Label>
              <Input
                id="sim-vf"
                value={simForm.videoFormat}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, videoFormat: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-ext">扩展名 (fileExt)</Label>
              <Input
                id="sim-ext"
                value={simForm.fileExt}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, fileExt: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-edition">版本 (edition)</Label>
              <Input
                id="sim-edition"
                value={simForm.edition}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, edition: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-effect">特效 (effect)</Label>
              <Input
                id="sim-effect"
                value={simForm.effect}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, effect: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-vc">视频编码 (videoCodec)</Label>
              <Input
                id="sim-vc"
                value={simForm.videoCodec}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, videoCodec: e.target.value }))}
                className="font-mono"
              />
            </div>
            <div>
              <Label htmlFor="sim-ac">音频编码 (audioCodec)</Label>
              <Input
                id="sim-ac"
                value={simForm.audioCodec}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, audioCodec: e.target.value }))}
                className="font-mono"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <Label htmlFor="sim-cust">自定义占位符 (customization)</Label>
              <Input
                id="sim-cust"
                value={simForm.customization}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, customization: e.target.value }))}
                placeholder="如 HQ.中字"
                className="font-mono"
              />
            </div>
            <div className="md:col-span-2">
              <Label htmlFor="sim-tpl">基础重命名模板（未命中分组模板时使用）</Label>
              <Input
                id="sim-tpl"
                value={simForm.template_string}
                onChange={(e: any) => setSimForm(prev => ({ ...prev, template_string: e.target.value }))}
                className="font-mono text-xs"
              />
            </div>
          </div>

          {simResult && (
            <Well padding="md" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <FlaskConical className="h-4 w-4 text-[var(--accent-text)]" />
                  <span className="text-[13px] font-semibold text-[var(--fg-primary)]">推演结果</span>
                  <Badge tone={simResult.updated ? 'ok' : 'neutral'}>{simResult.updated ? '已改写' : '无变化'}</Badge>
                  <Badge tone="neutral">{formatTemplateSource(simResult.template_matched_by)}</Badge>
                </div>
                <Button size="xs" variant="ghost" onClick={() => void copyText(simResult.final_str)}>
                  <Copy className="h-3.5 w-3.5" />
                  复制最终路径
                </Button>
              </div>

              <div className="space-y-2 text-xs font-mono">
                <div className="p-3 rounded-[10px] bg-[var(--bg-surface)]">
                  <div className="text-[11px] font-sans text-[var(--fg-muted)] mb-1">原始渲染结果</div>
                  <div className="text-[var(--fg-secondary)] break-all">{simResult.base_str || '(空)'}</div>
                </div>
                <div className="p-3 rounded-[10px] bg-[var(--accent-soft)]">
                  <div className="text-[11px] font-sans font-medium text-[var(--accent-text)] mb-1">智能重命名结果</div>
                  <div className="text-[var(--fg-primary)] font-medium break-all">{simResult.final_str || '(空)'}</div>
                </div>
              </div>

              {changedFieldEntries.length > 0 && (
                <div className="space-y-2">
                  <div className="text-[11px] font-medium text-[var(--fg-secondary)]">字段级分隔符改写</div>
                  <div className="flex flex-wrap gap-1.5">
                    {changedFieldEntries.map(([field, diff]) => (
                      <span
                        key={field}
                        className="px-2 py-1 rounded-md bg-[var(--bg-surface)] text-[11px] font-mono text-[var(--fg-primary)]"
                      >
                        <span className="text-[var(--accent-text)]">{field}</span>: {diff}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {Array.isArray(simResult.applied_words) && simResult.applied_words.length > 0 && (
                <div className="space-y-2">
                  <div className="text-[11px] font-medium text-[var(--fg-secondary)]">
                    命中的替换词 ({simResult.applied_words.length})
                  </div>
                  <div className="space-y-1">
                    {simResult.applied_words.map((rule, idx) => (
                      <div
                        key={idx}
                        className="px-3 py-1.5 rounded-md bg-[var(--bg-surface)] text-[11px] font-mono text-[var(--fg-secondary)] break-all"
                      >
                        {rule}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {simResult.warning && <InlineNote tone="warn">{simResult.warning}</InlineNote>}
            </Well>
          )}
        </Surface>
      )}

      {activeTab === 'history' && (
        <Surface padding="none" className="overflow-hidden">
          <div className="px-4 py-3 border-b border-[var(--border-subtle)] flex flex-wrap items-center justify-between gap-2">
            <SectionHeader
              title="近期命中改写记录"
              description={`保留最近 30 条实际整理入库触发的改写明细（试跑不计入统计）${
                stats.last_hit_at ? ` · 最近生效于 ${stats.last_hit_at}` : ''
              }`}
            />
            <div className="flex items-center gap-2 shrink-0">
              <Button size="xs" variant="ghost" disabled={busy !== null} onClick={() => void loadOverview(true)}>
                <RefreshCw className="h-3.5 w-3.5" />
                刷新
              </Button>
              <Button
                size="xs"
                variant="outline"
                disabled={history.length === 0 || busy !== null}
                onClick={() => setConfirmClearHistory(true)}
              >
                <Trash2 className="h-3.5 w-3.5" />
                清空记录
              </Button>
            </div>
          </div>

          {history.length === 0 ? (
            <EmptyState
              icon={<CheckCircle2 className="h-6 w-6" />}
              title="暂无智能重命名命中记录"
              description="启用并保存后，在实际媒体整理入库命中改写时，此处将实时展示改写前后路径对比；如需即时验证规则请使用「沙盒试跑」。"
            />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[540px] text-left border-collapse text-xs">
                <thead>
                  <tr className="bg-[var(--surface-recessed)] border-b border-[var(--border-subtle)] text-[11px] font-medium text-[var(--fg-muted)]">
                    <th className="px-4 py-2 font-medium whitespace-nowrap">时间与来源</th>
                    <th className="px-4 py-2 font-medium whitespace-nowrap">改写前后路径对比</th>
                  </tr>
                </thead>
                <tbody>
                  {history.map(item => (
                    <tr
                      key={item.id}
                      className="border-b border-[var(--border-subtle)] last:border-b-0 hover:bg-[var(--tile-bg)] transition-colors align-top"
                    >
                      <td className="px-4 py-3 whitespace-nowrap">
                        <div className="font-mono tabular-nums text-[var(--fg-muted)]">{item.time}</div>
                        <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                          {item.category && <Badge tone="neutral">{item.category}</Badge>}
                          {item.tmdb_id ? <Badge tone="neutral">TMDB #{item.tmdb_id}</Badge> : null}
                          {item.template_matched_by && (
                            <Badge tone="ok">{formatTemplateSource(item.template_matched_by)}</Badge>
                          )}
                          {Array.isArray(item.applied_words) && item.applied_words.length > 0 && (
                            <Badge tone="accent">命中 {item.applied_words.length} 条替换词</Badge>
                          )}
                        </div>
                      </td>
                      <td className="px-4 py-3 font-mono space-y-1">
                        <div className="text-[var(--fg-muted)] break-all">前：{item.before}</div>
                        <div className="text-[var(--fg-primary)] break-all">后：{item.after}</div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Surface>
      )}

      {/* 5. 统一吸底未保存变更守卫 */}
      <UnsavedChangesBar
        visible={isDirty}
        saving={busy === 'save'}
        saveText="保存配置"
        discardText="放弃修改"
        onSave={() => void saveConfig()}
        onDiscard={() => {
          if (savedConfig) setConfig(normalizeConfig(savedConfig))
        }}
      />

      <ConfirmModal
        open={confirmReset}
        onOpenChange={setConfirmReset}
        title="恢复原版默认示例配置？"
        description="将把分隔符、适用字段（默认 6 项）、自定义分隔符（@）与替换词恢复为原版 SmartRename v2.0.0 默认示例，自定义模板组将清空，启用状态保持不变。"
        confirmText="确认恢复"
        tone="danger"
        loading={busy === 'reset'}
        onConfirm={() => void resetDefaults()}
      />

      <ConfirmModal
        open={confirmClearHistory}
        onOpenChange={setConfirmClearHistory}
        title="清空全部命中记录？"
        description="仅清除历史展示列表，不会影响规则配置与累计统计。"
        confirmText="确认清空"
        tone="danger"
        loading={busy === 'clear'}
        onConfirm={() => void clearHistory()}
      />
    </div>
  )
}
