import './styles.css'
import { ensureEditorialFontsLoaded } from './fonts'
import { blobToBase64, renderAnnualSharePosterBlob, triggerBlobDownload } from './posterCanvas'
import type {
  AnnualMediaPosterItem,
  AnnualMonthlyPoint,
  AnnualNamedCount,
  AnnualReportBundle,
  AnnualTasteProfile,
  AnnualTicketMilestone,
  HallMode,
  PluginConfig,
  PluginMountContext,
  PosterFormat,
  PosterSkin,
  SourceEditionReport,
  SourceID,
  TypographyMood,
} from './types'

type ChildNodeLike = Node | string | number | boolean | null | undefined | ChildNodeLike[]

interface ElProps {
  className?: string
  title?: string
  style?: Partial<CSSStyleDeclaration> | Record<string, string>
  attrs?: Record<string, string | number | boolean | undefined>
  onClick?: (ev: MouseEvent) => void
  onChange?: (ev: Event) => void
}

function appendChildren(parent: Node, children: ChildNodeLike[]): void {
  for (const ch of children) {
    if (ch === null || ch === undefined || ch === false || ch === true) continue
    if (Array.isArray(ch)) {
      appendChildren(parent, ch)
    } else if (ch instanceof Node) {
      parent.appendChild(ch)
    } else {
      parent.appendChild(document.createTextNode(String(ch)))
    }
  }
}

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props?: ElProps | null,
  ...children: ChildNodeLike[]
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag)
  if (props) {
    if (props.className) node.className = props.className
    if (props.title) node.title = props.title
    if (props.style) {
      for (const [k, v] of Object.entries(props.style)) {
        if (v !== undefined && v !== null) {
          if (k.startsWith('--')) node.style.setProperty(k, String(v))
          else (node.style as unknown as Record<string, string>)[k] = String(v)
        }
      }
    }
    if (props.attrs) {
      for (const [k, v] of Object.entries(props.attrs)) {
        if (v !== undefined && v !== false) {
          node.setAttribute(k, v === true ? '' : String(v))
        }
      }
    }
    if (props.onClick) node.addEventListener('click', props.onClick)
    if (props.onChange) node.addEventListener('change', props.onChange)
  }
  appendChildren(node, children)
  return node
}

const SVG_NS = 'http://www.w3.org/2000/svg'
const ICON_PATHS: Record<string, string[]> = {
  download: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'M7 10l5 5 5-5', 'M12 15V3'],
  send: ['M22 2L11 13', 'M22 2l-7 20-4-9-9-4 20-7z'],
  refresh: ['M21 12a9 9 0 1 1-2.64-6.36', 'M21 3v6h-6'],
  eyeOff: ['M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94', 'M1 1l22 22'],
  eye: ['M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z', 'M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z'],
  settings: ['M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z', 'M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.77 1.02 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z'],
  type: ['M4 7V4h16v3', 'M9 20h6', 'M12 4v16'],
  chevronDown: ['M6 9l6 6 6-6'],
  check: ['M20 6L9 17l-5-5'],
  user: ['M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2', 'M12 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8z'],
}

function iconSvg(name: keyof typeof ICON_PATHS, size = 13): SVGSVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg')
  svg.setAttribute('width', String(size))
  svg.setAttribute('height', String(size))
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('fill', 'none')
  svg.setAttribute('stroke', 'currentColor')
  svg.setAttribute('stroke-width', '2')
  svg.setAttribute('stroke-linecap', 'round')
  svg.setAttribute('stroke-linejoin', 'round')
  svg.setAttribute('aria-hidden', 'true')
  for (const d of ICON_PATHS[name] || []) {
    const p = document.createElementNS(SVG_NS, 'path')
    p.setAttribute('d', d)
    svg.appendChild(p)
  }
  return svg
}

function formatBytesText(bytes?: number): string {
  const b = Number(bytes || 0)
  if (b <= 0) return '0 GB'
  const tb = 1024 ** 4
  const gb = 1024 ** 3
  if (b >= tb) return `${(b / tb).toFixed(2)} TB`
  return `${(b / gb).toFixed(1)} GB`
}

function formatHoursText(sec?: number): string {
  const s = Number(sec || 0)
  if (s <= 0) return '0h'
  return `${(s / 3600).toFixed(1)}h`
}

