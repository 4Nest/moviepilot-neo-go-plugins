import {
  CANVAS_MONO_STACK,
  CANVAS_NUM_SERIF_STACK,
  CANVAS_SANS_STACK,
  CANVAS_SERIF_STACK,
  waitForEditorialFontsReady,
} from './fonts'
import type { PosterFormat, PosterSkin, SharePosterPayload, TypographyMood } from './types'

interface Palette {
  bg: string
  glow: string
  ink: string
  sub: string
  accent: string
  line: string
  stampBg: string
  stampFg: string
  cardFallbackA: string
  cardFallbackB: string
  shadow: string
}

const PALETTES: Record<PosterSkin, Palette> = {
  noir: {
    bg: '#0B0B0E',
    glow: 'rgba(214, 185, 140, 0.16)',
    ink: '#F4F1EA',
    sub: 'rgba(244, 241, 234, 0.60)',
    accent: '#D6B98C',
    line: 'rgba(214, 185, 140, 0.22)',
    stampBg: '#B83929',
    stampFg: '#FAF7F2',
    cardFallbackA: '#1A1B22',
    cardFallbackB: '#101116',
    shadow: 'rgba(0, 0, 0, 0.45)',
  },
  nebula: {
    bg: '#0D0E14',
    glow: 'rgba(141, 81, 249, 0.22)',
    ink: '#F4F4F8',
    sub: 'rgba(244, 244, 248, 0.64)',
    accent: '#C4A8FF',
    line: 'rgba(196, 168, 255, 0.22)',
    stampBg: '#8D51F9',
    stampFg: '#FFFFFF',
    cardFallbackA: '#1B192B',
    cardFallbackB: '#11101C',
    shadow: 'rgba(9, 7, 22, 0.52)',
  },
  paper: {
    bg: '#F2EFE9',
    glow: 'rgba(255, 255, 255, 0.92)',
    ink: '#171715',
    sub: '#635F59',
    accent: '#8C683A',
    line: 'rgba(23, 23, 21, 0.13)',
    stampBg: '#B83929',
    stampFg: '#FAF7F2',
    cardFallbackA: '#E5DFD5',
    cardFallbackB: '#D8D0C3',
    shadow: 'rgba(23, 23, 21, 0.16)',
  },
}

function roundRectPath(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
): void {
  const rad = Math.min(r, w / 2, h / 2)
  ctx.beginPath()
  ctx.moveTo(x + rad, y)
  ctx.arcTo(x + w, y, x + w, y + h, rad)
  ctx.arcTo(x + w, y + h, x, y + h, rad)
  ctx.arcTo(x, y + h, x, y, rad)
  ctx.arcTo(x, y, x + w, y, rad)
  ctx.closePath()
}

function loadImageSafe(url?: string, timeoutMs = 7000): Promise<HTMLImageElement | null> {
  const clean = (url || '').trim()
  if (!clean) return Promise.resolve(null)
  return new Promise(resolve => {
    const img = new Image()
    img.crossOrigin = 'anonymous'
    let settled = false
    const timer = window.setTimeout(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    }, timeoutMs)
    img.onload = () => {
      if (!settled) {
        settled = true
        window.clearTimeout(timer)
        resolve(img)
      }
    }
    img.onerror = () => {
      if (!settled) {
        settled = true
        window.clearTimeout(timer)
        resolve(null)
      }
    }
    img.src = clean
  })
}

