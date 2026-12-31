import { useEffect, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'
import { formatBytes, formatTime, styleLabelById } from '../constants'
import type { HistoryEntry, LibraryView, StyleSpec } from '../types'
import { SignedImage } from './SignedImage'

interface HistoryLightboxModalProps {
  item: HistoryEntry | null
  libraries: LibraryView[]
  styles: StyleSpec[]
  client: WorkshopClient
  sdk: any
  onClose: () => void
  onChanged: () => Promise<void>
}

export function HistoryLightboxModal({
  item,
  libraries,
  styles,
  client,
  sdk,
  onClose,
  onChanged,
}: HistoryLightboxModalProps) {
  const { ui, toast, lucide } = sdk
  const {
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
    ConfirmDialog,
    Button,
    Badge,
    Select,
    Label,
    InlineNote,
  } = ui
  const { Check, Trash2 } = lucide

  const [targetLib, setTargetLib] = useState('')
  const [applying, setApplying] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false)
  const lastFileRef = useRef<string | null>(null)

  useEffect(() => {
    if (!item) {
      lastFileRef.current = null
      return
    }
    const isNewItem = lastFileRef.current !== item.file
    if (isNewItem) {
      lastFileRef.current = item.file
      const originalExists = Boolean(item.library_key && libraries.some(l => l.key === item.library_key))
      setTargetLib(originalExists ? item.library_key : '')
      setConfirmDeleteOpen(false)
    } else {
      setTargetLib(prev => (prev && libraries.some(l => l.key === prev) ? prev : ''))
    }
  }, [item, libraries])

  if (!item) return null

  const originalExists = Boolean(item.library_key && libraries.some(l => l.key === item.library_key))
  const validTargetSelected = Boolean(targetLib && libraries.some(l => l.key === targetLib))
  const libOptions = [
    ...(!validTargetSelected || !originalExists
      ? [{ value: '', label: libraries.length > 0 ? '请选择目标媒体库…' : '暂无可用媒体库' }]
      : []),
    ...libraries.map(l => ({
      value: l.key,
      label: `${l.server_name} / ${l.name}`,
    })),
  ]

  const handleApply = async () => {
    if (!validTargetSelected) {
      toast?.warning?.('请先明确选择一个可用的目标媒体库')
      return
    }
    setApplying(true)
    try {
      const res = await client.applySavedCover(item.file, targetLib)
      toast?.success?.(res.message || '已将历史封面重新应用到媒体库')
      client.clearSignedCache()
      await onChanged()
      onClose()
    } catch (err: any) {
      toast?.error?.('重新应用封面失败', err?.message)
    } finally {
      setApplying(false)
    }
  }

  const handleDelete = async () => {
    setDeleting(true)
    try {
      const res = await client.deleteSavedCover(item.file)
      toast?.success?.(res.message || '已删除历史封面')
      setConfirmDeleteOpen(false)
      await onChanged()
      onClose()
    } catch (err: any) {
      toast?.error?.('删除历史封面失败', err?.message)
    } finally {
      setDeleting(false)
    }
  }

  return (
    <>
      <Dialog open={Boolean(item)} onOpenChange={(open: boolean) => !open && onClose()}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{item.library_name || item.file}</DialogTitle>
            <DialogDescription className="font-mono break-all">{item.file}</DialogDescription>
          </DialogHeader>

          <DialogBody className="space-y-4">
            <div className="aspect-video w-full overflow-hidden rounded-xl border border-[var(--border-hairline)] bg-[var(--surface-recessed)]">
              <SignedImage
                client={client}
                path={`saved_cover?file=${encodeURIComponent(item.file)}`}
                alt={item.library_name || item.file}
                className="h-full w-full object-contain"
              />
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={item.animated ? 'accent' : 'neutral'}>{item.animated ? '动态封面' : '静态封面'}</Badge>
              {item.style && <Badge tone="info">{styleLabelById(item.style, styles)}</Badge>}
              {item.width > 0 && item.height > 0 && (
                <Badge tone="neutral">
                  {item.width} × {item.height}
                </Badge>
              )}
              <Badge tone="neutral">{formatBytes(item.size_bytes)}</Badge>
              <Badge tone="neutral">{formatTime(item.created_at)}</Badge>
            </div>

            {!originalExists && (
              <InlineNote tone="warn">
                原媒体库「{item.library_name || item.library_key || '未知'}」当前不可用或已移除，为避免误覆盖其他库，请手动选择目标媒体库后再应用。
              </InlineNote>
            )}

            <div>
              <Label>重新应用到目标媒体库</Label>
              <Select value={targetLib} onValueChange={setTargetLib} options={libOptions} />
            </div>
          </DialogBody>

          <DialogFooter className="justify-between">
            <Button variant="danger" size="sm" onClick={() => setConfirmDeleteOpen(true)}>
              <Trash2 className="h-3.5 w-3.5" />
              删除封面
            </Button>
            <div className="flex items-center gap-2">
              <Button variant="ghost" size="sm" onClick={onClose}>
                关闭
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={applying}
                disabled={!validTargetSelected || applying}
                onClick={() => void handleApply()}
              >
                <Check className="h-3.5 w-3.5" />
                重新应用到媒体库
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={confirmDeleteOpen}
        onOpenChange={setConfirmDeleteOpen}
        title="删除历史封面"
        description={`确定永久删除历史封面「${item.file}」吗？此操作无法撤销（不影响媒体服务器已生效的封面）。`}
        confirmText="删除历史封面"
        tone="danger"
        loading={deleting}
        onConfirm={handleDelete}
      />
    </>
  )
}
