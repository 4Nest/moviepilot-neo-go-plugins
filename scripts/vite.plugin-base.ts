import fs from 'node:fs'
import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import { defineConfig, type Plugin, type UserConfig } from 'vite'

/**
 * 读取插件目录 manifest.yaml 中的规范 id（不引入额外 yaml 解析依赖）。
 */
function readPluginId(uiDir: string): string {
  const manifestPath = path.resolve(uiDir, '..', 'manifest.yaml')
  try {
    const raw = fs.readFileSync(manifestPath, 'utf8').replace(/^\uFEFF/, '')
    const match = raw.match(/^\s*id\s*:\s*["']?([A-Za-z][A-Za-z0-9_-]{1,63})["']?/m)
    if (match?.[1]) {
      return match[1]
    }
  } catch {
    // ignore and fallback to directory name
  }
  return path.basename(path.resolve(uiDir, '..'))
}

/**
 * 将 react / react/jsx-runtime 桥接至宿主 window.__MP_PLUGIN_SDK__，
 * 避免双 React Hook 冲突；同时允许插件按需直接 `import { Icon } from 'lucide-react'`，
 * Vite 会自动 tree-shake 并将单个图标复用宿主 React 单例打包进插件产物，不再受宿主 50 图标白名单限制。
 */
function hostSingletonBridge(): Plugin {
  const virtualModules: Record<string, string> = {
    '\0mp:react': `
      const R = window.__MP_PLUGIN_SDK__.React;
      export default R;
      export const {
        useState, useEffect, useLayoutEffect, useId, useMemo, useCallback, useRef, useReducer, useContext,
        createContext, createElement, cloneElement, isValidElement, Children, Fragment, memo, forwardRef
      } = R;
    `,
    '\0mp:jsx-runtime': `
      const R = window.__MP_PLUGIN_SDK__.React;
      export const Fragment = R.Fragment;
      export function jsx(type, props, key) {
        if (key !== undefined) return R.createElement(type, { ...props, key });
        return R.createElement(type, props);
      }
      export const jsxs = jsx;
      export const jsxDEV = jsx;
    `,
  }
  return {
    name: 'mp-host-singleton-bridge',
    enforce: 'pre',
    resolveId(id) {
      if (id === 'react') return '\0mp:react'
      if (id === 'react/jsx-runtime' || id === 'react/jsx-dev-runtime') return '\0mp:jsx-runtime'
      return null
    },
    load(id) {
      return virtualModules[id] ?? null
    },
  }
}

interface ParsedCssNode {
  prelude: string
  body: string | null
  raw: string
}

function stripCssComments(css: string): string {
  let out = ''
  let i = 0
  let quote: string | null = null
  while (i < css.length) {
    const ch = css[i]
    if (ch === '\\' && i + 1 < css.length) {
      out += ch + css[i + 1]
      i += 2
      continue
    }
    if (quote) {
      out += ch
      if (ch === quote) quote = null
      i += 1
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      out += ch
      i += 1
      continue
    }
    if (ch === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2)
      if (end < 0) break
      i = end + 2
      continue
    }
    out += ch
    i += 1
  }
  return out
}

function parseTopLevelCssNodes(css: string): ParsedCssNode[] {
  const clean = stripCssComments(css)
  const nodes: ParsedCssNode[] = []
  let i = 0
  const n = clean.length
  while (i < n) {
    while (i < n && /\s/.test(clean[i])) i += 1
    if (i >= n) break
    const start = i
    let quote: string | null = null
    let braceStart = -1
    let semiPos = -1
    while (i < n) {
      const ch = clean[i]
      if (ch === '\\' && i + 1 < n) {
        i += 2
        continue
      }
      if (quote) {
        if (ch === quote) quote = null
        i += 1
        continue
      }
      if (ch === '"' || ch === "'") {
        quote = ch
        i += 1
        continue
      }
      if (ch === '{') {
        braceStart = i
        break
      }
      if (ch === ';') {
        semiPos = i
        break
      }
      i += 1
    }
    if (semiPos >= 0) {
      const stmt = clean.slice(start, semiPos + 1).trim()
      if (stmt) nodes.push({ prelude: stmt.slice(0, -1).trim(), body: null, raw: stmt })
      i = semiPos + 1
      continue
    }
    if (braceStart < 0) break
    const prelude = clean.slice(start, braceStart).trim()
    let depth = 0
    quote = null
    i = braceStart
    while (i < n) {
      const ch = clean[i]
      if (ch === '\\' && i + 1 < n) {
        i += 2
        continue
      }
      if (quote) {
        if (ch === quote) quote = null
        i += 1
        continue
      }
      if (ch === '"' || ch === "'") {
        quote = ch
        i += 1
        continue
      }
      if (ch === '{') depth += 1
      else if (ch === '}') {
        depth -= 1
        if (depth === 0) {
          nodes.push({ prelude, body: clean.slice(braceStart + 1, i), raw: clean.slice(start, i + 1).trim() })
          i += 1
          break
        }
      }
      i += 1
    }
  }
  return nodes
}

function normSel(sel: string): string {
  const s = sel.replace(/\s+/g, ' ').trim()
  let out = ''
  let quote: string | null = null
  let bracketDepth = 0
  for (let i = 0; i < s.length; i += 1) {
    const ch = s[i]
    if (ch === '\\' && i + 1 < s.length) {
      out += ch + s[i + 1]
      i += 1
      continue
    }
    if (quote) {
      out += ch
      if (ch === quote) quote = null
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      out += ch
      continue
    }
    if (ch === '[') {
      bracketDepth += 1
      out += ch
      continue
    }
    if (ch === ']') {
      if (bracketDepth > 0) bracketDepth -= 1
      out += ch
      continue
    }
    if (bracketDepth === 0 && (ch === ',' || ch === '>' || ch === '+' || ch === '~')) {
      if (out.endsWith(' ')) out = out.slice(0, -1)
      out += ch
      while (i + 1 < s.length && s[i + 1] === ' ') i += 1
      continue
    }
    if (bracketDepth === 0 && ch === ':' && s[i - 1] !== ':') {
      const m = /^:(before|after|first-line|first-letter)(?![a-z0-9_-])/i.exec(s.slice(i))
      if (m) {
        out += `::${m[1].toLowerCase()}`
        i += m[0].length - 1
        continue
      }
    }
    out += ch
  }
  return out.replace(/(^|[^\\])\[([A-Za-z0-9_-]+)=([^"'\s\]]+)\]/g, '$1[$2="$3"]')
}

function normMedia(cond: string): string {
  return cond
    .replace(/^@media\s*/i, '')
    .replace(/\s+/g, ' ')
    .replace(/\s*([():,>=<])\s*/g, '$1')
    .trim()
    .toLowerCase()
    .replace(/\((width|height)>=([^()]+)\)/g, '(min-$1:$2)')
    .replace(/\((width|height)<=([^()]+)\)/g, '(max-$1:$2)')
    .replace(/\(([^()]+)<=(width|height)\)/g, '(min-$2:$1)')
    .replace(/\(([^()]+)>=(width|height)\)/g, '(max-$2:$1)')
}

function isViewportMedia(cond: string): boolean {
  return /\b(?:min-|max-)?(?:width|height|aspect-ratio)\b|\borientation\b/.test(normMedia(cond))
}

/**
 * 构建期将生成的 Tailwind v4 style.css 预拆分为 [dedupKey, wrapperPrelude, rawRule] 结构，
 * 供老宿主（v1.0.5~v1.0.8）兜底运行时按宿主已有样式表去重后分层挂载，
 * 并显式前置 `@layer properties,theme,base,components,utilities;` 防止全局层序反转。
 */
function buildPreSplitFallbackPayload(cssSource: string): {
  props: string[]
  base: Array<[string, string, string]>
  resp: Array<[string, string, string]>
} {
  const props: string[] = []
  const base: Array<[string, string, string]> = []
  const resp: Array<[string, string, string]> = []

  const emitInner = (
    nodes: ParsedCssNode[],
    target: Array<[string, string, string]>,
    wrapper: string,
    mediaKey: string,
  ) => {
    for (const child of nodes) {
      if (child.body === null) continue
      const cp = child.prelude
      const cl = cp.toLowerCase()
      if (!cp.startsWith('@')) {
        const key = `${mediaKey ? `media:${mediaKey}` : 'base'}||${normSel(cp)}`
        target.push([key, wrapper, child.raw])
      } else if (cl.startsWith('@supports')) {
        emitInner(parseTopLevelCssNodes(child.body), target, wrapper ? `${wrapper}{${cp}` : cp, mediaKey)
      } else if (cl.startsWith('@keyframes') || cl.startsWith('@property')) {
        target.push([`at||${cp.replace(/\s+/g, ' ').trim()}`, '', child.raw])
      } else {
        target.push(['', wrapper, child.raw])
      }
    }
  }

  const walk = (nodes: ParsedCssNode[]) => {
    for (const node of nodes) {
      if (node.body === null) continue
      const p = node.prelude
      const lower = p.toLowerCase()
      if (lower.startsWith('@layer')) {
        const layerName = p.slice('@layer'.length).trim()
        if (layerName === 'properties') {
          props.push(node.raw)
        } else {
          walk(parseTopLevelCssNodes(node.body))
        }
      } else if (lower.startsWith('@media')) {
        const mKey = normMedia(p)
        const target = isViewportMedia(p) ? resp : base
        emitInner(parseTopLevelCssNodes(node.body), target, p, mKey)
      } else if (lower.startsWith('@supports')) {
        emitInner(parseTopLevelCssNodes(node.body), base, p, '')
      } else if (lower.startsWith('@keyframes') || lower.startsWith('@property')) {
        base.push([`at||${p.replace(/\s+/g, ' ').trim()}`, '', node.raw])
      } else if (!p.startsWith('@')) {
        base.push([`base||${normSel(p)}`, '', node.raw])
      } else {
        base.push(['', '', node.raw])
      }
    }
  }
  walk(parseTopLevelCssNodes(cssSource))
  return { props, base, resp }
}

function buildOldHostFallbackSnippet(pluginId: string, cssSource: string): string {
  const payload = buildPreSplitFallbackPayload(cssSource)
  return [
    '\n;(function(){',
    'if(typeof document==="undefined")return;',
    'var sdk=typeof window!=="undefined"?window.__MP_PLUGIN_SDK__:null;',
    'if(sdk&&sdk.supportsPluginCss)return;',
    `var pid=${JSON.stringify(pluginId)};`,
    `var P=${JSON.stringify(payload)};`,
    'function ns(raw){var s=String(raw||"").replace(/\\s+/g," ").trim(),o="",q=null,bd=0;for(var i=0;i<s.length;i++){var c=s[i];if(c==="\\\\"&&i+1<s.length){o+=c+s[i+1];i++;continue;}if(q){o+=c;if(c===q)q=null;continue;}if(c==="\\""||c==="\'"){q=c;o+=c;continue;}if(c==="["){bd++;o+=c;continue;}if(c==="]"){if(bd>0)bd--;o+=c;continue;}if(bd===0&&(c===","||c===">"||c==="+"||c==="~")){if(o.slice(-1)===" ")o=o.slice(0,-1);o+=c;while(i+1<s.length&&s[i+1]===" ")i++;continue;}if(bd===0&&c===":"&&s[i-1]!==":"){var pm=/^:(before|after|first-line|first-letter)(?![a-z0-9_-])/i.exec(s.slice(i));if(pm){o+="::"+pm[1].toLowerCase();i+=pm[0].length-1;continue;}}o+=c;}return o.replace(/(^|[^\\\\])\\[([A-Za-z0-9_-]+)=([^"\'\\s\\]]+)\\]/g,"$1[$2=\\"$3\\"]");}',
    'function nm(s){return String(s||"").replace(/^@media\\s*/i,"").replace(/\\s+/g," ").replace(/\\s*([():,>=<])\\s*/g,"$1").trim().toLowerCase().replace(/\\((width|height)>=([^()]+)\\)/g,"(min-$1:$2)").replace(/\\((width|height)<=([^()]+)\\)/g,"(max-$1:$2)").replace(/\\(([^()]+)<=(width|height)\\)/g,"(min-$2:$1)").replace(/\\(([^()]+)>=(width|height)\\)/g,"(max-$2:$1)");}',
    'function walkRules(rules,set,mk){',
    'for(var i=0;i<rules.length;i++){var r=rules[i];',
    'if(r.selectorText){set.add((mk?"media:"+mk:"base")+"||"+ns(r.selectorText));continue;}',
    'var ct=String(r.cssText||"").trim(),lc=ct.toLowerCase();',
    'if(lc.indexOf("@keyframes")===0||lc.indexOf("@property")===0){var bi=ct.indexOf("{");set.add("at||"+(bi>=0?ct.slice(0,bi):ct).replace(/\\s+/g," ").trim());continue;}',
    'if(r.cssRules){var nmk=mk;if(lc.indexOf("@media")===0){var cond=r.conditionText||(r.media&&r.media.mediaText)||"";if(cond){var m=nm(cond);nmk=mk?mk+"&&"+m:m;}}walkRules(r.cssRules,set,nmk);}',
    '}}',
    'var hostSet=new Set();',
    'for(var i=0;i<document.styleSheets.length;i++){var sh=document.styleSheets[i],on=sh.ownerNode;',
    'if(on&&on.hasAttribute&&(on.hasAttribute("data-mp-plugin-css")||on.hasAttribute("data-mp-plugin-inline-css")))continue;',
    'try{if(sh.cssRules)walkRules(sh.cssRules,hostSet,"");}catch(e){}}',
    'function wrapBlock(w,body){if(!w)return body;var opens=w.split("{");return w+"{"+body+new Array(opens.length+1).join("}");}',
    'function assemble(list,atOut){var g=Object.create(null),ord=[];for(var idx=0;idx<list.length;idx++){var it=list[idx];if(it[0]&&hostSet.has(it[0]))continue;if(atOut&&it[0].indexOf("at||")===0){atOut.push(it[2]);continue;}var w=it[1]||"";if(!g[w]){g[w]=[];ord.push(w);}g[w].push(it[2]);}var out=[];for(var j=0;j<ord.length;j++){out.push(wrapBlock(ord[j],g[ord[j]].join("")));}return out;}',
    'var bParts=P.props.slice(),atParts=[];',
    'var uParts=assemble(P.base,atParts);',
    'if(atParts.length)bParts.push(atParts.join(""));',
    'if(uParts.length)bParts.push("@layer utilities{"+uParts.join("")+"}");',
    'var rParts=assemble(P.resp,null);',
    'var baseText=bParts.length?"@layer properties,theme,base,components,utilities;\\n"+bParts.join("\\n"):"";',
    'var respText=rParts.length?"@layer utilities{"+rParts.join("")+"}":"";',
    'function findInline(tier){var all=document.head.querySelectorAll("style[data-mp-plugin-inline-css]");for(var x=0;x<all.length;x++){if(all[x].getAttribute("data-mp-plugin-inline-css")===pid&&all[x].getAttribute("data-mp-tier")===tier)return all[x];}return null;}',
    'function firstHost(){var ch=document.head.children;for(var x=0;x<ch.length;x++){var c=ch[x];if(c.hasAttribute("data-mp-plugin-css")||c.hasAttribute("data-mp-plugin-inline-css"))continue;if(c.tagName==="STYLE"||(c.tagName==="LINK"&&String(c.getAttribute("rel")||"").toLowerCase()==="stylesheet"))return c;}return null;}',
    'function upsert(tier,text,prepend){var el=findInline(tier);if(!text){if(el)el.remove();return;}if(!el){el=document.createElement("style");el.setAttribute("data-mp-plugin-inline-css",pid);el.setAttribute("data-mp-tier",tier);if(prepend){var fh=firstHost();if(fh)document.head.insertBefore(el,fh);else document.head.appendChild(el);}else{document.head.appendChild(el);}}el.textContent=text;}',
    'upsert("base",baseText,true);upsert("resp",respText,false);',
    '})();\n',
  ].join('')
}

/**
 * 为插件 UI 自动注入零 preflight、分层隔离的自包含 Tailwind v4 工具类样式表：
 * - 编译产出独立的 ui/dist/style.css（供新版宿主 Shadow DOM 原生加载与 legacy_react 去重分层挂载）；
 * - 通过 Rollup `generateBundle: { order: 'post' }` 在 vite:css-post 产出 style.css 之后，
 *   向 index.mjs 末尾追加老宿主（v1.0.5~v1.0.8）去重分层兜底脚本（新版宿主凭 sdk.supportsPluginCss=true 零开销跳过）。
 */
function selfContainedPluginCss(uiDir: string, pluginId: string): Plugin {
  const cssFileName = `.mp-plugin-utilities.${process.pid}.generated.css`
  const cssAbsPath = path.join(uiDir, cssFileName)
  const entryAbsPath = path.resolve(uiDir, 'src', 'index.tsx')
  const normalizedEntry = path.normalize(entryAbsPath)

  const cssContent = [
    '/* Auto-generated by scripts/vite.plugin-base.ts: zero-preflight layered Tailwind v4 utilities */',
    '@import "tailwindcss/theme.css" reference;',
    '@custom-variant dark (&:where(html.dark, html.dark *, [data-theme="dark"], [data-theme="dark"] *));',
    '@theme reference {',
    '  --color-canvas: var(--bg-canvas);',
    '  --color-sidebar: var(--bg-sidebar);',
    '  --color-surface: var(--bg-surface);',
    '  --color-elevated: var(--bg-elevated);',
    '  --color-fg: var(--fg-primary);',
    '  --color-fg-secondary: var(--fg-secondary);',
    '  --color-fg-muted: var(--fg-muted);',
    '  --color-line: var(--border-hairline);',
    '  --color-line-strong: var(--border-strong);',
    '  --color-accent: var(--accent-primary);',
    '  --color-accent-hover: var(--accent-hover);',
    '  --color-accent-soft: var(--accent-soft);',
    '  --color-info: var(--status-info);',
    '  --color-info-soft: var(--status-info-soft);',
    '  --color-ok: var(--status-ok);',
    '  --color-ok-soft: var(--status-ok-soft);',
    '  --color-warn: var(--status-warn);',
    '  --color-warn-soft: var(--status-warn-soft);',
    '  --color-err: var(--status-err);',
    '  --color-err-soft: var(--status-err-soft);',
    '}',
    '@import "tailwindcss/utilities.css" layer(utilities) source("./src");',
    '',
  ].join('\n')

  return {
    name: 'mp-self-contained-plugin-css',
    buildStart() {
      fs.writeFileSync(cssAbsPath, cssContent, 'utf8')
    },
    transform(code, id) {
      const cleanId = id.split('?')[0]
      if (path.normalize(cleanId) === normalizedEntry && !code.includes(cssFileName)) {
        return {
          code: `import ${JSON.stringify(cssAbsPath)};\n${code}`,
          map: null,
        }
      }
      return null
    },
    generateBundle: {
      order: 'post',
      handler(_options, bundle) {
        let cssSource = ''
        for (const [fileName, chunk] of Object.entries(bundle)) {
          if (chunk.type === 'asset' && fileName.endsWith('.css')) {
            cssSource = typeof chunk.source === 'string' ? chunk.source : Buffer.from(chunk.source).toString('utf8')
            break
          }
        }
        if (!cssSource.trim()) return

        const entryChunk = Object.values(bundle).find(
          item => item.type === 'chunk' && item.isEntry && item.fileName.endsWith('.mjs'),
        )
        if (entryChunk && entryChunk.type === 'chunk') {
          entryChunk.code += buildOldHostFallbackSnippet(pluginId, cssSource)
        }
      },
    },
    closeBundle() {
      if (this.meta.watchMode) return
      try {
        fs.rmSync(cssAbsPath, { force: true })
      } catch {
        // ignore cleanup failure
      }
    },
  }
}

export function createPluginViteConfig(uiDir: string): UserConfig {
  const pluginId = readPluginId(uiDir)
  return defineConfig({
    root: uiDir,
    plugins: [hostSingletonBridge(), selfContainedPluginCss(uiDir, pluginId), tailwindcss()],
    esbuild: {
      jsx: 'automatic',
      jsxImportSource: 'react',
    },
    build: {
      outDir: path.resolve(uiDir, 'dist'),
      emptyOutDir: true,
      minify: 'esbuild',
      sourcemap: false,
      cssCodeSplit: false,
      lib: {
        entry: path.resolve(uiDir, 'src/index.tsx'),
        formats: ['es'],
        fileName: () => 'index.mjs',
      },
      rollupOptions: {
        output: {
          assetFileNames: assetInfo => {
            if (assetInfo.names?.some(n => n.endsWith('.css')) || assetInfo.name?.endsWith('.css')) {
              return 'style.css'
            }
            return 'assets/[name]-[hash][extname]'
          },
        },
      },
    },
  })
}
