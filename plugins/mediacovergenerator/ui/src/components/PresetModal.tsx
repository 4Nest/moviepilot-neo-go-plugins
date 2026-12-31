import { useEffect, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'
import { copyTextSafe } from '../constants'

interface PresetModalProps {
  mode: 'export' | 'import' | null
  initialJson: string
  client: WorkshopClient
  sdk: any
  onClose: () => void
  onImported: () => Promise<void>
}

export function PresetModal({
  mode,
  initialJson,
  client,
  sdk,
  onClose,
  onImported,
}: PresetModalProps) {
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
    Textarea,
    Switch,
  } = ui
  const { Copy, Download, Upload, Check } = lucide

  const [text, setText] = useState('')
  const [merge, setMerge] = useState(false)
  const [importing, setImporting] = useState(false)
  const fileRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    if (mode === 'export') {
      setText(initialJson)
    } else if (mode === 'import') {
      setText('')
      setMerge(false)
    }
  }, [mode, initialJson])

  if (!mode) return null

  const handleCopy = async () => {
    const ok = await copyTextSafe(text)
    if (ok) toast?.success?.('预设 JSON 已复制到剪贴板')
    else toast?.info?.('自动复制受限，请手动全选复制')
  }

  const handleDownload = () => {
    try {
      const blob = new Blob([text], { type: 'application/json;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = 'mediacovergenerator-preset.json'
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      URL.revokeObjectURL(url)
      toast?.success?.('已导出预设 JSON 文件')
    } catch {
      toast?.error?.('浏览器导出文件失败，请直接复制 JSON 内容')
    }
  }

  const handleLoadFile = async (file: File | undefined) => {
    if (!file) return
    try {
      const content = await file.text()
      setText(content)
      toast?.info?.(`已读取文件：${file.name}`)
    } catch (err: any) {
      toast?.error?.('读取预设文件失败', err?.message)
    }
  }

  const handleConfirmImport = async () => {
    const raw = text.trim()
    if (!raw) {
      toast?.warning?.('请先粘贴或选择预设 JSON 文件')
      return
    }
    let parsed: unknown
    try {
      parsed = JSON.parse(raw)
    } catch (err: any) {
      toast?.error?.('JSON 格式无效', err?.message)
      return
    }
    setImporting(true)
    try {
      const res = await client.importPreset(parsed, merge)
      toast?.success?.(res.message || '预设已导入并生效')
      await onImported()
      onClose()
    } catch (err: any) {
      toast?.error?.('导入预设失败', err?.message)
    } finally {
      setImporting(false)
    }
  }

  return (
    <Dialog open={Boolean(mode)} onOpenChange={open => !open && onClose()}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{mode === 'export' ? '导出工坊预设 JSON' : '导入工坊预设 JSON'}</DialogTitle>
          <DialogDescription>
            {mode === 'export'
              ? '包含当前全部风格、排版、动图编码及媒体库定制参数，便于备份或跨实例迁移'
              : '支持粘贴或加载由工坊导出的预设 JSON 文件'}
          </DialogDescription>
        </DialogHeader>

        <DialogBody className="space-y-3">
          {mode === 'import' && (
            <div className="mp-well flex flex-wrap items-center justify-between gap-3 px-3 py-2.5">
              <div className="flex items-center gap-2">
                <input
                  ref={fileRef}
                  type="file"
                  accept="application/json,.json"
                  className="hidden"
                  onChange={e => {
                    const f = e.target.files?.[0]
                    if (fileRef.current) fileRef.current.value = ''
                    void handleLoadFile(f)
                  }}
                />
                <Button size="sm" variant="secondary" onClick={() => fileRef.current?.click()}>
                  <Upload className="h-3.5 w-3.5" />
                  从 JSON 文件加载
                </Button>
              </div>
              <label className="inline-flex items-center gap-2 text-xs text-[var(--fg-secondary)] cursor-pointer">
                <Switch checked={merge} onCheckedChange={setMerge} />
                <span>合并模式（保留未包含字段）</span>
              </label>
            </div>
          )}

          <Textarea
            rows={12}
            readOnly={mode === 'export'}
            value={text}
            onChange={(e: any) => mode === 'import' && setText(e.target.value)}
            placeholder={mode === 'import' ? '在此粘贴预设 JSON 内容…' : ''}
            className="font-mono text-xs"
          />
        </DialogBody>

        <DialogFooter>
          <Button variant="ghost" size="sm" onClick={onClose}>
            关闭
          </Button>
          {mode === 'export' ? (
            <>
              <Button variant="secondary" size="sm" onClick={handleDownload}>
                <Download className="h-3.5 w-3.5" />
                下载文件
              </Button>
              <Button variant="primary" size="sm" onClick={() => void handleCopy()}>
                <Copy className="h-3.5 w-3.5" />
                复制 JSON
              </Button>
            </>
          ) : (
            <Button variant="primary" size="sm" loading={importing} onClick={() => void handleConfirmImport()}>
              <Check className="h-3.5 w-3.5" />
              确认导入
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
