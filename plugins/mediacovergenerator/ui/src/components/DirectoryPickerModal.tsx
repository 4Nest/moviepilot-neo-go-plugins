import { useCallback, useEffect, useState } from 'react'
import type { WorkshopClient } from '../api'
import type { DirectoryPickerEntry, DirectoryPickerRoot } from '../types'

interface DirectoryPickerModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  initialPath: string
  client: WorkshopClient
  sdk: any
  onSelected: (path: string) => void
}

export function DirectoryPickerModal({
  open,
  onOpenChange,
  initialPath,
  client,
  sdk,
  onSelected,
}: DirectoryPickerModalProps) {
  const { ui, toast, lucide } = sdk
  const {
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    DialogDescription,
    DialogBody,
    DialogFooter,
    Button,
    InlineNote,
    EmptyState,
    Skeleton,
  } = ui
  const { Folder, ChevronRight, ArrowLeft, Check } = lucide

  const [currentPath, setCurrentPath] = useState(initialPath || '/')
  const [roots, setRoots] = useState<DirectoryPickerRoot[]>([])
  const [entries, setEntries] = useState<DirectoryPickerEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [errorMsg, setErrorMsg] = useState('')

  const loadDir = useCallback(
    async (targetPath: string) => {
      setLoading(true)
      setErrorMsg('')
      try {
        const res = await client.listConfiguredDirectory(targetPath || '/')
        setCurrentPath(res.path || targetPath || '/')
        setRoots(res.roots || [])
        const dirs = (res.entries || []).filter(e => e.is_dir !== false && e.type !== 'file')
        setEntries(dirs)
      } catch (err: any) {
        setErrorMsg(err?.message || '无法读取受限白名单目录，请确认已授权 storage:read 权限或直接手动输入路径。')
      } finally {
        setLoading(false)
      }
    },
    [client],
  )

  useEffect(() => {
    if (open) {
      const startPath = initialPath && initialPath.startsWith('/') ? initialPath : '/'
      void loadDir(startPath)
    }
  }, [open, initialPath, loadDir])

  const handleGoParent = () => {
    if (!currentPath || currentPath === '/') return
    const parts = currentPath.replace(/\/+$/, '').split('/').filter(Boolean)
    parts.pop()
    const next = parts.length > 0 ? `/${parts.join('/')}` : '/'
    void loadDir(next)
  }

  const handleConfirm = async () => {
    setConfirming(true)
    try {
      const confirmed = await client.confirmConfiguredDirectory(currentPath)
      onSelected(confirmed)
      onOpenChange(false)
      toast?.success?.(`已选择目录：${confirmed}`)
    } catch (err: any) {
      toast?.error?.('选择目录失败', err?.message || '请检查目录是否在允许范围内')
    } finally {
      setConfirming(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>选择自定义素材目录</DialogTitle>
          <DialogDescription>仅允许浏览宿主已配置的本地存储白名单目录 (configured_roots)</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-3">
          {errorMsg && <InlineNote tone="warn">{errorMsg}</InlineNote>}

          {roots.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              {roots.map(r => (
                <Button
                  key={r.path}
                  size="xs"
                  variant={currentPath === r.path ? 'tonal' : 'secondary'}
                  onClick={() => void loadDir(r.path)}
                >
                  <Folder className="h-3.5 w-3.5" />
                  {r.name || r.path}
                </Button>
              ))}
            </div>
          )}

          <div className="mp-well flex items-center justify-between gap-2 px-3 py-2">
            <div className="flex items-center gap-2 min-w-0">
              <Button
                size="xs"
                variant="ghost"
                disabled={loading || currentPath === '/'}
                onClick={handleGoParent}
                aria-label="返回上级目录"
              >
                <ArrowLeft className="h-3.5 w-3.5" />
                上级
              </Button>
              <span className="font-mono text-xs text-[var(--fg-primary)] truncate">{currentPath}</span>
            </div>
          </div>

          {loading ? (
            <div className="space-y-2">
              <Skeleton className="h-8 w-full" />
              <Skeleton className="h-8 w-full" />
              <Skeleton className="h-8 w-full" />
            </div>
          ) : entries.length === 0 ? (
            <EmptyState
              icon={<Folder className="h-5 w-5 text-[var(--fg-muted)]" />}
              title="当前目录无子文件夹"
              description="可直接点击下方确认使用当前目录"
            />
          ) : (
            <div className="max-h-64 overflow-y-auto space-y-1">
              {entries.map(item => (
                <button
                  key={item.path}
                  type="button"
                  onClick={() => void loadDir(item.path)}
                  className="w-full flex items-center justify-between gap-2 rounded-lg px-3 py-2 text-left text-xs text-[var(--fg-primary)] bg-[var(--tile-bg)] hover:bg-[var(--tile-hover-bg)] transition-colors cursor-pointer"
                >
                  <span className="flex items-center gap-2 min-w-0">
                    <Folder className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" />
                    <span className="truncate">{item.name}</span>
                  </span>
                  <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--fg-muted)]" />
                </button>
              ))}
            </div>
          )}
        </DialogBody>
        <DialogFooter>
          <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
            取消
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={confirming}
            disabled={loading || Boolean(errorMsg)}
            onClick={() => void handleConfirm()}
          >
            <Check className="h-3.5 w-3.5" />
            使用当前目录
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