function extractMonogramGlyph(title: string): string {
  const clean = (title || '').replace(/^[\[【(（《「『\s]+/, '').trim()
  const chars = Array.from(clean)
  return chars[0] || '影'
}

function makePosterFallback(alt: string, compact: boolean): HTMLElement {
  if (compact) {
    return el('div', { className: 'poster-fallback is-compact', title: alt }, extractMonogramGlyph(alt))
  }
  const chars = Array.from((alt || '').trim())
  const label = chars.length > 12 ? `${chars.slice(0, 11).join('')}…` : alt
  return el('div', { className: 'poster-fallback', title: alt }, label)
}

function renderPosterImage(url: string | undefined, alt: string, compact = false): HTMLElement {
  if (!url) {
    return makePosterFallback(alt, compact)
  }
  const img = el('img', {
    attrs: { src: url, alt, loading: 'lazy' },
  })
  img.addEventListener('load', () => {
    // 若上游媒体服里该作品封面本身是一张横图（宽显著大于高），自动切换为同源柔光底 + contain 完整居中展示，杜绝竖框硬裁
    if (img.naturalWidth > 0 && img.naturalHeight > 0 && img.naturalWidth > img.naturalHeight * 1.12) {
      const parent = img.parentElement
      if (parent && !parent.classList.contains('ar-landscape-fit')) {
        const fitWrap = el(
          'div',
          { className: 'ar-landscape-fit' },
          el('div', { className: 'ar-landscape-fit-bg', style: { backgroundImage: safeCssUrl(url) } }),
        )
        img.replaceWith(fitWrap)
        fitWrap.appendChild(img)
      }
    }
  })
  img.addEventListener('error', () => {
    img.replaceWith(makePosterFallback(alt, compact))
  })
  return img
}

interface CustomSelectHandle {
  node: HTMLElement
  getValue: () => string
}

function createCustomSelect(opts: {
  options: Array<{ value: string; label: string }>
  value: string
  ariaLabel: string
  block?: boolean
  alignRight?: boolean
  leadingIcon?: keyof typeof ICON_PATHS
  onChange?: (nextVal: string) => void
}): CustomSelectHandle {
  let currentVal = opts.value
  const currentOption = () => opts.options.find(o => o.value === currentVal) || opts.options[0]

  const labelSpan = el('span', { className: 'ar-dd-label' }, currentOption()?.label || '')
  const chevron = iconSvg('chevronDown', 12)
  chevron.classList.add('ar-dd-chevron')

  const wrap = el('div', {
    className: `ar-dd${opts.block ? ' is-block' : ''}${opts.alignRight ? ' is-align-right' : ''}`,
    attrs: { 'data-open': 'false' },
  })

  const closeMenu = () => {
    wrap.setAttribute('data-open', 'false')
  }

  const menu = el('div', {
    className: 'ar-dd-menu',
    attrs: { role: 'listbox', 'aria-label': opts.ariaLabel },
  })

  const rebuildOptions = () => {
    menu.innerHTML = ''
    for (const item of opts.options) {
      const selected = item.value === currentVal
      const checkIcon = iconSvg('check', 13)
      checkIcon.classList.add('ar-dd-check')
      const btn = el(
        'button',
        {
          className: 'ar-dd-option',
          attrs: {
            type: 'button',
            role: 'option',
            'aria-selected': String(selected),
          },
          onClick: ev => {
            ev.stopPropagation()
            const changed = currentVal !== item.value
            currentVal = item.value
            labelSpan.textContent = item.label
            rebuildOptions()
            closeMenu()
            if (changed && opts.onChange) {
              opts.onChange(currentVal)
            }
          },
        },
        el('span', { title: item.label }, item.label),
        checkIcon,
      )
      menu.appendChild(btn)
    }
  }
  rebuildOptions()

  const trigger = el(
    'button',
    {
      className: 'ar-dd-trigger',
      attrs: {
        type: 'button',
        'aria-haspopup': 'listbox',
        'aria-label': opts.ariaLabel,
      },
      onClick: ev => {
        ev.stopPropagation()
        const isOpen = wrap.getAttribute('data-open') === 'true'
        // 关闭同一容器内的其他打开菜单
        const root = wrap.getRootNode() as Document | ShadowRoot
        root.querySelectorAll?.('.ar-dd[data-open="true"]').forEach(other => {
          if (other !== wrap) other.setAttribute('data-open', 'false')
        })
        wrap.setAttribute('data-open', isOpen ? 'false' : 'true')
      },
    },
    opts.leadingIcon ? iconSvg(opts.leadingIcon, 12) : null,
    labelSpan,
    chevron,
  )

  wrap.appendChild(trigger)
  wrap.appendChild(menu)
  return {
    node: wrap,
    getValue: () => currentVal,
  }
}

function safeCssUrl(raw?: string): string {
  const clean = (raw || '').trim()
  if (!clean) return 'none'
  return `url("${clean.replace(/"/g, '%22')}")`
}

interface AppState {
  loading: boolean
  error: string | null
  bundle: AnnualReportBundle | null
  source: SourceID
  hall: HallMode
  hallPinnedByUser: boolean
  lumiereTab: 'spotlight' | 'gallery'
  lumiereIndex: number
  spatialTab: 'shelf' | 'journal'
  posterSkin: PosterSkin
  posterFormat: PosterFormat
  hidePosterTitles: boolean
  typo: TypographyMood
  privacy: boolean
  periodKey: string
  viewerSelection: string // "global" | "mp:<name>" | "emby:<id>:<name>" | "plex:<id>:<name>"
  exportingPoster: boolean
  pushingDigest: boolean
  settingsOpen: boolean
  config: PluginConfig | null
  savingConfig: boolean
}

class AnnualReportController {
  private container: HTMLElement
  private ctx: PluginMountContext
  private rootEl: HTMLElement
  private unsubTheme: (() => void) | null = null
  private onOutsidePointerDown: ((ev: Event) => void) | null = null
  private onEscKeyDown: ((ev: KeyboardEvent) => void) | null = null
  private state: AppState

  constructor(container: HTMLElement, ctx: PluginMountContext) {
    this.container = container
    this.ctx = ctx
    const hostTheme = this.safeGetTheme()
    this.state = {
      loading: true,
      error: null,
      bundle: null,
      source: 'emby',
      hall: hostTheme === 'light' ? 'cupertino' : 'lumiere',
      hallPinnedByUser: false,
      lumiereTab: 'spotlight',
      lumiereIndex: 0,
      spatialTab: 'shelf',
      posterSkin: hostTheme === 'light' ? 'paper' : 'noir',
      posterFormat: 'poster',
      hidePosterTitles: false,
      typo: 'editorial',
      privacy: false,
      periodKey: '',
      viewerSelection: 'global',
      exportingPoster: false,
      pushingDigest: false,
      settingsOpen: false,
      config: null,
      savingConfig: false,
    }

    ensureEditorialFontsLoaded(container.getRootNode() as Document | ShadowRoot)
    this.rootEl = el('div', { className: 'ar-root' })
    this.container.innerHTML = ''
    this.container.appendChild(this.rootEl)

    this.onOutsidePointerDown = (ev: Event) => {
      const path = typeof ev.composedPath === 'function' ? ev.composedPath() : []
      this.rootEl.querySelectorAll('.ar-dd[data-open="true"]').forEach(dd => {
        if (!path.includes(dd)) {
          dd.setAttribute('data-open', 'false')
        }
      })
    }
    this.onEscKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        this.rootEl.querySelectorAll('.ar-dd[data-open="true"]').forEach(dd => dd.setAttribute('data-open', 'false'))
      }
    }
    document.addEventListener('pointerdown', this.onOutsidePointerDown)
    document.addEventListener('keydown', this.onEscKeyDown)

    if (typeof this.ctx.onThemeChange === 'function') {
      this.unsubTheme = this.ctx.onThemeChange(theme => {
        if (!this.state.hallPinnedByUser) {
          const pref = this.state.bundle?.viewer.default_theme || 'auto'
          if (pref === 'auto') {
            this.state.hall = theme === 'light' ? 'cupertino' : 'lumiere'
            this.render()
          }
        }
      })
    }

    void this.loadReport(false, true)
  }

  public destroy(): void {
    if (this.unsubTheme) {
      this.unsubTheme()
      this.unsubTheme = null
    }
    if (this.onOutsidePointerDown) {
      document.removeEventListener('pointerdown', this.onOutsidePointerDown)
      this.onOutsidePointerDown = null
    }
    if (this.onEscKeyDown) {
      document.removeEventListener('keydown', this.onEscKeyDown)
      this.onEscKeyDown = null
    }
    this.container.innerHTML = ''
  }

  private safeGetTheme(): 'light' | 'dark' {
    try {
      if (typeof this.ctx.getTheme === 'function') {
        return this.ctx.getTheme() === 'light' ? 'light' : 'dark'
      }
      if (this.ctx.theme === 'light') return 'light'
    } catch {
      // ignore
    }
    return 'dark'
  }

  private setState(patch: Partial<AppState>): void {
    Object.assign(this.state, patch)
    this.render()
  }

  private async loadReport(forceRefresh = false, initial = false): Promise<void> {
    this.setState({ loading: true, error: null })
    try {
      const qs = new URLSearchParams()
      if (this.state.periodKey) qs.set('period', this.state.periodKey)
      if (forceRefresh) qs.set('refresh', '1')

      const sel = this.state.viewerSelection
      if (sel && sel !== 'global') {
        qs.set('scope', 'member')
        if (sel.startsWith('mp:')) {
          qs.set('mp_user', sel.slice(3))
        } else if (sel.startsWith('emby:')) {
          const [, uid, uname] = sel.split(':')
          if (uid) qs.set('emby_user_id', uid)
          if (uname) qs.set('mp_user', uname)
        } else if (sel.startsWith('plex:')) {
          const [, aid, uname] = sel.split(':')
          if (aid) qs.set('plex_account', aid)
          if (uname) qs.set('mp_user', uname)
        }
      } else {
        qs.set('scope', 'global')
      }

      const path = `/report${qs.toString() ? `?${qs.toString()}` : ''}`
      const resp = await this.ctx.fetch(path, { method: 'GET' })
      const json = (await resp.json()) as { success?: boolean; message?: string; data?: AnnualReportBundle }
      if (!resp.ok || json.success === false || !json.data) {
        throw new Error(json.message || `加载报告失败 (HTTP ${resp.status})`)
      }

      const bundle = json.data
      const nextPatch: Partial<AppState> = {
        loading: false,
        bundle,
        periodKey: bundle.period.key,
        lumiereIndex: 0,
      }

      if (initial) {
        nextPatch.source = bundle.viewer.recommended_source || 'moviepilot'
        const dt = bundle.viewer.default_theme
        if (dt === 'lumiere' || dt === 'cupertino' || dt === 'criterion') {
          nextPatch.hall = dt
        } else {
          nextPatch.hall = this.safeGetTheme() === 'light' ? 'cupertino' : 'lumiere'
        }
      } else if (!bundle.editions[this.state.source]) {
        nextPatch.source = bundle.viewer.recommended_source || 'moviepilot'
      }

      this.setState(nextPatch)
    } catch (err) {
      this.setState({
        loading: false,
        error: err instanceof Error ? err.message : String(err),
      })
    }
  }

  private async toggleSettings(): Promise<void> {
    if (this.state.settingsOpen) {
      this.setState({ settingsOpen: false })
      return
    }
    this.setState({ settingsOpen: true })
    if (!this.state.config) {
      try {
        const resp = await this.ctx.fetch('/admin/config', { method: 'GET' })
        const json = (await resp.json()) as { success?: boolean; data?: PluginConfig }
        if (json.success && json.data) {
          this.setState({ config: json.data })
        }
      } catch {
        // ignore
      }
    }
  }

  private async saveConfig(draft: PluginConfig): Promise<void> {
    this.setState({ savingConfig: true })
    try {
      const resp = await this.ctx.fetch('/admin/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(draft),
      })
      const json = (await resp.json()) as { success?: boolean; message?: string; data?: PluginConfig }
      if (!resp.ok || json.success === false) {
        throw new Error(json.message || '保存失败')
      }
      this.ctx.toast?.success(json.message || '设置已保存')
      this.setState({
        savingConfig: false,
        config: json.data || draft,
        settingsOpen: false,
      })
      void this.loadReport(true)
    } catch (err) {
      this.setState({ savingConfig: false })
      this.ctx.toast?.error('保存配置失败', err instanceof Error ? err.message : String(err))
    }
  }

  private async handleExportPoster(ed: SourceEditionReport): Promise<void> {
    if (this.state.exportingPoster) return
    this.setState({ exportingPoster: true })
    try {
      const blob = await renderAnnualSharePosterBlob(
        ed.share_poster,
        this.state.posterSkin,
        this.state.privacy,
        {
          format: this.state.posterFormat,
          hideTitles: this.state.hidePosterTitles,
          typo: this.state.typo,
        },
      )
      const periodSlug = (this.state.bundle?.period.key || 'annual').replace(':', '-')
      const fmtSlug = this.state.posterFormat === 'story' ? 'story' : 'poster'
      const filename = `AnnualReport-${ed.source}-${periodSlug}-${this.state.posterSkin}-${fmtSlug}.png`
      triggerBlobDownload(blob, filename)
      this.ctx.toast?.success('高清年度长海报已生成下载', filename)
    } catch (err) {
      this.ctx.toast?.error('导出海报失败', err instanceof Error ? err.message : String(err))
    } finally {
      this.setState({ exportingPoster: false })
    }
  }

  private async handlePushTelegram(sourceOverride?: string): Promise<void> {
    if (this.state.pushingDigest) return
    const bundle = this.state.bundle
    if (!bundle) return

    const targets: SourceEditionReport[] = []
    if (sourceOverride === 'all') {
      const order: SourceID[] = ['emby', 'moviepilot', 'plex']
      for (const sid of order) {
        const ed = bundle.editions?.[sid]
        if (ed && ed.available) {
          targets.push(ed)
        }
      }
    } else {
      const sid = (sourceOverride as SourceID) || this.state.source
      const ed = bundle.editions?.[sid]
      if (ed && ed.available) {
        targets.push(ed)
      }
    }

    if (targets.length === 0) {
      this.ctx.toast?.error('暂无可推送的年度海报')
      return
    }

    this.setState({ pushingDigest: true })
    try {
      const periodSlug = (bundle.period.key || 'annual').replace(':', '-')
      const fmtSlug = this.state.posterFormat === 'story' ? 'story' : 'poster'
      let sentCount = 0

      for (const ed of targets) {
        const blob = await renderAnnualSharePosterBlob(
          ed.share_poster,
          this.state.posterSkin,
          this.state.privacy,
          {
            format: this.state.posterFormat,
            hideTitles: this.state.hidePosterTitles,
            typo: this.state.typo,
          },
        )
        const base64 = await blobToBase64(blob)
        const ext = blob.type === 'image/jpeg' ? 'jpg' : 'png'
        const filename = `AnnualReport-${ed.source}-${periodSlug}-${this.state.posterSkin}-${fmtSlug}.${ext}`

        const payload: Record<string, string> = {
          period: this.state.periodKey,
          source: ed.source,
          scope: this.state.viewerSelection === 'global' ? 'global' : 'member',
          image_base64: base64,
          image_name: filename,
        }
        const sel = this.state.viewerSelection
        if (sel.startsWith('mp:')) {
          payload.mp_user = sel.slice(3)
        } else if (sel.startsWith('emby:')) {
          const [, uid, uname] = sel.split(':')
          if (uid) payload.emby_user_id = uid
          if (uname) {
            payload.emby_user = uname
            payload.mp_user = uname
          }
        } else if (sel.startsWith('plex:')) {
          const [, aid, uname] = sel.split(':')
          if (aid) payload.plex_account = aid
          if (uname) {
            payload.plex_user = uname
            payload.mp_user = uname
          }
        }

        const resp = await this.ctx.fetch('/admin/push-digest', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload),
        })
        const json = (await resp.json()) as { success?: boolean; message?: string }
        if (!resp.ok || json.success === false) {
          throw new Error(json.message || '推送海报失败')
        }
        sentCount++
      }

      this.ctx.toast?.success(
        sentCount > 1 ? `已将 ${sentCount} 张年度典藏海报图片推送至通知渠道` : '年度典藏海报图片已推送至通知渠道',
      )
    } catch (err) {
      this.ctx.toast?.error('推送年度海报失败', err instanceof Error ? err.message : String(err))
    } finally {
      this.setState({ pushingDigest: false })
    }
  }

  private render(): void {
    this.rootEl.dataset.typo = this.state.typo
    this.rootEl.dataset.arPrivacy = this.state.privacy ? 'true' : 'false'
    this.rootEl.innerHTML = ''

    const { loading, error, bundle } = this.state
    if (loading && !bundle) {
      this.rootEl.appendChild(
        el(
          'div',
          { className: 'ar-loading-box' },
          el('div', { className: 'ar-serif', style: { fontSize: '20px', fontWeight: '600' } }, '正在冲印三源光影年鉴…'),
          el('div', { style: { fontSize: '12.5px', opacity: '0.65', marginTop: '8px' } }, '并发聚合 MoviePilot · Emby · Plex 馆藏与放映档案'),
        ),
      )
      return
    }

    if (error && !bundle) {
      this.rootEl.appendChild(
        el(
          'div',
          { className: 'ar-empty-box' },
          el('div', { className: 'ar-serif', style: { fontSize: '19px', fontWeight: '600' } }, '光影年鉴暂时无法读取'),
          el('p', { style: { fontSize: '13px', opacity: '0.72', margin: '8px 0 16px' } }, error),
          el('button', { className: 'ar-action-btn is-gold', onClick: () => void this.loadReport(true) }, iconSvg('refresh'), '重新加载'),
        ),
      )
      return
    }

    if (!bundle) return

    if (!bundle.host_supported) {
      this.rootEl.appendChild(
        el(
          'div',
          { className: 'ar-empty-box' },
          el('div', { className: 'ar-serif', style: { fontSize: '20px', fontWeight: '600' } }, '宿主核心待升级'),
          el('p', { style: { fontSize: '13px', opacity: '0.72', marginTop: '8px' } }, bundle.upgrade_hint || '请更新 MoviePilot-Neo-Go 核心二进制以启用年度报告统计桥。'),
        ),
      )
      return
    }

    this.rootEl.appendChild(this.renderControlConsole(bundle))

    if (this.state.settingsOpen && bundle.viewer.is_superuser) {
      this.rootEl.appendChild(this.renderSettingsDrawer())
    }

    const edition = bundle.editions[this.state.source] || bundle.editions.moviepilot
    if (!edition) return

    // 先生成与当前数据源（MoviePilot / Emby / Plex）深度对应的专题数据长卷，
    // 确保挂载在各展厅前景层（如 .lumiere-z）内部，绝不被背景流光/暗角遮罩覆盖。
    const chronicleEl = this.renderDeepChronicleForSource(edition, bundle.viewer.is_superuser)

    let stageEl: HTMLElement
    switch (this.state.hall) {
      case 'cupertino':
        stageEl = this.renderCupertinoSpatialHall(edition, chronicleEl)
        break
      case 'criterion':
        stageEl = this.renderCriterionPosterHall(edition, bundle.viewer.is_superuser, chronicleEl)
        break
      default:
        stageEl = this.renderLumiereCinemaHall(edition, chronicleEl)
        break
    }

    this.rootEl.appendChild(stageEl)
  }

  private renderControlConsole(bundle: AnnualReportBundle): HTMLElement {
    const sources: Array<{ id: SourceID; label: string }> = [
      { id: 'emby', label: 'Emby 影院' },
      { id: 'moviepilot', label: 'MoviePilot' },
      { id: 'plex', label: 'Plex 母带' },
    ]

    const sourceTrack = el(
      'div',
      { className: 'ar-pill-track', attrs: { role: 'group', 'aria-label': '年度报告数据源切换' } },
      sources.map(s => {
        const ed = bundle.editions[s.id]
        const dotCls = ed?.available
          ? ed.has_activity
            ? 'ar-dot is-online'
            : 'ar-dot is-curated'
          : 'ar-dot'
        return el(
          'button',
          {
            className: 'ar-pill-btn',
            attrs: {
              type: 'button',
              'aria-pressed': String(this.state.source === s.id),
            },
            onClick: () => this.setState({ source: s.id, lumiereIndex: 0 }),
          },
          el('span', { className: dotCls }),
          s.label,
        )
      }),
    )

    const halls: Array<{ id: HallMode; label: string }> = [
      { id: 'lumiere', label: '流光巨幕' },
      { id: 'cupertino', label: '珠光画廊' },
      { id: 'criterion', label: '典藏海报' },
    ]

    const hallTrack = el(
      'div',
      { className: 'ar-pill-track', attrs: { role: 'group', 'aria-label': '美学展厅切换' } },
      halls.map(h =>
        el(
          'button',
          {
            className: 'ar-pill-btn',
            attrs: {
              type: 'button',
              'aria-pressed': String(this.state.hall === h.id),
            },
            onClick: () => this.setState({ hall: h.id, hallPinnedByUser: true }),
          },
          h.label,
        ),
      ),
    )

    // 定制磨砂胶囊时间窗口选择（彻底告别原生 <select> 蓝框菜单）
    const periodDD = createCustomSelect({
      options: (bundle.available_periods || [bundle.period]).map(p => ({ value: p.key, label: p.label })),
      value: bundle.period.key,
      ariaLabel: '报告时间窗口',
      onChange: val => {
        this.state.periodKey = val
        void this.loadReport(false)
      },
    })

    // 超管成员视角定制下拉
    let viewerNode: HTMLElement | null = null
    if (bundle.viewer.is_superuser) {
      const options: Array<{ value: string; label: string }> = [{ value: 'global', label: '全站总览' }]
      const seenNames = new Set<string>()
      for (const srv of bundle.viewer.servers || []) {
        const st = (srv.type || '').toLowerCase()
        for (const u of srv.users || []) {
          if (!u.name) continue
          const prefix = st === 'plex' ? 'plex' : 'emby'
          const key = `${prefix}:${u.id}:${u.name}`
          options.push({ value: key, label: `${srv.name} · ${u.name}` })
          seenNames.add(u.name.toLowerCase())
        }
      }
      for (const mu of bundle.viewer.mp_users || []) {
        if (!seenNames.has(mu.toLowerCase())) {
          options.push({ value: `mp:${mu}`, label: `MP · ${mu}` })
        }
      }
      viewerNode = createCustomSelect({
        options,
        value: this.state.viewerSelection,
        ariaLabel: '成员视角切换',
        leadingIcon: 'user',
        onChange: val => {
          this.state.viewerSelection = val
          void this.loadReport(false)
        },
      }).node
    }

    const typoBtn = el(
      'button',
      {
        className: 'ar-action-btn is-fixed-md',
        title: '切换标题排印字型：古典出版衬线 (Cormorant + 思源宋体) / 现代几何无衬线 (Plus Jakarta Sans)',
        attrs: { type: 'button' },
        onClick: () =>
          this.setState({
            typo: this.state.typo === 'editorial' ? 'modern' : 'editorial',
          }),
      },
      iconSvg('type'),
      this.state.typo === 'editorial' ? '典藏衬线' : '现代几何',
    )

    // 固定 2 字宽度，开启态通过 .is-toggled 香槟金微光呈现，彻底杜绝点击后按钮变宽挤折行跳动
    const privacyBtn = el(
      'button',
      {
        className: `ar-action-btn is-fixed-sm${this.state.privacy ? ' is-toggled' : ''}`,
        title: this.state.privacy ? '当前已开启隐私脱敏（点击恢复）' : '开启隐私脱敏模糊（模糊站点名与导出海报个人署名）',
        attrs: { type: 'button', 'aria-pressed': String(this.state.privacy) },
        onClick: () => this.setState({ privacy: !this.state.privacy }),
      },
      iconSvg(this.state.privacy ? 'eyeOff' : 'eye'),
      '脱敏',
    )

    // 固定 4 字宽度，任何展厅下切换零宽度跳变
    const exportQuickBtn = el(
      'button',
      {
        className: 'ar-action-btn is-gold is-fixed-cta',
        attrs: { type: 'button', disabled: this.state.exportingPoster },
        onClick: () => {
          if (this.state.hall !== 'criterion') {
            this.setState({ hall: 'criterion', hallPinnedByUser: true })
          } else {
            const ed = bundle.editions[this.state.source]
            if (ed) void this.handleExportPoster(ed)
          }
        },
      },
      iconSvg('download'),
      this.state.exportingPoster ? '绘图中…' : '导出海报',
    )

    const refreshBtn = el(
      'button',
      {
        className: 'ar-action-btn',
        title: '绕过快照缓存重新聚合实时数据',
        attrs: { type: 'button', disabled: this.state.loading },
        onClick: () => void this.loadReport(true),
      },
      iconSvg('refresh'),
    )

    const settingsBtn = bundle.viewer.is_superuser
      ? el(
          'button',
          {
            className: `ar-action-btn${this.state.settingsOpen ? ' is-toggled' : ''}`,
            title: '光影年鉴插件设置',
            attrs: { type: 'button', 'aria-expanded': String(this.state.settingsOpen) },
            onClick: () => void this.toggleSettings(),
          },
          iconSvg('settings'),
        )
      : null

    return el(
      'div',
      { className: 'ar-console' },
      el('div', { className: 'ar-console-group' }, sourceTrack, hallTrack),
      el(
        'div',
        { className: 'ar-console-group' },
        periodDD.node,
        viewerNode,
        typoBtn,
        privacyBtn,
        exportQuickBtn,
        refreshBtn,
        settingsBtn,
      ),
    )
  }

  // ==================== 展厅 I · Apple TV+ 沉浸流光巨幕 ====================
  private renderLumiereCinemaHall(ed: SourceEditionReport, chronicleEl: HTMLElement): HTMLElement {
    const slides = ed.spotlights || []
    const activeIdx = slides.length > 0 ? Math.min(this.state.lumiereIndex, slides.length - 1) : 0

    const ambientLayers = slides.map((s, idx) =>
      el(
        'div',
        { className: `ambient-layer ${idx === activeIdx ? 'is-active' : ''}` },
        el('div', { className: 'bg-glow', style: { backgroundImage: safeCssUrl(s.poster_url || s.backdrop_url) } }),
        s.backdrop_url
          ? el('div', { className: 'bg-still', style: { backgroundImage: safeCssUrl(s.backdrop_url) } })
          : null,
      ),
    )

    const topNav = el(
      'div',
      { className: 'lumiere-top' },
      el(
        'div',
        { className: 'brand-lockup' },
        el('span', { className: 'brand-pill' }, ed.brand_pill),
        el('span', { className: 'brand-sub' }, ed.mode_note ? `${ed.brand_subtitle}（${ed.mode_note}）` : ed.brand_subtitle),
      ),
      el(
        'div',
        { className: 'lumiere-subtabs', attrs: { role: 'tablist' } },
        el(
          'button',
          {
            className: 'lumiere-subtab',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.lumiereTab === 'spotlight') },
            onClick: () => this.setState({ lumiereTab: 'spotlight' }),
          },
          '巨幕焦点',
        ),
        el(
          'button',
          {
            className: 'lumiere-subtab',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.lumiereTab === 'gallery') },
            onClick: () => this.setState({ lumiereTab: 'gallery' }),
          },
          `年度 Top ${Math.max(ed.gallery?.length || 0, 1)} 海报画廊`,
        ),
      ),
    )

    let mainBody: HTMLElement
    if (!ed.available) {
      mainBody = el(
        'div',
        { style: { padding: '44px 0 24px', textAlign: 'center' } },
        el('h2', { className: 'film-title' }, ed.hero_unit),
        el('p', { className: 'film-story', style: { margin: '12px auto 0' } }, ed.hero_prose),
      )
    } else if (this.state.lumiereTab === 'gallery') {
      const cards = (ed.gallery || []).slice(0, 12).map(w => {
        const rightStat =
          w.watch_seconds && w.watch_seconds > 0
            ? formatHoursText(w.watch_seconds)
            : w.size_bytes && w.size_bytes > 0
              ? formatBytesText(w.size_bytes)
              : w.library_name || ''
        const leftStat = w.rating && w.rating > 0 ? `★ ${w.rating.toFixed(1)}` : w.specs?.[0] || w.year || ''
        const subMeta = [w.year, w.library_name || w.genres?.slice(0, 2).join(' / ') || w.specs?.[0]]
          .filter(Boolean)
          .join(' · ')
        return el(
          'div',
          { className: 'wall-card' },
          el(
            'div',
            { className: 'wall-poster' },
            renderPosterImage(w.poster_url, w.title),
            el('div', { className: 'wall-overlay' }, el('span', null, leftStat), el('span', null, rightStat)),
          ),
          el('div', { className: 'wall-name', title: w.title }, w.title),
          el('div', { className: 'wall-meta' }, subMeta || '年度典藏'),
        )
      })
      mainBody =
        cards.length > 0
          ? el('div', { className: 'wall-grid' }, cards)
          : el('p', { className: 'film-story', style: { padding: '32px 0' } }, ed.hero_prose)
    } else {
      const cur = slides[activeIdx]
      const heroContent = cur
        ? el(
            'div',
            { className: 'film-slide' },
            el(
              'div',
              { className: 'poster-sleeve' },
              el('span', { className: 'rank-crown' }, cur.rank_badge),
              renderPosterImage(cur.poster_url, cur.title),
            ),
            el(
              'div',
              null,
              el('h2', { className: 'film-title' }, cur.title),
              cur.original_line ? el('div', { className: 'film-orig' }, cur.original_line) : null,
              cur.specs?.length
                ? el(
                    'div',
                    { className: 'spec-badges' },
                    cur.specs.map(sp => el('span', { className: 's-badge' }, sp)),
                  )
                : null,
              el('p', { className: 'film-story' }, cur.story),
              el(
                'div',
                { className: 'film-metrics-inline' },
                (cur.inline_metrics || []).map(m =>
                  el(
                    'div',
                    null,
                    el('div', { className: 'fmi-val' }, m.value, m.unit ? el('small', null, m.unit) : null),
                    el('div', { className: 'fmi-lbl' }, m.label),
                  ),
                ),
              ),
            ),
          )
        : el(
            'div',
            { style: { padding: '32px 0 24px' } },
            el('h2', { className: 'film-title' }, `${ed.hero_number} ${ed.hero_unit}`),
            el('p', { className: 'film-story' }, ed.hero_prose),
          )

      const dockItems = slides.map((s, idx) =>
        el(
          'button',
          {
            className: `dock-item ${idx === activeIdx ? 'is-active' : ''}`,
            title: s.title,
            attrs: { type: 'button', 'aria-label': `切换焦点作品 ${s.title}` },
            onClick: () => this.setState({ lumiereIndex: idx }),
          },
          renderPosterImage(s.poster_url, s.title, true),
        ),
      )

      const strip = el(
        'div',
        { className: 'annual-strip' },
        (ed.strip_metrics || []).slice(0, 4).map(m =>
          el(
            'div',
            null,
            el('div', { className: `as-num ${m.privacy ? 'ar-privacy' : ''}` }, m.unit ? `${m.value} ${m.unit}` : m.value),
            el('div', { className: 'as-lbl' }, m.label),
          ),
        ),
      )

      mainBody = el(
        'div',
        null,
        heroContent,
        el(
          'div',
          { className: 'dock-bar' },
          dockItems.length > 0
            ? el('div', { className: 'poster-dock' }, dockItems)
            : el('div'),
          strip,
        ),
      )
    }

    const personaRibbon = el(
      'div',
      { className: 'lumiere-persona-ribbon' },
      el(
        'div',
        null,
        el(
          'div',
          { style: { display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px' } },
          el('div', { className: 'lpr-title' }, ed.persona.title),
          ed.companion && ed.companion.days > 0
            ? el('span', { className: 'companion-pill', title: `最早可溯日期 ${ed.companion.since_date}` }, `并肩同行 ${ed.companion.days} 天`)
            : null,
        ),
        el('div', { className: 'lpr-summary' }, ed.persona.summary),
      ),
      el(
        'div',
        { className: 'lpr-badges' },
        (ed.persona.badges || []).map(b => el('span', { className: 'lpr-badge' }, b)),
      ),
    )

    return el(
      'div',
      { className: 'lumiere-stage' },
      ambientLayers,
      el('div', { className: 'ambient-scrim' }),
      el('div', { className: 'lumiere-z' }, topNav, mainBody, personaRibbon, chronicleEl),
    )
  }

  // ==================== 展厅 II · SwiftUI 空间珠光画廊 ====================
  private renderCupertinoSpatialHall(ed: SourceEditionReport, chronicleEl: HTMLElement): HTMLElement {
    const header = el(
      'div',
      { className: 'sp-header' },
      el(
        'div',
        { className: 'sp-title-group' },
        el('span', { className: 'sp-year-chip' }, ed.brand_pill),
        el('span', { className: 'sp-heading' }, ed.brand_subtitle),
      ),
      el(
        'div',
        { className: 'sp-seg-control', attrs: { role: 'tablist' } },
        el(
          'button',
          {
            className: 'sp-seg-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.spatialTab === 'shelf') },
            onClick: () => this.setState({ spatialTab: 'shelf' }),
          },
          '彩色漫射海报架',
        ),
        el(
          'button',
          {
            className: 'sp-seg-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.spatialTab === 'journal') },
            onClick: () => this.setState({ spatialTab: 'journal' }),
          },
          '高光剧照时刻 (Journal)',
        ),
      ),
    )

    const top3 = ed.gallery || []
    const c0 = top3[0]
    const c1 = top3[1] || top3[0]
    const c2 = top3[2] || top3[1] || top3[0]

    const renderFanCard = (item: AnnualMediaPosterItem | undefined, posCls: string) =>
      el(
        'div',
        { className: `fan-card ${posCls}` },
        item?.poster_url
          ? el('div', { className: 'color-shadow', style: { backgroundImage: safeCssUrl(item.poster_url) } })
          : null,
        el('div', { className: 'face-wrap' }, renderPosterImage(item?.poster_url, item?.title || 'CINEMA')),
      )

    const heroSheet = el(
      'div',
      { className: 'hero-glass-sheet' },
      el(
        'div',
        null,
        el(
          'div',
          { className: 'sp-persona-line' },
          el('span', { className: 'sp-persona-name' }, ed.persona.title),
          (ed.persona.badges || []).map(b => el('span', { className: 'sp-persona-chip' }, b)),
        ),
        el('div', { className: 'sp-mega' }, ed.hero_number, el('small', null, ed.hero_unit)),
        el('p', { className: 'sp-prose' }, ed.hero_prose),
        el(
          'div',
          { className: 'mini-kpis' },
          (ed.strip_metrics || []).slice(0, 4).map(m =>
            el(
              'div',
              null,
              el('div', { className: `mk-v ${m.privacy ? 'ar-privacy' : ''}` }, m.unit ? `${m.value} ${m.unit}` : m.value),
              el('div', { className: 'mk-l' }, m.label),
            ),
          ),
        ),
      ),
      el(
        'div',
        { className: 'poster-fan-stage' },
        renderFanCard(c1, 'fan-left'),
        renderFanCard(c2, 'fan-right'),
        renderFanCard(c0, 'fan-center'),
      ),
    )

    let lowerPanel: HTMLElement
    if (this.state.spatialTab === 'journal' && (ed.journals?.length || 0) > 0) {
      lowerPanel = el(
        'div',
        { className: 'journal-grid' },
        (ed.journals || []).map(j => {
          const hasTrueBackdrop = Boolean((j.backdrop_url || '').trim())
          const stillBox = hasTrueBackdrop
            ? el(
                'div',
                { className: 'jm-still', style: { backgroundImage: safeCssUrl(j.backdrop_url) } },
                el('span', { className: 'jm-tag' }, j.tag),
              )
            : el(
                'div',
                { className: 'jm-still is-poster-stage' },
                j.poster_url
                  ? el('div', { className: 'jm-still-blur', style: { backgroundImage: safeCssUrl(j.poster_url) } })
                  : null,
                el('span', { className: 'jm-tag' }, j.tag),
                j.poster_url
                  ? el('div', { className: 'jm-still-poster' }, renderPosterImage(j.poster_url, j.title, true))
                  : null,
              )
          return el(
            'div',
            { className: 'journal-moment' },
            stillBox,
            el(
              'div',
              { className: 'jm-body' },
              el('div', { className: 'jm-title' }, j.title),
              el('div', { className: 'jm-desc' }, j.description),
            ),
          )
        }),
      )
    } else {
      const shelfItems = (ed.gallery || []).slice(0, 6).map(w => {
        const left =
          w.watch_seconds && w.watch_seconds > 0
            ? `${(w.watch_seconds / 3600).toFixed(1)} 小时`
            : w.size_bytes && w.size_bytes > 0
              ? formatBytesText(w.size_bytes)
              : w.library_name || w.year || ''
        const right = w.rating && w.rating > 0 ? `★ ${w.rating.toFixed(1)}` : w.specs?.[0] || ''
        return el(
          'div',
          { className: 'ap-item' },
          el(
            'div',
            { className: 'ap-art-wrap' },
            w.poster_url
              ? el('div', { className: 'ap-ambient-drop', style: { backgroundImage: safeCssUrl(w.poster_url) } })
              : null,
            el('div', { className: 'ap-art-box' }, renderPosterImage(w.poster_url, w.title)),
          ),
          el('div', { className: 'ap-name', title: w.title }, w.title),
          el('div', { className: 'ap-sub' }, el('span', null, left), el('span', null, right)),
        )
      })
      lowerPanel =
        shelfItems.length > 0
          ? el('div', { className: 'apple-poster-row' }, shelfItems)
          : el('div', { style: { fontSize: '13px', color: 'var(--sp-sub)' } }, ed.persona.summary)
    }

    return el('div', { className: 'spatial-canvas' }, header, heroSheet, lowerPanel, chronicleEl)
  }

  // ==================== 展厅 III · 影展典藏画册 & 双皮肤分享长海报工坊 ====================
  private renderCriterionPosterHall(ed: SourceEditionReport, isSuperuser: boolean, chronicleEl: HTMLElement): HTMLElement {
    const sp = ed.share_poster
    const posters = sp.posters || []
    const pTitles = sp.poster_titles || []

    const dimLabel = this.state.posterFormat === 'story' ? '1080 × 1920 手机全屏 Story' : '1080 × 1800 典藏长海报'
    const deskBar = el(
      'div',
      { className: 'desk-bar' },
      el(
        'div',
        { className: 'desk-label' },
        el('span', { className: 'gold-dot' }),
        el('span', null, `「${ed.brand_pill}」${dimLabel}工坊`),
      ),
      el(
        'div',
        { className: 'skin-switch', attrs: { role: 'tablist' } },
        el(
          'button',
          {
            className: 'skin-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.posterSkin === 'noir') },
            onClick: () => this.setState({ posterSkin: 'noir' }),
          },
          '曜石黑金',
        ),
        el(
          'button',
          {
            className: 'skin-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.posterSkin === 'nebula') },
            onClick: () => this.setState({ posterSkin: 'nebula' }),
          },
          '星云鸢尾',
        ),
        el(
          'button',
          {
            className: 'skin-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.posterSkin === 'paper') },
            onClick: () => this.setState({ posterSkin: 'paper' }),
          },
          '美术馆和纸',
        ),
      ),
    )

    const colophonDisplay = this.state.privacy ? 'CURATED BY PRIVATE CINEMA · MP-NEO' : sp.colophon
    const hideTitles = this.state.hidePosterTitles
    const previewQuote = hideTitles
      ? (sp.persona_quote || '').replace(/《[^》]+》/g, '「私藏佳作」')
      : sp.persona_quote

    const posterCard = el(
      'div',
      { className: 'share-poster-card', attrs: { 'data-skin': this.state.posterSkin } },
      el(
        'div',
        { className: 'sp-masthead' },
        el('span', { className: 'sp-issue' }, sp.issue_header),
        el('span', { className: 'sp-seal' }, sp.seal_stamp),
      ),
      el(
        'div',
        { className: 'poster-collage' },
        el(
          'div',
          { className: 'collage-hero' },
          hideTitles ? makePosterFallback('NO.1 · PRIVATE', false) : renderPosterImage(posters[0], pTitles[0] || 'NO.1'),
          sp.hero_badge ? el('span', { className: 'collage-badge' }, sp.hero_badge) : null,
        ),
        el(
          'div',
          { className: 'collage-quad' },
          [1, 2, 3, 4].map(idx =>
            el(
              'div',
              { className: 'collage-cell' },
              hideTitles
                ? makePosterFallback(`NO.${idx + 1}`, true)
                : renderPosterImage(posters[idx], pTitles[idx] || `TOP ${idx + 1}`, true),
            ),
          ),
        ),
      ),
      el('div', { className: 'sp-persona-title' }, sp.persona_title),
      el('p', { className: 'sp-persona-quote' }, previewQuote),
      el(
        'div',
        { className: 'sp-stats-grid' },
        (sp.stats || []).slice(0, 4).map(st =>
          el(
            'div',
            null,
            el('div', { className: 'sps-val' }, st.value, st.unit ? el('small', null, st.unit) : null),
            el('div', { className: 'sps-lbl' }, st.label),
          ),
        ),
      ),
      el(
        'div',
        { className: 'sp-colophon' },
        el('span', null, colophonDisplay),
        el(
          'div',
          { className: 'barcode-bars', attrs: { 'aria-hidden': 'true' } },
          [2, 1, 3, 1, 2, 2, 1, 3, 1, 2].map(w => el('i', { style: { width: `${w}px` } })),
        ),
      ),
    )

    const formatSwitch = el(
      'div',
      { className: 'poster-opt-bar' },
      el(
        'div',
        { className: 'skin-switch', attrs: { role: 'tablist', 'aria-label': '导出画幅切换' } },
        el(
          'button',
          {
            className: 'skin-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.posterFormat === 'poster') },
            onClick: () => this.setState({ posterFormat: 'poster' }),
          },
          '典藏长海报 (3:5)',
        ),
        el(
          'button',
          {
            className: 'skin-btn',
            attrs: { type: 'button', role: 'tab', 'aria-selected': String(this.state.posterFormat === 'story') },
            onClick: () => this.setState({ posterFormat: 'story' }),
          },
          '手机 Story (9:16)',
        ),
      ),
      el(
        'button',
        {
          className: `ar-action-btn${hideTitles ? ' is-toggled' : ''}`,
          title: '开启后在预览与导出 PNG 中自动隐藏具体片名与海报，放心发群晒图',
          attrs: { type: 'button', 'aria-pressed': String(hideTitles) },
          onClick: () => this.setState({ hidePosterTitles: !hideTitles }),
        },
        iconSvg(hideTitles ? 'eyeOff' : 'eye'),
        hideTitles ? '已隐藏片名' : '隐藏片名',
      ),
    )

    const exportBtn = el(
      'button',
      {
        className: 'ar-action-btn is-gold',
        style: { height: '36px', padding: '0 16px', fontSize: '13px' },
        attrs: { type: 'button', disabled: this.state.exportingPoster },
        onClick: () => void this.handleExportPoster(ed),
      },
      iconSvg('download', 14),
      this.state.exportingPoster
        ? '正在渲染高清海报…'
        : this.state.posterFormat === 'story'
          ? '导出 1080×1920 Story PNG'
          : '导出 1080×1800 长海报 PNG',
    )

    const pushCurrentBtn = isSuperuser
      ? el(
          'button',
          {
            className: 'ar-action-btn',
            style: { height: '36px', padding: '0 15px', fontSize: '13px' },
            attrs: { type: 'button', disabled: this.state.pushingDigest },
            onClick: () => void this.handlePushTelegram(this.state.source),
          },
          iconSvg('send', 14),
          this.state.pushingDigest ? '正在生成并推送海报…' : '推送当前海报至通知渠道',
        )
      : null

    const pushAllBtn = isSuperuser
      ? el(
          'button',
          {
            className: 'ar-action-btn',
            style: { height: '36px', padding: '0 15px', fontSize: '13px' },
            attrs: { type: 'button', disabled: this.state.pushingDigest },
            onClick: () => void this.handlePushTelegram('all'),
          },
          iconSvg('send', 14),
          '推送三源海报合集',
        )
      : null

    const filmstrip = el(
      'div',
      { className: 'monthly-filmstrip' },
      el(
        'div',
        { className: 'mf-head' },
        el('span', null, '四季胶片印记'),
        el('span', { className: 'ar-mono' }, 'Q1 — Q4'),
      ),
      el(
        'div',
        { className: 'mf-row' },
        (ed.season_stamps || []).map(st =>
          el(
            'div',
            { className: 'mf-slot' },
            el('div', { className: 'mf-thumb' }, renderPosterImage(st.poster_url, st.title, true)),
            el(
              'div',
              { style: { minWidth: '0' } },
              el('div', { className: 'mf-m' }, st.season_code),
              el('div', { className: 'mf-n', title: st.title }, st.title),
              el('div', { className: 'mf-meta' }, st.meta),
            ),
          ),
        ),
      ),
    )

    const sideCol = el(
      'div',
      { className: 'editorial-side' },
      el(
        'div',
        null,
        el('h3', { className: 'ed-title' }, '年度藏票 · 分享海报工坊'),
        el(
          'p',
          { className: 'ed-desc' },
          '支持多款纸感皮肤与 3:5 / 9:16 双画幅直出，自动剔除站点域名与内网地址。',
        ),
      ),
      el('div', { className: 'ed-cta-row' }, formatSwitch),
      el('div', { className: 'ed-cta-row' }, exportBtn, pushCurrentBtn, pushAllBtn),
      filmstrip,
    )

    return el(
      'div',
      { className: 'studio-desk' },
      deskBar,
      el('div', { className: 'poster-workbench' }, posterCard, sideCol),
      chronicleEl,
    )
  }

  // ==================== 三源专属深度数据长卷 ====================
  private renderDeepChronicleForSource(ed: SourceEditionReport, isSuperuser: boolean): HTMLElement {
    const wrap = el('div', { className: 'deep-chronicle' })
    if (!ed.available) return wrap

    if (ed.easter_egg) {
      const egg = ed.easter_egg
      const copyNodes: ChildNodeLike[] = []
      if (egg.title) {
        copyNodes.push(el('b', null, `《${egg.title}》`), ' · ')
      }
      copyNodes.push(egg.text)
      wrap.appendChild(
        el(
          'div',
          { className: 'easter-egg-bar' },
          el('span', { className: 'egg-tag' }, egg.tag),
          el('div', { className: 'egg-copy' }, copyNodes),
        ),
      )
    }

    if (ed.tickets && ed.tickets.length > 0) {
      wrap.appendChild(this.renderTicketsRow(ed.tickets))
    }

    if (ed.source === 'moviepilot' && ed.mp_detail) {
      this.appendMoviePilotChronicle(wrap, ed, isSuperuser)
    } else if (ed.source === 'emby' && ed.emby_detail) {
      this.appendEmbyChronicle(wrap, ed)
    } else if (ed.source === 'plex' && ed.plex_detail) {
      this.appendPlexChronicle(wrap, ed)
    }

    if (ed.credits && ed.credits.length > 0) {
      wrap.appendChild(
        el(
          'div',
          { className: 'dc-panel' },
          el(
            'h4',
            { className: 'dc-heading' },
            '年度片尾演职员表',
            el('small', null, ed.companion && ed.companion.days > 0 ? `自 ${ed.companion.since_date} 并肩同行 ${ed.companion.days} 天` : 'END CREDITS'),
          ),
          el(
            'div',
            { className: 'credits-grid' },
            ed.credits.map(cr =>
              el(
                'div',
                { className: 'credit-row' },
                el('span', { className: 'credit-lbl' }, cr.label),
                el('span', { className: `credit-val${cr.privacy ? ' ar-privacy' : ''}`, title: cr.value }, cr.value),
              ),
            ),
          ),
        ),
      )
    }

    return wrap
  }

  private renderTicketsRow(tickets: AnnualTicketMilestone[]): HTMLElement {
    return el(
      'div',
      { className: 'ticket-row' },
      tickets.map(tk => {
        const footParts = [tk.date, tk.clock, tk.client, tk.duration_min ? `${tk.duration_min} min` : '']
          .filter(Boolean)
          .join(' · ')
        return el(
          'div',
          { className: 'cinema-ticket' },
          el('div', { className: 'tk-art' }, renderPosterImage(tk.poster_url, tk.title, true)),
          el(
            'div',
            { style: { minWidth: '0' } },
            el('div', { className: 'tk-meta-top' }, tk.label),
            el('div', { className: 'tk-title', title: tk.title }, tk.title),
            el('div', { className: 'tk-foot' }, footParts),
          ),
        )
      }),
    )
  }

  private renderMonthlyChartPanel(title: string, note: string, pts: AnnualMonthlyPoint[], useHours = false): HTMLElement {
    const list = pts && pts.length === 12 ? pts : Array.from({ length: 12 }, (_, i) => ({ month: String(i + 1).padStart(2, '0'), count: 0, seconds: 0 }))
    const vals = list.map(p => (useHours && p.seconds ? p.seconds / 3600 : p.count))
    const maxV = Math.max(1, ...vals)

    return el(
      'div',
      { className: 'dc-panel' },
      el('h4', { className: 'dc-heading' }, title, el('small', null, note)),
      el(
        'div',
        { className: 'bar-chart-12' },
        list.map((p, idx) => {
          const v = vals[idx]
          const isZero = v <= 0
          const pct = isZero ? 3 : Math.max(8, Math.round((v / maxV) * 82))
          const numText = isZero ? '' : useHours ? `${v.toFixed(v >= 10 ? 0 : 1)}h` : String(p.count)
          const tip = useHours
            ? `${p.month}月：${v.toFixed(1)} 小时${p.top_title ? `（代表作：${p.top_title}）` : ''}`
            : `${p.month}月：${p.count} 次${p.top_title ? `（代表作：${p.top_title}）` : ''}`
          return el(
            'div',
            { className: 'bc-col', title: tip },
            numText ? el('span', { className: 'bc-num' }, numText) : null,
            el('div', { className: `bc-fill ${isZero ? 'is-zero' : ''}`, style: { height: `${pct}%` } }),
            el('span', { className: 'bc-lbl' }, `${idx + 1}月`),
          )
        }),
      ),
    )
  }

  private renderNamedRankPanel(
    title: string,
    note: string,
    items: AnnualNamedCount[] | undefined,
    formatRight?: (it: AnnualNamedCount) => string,
  ): HTMLElement {
    const list = (items || []).slice(0, 8)
    const maxVal = Math.max(1, ...list.map(x => (x.bytes && x.bytes > 0 ? x.bytes : x.seconds && x.seconds > 0 ? x.seconds : x.count)))

    return el(
      'div',
      { className: 'dc-panel' },
      el('h4', { className: 'dc-heading' }, title, el('small', null, note)),
      list.length === 0
        ? el('div', { style: { fontSize: '12.5px', color: 'var(--dc-sub)' } }, '当前时间窗暂无统计明细')
        : el(
            'div',
            { className: 'rank-list' },
            list.map(it => {
              const rawMetric = it.bytes && it.bytes > 0 ? it.bytes : it.seconds && it.seconds > 0 ? it.seconds : it.count
              const pct = Math.max(4, Math.min(100, Math.round((rawMetric / maxVal) * 100)))
              const rightText = formatRight
                ? formatRight(it)
                : it.share_pct
                  ? `${it.count} (${it.share_pct}%)`
                  : String(it.count)
              return el(
                'div',
                { className: 'rl-row' },
                el(
                  'div',
                  { className: 'rl-head' },
                  el('span', { className: it.privacy ? 'ar-privacy' : '' }, it.name),
                  el('span', { className: 'rl-val' }, rightText),
                ),
                el('div', { className: 'rl-track' }, el('div', { className: 'rl-bar', style: { width: `${pct}%` } })),
              )
            }),
          ),
    )
  }

  // 24 小时极坐标午夜星盘 SVG（借鉴 mpv3 MidnightAstrolabe，Emby 观影与 MP 凌晨值守双频道通用）
  private renderCircadianPanel(ed: SourceEditionReport, panelTitle?: string, actionUnit = '场放映'): HTMLElement | null {
    const cir = ed.circadian
    if (!cir) return null
    const hrs = Array.from({ length: 24 }, (_, h) => Math.max(0, Number(cir.hourly_sessions?.[h] || 0)))
    const maxH = Math.max(1, ...hrs)

    const isMP = ed.source === 'moviepilot'
    const weekNames = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']
    const wk = cir.weekday_sessions || []
    let bestWkIdx = -1
    let bestWkVal = 0
    for (let i = 0; i < wk.length; i++) {
      if (wk[i] > bestWkVal) {
        bestWkVal = wk[i]
        bestWkIdx = i
      }
    }

    const headingTitle = panelTitle || (isMP ? '24 小时自动化午夜星盘' : '24 小时银幕昼夜星盘')
    const noteParts = [
      `黄金时刻 ${String(cir.prime_hour).padStart(2, '0')}:00`,
      `${isMP ? '凌晨值守' : '深夜占比'} ${cir.night_owl_pct}%`,
    ]
    if (bestWkIdx >= 0) {
      noteParts.push(`偏爱${weekNames[bestWkIdx]}`)
    }

    const svgEl = <K extends keyof SVGElementTagNameMap>(
      tag: K,
      attrs: Record<string, string | number>,
      text?: string,
    ): SVGElementTagNameMap[K] => {
      const node = document.createElementNS(SVG_NS, tag)
      for (const [k, v] of Object.entries(attrs)) {
        node.setAttribute(k, String(v))
      }
      if (text !== undefined) node.textContent = text
      return node
    }

    const cx = 180
    const cy = 180
    const innerR = 54
    const maxBarR = 130
    const polar = (hourFloat: number, radius: number) => {
      const angle = ((hourFloat / 24) * 360 - 90) * (Math.PI / 180)
      return { x: cx + Math.cos(angle) * radius, y: cy + Math.sin(angle) * radius }
    }

    const isLight = this.state.hall === 'cupertino'
    const cNight = isLight ? '#2E5E4E' : '#E5CFA8'
    const cEvening = isLight ? '#C96B4B' : '#F472B6'
    const cDay = isLight ? '#5B8EA8' : '#60A5FA'
    const cFaint = isLight ? 'rgba(29,29,31,0.14)' : 'rgba(255,255,255,0.16)'
    const cRing = isLight ? 'rgba(29,29,31,0.11)' : 'rgba(255,255,255,0.12)'
    const cCoreBg = isLight ? '#F8F9FB' : '#0E1016'
    const cInk = isLight ? '#1D1D1F' : '#F5F5F7'
    const cSub = isLight ? '#5E5E63' : 'rgba(245,245,247,0.62)'

    const svg = svgEl('svg', {
      viewBox: '-16 -12 392 384',
      class: 'astrolabe-svg',
      role: 'img',
      'aria-label': headingTitle,
    })

    // 00:00–05:00 凌晨高亮扇区
    const gradId = `ar-moon-${ed.source}-${this.state.hall}`
    const defs = svgEl('defs', {})
    const rg = svgEl('radialGradient', { id: gradId, cx: '50%', cy: '50%', r: '55%' })
    rg.appendChild(svgEl('stop', { offset: '0%', 'stop-color': cNight, 'stop-opacity': '0.04' }))
    rg.appendChild(svgEl('stop', { offset: '65%', 'stop-color': cNight, 'stop-opacity': '0.20' }))
    rg.appendChild(svgEl('stop', { offset: '100%', 'stop-color': cNight, 'stop-opacity': '0.03' }))
    defs.appendChild(rg)
    svg.appendChild(defs)

    const pStart = polar(0, maxBarR + 10)
    const pEnd = polar(5, maxBarR + 10)
    svg.appendChild(
      svgEl('path', {
        d: `M ${cx} ${cy} L ${pStart.x.toFixed(1)} ${pStart.y.toFixed(1)} A ${maxBarR + 10} ${maxBarR + 10} 0 0 1 ${pEnd.x.toFixed(1)} ${pEnd.y.toFixed(1)} Z`,
        fill: `url(#${gradId})`,
      }),
    )

    // 同心刻度虚线环
    for (const [idx, r] of [innerR, 82, 108, maxBarR].entries()) {
      svg.appendChild(
        svgEl('circle', {
          cx,
          cy,
          r,
          fill: 'none',
          stroke: idx === 3 ? cNight : cRing,
          'stroke-opacity': idx === 3 ? '0.32' : '1',
          'stroke-width': idx === 0 || idx === 3 ? '1.1' : '0.8',
          ...(idx === 1 || idx === 2 ? { 'stroke-dasharray': '2 5' } : {}),
        }),
      )
    }

    // 中心动态读数（悬停任意时辰切换为该时段实时读数）
    const centerTop = svgEl(
      'text',
      { x: cx, y: cy - 12, 'text-anchor': 'middle', fill: cSub, 'font-size': '10.5', 'letter-spacing': '0.8' },
      isMP ? '凌晨值守' : '深夜占比',
    )
    const centerMid = svgEl(
      'text',
      { x: cx, y: cy + 12, 'text-anchor': 'middle', fill: cInk, 'font-size': '22', 'font-weight': '700' },
      `${cir.night_owl_pct}%`,
    )
    const latestClock = cir.latest_night_ticket?.clock || ''
    const defaultFoot = latestClock ? `最晚 ${latestClock}` : `峰值 ${String(cir.prime_hour).padStart(2, '0')}:00`
    const centerFoot = svgEl(
      'text',
      { x: cx, y: cy + 29, 'text-anchor': 'middle', fill: cNight, 'font-size': '10.5', 'font-weight': '600' },
      defaultFoot,
    )

    const setCenterDefault = () => {
      centerTop.textContent = isMP ? '凌晨值守' : '深夜占比'
      centerMid.textContent = `${cir.night_owl_pct}%`
      centerFoot.textContent = defaultFoot
    }
    const setCenterHour = (hour: number, count: number) => {
      centerTop.textContent = `${String(hour).padStart(2, '0')}:00`
      centerMid.textContent = String(count)
      centerFoot.textContent = actionUnit
    }

    // 24 根极坐标时辰辐射线
    for (let h = 0; h < 24; h++) {
      const cnt = hrs[h]
      const ratio = cnt > 0 ? Math.max(0.14, cnt / maxH) : 0.05
      const r2 = innerR + ratio * (maxBarR - innerR)
      const p1 = polar(h + 0.5, innerR + 3)
      const p2 = polar(h + 0.5, r2)
      const pHit = polar(h + 0.5, maxBarR + 10)
      const stroke = h < 5 ? cNight : h >= 19 ? cEvening : cnt > 0 ? cDay : cFaint

      const grp = svgEl('g', {
        class: 'astrolabe-spoke',
        role: 'button',
        tabindex: '0',
        'aria-label': `${String(h).padStart(2, '0')}:00 ${cnt} ${actionUnit}`,
      })
      grp.appendChild(
        svgEl('line', {
          class: 'spoke-bar',
          x1: p1.x.toFixed(1),
          y1: p1.y.toFixed(1),
          x2: p2.x.toFixed(1),
          y2: p2.y.toFixed(1),
          stroke,
          'stroke-width': cnt > 0 ? '6' : '3',
          'stroke-linecap': 'round',
          opacity: cnt > 0 ? '0.92' : '0.32',
        }),
      )
      grp.appendChild(
        svgEl('line', {
          x1: p1.x.toFixed(1),
          y1: p1.y.toFixed(1),
          x2: pHit.x.toFixed(1),
          y2: pHit.y.toFixed(1),
          stroke: 'transparent',
          'stroke-width': '13',
        }),
      )
      grp.addEventListener('mouseenter', () => setCenterHour(h, cnt))
      grp.addEventListener('focus', () => setCenterHour(h, cnt))
      grp.addEventListener('mouseleave', setCenterDefault)
      grp.addEventListener('blur', setCenterDefault)
      grp.addEventListener('click', () => setCenterHour(h, cnt))
      svg.appendChild(grp)
    }

    // 4 个正点刻度标签
    for (const [h, lbl] of [
      [0, '00:00'],
      [6, '06:00'],
      [12, '12:00'],
      [18, '18:00'],
    ] as const) {
      const pos = polar(h, maxBarR + 22)
      svg.appendChild(
        svgEl(
          'text',
          {
            x: pos.x.toFixed(1),
            y: pos.y.toFixed(1),
            'text-anchor': 'middle',
            'dominant-baseline': 'central',
            fill: h === 0 ? cNight : cSub,
            'font-size': '11',
            'font-weight': h === 0 ? '600' : '400',
          },
          lbl,
        ),
      )
    }

    // 最晚深夜时刻脉冲星标
    if (latestClock && /^\d{2}:\d{2}$/.test(latestClock)) {
      const [hh, mm] = latestClock.split(':').map(Number)
      const pt = polar((hh + mm / 60) % 24, maxBarR + 3)
      svg.appendChild(
        svgEl('circle', {
          cx: pt.x.toFixed(1),
          cy: pt.y.toFixed(1),
          r: '7.5',
          fill: 'none',
          stroke: cNight,
          'stroke-width': '1.5',
          class: 'astrolabe-pulse',
        }),
      )
      svg.appendChild(
        svgEl('circle', {
          cx: pt.x.toFixed(1),
          cy: pt.y.toFixed(1),
          r: '4.2',
          fill: '#FFF8DC',
          stroke: cNight,
          'stroke-width': '1.5',
        }),
      )
    }

    // 中心圆盘
    svg.appendChild(svgEl('circle', { cx, cy, r: innerR - 3, fill: cCoreBg, stroke: cRing, 'stroke-width': '1' }))
    svg.appendChild(centerTop)
    svg.appendChild(centerMid)
    svg.appendChild(centerFoot)

    const legend = el(
      'div',
      { className: 'astrolabe-legend' },
      el('span', null, el('i', { className: 'astrolabe-dot', style: { background: cNight } }), '00–05 凌晨'),
      el('span', null, el('i', { className: 'astrolabe-dot', style: { background: cDay } }), '05–19 日间'),
      el('span', null, el('i', { className: 'astrolabe-dot', style: { background: cEvening } }), '19–24 黄金晚间'),
    )

    return el(
      'div',
      { className: 'dc-panel' },
      el('h4', { className: 'dc-heading' }, headingTitle, el('small', null, noteParts.join(' · '))),
      el('div', { className: 'astrolabe-wrap' }, svg, legend),
    )
  }

  private renderTasteAndCreditsPanel(taste: AnnualTasteProfile | undefined, extraNote: string): HTMLElement {
    const hasSpan = (taste?.oldest_year || 0) > 0 && (taste?.newest_year || 0) > 0
    const actors = taste?.top_actors || []
    const directors = taste?.top_directors || []

    return el(
      'div',
      { className: 'dc-panel' },
      el('h4', { className: 'dc-heading' }, '影史跨度与常驻影人图谱', el('small', null, extraNote)),
      hasSpan
        ? el(
            'div',
            { className: 'span-timeline' },
            el(
              'div',
              { className: 'st-endpoint' },
              el('b', null, String(taste!.oldest_year)),
              el('span', { title: taste!.oldest_title || '最早经典' }, taste!.oldest_title || '最早经典'),
            ),
            el(
              'div',
              { className: 'st-mid' },
              el('span', { className: 'st-hairline' }),
              el('span', { className: 'st-badge' }, `横跨 ${taste!.span_years || 0} 年影史`),
              el('span', { className: 'st-hairline' }),
            ),
            el(
              'div',
              { className: 'st-endpoint', style: { textAlign: 'right' } },
              el('b', null, String(taste!.newest_year)),
              el('span', { title: taste!.newest_title || '最新院线' }, taste!.newest_title || '最新院线'),
            ),
          )
        : null,
      directors.length > 0
        ? el(
            'div',
            { style: { marginBottom: '10px' } },
            el('div', { style: { fontSize: '11.5px', color: 'var(--dc-sub)', marginBottom: '6px' } }, '偏爱导演席位'),
            el(
              'div',
              { className: 'tag-cloud' },
              directors.map(d => el('span', { className: 'tc-chip' }, d.name, el('small', null, `${d.count}`))),
            ),
          )
        : null,
      actors.length > 0
        ? el(
            'div',
            null,
            el('div', { style: { fontSize: '11.5px', color: 'var(--dc-sub)', marginBottom: '6px' } }, '银幕常驻演员'),
            el(
              'div',
              { className: 'tag-cloud' },
              actors.map(a => el('span', { className: 'tc-chip' }, a.name, el('small', null, `${a.count}`))),
            ),
          )
        : null,
    )
  }

  private renderHeatmapPanel(title: string, note: string, dailyMap: Record<string, number> | undefined): HTMLElement {
    const map = dailyMap || {}
    const vals = Object.values(map).filter(v => v > 0)
    const maxV = Math.max(1, ...vals)

    const endStr = this.state.bundle?.period.end_date
    const endDate = endStr ? new Date(`${endStr}T00:00:00`) : new Date()
    const totalDays = 52 * 7
    const cells: HTMLElement[] = []

    for (let i = totalDays - 1; i >= 0; i--) {
      const d = new Date(endDate)
      d.setDate(d.getDate() - i)
      const key = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
      const v = map[key] || 0
      let lv = 0
      if (v > 0) {
        const ratio = v / maxV
        lv = ratio > 0.72 ? 4 : ratio > 0.45 ? 3 : ratio > 0.2 ? 2 : 1
      }
      cells.push(
        el('div', {
          className: 'hm-cell',
          title: `${key}：${v}`,
          attrs: lv > 0 ? { 'data-lv': String(lv) } : undefined,
        }),
      )
    }

    return el(
      'div',
      { className: 'dc-panel' },
      el('h4', { className: 'dc-heading' }, title, el('small', null, note)),
      el('div', { className: 'heatmap-wrap' }, el('div', { className: 'heatmap-grid' }, cells)),
    )
  }

  private appendMoviePilotChronicle(wrap: HTMLElement, ed: SourceEditionReport, isSuperuser: boolean): void {
    const mp = ed.mp_detail!
    const tr = mp.transfer
    const dl = mp.download
    const cs = mp.cloud_strm
    const st = mp.sites

    if (tr) {
      const leftChart = ed.circadian
        ? this.renderCircadianPanel(ed, '24 小时自动化午夜星盘', '次自动动作')
        : this.renderHeatmapPanel(
            '365 天自动化归档热力矩阵',
            `活跃 ${tr.active_days} 天 · 最长连续 ${tr.max_streak_days} 天${tr.peak_day ? ` · 峰值 ${tr.peak_day} (${tr.peak_day_count})` : ''}`,
            tr.daily_counts,
          )
      wrap.appendChild(
        el(
          'div',
          { className: 'dc-grid-2' },
          leftChart,
          this.renderMonthlyChartPanel(
            '12 个月整理入库吞吐曲线',
            `电影 ${tr.movie_count} · 剧集文件 ${tr.tv_file_count} · 共 ${formatBytesText(tr.total_bytes)}`,
            ed.monthly_series,
            false,
          ),
        ),
      )
      if (ed.circadian) {
        wrap.appendChild(
          this.renderHeatmapPanel(
            '365 天自动化归档热力矩阵',
            `活跃 ${tr.active_days} 天 · 最长连续 ${tr.max_streak_days} 天${tr.peak_day ? ` · 峰值 ${tr.peak_day} (${tr.peak_day_count})` : ''}`,
            tr.daily_counts,
          ),
        )
      }
    }

    const row2: HTMLElement[] = []
    if (dl?.top_groups?.length) {
      row2.push(this.renderNamedRankPanel('年度致敬官组与字幕组榜', `总抓种 ${dl.total_grabs} 次`, dl.top_groups))
    }
    if (cs?.dynamic_ranges?.length) {
      row2.push(
        this.renderNamedRankPanel(
          '云端 STRM 视听动态范围谱',
          `总片长 ${cs.total_runtime_hours}h · 302 直放 ${cs.total_play_ok} 次`,
          cs.dynamic_ranges,
        ),
      )
    }
    if (isSuperuser && st?.site_rankings?.length) {
      row2.push(
        this.renderNamedRankPanel(
          'PT 星际粮仓站点贡献榜',
          `保种 ${formatBytesText(st.total_seeding_bytes)} (${st.total_seeding_count} 种)`,
          st.site_rankings,
          it => formatBytesText(it.bytes),
        ),
      )
    }
    if (tr?.storage_flows?.length) {
      row2.push(
        this.renderNamedRankPanel('多云存储归档流向', '源 → 目标流转', tr.storage_flows, it => `${it.count} (${formatBytesText(it.bytes)})`),
      )
    }
    if (tr?.top_modes?.length) {
      row2.push(this.renderNamedRankPanel('整理方式流派分布', '自动整理模式占比', tr.top_modes))
    }
    if (tr?.top_categories?.length) {
      row2.push(this.renderNamedRankPanel('片库二级分类偏好', '按归档频次排行', tr.top_categories))
    } else if (dl?.channel_requests?.length) {
      row2.push(this.renderNamedRankPanel('求片与订阅触发渠道', '来源分布', dl.channel_requests))
    }

    for (let i = 0; i < row2.length; i += 3) {
      const chunk = row2.slice(i, i + 3)
      wrap.appendChild(el('div', { className: chunk.length >= 3 ? 'dc-grid-3' : 'dc-grid-2' }, chunk))
    }
  }

  private appendEmbyChronicle(wrap: HTMLElement, ed: SourceEditionReport): void {
    const em = ed.emby_detail!
    const cirPanel = this.renderCircadianPanel(ed, '24 小时银幕昼夜星盘', '场放映')
    const monthPanel = this.renderMonthlyChartPanel(
      '12 个月银幕驻留曲线',
      `活跃 ${em.watch_overview.active_days} 天 · 连刷 ${em.watch_overview.max_streak_days} 天`,
      ed.monthly_series,
      true,
    )
    wrap.appendChild(el('div', { className: 'dc-grid-2' }, cirPanel, monthPanel))

    // Emby 观影页纯粹展示影迷最常相伴的播放终端（彻底移除 DirectPlay / DirectStream / 无损直连遥测等运维指标）
    const clientItems = (em.playback_tech.top_clients || []).slice(0, 6)
    const topClientName = clientItems[0]?.name || '私人放映终端'

    wrap.appendChild(
      el(
        'div',
        { className: 'dc-grid-3' },
        this.renderNamedRankPanel('观影流派审美基因', '按点亮作品分布', ed.taste?.top_genres),
        this.renderNamedRankPanel('最常相伴的观影终端', `主力设备 ${topClientName}`, clientItems),
        this.renderTasteAndCreditsPanel(ed.taste, `馆藏 ${em.library_summary.movie_total} 影 · ${em.library_summary.series_total} 剧`),
      ),
    )

    if (em.user_leaderboard && em.user_leaderboard.length > 1) {
      const lbCounts: AnnualNamedCount[] = em.user_leaderboard.map(u => ({
        name: u.top_title ? `${u.user_name}（挚爱《${u.top_title}》）` : u.user_name,
        count: u.sessions,
        seconds: u.watch_seconds,
        share_pct: u.share_pct,
        privacy: true,
      }))
      wrap.appendChild(
        this.renderNamedRankPanel(
          '家庭放映室成员活跃风云榜',
          '仅超管全站总览可见 · 成员个人报告已物理隔离',
          lbCounts,
          it => `${formatHoursText(it.seconds)} · ${it.count} 场`,
        ),
      )
    }
  }

  private appendPlexChronicle(wrap: HTMLElement, ed: SourceEditionReport): void {
    const px = ed.plex_detail!
    const hasWatch = px.watch_overview.total_sessions > 0

    const leftChart = hasWatch
      ? this.renderCircadianPanel(ed)
      : this.renderNamedRankPanel(
          `Plex ${px.library_summary.section_count} 大专题影库版图`,
          `共 ${px.library_summary.movie_total} 影 · ${px.library_summary.series_total} 剧`,
          px.library_summary.section_breakdown,
        )

    const rightChart = this.renderMonthlyChartPanel(
      hasWatch ? '12 个月 Plex 放映曲线' : '12 个月 Plex 母带入库节律',
      hasWatch ? `累计 ${px.watch_overview.total_sessions} 场会话` : `本周期新入库 ${px.library_summary.added_in_period} 部`,
      ed.monthly_series,
      hasWatch,
    )
    wrap.appendChild(el('div', { className: 'dc-grid-2' }, leftChart, rightChart))

    const codecMerged = [
      ...(px.codec_matrix.resolutions || []).slice(0, 2),
      ...(px.codec_matrix.video_codecs || []).slice(0, 2),
      ...(px.codec_matrix.audio_codecs || []).slice(0, 3),
    ]

    wrap.appendChild(
      el(
        'div',
        { className: 'dc-grid-3' },
        this.renderNamedRankPanel(
          '母带级视听编码矩阵',
          `均码 ${px.codec_matrix.avg_bitrate_mbps} Mbps · 峰值 ${px.codec_matrix.peak_bitrate_mbps} Mbps`,
          codecMerged,
        ),
        this.renderNamedRankPanel(
          '全球制片地区与流派版图',
          'Plex 原生国家/流派标签',
          (ed.taste?.top_countries?.length ? ed.taste.top_countries : ed.taste?.top_genres),
        ),
        this.renderTasteAndCreditsPanel(ed.taste, `总可放映 ${Math.round(px.library_summary.total_duration_hours)} 小时`),
      ),
    )
  }

  // ==================== 管理员轻量内联设置卡 ====================
  private renderSettingsDrawer(): HTMLElement {
    const cfg: PluginConfig = this.state.config
      ? { ...this.state.config }
      : {
          enabled: true,
          allow_member_access: true,
          default_period: this.state.periodKey || 'year:2026',
          default_theme: 'auto',
          default_source: 'auto',
          cache_minutes: 30,
          enable_cron_digest: false,
          cron_expr: '0 21 31 12 *',
          notify_title_prefix: '光影年鉴 · 年度报告',
          curator_signature: '',
        }

    const switchValues = {
      enabled: Boolean(cfg.enabled),
      allowMember: Boolean(cfg.allow_member_access),
      enableCron: Boolean(cfg.enable_cron_digest),
    }

    const makeSwitchCard = (key: keyof typeof switchValues, title: string, desc: string): HTMLElement => {
      const btn = el('button', {
        className: 'ar-toggle-pill',
        attrs: {
          type: 'button',
          role: 'switch',
          'aria-checked': String(switchValues[key]),
          'aria-label': title,
        },
      })
      const toggle = () => {
        switchValues[key] = !switchValues[key]
        btn.setAttribute('aria-checked', String(switchValues[key]))
      }
      return el(
        'div',
        {
          className: 'ar-switch-card',
          onClick: ev => {
            ev.preventDefault()
            toggle()
          },
        },
        el(
          'div',
          { className: 'ar-sw-text' },
          el('div', { className: 'ar-sw-title' }, title),
          el('div', { className: 'ar-sw-desc' }, desc),
        ),
        btn,
      )
    }

    const themeDD = createCustomSelect({
      options: [
        { value: 'auto', label: '自动跟随明暗主题' },
        { value: 'lumiere', label: '流光巨幕（Apple TV+ 暗房）' },
        { value: 'cupertino', label: '珠光画廊（SwiftUI 空间）' },
        { value: 'criterion', label: '典藏海报工坊' },
      ],
      value: cfg.default_theme || 'auto',
      ariaLabel: '默认进入展厅',
      block: true,
    })

    const sourceDD = createCustomSelect({
      options: [
        { value: 'auto', label: '智能优选（有记录源优先）' },
        { value: 'emby', label: 'Emby 影院年鉴' },
        { value: 'moviepilot', label: 'MoviePilot 自动化' },
        { value: 'plex', label: 'Plex 母带馆' },
      ],
      value: cfg.default_source || 'auto',
      ariaLabel: '默认激活数据源',
      block: true,
    })

    const sigInput = el('input', {
      className: 'ar-input',
      attrs: {
        type: 'text',
        value: cfg.curator_signature || '',
        placeholder: '留空自动使用登录名',
      },
    }) as HTMLInputElement

    const cacheInput = el('input', {
      className: 'ar-input',
      attrs: {
        type: 'number',
        min: '0',
        max: '1440',
        value: String(cfg.cache_minutes ?? 30),
      },
    }) as HTMLInputElement

    const cronInput = el('input', {
      className: 'ar-input',
      attrs: {
        type: 'text',
        value: cfg.cron_expr || '0 21 31 12 *',
        placeholder: '0 21 31 12 *',
      },
    }) as HTMLInputElement

    return el(
      'div',
      { className: 'ar-settings-drawer' },
      el(
        'div',
        { style: { display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px' } },
        el('div', { className: 'ar-serif', style: { fontSize: '17px', fontWeight: '600' } }, '偏好与权限设置'),
        el(
          'div',
          { style: { display: 'flex', gap: '8px' } },
          el('button', { className: 'ar-action-btn', attrs: { type: 'button' }, onClick: () => this.setState({ settingsOpen: false }) }, '收起'),
          el(
            'button',
            {
              className: 'ar-action-btn is-gold',
              attrs: { type: 'button', disabled: this.state.savingConfig },
              onClick: () => {
                void this.saveConfig({
                  ...cfg,
                  enabled: switchValues.enabled,
                  allow_member_access: switchValues.allowMember,
                  enable_cron_digest: switchValues.enableCron,
                  default_theme: themeDD.getValue(),
                  default_source: sourceDD.getValue(),
                  curator_signature: sigInput.value.trim(),
                  cache_minutes: Math.max(0, Math.min(1440, Number(cacheInput.value || 30))),
                  cron_expr: cronInput.value.trim() || '0 21 31 12 *',
                })
              },
            },
            this.state.savingConfig ? '保存中…' : '保存生效',
          ),
        ),
      ),
      el(
        'div',
        { className: 'ar-switches-grid' },
        makeSwitchCard('enabled', '启用年度报告', '关闭后隐藏侧栏入口并暂停定时推送'),
        makeSwitchCard('allowMember', '家庭成员个人入口', '向普通成员开放「发现 → 年度报告」隔离视图'),
        makeSwitchCard('enableCron', '年末定时战报推送', '按 Cron 表达式向通知渠道推送图文摘要'),
      ),
      el(
        'div',
        { className: 'ar-settings-grid' },
        el('div', { className: 'ar-field' }, el('label', null, '默认进入展厅'), themeDD.node),
        el('div', { className: 'ar-field' }, el('label', null, '默认激活数据源'), sourceDD.node),
        el('div', { className: 'ar-field' }, el('label', null, '海报落款署名'), sigInput),
        el('div', { className: 'ar-field' }, el('label', null, '缓存时长（分钟）'), cacheInput),
        el('div', { className: 'ar-field' }, el('label', null, '定时 Cron 表达式'), cronInput),
      ),
    )
  }
}

const activeControllers = new WeakMap<HTMLElement, AnnualReportController>()

export function mount(container: HTMLElement, ctx: PluginMountContext): () => void {
  const prev = activeControllers.get(container)
  if (prev) prev.destroy()
  const ctrl = new AnnualReportController(container, ctx)
  activeControllers.set(container, ctrl)
  return () => {
    ctrl.destroy()
    activeControllers.delete(container)
  }
}

export function unmount(container: HTMLElement): void {
  const prev = activeControllers.get(container)
  if (prev) {
    prev.destroy()
    activeControllers.delete(container)
  }
}

export default { mount, unmount }
