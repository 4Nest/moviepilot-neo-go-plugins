import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'
import {
  ANIM_FORMAT_OPTIONS,
  ANIM_REDUCE_OPTIONS,
  ANIM_RESOLUTION_OPTIONS,
  BG_COLOR_MODE_OPTIONS,
  CRON_PRESETS,
  fileToBase64,
  HEX_DEFAULTS,
  normalizeHexColor,
  parseStyleNumber,
  RESOLUTION_OPTIONS,
  ROTATE_CRON_PRESETS,
  safePickerColor,
  SORT_BY_OPTIONS,
  USE_PRIMARY_OPTIONS,
} from '../constants'
import type {
  CacheStats,
  EngineCapabilities,
  FontInventory,
  LibraryView,
  MediaServerSummary,
  StyleSpec,
  WorkshopConfig,
} from '../types'

interface SettingsTabProps {
  draft: WorkshopConfig
  styles: StyleSpec[]
  servers: MediaServerSummary[]
  libraries: LibraryView[]
  fonts: FontInventory
  capabilities: EngineCapabilities
  cache: CacheStats
  previewStyleId: string
  previewTriggerNonce: number
  onPreviewStyleIdChange: (styleId: string) => void
  onDraftChange: (patch: Partial<WorkshopConfig>, triggerPreview?: boolean) => void
  onExportPreset: () => Promise<void>
  onOpenImportPreset: () => void
  onRequestCleanCache: (scope: 'history' | 'materials' | 'all') => void
  onStateChanged: () => Promise<void>
  client: WorkshopClient
  sdk: any
  primitives: {
    Well: any
    SettingRow: any
    ChoiceChip: any
    Slider: any
    ProgressBar: any
  }
}

