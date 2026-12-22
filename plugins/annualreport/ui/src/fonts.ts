const FONT_STYLE_ID = 'mp-annual-report-editorial-fonts'

const GOOGLE_FONT_QUERY =
  'family=Cormorant+Garamond:ital,wght@0,500;0,600;0,700;1,600&family=JetBrains+Mono:wght@400;500;600&family=Noto+Sans+SC:wght@300;400;500;600&family=Noto+Serif+SC:wght@500;600;700&family=Plus+Jakarta+Sans:wght@300;400;500;600;700&display=swap'

/**
 * 幂等向宿主 document.head（使得 Shadow DOM 与 HTML5 Canvas 2D 均能共享字体族度量）注入高级出版级字体集。
 * 采用 font-display: swap 非阻塞渐进增强：网络可达时呈现 Cormorant Garamond + 思源宋体 + Plus Jakarta Sans，
 * 纯离线内网时零阻塞平滑回落至 Songti SC / Iowan Old Style / SF Pro Display 等本地高级字型。
 */
export function ensureEditorialFontsLoaded(extraRoot?: Document | ShadowRoot | null): void {
  if (typeof document === 'undefined') return

  if (!document.getElementById(FONT_STYLE_ID)) {
    const preconnect = document.createElement('link')
    preconnect.rel = 'preconnect'
    preconnect.href = 'https://fonts.loli.net'
    preconnect.crossOrigin = 'anonymous'
    document.head.appendChild(preconnect)

    const link = document.createElement('link')
    link.id = FONT_STYLE_ID
    link.rel = 'stylesheet'
    link.href = `https://fonts.loli.net/css2?${GOOGLE_FONT_QUERY}`
    link.onerror = () => {
      // 主镜像不可达时平滑切换至官方 Google Fonts 边缘节点，再失败则静默使用本地高级衬线回退栈
      if (!link.dataset.retried) {
        link.dataset.retried = '1'
        link.href = `https://fonts.googleapis.com/css2?${GOOGLE_FONT_QUERY}`
      }
    }
    document.head.appendChild(link)
  }

  // 若在 ShadowRoot 中运行，同步放一份轻量引用确保部分 WebKit 内核立即刷新 Shadow 树字形
  if (extraRoot && 'appendChild' in extraRoot && extraRoot !== document) {
    const sr = extraRoot as ShadowRoot
    if (!sr.querySelector(`link[data-ar-fonts="1"]`)) {
      const sLink = document.createElement('link')
      sLink.dataset.arFonts = '1'
      sLink.rel = 'stylesheet'
      sLink.href = `https://fonts.loli.net/css2?${GOOGLE_FONT_QUERY}`
      sr.appendChild(sLink)
    }
  }
}

export async function waitForEditorialFontsReady(timeoutMs = 1400): Promise<void> {
  if (typeof document === 'undefined' || !('fonts' in document)) return
  try {
    await Promise.race([
      document.fonts.ready,
      new Promise<void>(resolve => window.setTimeout(resolve, timeoutMs)),
    ])
  } catch {
    // 忽略字体加载超时，Canvas 将无缝回退至系统衬线与无衬线栈
  }
}

export const CANVAS_SERIF_STACK =
  '"Noto Serif SC", "Source Han Serif SC", "Songti SC", "Iowan Old Style", Georgia, serif'

export const CANVAS_NUM_SERIF_STACK =
  '"Noto Serif SC", "Source Han Serif SC", "Songti SC", "Iowan Old Style", Georgia, serif'

export const CANVAS_SANS_STACK =
  '"Plus Jakarta Sans", "Noto Sans SC", -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif'

export const CANVAS_MONO_STACK =
  '"JetBrains Mono", "SF Mono", Menlo, Consolas, "PingFang SC", monospace'