function drawCoverImageOrFallback(
  ctx: CanvasRenderingContext2D,
  img: HTMLImageElement | null,
  fallbackTitle: string,
  x: number,
  y: number,
  w: number,
  h: number,
  radius: number,
  pal: Palette,
): void {
  ctx.save()
  ctx.shadowColor = pal.shadow
  ctx.shadowBlur = 24
  ctx.shadowOffsetY = 10
  roundRectPath(ctx, x, y, w, h, radius)
  ctx.fillStyle = pal.cardFallbackA
  ctx.fill()
  ctx.restore()

  ctx.save()
  roundRectPath(ctx, x, y, w, h, radius)
  ctx.clip()

  if (img && img.naturalWidth > 0 && img.naturalHeight > 0) {
    const isLandscape = img.naturalWidth > img.naturalHeight * 1.12
    if (isLandscape) {
      // 上游封面为横图时：同源高斯柔光铺底 + contain 居中完整绘制，杜绝竖框硬裁横图
      const bgScale = Math.max(w / img.naturalWidth, h / img.naturalHeight) * 1.12
      const bgW = img.naturalWidth * bgScale
      const bgH = img.naturalHeight * bgScale
      ctx.save()
      ctx.filter = 'blur(18px) brightness(0.55) saturate(150%)'
      ctx.drawImage(img, x + (w - bgW) / 2, y + (h - bgH) / 2, bgW, bgH)
      ctx.restore()

      const fitScale = Math.min(w / img.naturalWidth, h / img.naturalHeight)
      const dw = img.naturalWidth * fitScale
      const dh = img.naturalHeight * fitScale
      ctx.drawImage(img, x + (w - dw) / 2, y + (h - dh) / 2, dw, dh)
    } else {
      const scale = Math.max(w / img.naturalWidth, h / img.naturalHeight)
      const dw = img.naturalWidth * scale
      const dh = img.naturalHeight * scale
      const dx = x + (w - dw) / 2
      const dy = y + (h - dh) / 2
      ctx.drawImage(img, dx, dy, dw, dh)
    }
  } else {
    const grad = ctx.createLinearGradient(x, y, x + w, y + h)
    grad.addColorStop(0, pal.cardFallbackA)
    grad.addColorStop(1, pal.cardFallbackB)
    ctx.fillStyle = grad
    ctx.fillRect(x, y, w, h)

    ctx.strokeStyle = pal.line
    ctx.lineWidth = 2
    roundRectPath(ctx, x + 14, y + 14, w - 28, h - 28, Math.max(8, radius - 8))
    ctx.stroke()

    const fontSize = Math.max(18, Math.round(w * 0.082))
    ctx.fillStyle = pal.accent
    ctx.font = `600 ${fontSize}px ${CANVAS_SERIF_STACK}`
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    const lines = wrapLinesCJK(ctx, fallbackTitle || 'CINEMA', Math.max(40, w - 44), 2)
    const lineH = Math.round(fontSize * 1.38)
    const startY = y + h / 2 - ((lines.length - 1) * lineH) / 2
    for (let li = 0; li < lines.length; li++) {
      ctx.fillText(lines[li], x + w / 2, startY + li * lineH)
    }
  }

  // 细微封套边缘光泽框
  roundRectPath(ctx, x, y, w, h, radius)
  ctx.strokeStyle = 'rgba(255,255,255,0.16)'
  ctx.lineWidth = 2
  ctx.stroke()
  ctx.restore()
}

function wrapLinesCJK(
  ctx: CanvasRenderingContext2D,
  text: string,
  maxWidth: number,
  maxLines: number,
): string[] {
  const chars = Array.from((text || '').trim())
  if (chars.length === 0) return []
  const lines: string[] = []
  let current = ''

  for (let i = 0; i < chars.length; i++) {
    const next = current + chars[i]
    if (ctx.measureText(next).width > maxWidth && current.length > 0) {
      lines.push(current)
      current = chars[i]
      if (lines.length >= maxLines - 1) {
        const rest = chars.slice(i).join('')
        let tail = rest
        while (tail.length > 1 && ctx.measureText(tail + '…').width > maxWidth) {
          tail = tail.slice(0, -1)
        }
        lines.push(tail.length < rest.length ? tail + '…' : tail)
        return lines
      }
    } else {
      current = next
    }
  }
  if (current) lines.push(current)
  return lines.slice(0, maxLines)
}

/**
 * 原生 Canvas 绘制视网膜级多皮肤双画幅年度分享长海报（3:5 1080×1800 / 9:16 Story 1080×1920）。
 * 支持一键隐藏具体片名（脱敏发群晒图），导出完成后立即归零离屏画布释放内存（防 iOS Safari IOSurface 溢出）。
 */