export function SettingsTab({
  draft,
  styles,
  servers,
  libraries,
  fonts,
  capabilities,
  cache,
  previewStyleId,
  previewTriggerNonce,
  onPreviewStyleIdChange,
  onDraftChange,
  onExportPreset,
  onOpenImportPreset,
  onRequestCleanCache,
  onStateChanged,
  client,
  sdk,
  primitives,
}: SettingsTabProps) {
  const { ui, toast, lucide } = sdk
  const {
    Surface,
    SectionHeader,
    Button,
    Badge,
    Input,
    NumberInput,
    Label,
    Select,
    Switch,
    InlineNote,
  } = ui
  const { Well, SettingRow, ChoiceChip, Slider, ProgressBar } = primitives
  const { RefreshCw, Upload, Trash2, Download, HardDrive, Eye } = lucide

  const [previewLibrary, setPreviewLibrary] = useState('')
  const [previewTitle, setPreviewTitle] = useState('电影')
  const [previewSubtitle, setPreviewSubtitle] = useState('MOVIES')
  const [previewSrc, setPreviewSrc] = useState('')
  const [previewLoading, setPreviewLoading] = useState(false)
  const [previewError, setPreviewError] = useState('')
  const [uploadingFont, setUploadingFont] = useState(false)

  const fontInputRef = useRef<HTMLInputElement | null>(null)
  const previewSeqRef = useRef(0)
  const previewTimerRef = useRef<number | null>(null)

  const buildFontSelectOptions = useCallback(
    (kind: 'zh' | 'en') => {
      const opts: Array<{ value: string; label: string }> = [{ value: 'auto', label: '自动匹配（推荐）' }]
      const primary =
        Array.isArray(fonts[kind]) && fonts[kind]!.length > 0
          ? fonts[kind]!
          : Array.isArray(fonts.builtin)
            ? fonts.builtin!
            : []
      const seen = new Set<string>(['auto'])
      for (const f of primary) {
        const id = typeof f === 'string' ? f : f.id || f.name || f.path || ''
        const label = typeof f === 'string' ? f : f.label || f.name || f.id || ''
        if (!id || seen.has(id)) continue
        seen.add(id)
        opts.push({ value: id, label })
      }
      const uploaded = Array.isArray(fonts.uploaded) ? fonts.uploaded : []
      for (const f of uploaded) {
        const id = typeof f === 'string' ? f : f.id || f.name || f.path || ''
        const label = typeof f === 'string' ? f : f.name || f.id || ''
        if (!id || seen.has(id)) continue
        seen.add(id)
        opts.push({ value: id, label: `[自定义] ${label}` })
      }
      return opts
    },
    [fonts],
  )

  const zhFontOptions = useMemo(() => buildFontSelectOptions('zh'), [buildFontSelectOptions])
  const enFontOptions = useMemo(() => buildFontSelectOptions('en'), [buildFontSelectOptions])

  const previewStyleOptions = useMemo(
    () =>
      styles.map(s => ({
        value: `static_${s.number}`,
        label: `${String(s.number).padStart(2, '0')} ${s.name} — ${s.subtitle}`,
      })),
    [styles],
  )

  const previewLibOptions = useMemo(
    () => [
      { value: '', label: '自动使用内置 / 缓存样例素材' },
      ...libraries.map(l => ({
        value: l.key,
        label: `${l.server_name} / ${l.name}`,
      })),
    ],
    [libraries],
  )

  const requestPreview = useCallback(async () => {
    const seq = ++previewSeqRef.current
    setPreviewLoading(true)
    setPreviewError('')
    const zhFont = draft.zh_font_preset || 'auto'
    const enFont = draft.en_font_preset || 'auto'
    try {
      const res = await client.renderLivePreview({
        style_id: previewStyleId || `static_${parseStyleNumber(draft.cover_style, styles.length)}`,
        title: previewTitle || '电影',
        subtitle: previewSubtitle || '',
        zh_font_preset: zhFont,
        en_font_preset: enFont,
        zh_font: zhFont,
        en_font: enFont,
        title_scale: Number(draft.title_scale ?? 1.0),
        zh_font_size: Number(draft.zh_font_size ?? 0),
        en_font_size: Number(draft.en_font_size ?? 0),
        zh_font_offset: Number(draft.zh_font_offset ?? 0),
        title_spacing: Number(draft.title_spacing ?? 0),
        en_line_spacing: Number(draft.en_line_spacing ?? 0),
        zh_letter_spacing: Number(draft.zh_letter_spacing ?? 0),
        en_letter_spacing: Number(draft.en_letter_spacing ?? 0),
        blur_size: Number(draft.blur_size ?? 50),
        color_ratio: Number(draft.color_ratio ?? 0.8),
        bg_color_mode: draft.bg_color_mode || 'auto',
        custom_bg_color: draft.custom_bg_color || '',
        library_key: previewLibrary,
        library: previewLibrary,
      })
      if (seq !== previewSeqRef.current) return
      if (!res?.data_base64) {
        throw new Error('后端未返回预览图数据')
      }
      const rawMime = String(res.content_type || 'image/jpeg').split(';')[0].trim().toLowerCase()
      const allowedRasterMimes = new Set(['image/jpeg', 'image/png', 'image/webp', 'image/gif'])
      if (!allowedRasterMimes.has(rawMime)) {
        throw new Error(`预览图格式不受支持: ${rawMime || 'unknown'}`)
      }
      setPreviewSrc(`data:${rawMime};base64,${res.data_base64}`)
    } catch (err: any) {
      if (seq !== previewSeqRef.current) return
      setPreviewError(err?.message || '预览渲染失败')
    } finally {
      if (seq === previewSeqRef.current) {
        setPreviewLoading(false)
      }
    }
  }, [client, draft, previewLibrary, previewStyleId, previewSubtitle, previewTitle, styles.length])

  // Debounced live preview whenever typography/visual controls change
  useEffect(() => {
    if (previewTimerRef.current !== null) {
      window.clearTimeout(previewTimerRef.current)
    }
    previewTimerRef.current = window.setTimeout(() => {
      previewTimerRef.current = null
      void requestPreview()
    }, 380)
    return () => {
      if (previewTimerRef.current !== null) {
        window.clearTimeout(previewTimerRef.current)
        previewTimerRef.current = null
      }
    }
  }, [
    requestPreview,
    previewTriggerNonce,
    previewStyleId,
    previewLibrary,
    previewTitle,
    previewSubtitle,
    draft.zh_font_preset,
    draft.en_font_preset,
    draft.title_scale,
    draft.blur_size,
    draft.color_ratio,
    draft.bg_color_mode,
    draft.custom_bg_color,
    draft.zh_font_size,
    draft.en_font_size,
    draft.zh_font_offset,
    draft.title_spacing,
    draft.en_line_spacing,
    draft.zh_letter_spacing,
    draft.en_letter_spacing,
  ])

  const handleUploadFont = async (file: File | undefined) => {
    if (!file) return
    const lower = file.name.toLowerCase()
    if (!lower.endsWith('.ttf') && !lower.endsWith('.otf')) {
      toast?.warning?.('仅支持 .ttf 或 .otf 字体文件')
      return
    }
    setUploadingFont(true)
    try {
      const b64 = await fileToBase64(file)
      const res = await client.uploadFont(file.name, b64)
      toast?.success?.(res.message || `字体 ${file.name} 上传成功`)
      await onStateChanged()
    } catch (err: any) {
      toast?.error?.('上传字体失败', err?.message)
    } finally {
      setUploadingFont(false)
    }
  }

  const toggleStringArray = (key: 'selected_servers' | 'include_libraries', val: string) => {
    const cur = Array.isArray(draft[key]) ? draft[key] : []
    const next = cur.includes(val) ? cur.filter(x => x !== val) : [...cur, val]
    onDraftChange({ [key]: next })
  }

  const toggleRotatePool = (num: number) => {
    const cur = Array.isArray(draft.rotate_styles) ? draft.rotate_styles : []
    const next = cur.includes(num) ? cur.filter(x => x !== num) : [...cur, num].sort((a, b) => a - b)
    onDraftChange({ rotate_styles: next })
  }

  const maxCacheMb = Math.max(1, Number(cache.max_cache_mb || draft.max_cache_mb || 256))
  const usedCacheMb = Number(cache.total_mb || 0)
  const cachePct = Math.min(100, Math.round((usedCacheMb / maxCacheMb) * 100))

  const selectedServerSet = new Set(draft.selected_servers || [])
  const includeLibSet = new Set(draft.include_libraries || [])
  const rotatePoolSet = new Set((draft.rotate_styles || []).map(Number))

  return (
    <div className="space-y-4">
      {/* 1. 基础与自动化 */}
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title="基础范围与自动化调度"
          description="配置目标媒体服务器、托管库范围、入库监听与双 Cron 定时更新 / 风格轮换策略"
        />

        <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
          <SettingRow
            title="启用动态封面工坊"
            description="关闭后暂停全部定时计划、入库监听与自动轮换"
            control={
              <Switch
                checked={draft.enabled !== false}
                onCheckedChange={(checked: boolean) => onDraftChange({ enabled: checked })}
              />
            }
          />
          <SettingRow
            title="整理入库 / 刮削完成监听"
            description="监听 transfer.complete 与 media.scraped，延时防抖后自动刷新对应媒体库封面"
            control={
              <Switch
                checked={Boolean(draft.transfer_monitor)}
                onCheckedChange={(checked: boolean) => onDraftChange({ transfer_monitor: checked })}
              />
            }
          />
          <SettingRow
            title="完成后发送系统通知"
            description="任务完成或出现错误时通过宿主通知渠道推送摘要"
            control={
              <Switch
                checked={Boolean(draft.notify)}
                onCheckedChange={(checked: boolean) => onDraftChange({ notify: checked })}
              />
            }
          />
          <SettingRow
            title="开启定时风格轮换"
            description="按独立轮换 Cron 为未锁定媒体库顺延切换 01–16 风格并重绘封面"
            control={
              <Switch
                checked={Boolean(draft.rotate_style)}
                onCheckedChange={(checked: boolean) => onDraftChange({ rotate_style: checked })}
              />
            }
          />
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
          <div>
            <Label>选图排序策略</Label>
            <Select
              value={draft.sort_by || 'Random'}
              onValueChange={(v: string) => onDraftChange({ sort_by: v })}
              options={SORT_BY_OPTIONS}
            />
          </div>
          <div>
            <Label>主图 / 剧照倾向</Label>
            <Select
              value={String(draft.use_primary || 'auto')}
              onValueChange={(v: string) => onDraftChange({ use_primary: v })}
              options={USE_PRIMARY_OPTIONS}
            />
          </div>
          <div>
            <Label>静态输出分辨率</Label>
            <Select
              value={draft.resolution || '720p'}
              onValueChange={(v: string) => onDraftChange({ resolution: v })}
              options={RESOLUTION_OPTIONS}
            />
          </div>
          <div>
            <Label>入库监听防抖延时</Label>
            <NumberInput
              value={draft.delay ?? 60}
              min={5}
              max={3600}
              step={5}
              unit="秒"
              onValueChange={(v: number) => onDraftChange({ delay: v })}
            />
          </div>
        </div>

        {/* 双 Cron 定时计划 */}
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
          <Well padding="sm" className="space-y-2">
            <Label htmlFor="mcg-cfg-cron" className="mb-0">
              定时更新 Cron（留空禁用）
            </Label>
            <Input
              id="mcg-cfg-cron"
              value={draft.cron || ''}
              onChange={(e: any) => onDraftChange({ cron: e.target.value })}
              placeholder="例如 0 3 * * *（标准 5 段 Cron）"
              className="font-mono"
            />
            <div className="flex flex-wrap gap-1.5">
              {CRON_PRESETS.map(p => (
                <ChoiceChip
                  key={p.label}
                  size="sm"
                  selected={(draft.cron || '') === p.value}
                  onClick={() => onDraftChange({ cron: p.value })}
                >
                  {p.label}
                </ChoiceChip>
              ))}
            </div>
          </Well>

          <Well padding="sm" className="space-y-2">
            <Label htmlFor="mcg-cfg-rotate-cron" className="mb-0">
              定时轮换风格 Cron（需开启上方轮换开关）
            </Label>
            <Input
              id="mcg-cfg-rotate-cron"
              value={draft.rotate_cron || ''}
              onChange={(e: any) => onDraftChange({ rotate_cron: e.target.value })}
              placeholder="例如 0 5 * * 1（每周一 05:00 轮换）"
              className="font-mono"
            />
            <div className="flex flex-wrap gap-1.5">
              {ROTATE_CRON_PRESETS.map(p => (
                <ChoiceChip
                  key={p.label}
                  size="sm"
                  selected={(draft.rotate_cron || '') === p.value}
                  onClick={() => onDraftChange({ rotate_cron: p.value })}
                >
                  {p.label}
                </ChoiceChip>
              ))}
            </div>
          </Well>
        </div>

        {/* 目标服务器与媒体库多选 */}
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
          <Well padding="sm" className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--fg-secondary)]">
                目标媒体服务器（留空表示全部）
              </span>
              {draft.selected_servers.length > 0 && (
                <Button size="xs" variant="ghost" onClick={() => onDraftChange({ selected_servers: [] })}>
                  清空（全部）
                </Button>
              )}
            </div>
            {servers.length === 0 ? (
              <p className="text-xs text-[var(--fg-muted)]">未检测到已配置的 Emby / Jellyfin 媒体服务器</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {servers.map(s => {
                  const val = s.id || s.name
                  const active = selectedServerSet.has(val) || selectedServerSet.has(s.name)
                  return (
                    <ChoiceChip
                      key={val}
                      size="sm"
                      selected={active}
                      onClick={() => toggleStringArray('selected_servers', val)}
                    >
                      <span>{s.name || val}</span>
                      {s.type && <span className="opacity-70">{s.type}</span>}
                    </ChoiceChip>
                  )
                })}
              </div>
            )}
          </Well>

          <Well padding="sm" className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--fg-secondary)]">
                托管媒体库白名单（留空表示全部）
              </span>
              {draft.include_libraries.length > 0 && (
                <Button size="xs" variant="ghost" onClick={() => onDraftChange({ include_libraries: [] })}>
                  清空（全部）
                </Button>
              )}
            </div>
            {libraries.length === 0 ? (
              <p className="text-xs text-[var(--fg-muted)]">暂无可选媒体库</p>
            ) : (
              <div className="flex flex-wrap gap-1.5 max-h-64 overflow-y-auto">
                {libraries.map(l => {
                  const active = includeLibSet.has(l.key) || includeLibSet.has(l.name)
                  return (
                    <ChoiceChip
                      key={l.key}
                      size="sm"
                      selected={active}
                      onClick={() => toggleStringArray('include_libraries', l.key)}
                    >
                      <span>{l.name}</span>
                      <span className="opacity-70">{l.server_name}</span>
                    </ChoiceChip>
                  )
                })}
              </div>
            )}
          </Well>
        </div>

        {/* 全局 01-16 轮换风格池 */}
        <Well padding="sm" className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-medium text-[var(--fg-secondary)]">
              全局风格轮换池（01–16，已选 {draft.rotate_styles.length} / {styles.length} 款）
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => onDraftChange({ rotate_styles: styles.map(s => s.number) })}
              >
                全选 01–16
              </Button>
              <Button
                size="xs"
                variant="ghost"
                onClick={() => onDraftChange({ rotate_styles: [1, 2, 3, 4, 5, 6, 7, 8] })}
              >
                经典 01–08
              </Button>
              <Button
                size="xs"
                variant="ghost"
                onClick={() => onDraftChange({ rotate_styles: [9, 10, 11, 12, 13, 14, 15, 16] })}
              >
                新锐 09–16
              </Button>
            </div>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {styles.map(s => (
              <ChoiceChip
                key={s.number}
                size="sm"
                selected={rotatePoolSet.has(s.number)}
                onClick={() => toggleRotatePool(s.number)}
              >
                {String(s.number).padStart(2, '0')} {s.name}
              </ChoiceChip>
            ))}
          </div>
        </Well>
      </Surface>

      {/* 2. 排版字体与实时 WYSIWYG 预览 */}
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title="排版视觉与所见即所得实时预览"
          description="调整中英文字体、字号缩放、背景模糊与色彩占比，右侧实时渲染真实封面效果"
          actions={
            <>
              <input
                ref={fontInputRef}
                type="file"
                accept=".ttf,.otf"
                className="hidden"
                onChange={e => {
                  const file = e.target.files?.[0]
                  if (fontInputRef.current) fontInputRef.current.value = ''
                  void handleUploadFont(file)
                }}
              />
              <Button
                size="sm"
                variant="secondary"
                loading={uploadingFont}
                onClick={() => fontInputRef.current?.click()}
              >
                <Upload className="h-3.5 w-3.5" />
                上传字体 (.ttf/.otf)
              </Button>
              <Button size="sm" variant="secondary" loading={previewLoading} onClick={() => void requestPreview()}>
                <RefreshCw className="h-3.5 w-3.5" />
                刷新预览
              </Button>
            </>
          }
        />

        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
          {/* 左侧：参数控制 */}
          <div className="space-y-3">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <Label>中文字体预设</Label>
                <Select
                  value={draft.zh_font_preset || 'auto'}
                  onValueChange={(v: string) => onDraftChange({ zh_font_preset: v }, true)}
                  options={zhFontOptions}
                />
              </div>
              <div>
                <Label>英文字体预设</Label>
                <Select
                  value={draft.en_font_preset || 'auto'}
                  onValueChange={(v: string) => onDraftChange({ en_font_preset: v }, true)}
                  options={enFontOptions}
                />
              </div>
            </div>

            <Well padding="sm" className="space-y-3">
              <div className="space-y-1">
                <div className="flex items-center justify-between text-xs">
                  <span className="text-[var(--fg-secondary)] font-medium">标题整体缩放 (title_scale)</span>
                  <span className="font-mono tabular-nums text-[var(--fg-primary)]">
                    {Number(draft.title_scale ?? 1.0).toFixed(2)}×
                  </span>
                </div>
                <Slider
                  value={Number(draft.title_scale ?? 1.0)}
                  min={0.5}
                  max={2.0}
                  step={0.05}
                  aria-label="标题整体缩放"
                  onValueChange={(v: number) => onDraftChange({ title_scale: v }, true)}
                />
              </div>

              <div className="space-y-1">
                <div className="flex items-center justify-between text-xs">
                  <span className="text-[var(--fg-secondary)] font-medium">背景虚化强度 (blur_size)</span>
                  <span className="font-mono tabular-nums text-[var(--fg-primary)]">
                    {Number(draft.blur_size ?? 50)}
                  </span>
                </div>
                <Slider
                  value={Number(draft.blur_size ?? 50)}
                  min={0}
                  max={200}
                  step={5}
                  aria-label="背景虚化强度"
                  onValueChange={(v: number) => onDraftChange({ blur_size: v }, true)}
                />
              </div>

              <div className="space-y-1">
                <div className="flex items-center justify-between text-xs">
                  <span className="text-[var(--fg-secondary)] font-medium">氛围染色占比 (color_ratio)</span>
                  <span className="font-mono tabular-nums text-[var(--fg-primary)]">
                    {Number(draft.color_ratio ?? 0.8).toFixed(2)}
                  </span>
                </div>
                <Slider
                  value={Number(draft.color_ratio ?? 0.8)}
                  min={0}
                  max={1}
                  step={0.05}
                  aria-label="氛围染色占比"
                  onValueChange={(v: number) => onDraftChange({ color_ratio: v }, true)}
                />
              </div>
            </Well>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <Label>背景色模式</Label>
                <Select
                  value={draft.bg_color_mode || 'auto'}
                  onValueChange={(v: string) => onDraftChange({ bg_color_mode: v }, true)}
                  options={BG_COLOR_MODE_OPTIONS}
                />
              </div>
              {draft.bg_color_mode === 'custom' && (
                <div>
                  <Label htmlFor="mcg-cfg-custom-bg">固定背景色</Label>
                  <div className="flex items-center gap-2">
                    <input
                      type="color"
                      aria-label="选择固定背景色"
                      value={safePickerColor(draft.custom_bg_color, HEX_DEFAULTS.customBg)}
                      onChange={e => onDraftChange({ custom_bg_color: e.target.value }, true)}
                      className="h-8 w-10 shrink-0 rounded-lg border border-[var(--border-hairline)] bg-[var(--field-bg)] p-1 cursor-pointer"
                    />
                    <Input
                      id="mcg-cfg-custom-bg"
                      value={draft.custom_bg_color || ''}
                      onChange={(e: any) =>
                        onDraftChange({ custom_bg_color: normalizeHexColor(e.target.value) }, true)
                      }
                      placeholder="自动"
                      className="font-mono"
                    />
                  </div>
                </div>
              )}
            </div>

            {/* 精细字号与间距微调 */}
            <Well padding="sm" className="space-y-3">
              <p className="text-xs font-medium text-[var(--fg-secondary)]">精细字号与间距微调（0 = 按风格默认）</p>
              <div className="grid grid-cols-2 sm:grid-cols-3 gap-2.5">
                <div>
                  <Label>中文字号</Label>
                  <NumberInput
                    size="sm"
                    value={draft.zh_font_size ?? 0}
                    min={0}
                    max={240}
                    onValueChange={(v: number) => onDraftChange({ zh_font_size: v }, true)}
                  />
                </div>
                <div>
                  <Label>英文字号</Label>
                  <NumberInput
                    size="sm"
                    value={draft.en_font_size ?? 0}
                    min={0}
                    max={240}
                    onValueChange={(v: number) => onDraftChange({ en_font_size: v }, true)}
                  />
                </div>
                <div>
                  <Label>主标纵向偏移</Label>
                  <NumberInput
                    size="sm"
                    value={draft.zh_font_offset ?? 0}
                    min={-200}
                    max={200}
                    onValueChange={(v: number) => onDraftChange({ zh_font_offset: v }, true)}
                  />
                </div>
                <div>
                  <Label>主副标题间距</Label>
                  <NumberInput
                    size="sm"
                    value={draft.title_spacing ?? 0}
                    min={-60}
                    max={200}
                    onValueChange={(v: number) => onDraftChange({ title_spacing: v }, true)}
                  />
                </div>
                <div>
                  <Label>中文字距</Label>
                  <NumberInput
                    size="sm"
                    value={draft.zh_letter_spacing ?? 0}
                    min={-20}
                    max={80}
                    onValueChange={(v: number) => onDraftChange({ zh_letter_spacing: v }, true)}
                  />
                </div>
                <div>
                  <Label>英文字距</Label>
                  <NumberInput
                    size="sm"
                    value={draft.en_letter_spacing ?? 0}
                    min={-20}
                    max={80}
                    onValueChange={(v: number) => onDraftChange({ en_letter_spacing: v }, true)}
                  />
                </div>
              </div>
            </Well>
          </div>

          {/* 右侧：WYSIWYG 实时预览画布 */}
          <Well padding="md" className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-[var(--fg-primary)]">
                <Eye className="h-3.5 w-3.5 text-[var(--accent-text)]" />
                <span>所见即所得实时预览</span>
              </div>
              <Badge tone={previewLoading ? 'warn' : 'ok'}>
                {previewLoading ? '渲染中…' : '16:9 实时同步'}
              </Badge>
            </div>

            <div className="aspect-video w-full relative overflow-hidden rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] flex items-center justify-center">
              {previewSrc ? (
                <img
                  src={previewSrc}
                  alt="实时排版预览"
                  className="h-full w-full object-cover"
                />
              ) : (
                <span className="text-xs text-[var(--fg-muted)] px-4 text-center">
                  {previewError || '正在生成实时预览…'}
                </span>
              )}
              {previewLoading && (
                <div className="absolute inset-0 flex items-center justify-center bg-[var(--bg-surface)] opacity-80">
                  <span className="text-xs font-medium text-[var(--fg-primary)]">正在渲染封面预览…</span>
                </div>
              )}
            </div>

            {previewError && <InlineNote tone="err">{previewError}</InlineNote>}

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <div>
                <Label>预览风格（01–16）</Label>
                <Select
                  size="sm"
                  value={previewStyleId}
                  onValueChange={onPreviewStyleIdChange}
                  options={previewStyleOptions}
                />
              </div>
              <div>
                <Label>预览素材来源</Label>
                <Select
                  size="sm"
                  value={previewLibrary}
                  onValueChange={setPreviewLibrary}
                  options={previewLibOptions}
                />
              </div>
              <div>
                <Label htmlFor="mcg-preview-title">示例主标题</Label>
                <Input
                  id="mcg-preview-title"
                  value={previewTitle}
                  onChange={(e: any) => setPreviewTitle(e.target.value)}
                  placeholder="电影"
                />
              </div>
              <div>
                <Label htmlFor="mcg-preview-sub">示例副标题</Label>
                <Input
                  id="mcg-preview-sub"
                  value={previewSubtitle}
                  onChange={(e: any) => setPreviewSubtitle(e.target.value)}
                  placeholder="MOVIES"
                />
              </div>
            </div>
          </Well>
        </div>
      </Surface>

      {/* 3. 动图编码与 FFmpeg 能力 */}
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title="动图编码与 FFmpeg 引擎"
          description="控制动态封面的编码格式、分辨率、帧率与循环时长"
          actions={
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge tone={capabilities.has_ffmpeg ? 'ok' : 'err'}>
                FFmpeg: {capabilities.has_ffmpeg ? '可用' : '缺失'}
              </Badge>
              <Badge tone={capabilities.supports_gif ? 'ok' : 'neutral'}>
                GIF: {capabilities.supports_gif ? '支持' : '不可用'}
              </Badge>
              <Badge tone={capabilities.supports_webp ? 'ok' : 'neutral'}>
                WebP: {capabilities.supports_webp ? '支持' : '不可用'}
              </Badge>
            </div>
          }
        />

        {!capabilities.has_ffmpeg && (
          <InlineNote tone="warn">
            当前环境未检测到 ffmpeg 二进制，动态风格将自动降级为静态 JPEG 封面输出。
          </InlineNote>
        )}
        {capabilities.has_ffmpeg && draft.animation_format === 'webp' && !capabilities.supports_webp && (
          <InlineNote tone="warn">
            当前 ffmpeg 未启用 libwebp_anim 编码器，选择 Animated WebP 时将自动回退为 GIF 输出。
          </InlineNote>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
          <div>
            <Label>动图编码格式</Label>
            <Select
              value={draft.animation_format || 'gif'}
              onValueChange={(v: string) => onDraftChange({ animation_format: v })}
              options={ANIM_FORMAT_OPTIONS}
            />
          </div>
          <div>
            <Label>动图画幅分辨率</Label>
            <Select
              value={draft.animation_resolution || '400x225'}
              onValueChange={(v: string) => onDraftChange({ animation_resolution: v })}
              options={ANIM_RESOLUTION_OPTIONS}
            />
          </div>
          <div>
            <Label>GIF 调色板压缩</Label>
            <Select
              value={draft.animation_reduce_colors || 'medium'}
              onValueChange={(v: string) => onDraftChange({ animation_reduce_colors: v })}
              options={ANIM_REDUCE_OPTIONS}
            />
          </div>
          <div>
            <Label>单次动图取材数</Label>
            <NumberInput
              value={draft.animation_image_count ?? 6}
              min={2}
              max={12}
              unit="张"
              onValueChange={(v: number) => onDraftChange({ animation_image_count: v })}
            />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Well padding="sm" className="space-y-1">
            <div className="flex items-center justify-between text-xs">
              <span className="text-[var(--fg-secondary)] font-medium">循环时长 (animation_duration)</span>
              <span className="font-mono tabular-nums text-[var(--fg-primary)]">
                {Number(draft.animation_duration ?? 10)} 秒
              </span>
            </div>
            <Slider
              value={Number(draft.animation_duration ?? 10)}
              min={1}
              max={60}
              step={1}
              aria-label="循环时长"
              onValueChange={(v: number) => onDraftChange({ animation_duration: v })}
            />
          </Well>

          <Well padding="sm" className="space-y-1">
            <div className="flex items-center justify-between text-xs">
              <span className="text-[var(--fg-secondary)] font-medium">帧率 (animation_fps)</span>
              <span className="font-mono tabular-nums text-[var(--fg-primary)]">
                {Number(draft.animation_fps ?? 12)} fps
              </span>
            </div>
            <Slider
              value={Number(draft.animation_fps ?? 12)}
              min={1}
              max={30}
              step={1}
              aria-label="帧率"
              onValueChange={(v: number) => onDraftChange({ animation_fps: v })}
            />
          </Well>
        </div>
      </Surface>

      {/* 4. 存储缓存与预设维护 */}
      <Surface padding="md" className="space-y-4">
        <SectionHeader
          title="历史归档、缓存空间与预设迁移"
          description="管理本地历史封面保留数量、清理缓存并支持导出或导入完整工坊 JSON 预设"
        />

        <div className="grid grid-cols-1 lg:grid-cols-3 gap-3">
          <SettingRow
            title="保留历史封面归档"
            description="开启后可在「历史封面」回溯预览并一键恢复"
            control={
              <Switch
                checked={draft.save_recent_covers !== false}
                onCheckedChange={(checked: boolean) => onDraftChange({ save_recent_covers: checked })}
              />
            }
          />
          <div>
            <Label>单库最多保留历史数</Label>
            <NumberInput
              value={draft.covers_history_limit_per_library ?? 10}
              min={1}
              max={100}
              unit="张"
              onValueChange={(v: number) => onDraftChange({ covers_history_limit_per_library: v })}
            />
          </div>
          <div>
            <Label>本地缓存上限</Label>
            <NumberInput
              value={draft.max_cache_mb ?? 256}
              min={32}
              max={4096}
              step={32}
              unit="MB"
              onValueChange={(v: number) => onDraftChange({ max_cache_mb: v })}
            />
          </div>
        </div>

        <Well padding="md" className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-xs font-medium text-[var(--fg-primary)]">
              <HardDrive className="h-3.5 w-3.5 text-[var(--accent-text)]" />
              <span>本地存储占用</span>
              <span className="font-mono tabular-nums text-[var(--fg-secondary)]">
                {usedCacheMb.toFixed(2)} MB / {maxCacheMb} MB ({cachePct}%)
              </span>
            </div>
            <span className="text-xs text-[var(--fg-muted)] tabular-nums">
              历史封面 {cache.cover_count} · 自定义素材 {cache.material_count} · 已上传字体 {cache.font_count}
            </span>
          </div>

          <ProgressBar value={cachePct} tone={cachePct >= 85 ? 'warn' : 'accent'} />

          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="secondary" onClick={() => onRequestCleanCache('history')}>
                <Trash2 className="h-3.5 w-3.5" />
                清理历史封面
              </Button>
              <Button size="sm" variant="secondary" onClick={() => onRequestCleanCache('all')}>
                <Trash2 className="h-3.5 w-3.5" />
                清理生成历史与选图缓存
              </Button>
              <Button size="sm" variant="danger" onClick={() => onRequestCleanCache('materials')}>
                <Trash2 className="h-3.5 w-3.5" />
                清空自定义上传素材
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="secondary" onClick={() => void onExportPreset()}>
                <Download className="h-3.5 w-3.5" />
                导出预设 JSON
              </Button>
              <Button size="sm" variant="secondary" onClick={onOpenImportPreset}>
                <Upload className="h-3.5 w-3.5" />
                导入预设 JSON
              </Button>
            </div>
          </div>
        </Well>
      </Surface>
    </div>
  )
}
