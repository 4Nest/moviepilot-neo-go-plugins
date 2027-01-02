import { useCallback, useEffect, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'
import {
  deepClone,
  fileToBase64,
  HEX_DEFAULTS,
  LIB_SORT_BY_OPTIONS,
  MAX_EXCLUDED,
  MAX_PINNED,
  normalizeHexColor,
  safePickerColor,
} from '../constants'
import type { ItemRef, LibraryItem, LibraryView, StyleSpec } from '../types'
import { DirectoryPickerModal } from './DirectoryPickerModal'
import { SignedImage } from './SignedImage'

interface LibraryCustomizeModalProps {
  library: LibraryView | null
  styles: StyleSpec[]
  builtinSubtitles: Record<string, string>
  canUseDirectoryPicker?: boolean
  client: WorkshopClient
  sdk: any
  onClose: () => void
  onSaved: () => Promise<void>
}

const ITEMS_PAGE_SIZE = 60

export function LibraryCustomizeModal({
  library,
  styles,
  builtinSubtitles,
  canUseDirectoryPicker = true,
  client,
  sdk,
  onClose,
  onSaved,
}: LibraryCustomizeModalProps) {
  const { ui, toast, lucide } = sdk
  const {
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
    SegmentedControl,
    Button,
    Badge,
    Input,
    SearchInput,
    Label,
    Select,
    Switch,
    EmptyState,
    Skeleton,
  } = ui

  const ChoiceChip =
    ui.ChoiceChip ||
    (({ selected = false, size = 'sm', className = '', children, ...rest }: any) => (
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

  const SettingRow =
    ui.SettingRow ||
    (({ title, description, control, className = '' }: any) => (
      <div className={`mp-well flex items-center justify-between gap-3 px-3.5 py-2.5 min-h-[44px] ${className}`}>
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium text-[var(--fg-primary)] leading-5">{title}</div>
          {description && <div className="mt-0.5 text-xs text-[var(--fg-muted)] leading-4">{description}</div>}
        </div>
        <div className="shrink-0 flex items-center gap-2">{control}</div>
      </div>
    ))

  const { Sparkles, Search, Upload, Folder, Save, X, Film, RefreshCw } = lucide

  const [pane, setPane] = useState<'basic' | 'items' | 'materials'>('basic')
  const [title, setTitle] = useState('')
  const [subtitle, setSubtitle] = useState('')
  const [titleColor, setTitleColor] = useState('')
  const [sortBy, setSortBy] = useState('')
  const [bgColor, setBgColor] = useState('')
  const [locked, setLocked] = useState(false)
  const [customDir, setCustomDir] = useState('')
  const [rotateStyles, setRotateStyles] = useState<number[]>([])
  const [pinned, setPinned] = useState<ItemRef[]>([])
  const [excluded, setExcluded] = useState<ItemRef[]>([])
  const [materialCount, setMaterialCount] = useState(0)

  const [itemQuery, setItemQuery] = useState('')
  const [activeItemQuery, setActiveItemQuery] = useState('')
  const [items, setItems] = useState<LibraryItem[]>([])
  const [itemsTotal, setItemsTotal] = useState(0)
  const [itemsAttempted, setItemsAttempted] = useState(false)
  const [itemsLoading, setItemsLoading] = useState(false)
  const [itemsLoadingMore, setItemsLoadingMore] = useState(false)
  const [itemsError, setItemsError] = useState('')

  const [uploading, setUploading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [pickerOpen, setPickerOpen] = useState(false)
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const initKeyRef = useRef<string | null>(null)
  const itemsReqSeqRef = useRef(0)

  useEffect(() => {
    if (!library) {
      initKeyRef.current = null
      itemsReqSeqRef.current += 1
      setPickerOpen(false)
      return
    }
    if (initKeyRef.current === library.key) {
      // Preserve dirty form draft across parent /state refreshes; only sync live material count.
      setMaterialCount(library.material_count || 0)
      return
    }
    initKeyRef.current = library.key
    itemsReqSeqRef.current += 1
    const ov = library.override || {}
    setPane('basic')
    setTitle(ov.title || '')
    setSubtitle(ov.subtitle || '')
    setTitleColor(normalizeHexColor(ov.title_color || ov.color_hex || ''))
    setSortBy(ov.sort_by || '')
    setBgColor(normalizeHexColor(ov.bg_color || ''))
    setLocked(Boolean(ov.locked ?? library.locked))
    setCustomDir(ov.custom_dir || '')
    setRotateStyles(Array.isArray(ov.rotate_styles) ? ov.rotate_styles.map(Number) : [])
    setPinned(deepClone(ov.pinned_items || []))
    setExcluded(deepClone(ov.excluded_items || []))
    setMaterialCount(library.material_count || 0)
    setItemQuery('')
    setActiveItemQuery('')
    setItems([])
    setItemsTotal(0)
    setItemsAttempted(false)
    setItemsLoading(false)
    setItemsLoadingMore(false)
    setItemsError('')
  }, [library])

  const searchItems = useCallback(
    async (queryText: string, start = 0, append = false) => {
      if (!library) return
      const reqSeq = ++itemsReqSeqRef.current
      const trimmed = queryText.trim()
      setItemsAttempted(true)
      setItemsError('')
      if (append) {
        setItemsLoadingMore(true)
      } else {
        setItemsLoading(true)
      }
      try {
        const page = await client.listLibraryItems(library.server_id, library.library_id, trimmed, {
          start,
          limit: ITEMS_PAGE_SIZE,
          sortBy: sortBy || undefined,
          collectionType: library.collection_type || undefined,
        })
        if (reqSeq !== itemsReqSeqRef.current) return
        setActiveItemQuery(trimmed)
        setItemsTotal(page.total)
        if (append) {
          setItems(prev => {
            const seen = new Set(prev.map(x => x.id))
            const merged = [...prev]
            for (const it of page.items) {
              if (!seen.has(it.id)) {
                seen.add(it.id)
                merged.push(it)
              }
            }
            return merged
          })
        } else {
          setItems(page.items)
        }
      } catch (err: any) {
        if (reqSeq !== itemsReqSeqRef.current) return
        if (!append) {
          setItems([])
          setItemsTotal(0)
        }
        setItemsError(err?.message || '加载媒体库条目失败')
      } finally {
        if (reqSeq === itemsReqSeqRef.current) {
          setItemsLoading(false)
          setItemsLoadingMore(false)
        }
      }
    },
    [client, library, sortBy],
  )

  useEffect(() => {
    if (library && pane === 'items' && !itemsAttempted && !itemsLoading) {
      void searchItems('', 0, false)
    }
  }, [library, pane, itemsAttempted, itemsLoading, searchItems])

  if (!library) return null

  const fillBuiltinSubtitle = () => {
    const targetTitle = title.trim() || library.name
    let found = builtinSubtitles[targetTitle] || builtinSubtitles[library.name]
    if (!found) {
      for (const [k, v] of Object.entries(builtinSubtitles)) {
        if (targetTitle.includes(k) || library.name.includes(k)) {
          found = v
          break
        }
      }
    }
    if (found) {
      setSubtitle(found)
      toast?.success?.(`已填充内置副标题：${found}`)
    } else {
      toast?.info?.('未在内置词典中匹配到该库名，可手动输入副标题')
    }
  }

  const toggleRotateStyle = (num: number) => {
    setRotateStyles(prev =>
      prev.includes(num) ? prev.filter(x => x !== num) : [...prev, num].sort((a, b) => a - b),
    )
  }

  const togglePin = (item: LibraryItem) => {
    const exists = pinned.some(x => x.id === item.id)
    if (exists) {
      setPinned(prev => prev.filter(x => x.id !== item.id))
      return
    }
    if (pinned.length >= MAX_PINNED) {
      toast?.warning?.(`最多置顶 ${MAX_PINNED} 个条目`)
      return
    }
    setExcluded(prev => prev.filter(x => x.id !== item.id))
    setPinned(prev => [...prev, { id: item.id, name: item.name }])
  }

  const toggleExclude = (item: LibraryItem) => {
    const exists = excluded.some(x => x.id === item.id)
    if (exists) {
      setExcluded(prev => prev.filter(x => x.id !== item.id))
      return
    }
    if (excluded.length >= MAX_EXCLUDED) {
      toast?.warning?.(`最多排除 ${MAX_EXCLUDED} 个条目`)
      return
    }
    setPinned(prev => prev.filter(x => x.id !== item.id))
    setExcluded(prev => [...prev, { id: item.id, name: item.name }])
  }

  const handleUploadMaterials = async (files: FileList | null) => {
    if (!files || files.length === 0) return
    setUploading(true)
    let okCount = 0
    let latestCount = materialCount
    for (const file of Array.from(files)) {
      try {
        const b64 = await fileToBase64(file)
        const res = await client.uploadMaterial(library.key, file.name, b64)
        okCount += 1
        if (res.data?.count !== undefined) {
          latestCount = Number(res.data.count)
        }
      } catch (err: any) {
        toast?.error?.(`上传 ${file.name} 失败`, err?.message)
      }
    }
    setUploading(false)
    if (okCount > 0) {
      setMaterialCount(latestCount)
      toast?.success?.(`成功上传 ${okCount} 张自定义素材`)
      await onSaved()
    }
  }

  const handleSave = async () => {
    setSaving(true)
    try {
      const preservedStyleId = library.custom_style || library.override?.style_id || ''
      const normTitleColor = normalizeHexColor(titleColor)
      const normBgColor = normalizeHexColor(bgColor)
      const override = {
        style_id: preservedStyleId,
        title: title.trim(),
        subtitle: subtitle.trim(),
        title_color: normTitleColor,
        color_hex: normTitleColor,
        sort_by: sortBy,
        bg_color: normBgColor,
        locked,
        custom_dir: customDir.trim(),
        rotate_styles: [...rotateStyles].sort((a, b) => a - b),
        pinned_items: pinned,
        excluded_items: excluded,
      }
      const res = await client.saveLibraryOverride(library.key, override)
      toast?.success?.(res.message || '媒体库精细定制已保存')
      await onSaved()
      onClose()
    } catch (err: any) {
      toast?.error?.('保存定制失败', err?.message)
    } finally {
      setSaving(false)
    }
  }

  const pinSet = new Set(pinned.map(x => x.id))
  const excSet = new Set(excluded.map(x => x.id))

  return (
    <>
      <Dialog open={Boolean(library)} onOpenChange={(open: boolean) => !open && onClose()}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>精细定制 · {library.name}</DialogTitle>
            <DialogDescription>
              {library.server_name} · {library.key}
            </DialogDescription>
          </DialogHeader>

          <DialogBody className="space-y-4">
            <SegmentedControl
              value={pane}
              onValueChange={(v: string) => setPane(v as 'basic' | 'items' | 'materials')}
              size="sm"
              options={[
                { value: 'basic', label: '基础与标题' },
                { value: 'items', label: '选图置顶与排除', badge: pinned.length + excluded.length || undefined },
                { value: 'materials', label: '自定义素材', badge: materialCount || undefined },
              ]}
            />

            {pane === 'basic' && (
              <div className="space-y-4">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <Label htmlFor="mcg-ov-title">主标题覆盖</Label>
                    <Input
                      id="mcg-ov-title"
                      value={title}
                      onChange={(e: any) => setTitle(e.target.value)}
                      placeholder={
                        library.title
                          ? `留空自动使用：${library.title}`
                          : `留空默认使用库名：${library.name}`
                      }
                    />
                  </div>
                  <div>
                    <Label htmlFor="mcg-ov-subtitle">副标题覆盖</Label>
                    <div className="flex items-center gap-2">
                      <Input
                        id="mcg-ov-subtitle"
                        value={subtitle}
                        onChange={(e: any) => setSubtitle(e.target.value)}
                        placeholder={
                          library.subtitle
                            ? `留空自动匹配：${library.subtitle}`
                            : '留空自动匹配内置英文副标题'
                        }
                      />
                      <Button size="sm" variant="secondary" onClick={fillBuiltinSubtitle} title="自动匹配内置副标题">
                        <Sparkles className="h-3.5 w-3.5" />
                        自动填充
                      </Button>
                    </div>
                  </div>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <Label>排序策略覆盖</Label>
                    <Select
                      value={sortBy}
                      onValueChange={(nextSort: string) => {
                        setSortBy(nextSort)
                        itemsReqSeqRef.current += 1
                        setItemsAttempted(false)
                        setItems([])
                        setItemsTotal(0)
                        setItemsError('')
                      }}
                      options={LIB_SORT_BY_OPTIONS}
                    />
                  </div>
                  <div>
                    <Label htmlFor="mcg-ov-title-color">标题强调色（留空自动）</Label>
                    <div className="flex items-center gap-2">
                      <input
                        type="color"
                        aria-label="选择标题颜色"
                        value={safePickerColor(titleColor, HEX_DEFAULTS.titleColor)}
                        onChange={e => setTitleColor(e.target.value)}
                        className="h-8 w-10 shrink-0 rounded-lg border border-[var(--border-hairline)] bg-[var(--field-bg)] p-1 cursor-pointer"
                      />
                      <Input
                        id="mcg-ov-title-color"
                        value={titleColor}
                        onChange={(e: any) => setTitleColor(e.target.value)}
                        placeholder="自动配色"
                        className="font-mono"
                      />
                      {titleColor && (
                        <Button size="sm" variant="ghost" onClick={() => setTitleColor('')}>
                          清除
                        </Button>
                      )}
                    </div>
                  </div>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <Label htmlFor="mcg-ov-bg-color">背景底色覆盖（留空自动）</Label>
                    <div className="flex items-center gap-2">
                      <input
                        type="color"
                        aria-label="选择背景底色"
                        value={safePickerColor(bgColor, HEX_DEFAULTS.libraryBg)}
                        onChange={e => setBgColor(e.target.value)}
                        className="h-8 w-10 shrink-0 rounded-lg border border-[var(--border-hairline)] bg-[var(--field-bg)] p-1 cursor-pointer"
                      />
                      <Input
                        id="mcg-ov-bg-color"
                        value={bgColor}
                        onChange={(e: any) => setBgColor(e.target.value)}
                        placeholder="自动取色"
                        className="font-mono"
                      />
                      {bgColor && (
                        <Button size="sm" variant="ghost" onClick={() => setBgColor('')}>
                          清除
                        </Button>
                      )}
                    </div>
                  </div>
                  <div className="flex items-end">
                    <SettingRow
                      className="w-full"
                      title="锁定此媒体库"
                      description="锁定后定时更新、入库监听和风格轮换都会跳过此库"
                      control={<Switch checked={locked} onCheckedChange={setLocked} />}
                    />
                  </div>
                </div>

                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <Label className="mb-0">专属轮换风格池（留空跟随全局 01–16 池）</Label>
                    {rotateStyles.length > 0 && (
                      <Button size="xs" variant="ghost" onClick={() => setRotateStyles([])}>
                        恢复跟随全局
                      </Button>
                    )}
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {styles.map(s => {
                      const numLabel = String(s.number).padStart(2, '0')
                      return (
                        <ChoiceChip
                          key={s.number}
                          size="sm"
                          selected={rotateStyles.includes(s.number)}
                          onClick={() => toggleRotateStyle(s.number)}
                        >
                          {numLabel} {s.name}
                        </ChoiceChip>
                      )
                    })}
                  </div>
                </div>
              </div>
            )}

            {pane === 'items' && (
              <div className="space-y-4">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div className="mp-well p-3 space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-[var(--fg-primary)]">
                        已置顶条目 ({pinned.length}/{MAX_PINNED})
                      </span>
                      {pinned.length > 0 && (
                        <Button size="xs" variant="ghost" onClick={() => setPinned([])}>
                          清空
                        </Button>
                      )}
                    </div>
                    {pinned.length === 0 ? (
                      <p className="text-xs text-[var(--fg-muted)]">暂无置顶条目（置顶作品优先出现在封面核心位）</p>
                    ) : (
                      <div className="flex flex-wrap gap-1.5">
                        {pinned.map(it => (
                          <Badge key={it.id} tone="ok" className="inline-flex items-center gap-1">
                            <span className="max-w-xs truncate">{it.name || it.id}</span>
                            <button
                              type="button"
                              onClick={() => setPinned(prev => prev.filter(x => x.id !== it.id))}
                              className="cursor-pointer opacity-75 hover:opacity-100"
                              aria-label="移除置顶"
                            >
                              <X className="h-3 w-3" />
                            </button>
                          </Badge>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="mp-well p-3 space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-[var(--fg-primary)]">
                        已排除条目 ({excluded.length}/{MAX_EXCLUDED})
                      </span>
                      {excluded.length > 0 && (
                        <Button size="xs" variant="ghost" onClick={() => setExcluded([])}>
                          清空
                        </Button>
                      )}
                    </div>
                    {excluded.length === 0 ? (
                      <p className="text-xs text-[var(--fg-muted)]">暂无排除条目（排除后不会参与封面选图）</p>
                    ) : (
                      <div className="flex flex-wrap gap-1.5">
                        {excluded.map(it => (
                          <Badge key={it.id} tone="err" className="inline-flex items-center gap-1">
                            <span className="max-w-xs truncate">{it.name || it.id}</span>
                            <button
                              type="button"
                              onClick={() => setExcluded(prev => prev.filter(x => x.id !== it.id))}
                              className="cursor-pointer opacity-75 hover:opacity-100"
                              aria-label="移除排除"
                            >
                              <X className="h-3 w-3" />
                            </button>
                          </Badge>
                        ))}
                      </div>
                    )}
                  </div>
                </div>

                <div className="flex items-center gap-2">
                  <SearchInput
                    value={itemQuery}
                    onValueChange={setItemQuery}
                    placeholder="搜索媒体库内的电影 / 剧集名称…"
                    className="flex-1"
                    onKeyDown={(e: any) => {
                      if (e.key === 'Enter') {
                        e.preventDefault()
                        void searchItems(itemQuery, 0, false)
                      }
                    }}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    loading={itemsLoading}
                    onClick={() => void searchItems(itemQuery, 0, false)}
                  >
                    <Search className="h-3.5 w-3.5" />
                    搜索
                  </Button>
                </div>

                {itemsLoading ? (
                  <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3">
                    {Array.from({ length: 8 }).map((_, idx) => (
                      <Skeleton key={idx} className="h-44 w-full" />
                    ))}
                  </div>
                ) : itemsError && items.length === 0 ? (
                  <EmptyState
                    icon={<Film className="h-5 w-5 text-[var(--fg-muted)]" />}
                    title="加载条目失败"
                    description={itemsError}
                    action={
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => void searchItems(itemQuery, 0, false)}
                      >
                        <RefreshCw className="h-3.5 w-3.5" />
                        重试
                      </Button>
                    }
                  />
                ) : items.length === 0 ? (
                  <EmptyState
                    icon={<Film className="h-5 w-5 text-[var(--fg-muted)]" />}
                    title="未检索到匹配条目"
                    description="尝试更换关键词或清空搜索条件重新检索"
                  />
                ) : (
                  <div className="space-y-3">
                    <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3 max-h-80 overflow-y-auto pr-1">
                      {items.map(item => {
                        const isPinned = pinSet.has(item.id)
                        const isExcluded = excSet.has(item.id)
                        const imgType = item.has_primary !== false ? 'Primary' : 'Backdrop'
                        const tag = imgType === 'Primary' ? item.primary_tag || '' : item.backdrop_tag || ''
                        const qs = new URLSearchParams({
                          server_id: library.server_id,
                          item_id: item.id,
                          type: imgType,
                          max_width: '320',
                        })
                        if (tag) qs.set('tag', tag)
                        return (
                          <div
                            key={item.id}
                            className={`rounded-xl border overflow-hidden bg-[var(--bg-surface)] flex flex-col ${
                              isPinned
                                ? 'border-[var(--status-ok)]'
                                : isExcluded
                                  ? 'border-[var(--status-err)] opacity-60'
                                  : 'border-[var(--border-hairline)]'
                            }`}
                          >
                            <div className="aspect-[2/3] w-full bg-[var(--surface-recessed)] overflow-hidden">
                              <SignedImage
                                client={client}
                                path={`item_thumb?${qs.toString()}`}
                                alt={item.name}
                                fallbackTitle={item.name}
                              />
                            </div>
                            <div className="p-2 space-y-1.5">
                              <p className="text-xs font-medium text-[var(--fg-primary)] truncate" title={item.name}>
                                {item.name}
                              </p>
                              <div className="flex items-center gap-1">
                                <Button
                                  size="xs"
                                  variant={isPinned ? 'primary' : 'ghost'}
                                  className="flex-1"
                                  onClick={() => togglePin(item)}
                                >
                                  {isPinned ? '已置顶' : '置顶'}
                                </Button>
                                <Button
                                  size="xs"
                                  variant={isExcluded ? 'danger' : 'ghost'}
                                  className="flex-1"
                                  onClick={() => toggleExclude(item)}
                                >
                                  {isExcluded ? '已排除' : '排除'}
                                </Button>
                              </div>
                            </div>
                          </div>
                        )
                      })}
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                      <span className="text-xs text-[var(--fg-muted)] tabular-nums">
                        已加载 {items.length} / {Math.max(itemsTotal, items.length)} 条
                        {itemsError ? ` · ${itemsError}` : ''}
                      </span>
                      {items.length < itemsTotal && (
                        <Button
                          size="xs"
                          variant="secondary"
                          loading={itemsLoadingMore}
                          disabled={itemsLoading || itemsLoadingMore}
                          onClick={() => void searchItems(activeItemQuery, items.length, true)}
                        >
                          加载更多
                        </Button>
                      )}
                    </div>
                  </div>
                )}
              </div>
            )}

            {pane === 'materials' && (
              <div className="space-y-4">
                <div className="mp-well p-4 flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 space-y-1">
                    <p className="text-sm font-medium text-[var(--fg-primary)]">上传专属自定义素材</p>
                    <p className="text-xs text-[var(--fg-muted)]">
                      当前已上传 <span className="font-medium text-[var(--fg-primary)] tabular-nums">{materialCount}</span> 张图片（支持 JPG / PNG / WebP，生成封面时优先选用）
                    </p>
                  </div>
                  <div>
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept="image/jpeg,image/png,image/webp"
                      multiple
                      className="hidden"
                      onChange={e => {
                        const fl = e.target.files
                        void handleUploadMaterials(fl).finally(() => {
                          if (fileInputRef.current) fileInputRef.current.value = ''
                        })
                      }}
                    />
                    <Button
                      size="sm"
                      variant="primary"
                      loading={uploading}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      <Upload className="h-3.5 w-3.5" />
                      上传本地图片
                    </Button>
                  </div>
                </div>

                <div className="space-y-2">
                  <Label htmlFor="mcg-ov-custom-dir">本地自定义素材目录（可选）</Label>
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      id="mcg-ov-custom-dir"
                      value={customDir}
                      onChange={(e: any) => setCustomDir(e.target.value)}
                      placeholder="/media/custom-covers/movies（留空使用媒体服务器与已上传素材）"
                      className="flex-1 font-mono"
                    />
                    {canUseDirectoryPicker && (
                      <Button size="sm" variant="secondary" onClick={() => setPickerOpen(true)}>
                        <Folder className="h-3.5 w-3.5" />
                        选择目录
                      </Button>
                    )}
                    {customDir && (
                      <Button size="sm" variant="ghost" onClick={() => setCustomDir('')}>
                        清空
                      </Button>
                    )}
                  </div>
                  <p className="text-xs text-[var(--fg-muted)]">
                    {canUseDirectoryPicker
                      ? '目录选择器受宿主白名单（configured_roots）约束；如未配置本地存储根目录也可直接粘贴容器内路径。'
                      : '当前宿主版本未开启目录选择器能力，请直接粘贴容器内路径。'}
                  </p>
                </div>
              </div>
            )}
          </DialogBody>

          <DialogFooter>
            <Button variant="ghost" size="sm" onClick={onClose}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={saving} onClick={() => void handleSave()}>
              <Save className="h-3.5 w-3.5" />
              保存定制
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {canUseDirectoryPicker && (
        <DirectoryPickerModal
          open={pickerOpen}
          onOpenChange={setPickerOpen}
          initialPath={customDir}
          client={client}
          sdk={sdk}
          onSelected={path => setCustomDir(path)}
        />
      )}
    </>
  )
}