export async function renderAnnualSharePosterBlob(
  payload: SharePosterPayload,
  skin: PosterSkin,
  privacyMaskActor: boolean,
  options?: { format?: PosterFormat; hideTitles?: boolean; typo?: TypographyMood },
): Promise<Blob> {
  await waitForEditorialFontsReady()

  const format: PosterFormat = options?.format || 'poster'
  const hideTitles = Boolean(options?.hideTitles)
  const isStory = format === 'story'
  const isModernTypo = options?.typo === 'modern'
  const titleFontStack = isModernTypo ? CANVAS_SANS_STACK : CANVAS_SERIF_STACK
  const numFontStack = isModernTypo ? CANVAS_SANS_STACK : CANVAS_NUM_SERIF_STACK

  const W = 1080
  const H = isStory ? 1920 : 1800
  const padX = 72
  const innerW = W - padX * 2
  const pal = PALETTES[skin] || PALETTES.noir

  const canvas = document.createElement('canvas')
  canvas.width = W
  canvas.height = H
  const ctx = canvas.getContext('2d')
  if (!ctx) {
    throw new Error('当前浏览器不支持 Canvas 2D 绘图上下文')
  }

  try {
    // 1. 画册底色与顶部漫射柔光
    ctx.fillStyle = pal.bg
    ctx.fillRect(0, 0, W, H)

    const radial = ctx.createRadialGradient(
      skin === 'paper' ? W * 0.18 : W * 0.85,
      0,
      20,
      skin === 'paper' ? W * 0.18 : W * 0.85,
      0,
      720,
    )
    radial.addColorStop(0, pal.glow)
    radial.addColorStop(1, 'rgba(0,0,0,0)')
    ctx.fillStyle = radial
    ctx.fillRect(0, 0, W, 820)

    // 外围画框细线
    ctx.strokeStyle = pal.line
    ctx.lineWidth = 2
    roundRectPath(ctx, 24, 24, W - 48, H - 48, 36)
    ctx.stroke()

    const topShift = isStory ? 44 : 0

    // 2. 顶部刊头 Masthead + 朱砂/星云方印
    const mastY = 92 + topShift
    ctx.fillStyle = pal.accent
    ctx.font = `600 28px ${CANVAS_MONO_STACK}`
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillText((payload.issue_header || 'PRIVATE CINEMA · 2026').toUpperCase(), padX, mastY)

    const sealText = payload.seal_stamp || '年度藏票'
    ctx.font = `600 26px ${CANVAS_SERIF_STACK}`
    const sealW = Math.max(138, ctx.measureText(sealText).width + 36)
    const sealH = 46
    const sealX = W - padX - sealW
    const sealY = mastY - sealH / 2
    roundRectPath(ctx, sealX, sealY, sealW, sealH, 9)
    ctx.fillStyle = pal.stampBg
    ctx.fill()
    ctx.fillStyle = pal.stampFg
    ctx.textAlign = 'center'
    ctx.fillText(sealText, sealX + sealW / 2, mastY + 1)

    // 刊头分隔发丝线
    const line1Y = 144 + topShift
    ctx.beginPath()
    ctx.moveTo(padX, line1Y)
    ctx.lineTo(W - padX, line1Y)
    ctx.strokeStyle = pal.line
    ctx.lineWidth = 1.5
    ctx.stroke()

    // 3. 并行预加载 Top 5 海报图并绘制左主冠 + 右四杰蒙太奇（开启「隐藏片名」时改用匿名典藏卡）
    const posterUrls = payload.posters || []
    const posterTitles = payload.poster_titles || []
    const imgs = hideTitles
      ? [null, null, null, null, null]
      : await Promise.all([0, 1, 2, 3, 4].map(idx => loadImageSafe(posterUrls[idx])))

    const collageY = 184 + topShift
    const gap = 24
    const heroW = Math.round((innerW - gap) * 0.54)
    const heroH = Math.round(heroW * 1.5) // 标准 2:3 比例 (约 492 x 738)
    const quadW = innerW - gap - heroW
    const cellGap = 18
    const cellW = Math.floor((quadW - cellGap) / 2)
    const cellH = Math.floor((heroH - cellGap) / 2)

    drawCoverImageOrFallback(
      ctx,
      imgs[0],
      hideTitles ? 'NO.1 · PRIVATE' : posterTitles[0] || 'NO.1',
      padX,
      collageY,
      heroW,
      heroH,
      26,
      pal,
    )

    // Top 1 左下角磨砂角标
    if (payload.hero_badge) {
      ctx.font = `600 24px ${CANVAS_MONO_STACK}`
      const bw = ctx.measureText(payload.hero_badge).width + 36
      const bh = 46
      const bx = padX + 22
      const by = collageY + heroH - bh - 22
      roundRectPath(ctx, bx, by, bw, bh, 12)
      ctx.fillStyle = 'rgba(10, 10, 14, 0.82)'
      ctx.fill()
      ctx.strokeStyle = 'rgba(245, 230, 200, 0.28)'
      ctx.lineWidth = 1.5
      ctx.stroke()
      ctx.fillStyle = '#F5E6C8'
      ctx.textAlign = 'left'
      ctx.textBaseline = 'middle'
      ctx.fillText(payload.hero_badge, bx + 18, by + bh / 2 + 1)
    }

    const quadStartX = padX + heroW + gap
    for (let idx = 0; idx < 4; idx++) {
      const col = idx % 2
      const row = Math.floor(idx / 2)
      const cx = quadStartX + col * (cellW + cellGap)
      const cy = collageY + row * (cellH + cellGap)
      drawCoverImageOrFallback(
        ctx,
        imgs[idx + 1],
        hideTitles ? `NO.${idx + 2}` : posterTitles[idx + 1] || `TOP ${idx + 2}`,
        cx,
        cy,
        cellW,
        cellH,
        20,
        pal,
      )
    }

    // 4. 年度观影/策展人格大标题与叙事判词
    let cursorY = collageY + heroH + 62
    const subtitleBanner = payload.companion_days && payload.companion_days > 0
      ? `ANNUAL PERSONA · 并肩同行 ${payload.companion_days} 天`
      : 'ANNUAL PERSONA · 年度光影人格'
    ctx.fillStyle = pal.accent
    ctx.font = `600 25px ${CANVAS_MONO_STACK}`
    ctx.textAlign = 'left'
    ctx.textBaseline = 'top'
    ctx.fillText(subtitleBanner, padX, cursorY)

    cursorY += 44
    ctx.fillStyle = pal.ink
    ctx.font = `700 68px ${titleFontStack}`
    ctx.fillText(payload.persona_title || '午夜银幕守夜人', padX, cursorY)

    cursorY += 92
    const safeQuote = hideTitles
      ? (payload.persona_quote || '').replace(/《[^》]+》/g, '「私藏佳作」')
      : (payload.persona_quote || '')
    ctx.fillStyle = pal.sub
    ctx.font = `400 30px ${CANVAS_SANS_STACK}`
    const quoteLines = wrapLinesCJK(ctx, safeQuote, innerW, 2)
    for (const line of quoteLines) {
      ctx.fillText(line, padX, cursorY)
      cursorY += 45
    }

    // Story 画幅或有专属彩蛋时在战绩上方呈现彩蛋徽章条
    if (isStory && payload.easter_egg_tag && payload.easter_egg_text) {
      const eggY = cursorY + 14
      const eggH = 66
      roundRectPath(ctx, padX, eggY, innerW, eggH, 16)
      ctx.fillStyle = skin === 'paper' ? 'rgba(140, 104, 58, 0.10)' : 'rgba(255, 255, 255, 0.055)'
      ctx.fill()
      ctx.strokeStyle = pal.line
      ctx.lineWidth = 1.5
      ctx.stroke()

      ctx.font = `600 22px ${CANVAS_MONO_STACK}`
      const tagW = ctx.measureText(payload.easter_egg_tag).width + 26
      roundRectPath(ctx, padX + 16, eggY + 15, tagW, 36, 9)
      ctx.fillStyle = pal.stampBg
      ctx.fill()
      ctx.fillStyle = pal.stampFg
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      ctx.fillText(payload.easter_egg_tag, padX + 16 + tagW / 2, eggY + 34)

      ctx.fillStyle = pal.ink
      ctx.font = `500 25px ${CANVAS_SANS_STACK}`
      ctx.textAlign = 'left'
      const eggLine = wrapLinesCJK(ctx, payload.easter_egg_text, innerW - tagW - 48, 1)[0] || ''
      ctx.fillText(eggLine, padX + 30 + tagW, eggY + 34)
    }

    // 5. 2x2 脱敏核心战绩对账区
    const statsTopY = isStory ? 1420 : 1318
    ctx.beginPath()
    ctx.moveTo(padX, statsTopY)
    ctx.lineTo(W - padX, statsTopY)
    ctx.strokeStyle = pal.line
    ctx.lineWidth = 1.5
    ctx.stroke()

    const stats = (payload.stats || []).slice(0, 4)
    const colW = innerW / 2
    const rowH = 148
    for (let i = 0; i < stats.length; i++) {
      const col = i % 2
      const row = Math.floor(i / 2)
      const sx = padX + col * colW
      const sy = statsTopY + 32 + row * rowH

      ctx.fillStyle = pal.ink
      ctx.font = `700 54px ${numFontStack}`
      ctx.textAlign = 'left'
      ctx.textBaseline = 'alphabetic'
      const mainVal = stats[i].value || '—'
      ctx.fillText(mainVal, sx, sy + 52)

      if (stats[i].unit) {
        const vw = ctx.measureText(mainVal).width
        ctx.fillStyle = pal.sub
        ctx.font = `400 28px ${CANVAS_SANS_STACK}`
        ctx.fillText(stats[i].unit!, sx + vw + 10, sy + 50)
      }

      ctx.fillStyle = pal.sub
      ctx.font = `400 26px ${CANVAS_SANS_STACK}`
      ctx.fillText(stats[i].label || '', sx, sy + 92)
    }

    const statsBottomY = statsTopY + 326
    ctx.beginPath()
    ctx.moveTo(padX, statsBottomY)
    ctx.lineTo(W - padX, statsBottomY)
    ctx.strokeStyle = pal.line
    ctx.lineWidth = 1.5
    ctx.stroke()

    // 6. 底部电影节票根署名与精密条码
    const footerY = statsBottomY + 56
    const colophon = privacyMaskActor
      ? 'CURATED BY PRIVATE CINEMA · MP-NEO'
      : (payload.colophon || 'CURATED BY MP-NEO')
    ctx.fillStyle = pal.sub
    ctx.font = `500 24px ${CANVAS_MONO_STACK}`
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillText(colophon.toUpperCase(), padX, footerY)

    const barPattern = [6, 3, 9, 3, 6, 6, 3, 10, 3, 6, 4, 8, 3, 5]
    let bx = W - padX
    for (let i = barPattern.length - 1; i >= 0; i--) {
      const bw = barPattern[i]
      bx -= bw
      ctx.fillStyle = pal.sub
      ctx.fillRect(bx, footerY - 20, bw, 40)
      bx -= 6
    }

    const pngBlob = await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob(blob => {
        if (blob) resolve(blob)
        else reject(new Error('导出 PNG 图像流失败'))
      }, 'image/png')
    })
    // 若单张 PNG 体积超过 4.5MB（罕见超高频复杂纹理），回退高质量 JPEG 0.94 保证推送秒传不超限
    if (pngBlob.size > 4.5 * 1024 * 1024) {
      const jpgBlob = await new Promise<Blob | null>(resolve => {
        canvas.toBlob(blob => resolve(blob), 'image/jpeg', 0.94)
      })
      if (jpgBlob && jpgBlob.size > 0) {
        return jpgBlob
      }
    }
    return pngBlob
  } finally {
    // 主动释放高分 Canvas 内存（防 iOS Safari / PWA 连续导图溢出 IOSurface）
    canvas.width = 0
    canvas.height = 0
  }
}

export function blobToBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onloadend = () => {
      const result = typeof reader.result === 'string' ? reader.result : ''
      const comma = result.indexOf(',')
      resolve(comma >= 0 ? result.slice(comma + 1) : result)
    }
    reader.onerror = () => reject(new Error('读取海报图片流失败'))
    reader.readAsDataURL(blob)
  })
}

export function triggerBlobDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 5000)
}
