import { useEffect, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'
import { copyTextSafe, DEFAULT_CONFIG } from '../constants'

const KNOWN_CONFIG_KEYS = new Set<string>(Object.keys(DEFAULT_CONFIG))

function isPlainObject(val: unknown): val is Record<string, unknown> {
  return Boolean(val) && typeof val === 'object' && !Array.isArray(val)
}

function validatePresetPayload(parsed: unknown): string | null {
  if (!isPlainObject(parsed)) {
    return '预设 JSON 顶层必须是对象（不支持数组、字符串或空值）'
  }
  const topKeys = Object.keys(parsed)
  if (topKeys.length === 0) {
    return '预设 JSON 对象为空，未包含任何配置项'
  }
  if (typeof parsed.plugin === 'string' && parsed.plugin.trim() !== '') {
    if (parsed.plugin.trim().toLowerCase() !== 'mediacovergenerator') {
      return `预设所属插件不匹配（期望 MediaCoverGenerator，实际为 ${parsed.plugin}）`
    }
  }
  let candidate: Record<string, unknown> = parsed
  if ('preset' in parsed) {
    if (!isPlainObject(parsed.preset)) {
      return '预设字段 preset 必须是非空对象'
    }
    candidate = parsed.preset
    if (typeof candidate.plugin === 'string' && candidate.plugin.trim() !== '') {
      if (candidate.plugin.trim().toLowerCase() !== 'mediacovergenerator') {
        return `预设所属插件不匹配（期望 MediaCoverGenerator，实际为 ${candidate.plugin}）`
      }
    }
  }
  if ('config' in candidate) {
    if (!isPlainObject(candidate.config) || Object.keys(candidate.config).length === 0) {
      return '预设字段 config 必须是非空配置对象'
    }
    candidate = candidate.config
  }
  const hasKnownKey = Object.keys(candidate).some(k => KNOWN_CONFIG_KEYS.has(k))
  if (!hasKnownKey) {
    return '预设 JSON 中未识别到任何有效的 MediaCoverGenerator 配置字段，请检查文件是否正确'
  }
  return null
}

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
    InlineNote,
  } = ui
  const { Copy, Download, Upload, Check } = lucide

  const [text, setText] = useState('')
  const [merge, setMerge] = useState(false)
  const [importing, setImporting] = useState(false)
  const [importError, setImportError] = useState('')
  const fileRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    setImportError('')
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
      setImportError('')
      toast?.info?.(`已读取文件：${file.name}`)
    } catch (err: any) {
      const msg = err?.message || '读取预设文件失败'
      setImportError(msg)
      toast?.error?.('读取预设文件失败', msg)
    }
  }

  const handleConfirmImport = async () => {
    setImportError('')
    const raw = text.trim()
    if (!raw) {
      const msg = '请先粘贴或选择预设 JSON 文件'
      setImportError(msg)
      toast?.warning?.(msg)
      return
    }
    let parsed: unknown
    try {
      parsed = JSON.parse(raw)
    } catch (err: any) {
      const msg = `JSON 语法无效：${err?.message || '无法解析'}`
      setImportError(msg)
      toast?.error?.('JSON 格式无效', err?.message)
      return
    }
    const validationErr = validatePresetPayload(parsed)
    if (validationErr) {
      setImportError(validationErr)
      toast?.error?.('预设内容无效', validationErr)
      return
    }
    setImporting(true)
    try {
      const res = await client.importPreset(parsed, merge)
      toast?.success?.(res.message || '预设已导入并生效')
      await onImported()
      onClose()
    } catch (err: any) {
      const msg = err?.message || '后端拒绝导入该预设'
      setImportError(msg)
      toast?.error?.('导入预设失败', msg)
    } finally {
      setImporting(false)
    }
  }

  return (
    <Dialog open={Boolean(mode)} onOpenChange={(open: boolean) => !open && onClose()}>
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

          {mode === 'import' && importError && <InlineNote tone="err">{importError}</InlineNote>}

          <Textarea
            rows={12}
            readOnly={mode === 'export'}
            value={text}
            onChange={(e: any) => {
              if (mode === 'import') {
                setText(e.target.value)
                if (importError) setImportError('')
              }
            }}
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
