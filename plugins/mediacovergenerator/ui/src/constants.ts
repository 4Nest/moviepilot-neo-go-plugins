import type { StyleSpec, WorkshopConfig } from './types'

export const MAX_PINNED = 12
export const MAX_EXCLUDED = 50
export const SIGN_TTL_MS = 45 * 1000

// Keep all hex literals strictly inside .ts (never in .tsx) to satisfy check_ui_spec.py.
export const HEX_DEFAULTS = {
  titleColor: '#ffffff',
  libraryBg: '#1b2030',
  customBg: '#1e2433',
} as const

const HEX_6_RE = /^#[0-9a-fA-F]{6}$/
const RAW_6_RE = /^[0-9a-fA-F]{6}$/

export function normalizeHexColor(val: string): string {
  const s = String(val || '').trim()
  if (!s) return ''
  if (HEX_6_RE.test(s)) return s.toLowerCase()
  if (RAW_6_RE.test(s)) return `#${s.toLowerCase()}`
  return s
}

export function isValidHexColor(val: string): boolean {
  return HEX_6_RE.test(String(val || '').trim())
}

export function safePickerColor(val: string | undefined, fallback: string): string {
  const norm = normalizeHexColor(val || '')
  return isValidHexColor(norm) ? norm : fallback
}

export const DEFAULT_STYLES: StyleSpec[] = [
  {
    id: 'animated_1',
    base_id: 'static_1',
    number: 1,
    name: '序幕',
    subtitle: '画幅舒展换位，标题淡出再升起',
    description: '满屏竖幅画廊，一幅展开，标题和标签落在展开的画面里',
    aspect: 'poster',
    slots: 6,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_2',
    base_id: 'static_2',
    number: 2,
    name: '巨幕',
    subtitle: '镜头推近叠化，小窗上滑换片',
    description: '满幅大图配粗宋体片名，角落的玻璃小窗预告下一张',
    aspect: 'wide',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_3',
    base_id: 'static_3',
    number: 3,
    name: '404',
    subtitle: '信号闪烁切出完整大图，再闪回下一张 404',
    description: '黑底上巨大的 404 透出一整幅图，主副标题清楚地写在下面',
    aspect: 'wide',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_4',
    base_id: 'static_4',
    number: 4,
    name: '预告',
    subtitle: '斜切成条错开滑入，刻度点亮下一根',
    description: '右侧平行四边形的大图，左下角一排同样斜度的细刻度和编号',
    aspect: 'dual',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_5',
    base_id: 'static_5',
    number: 5,
    name: '环幕',
    subtitle: '整圈弧幕平稳转动',
    description: '站在弧形巨幕中间，两侧画面朝你包过来，标题居中',
    aspect: 'poster',
    slots: 6,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_6',
    base_id: 'static_6',
    number: 6,
    name: '景深',
    subtitle: '前卡飞向镜头，后卡依次上前',
    description: '大卡后面层层后退的卡片，标题落在最前面一张上',
    aspect: 'wide',
    slots: 5,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_7',
    base_id: 'static_7',
    number: 7,
    name: '详情',
    subtitle: '缩略图放大成主卡，其余左移补位',
    description: '虚化背景上的预告大卡，右侧标题和播放键，下方露出同系列',
    aspect: 'wide',
    slots: 6,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_8',
    base_id: 'static_8',
    number: 8,
    name: '扇面',
    subtitle: '扇面转动一格，带一点回弹',
    description: '海报沿大圆弧排成扇形，粗宋体标题居中在上方',
    aspect: 'poster',
    slots: 8,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_9',
    base_id: 'static_9',
    number: 9,
    name: '百叶',
    subtitle: '整幅画面像百叶窗一样逐条翻面',
    description: '海报三色调印在立体百叶窗上，片名在左，完整海报在右',
    aspect: 'poster',
    slots: 3,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_10',
    base_id: 'static_10',
    number: 10,
    name: '对开',
    subtitle: '新海报从上往下切入，色块带着片名从下往上升起',
    description: '整幅海报在左，右边是取自海报的色块和片名，前后两张颜色不重样',
    aspect: 'poster',
    slots: 3,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_11',
    base_id: 'static_11',
    number: 11,
    name: '月洞',
    subtitle: '旧画顺着龛口滑上去，下一幅从下面推上来，墙的颜色跟着换',
    description: '深色墙上开一扇顶天的大拱龛，整幅海报装在卡纸里，片名刻在右侧墙上',
    aspect: 'poster',
    slots: 3,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_12',
    base_id: 'static_12',
    number: 12,
    name: '展墙',
    subtitle: '整排挂画缓缓向左滑过，一幅接一幅从板后出来',
    description: '纸墙上一块说明板写着竖排片名，横杆上挂着一排大小不一的画',
    aspect: 'poster',
    slots: 3,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_13',
    base_id: 'static_13',
    number: 13,
    name: '焦距',
    subtitle: '半按快门绿框合焦锁定，上下暗钛双帘快门 2.6× 疾速中缝合拢闪拍切出新画',
    description: '现代微单取景器构图：纤细四角对焦括号、中心留空十字准星、曝光标尺与镜头参数',
    aspect: 'wide',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_14',
    base_id: 'static_14',
    number: 14,
    name: '叠影',
    subtitle: '前卡向右上方弧线飞旋钻回牌底，后方海报弹性扶正迎光扫过镜面高光',
    description: '美术馆典藏展墙光影与渐层粗宋体，右侧三张精装棱边海报错层悬浮带景深微光',
    aspect: 'poster',
    slots: 3,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_15',
    base_id: 'static_15',
    number: 15,
    name: '胶卷',
    subtitle: '整条胶片带连同齿孔疾速斜向过片，带运动拖影与抓片回弹',
    description: '大斜角 35mm 电影胶片带斜贯画布，镂空透光齿孔映出暗房彩色流光',
    aspect: 'wide',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
  {
    id: 'animated_16',
    base_id: 'static_16',
    number: 16,
    name: '窥视',
    subtitle: '血脉脉动蔓延，巨眼闭合成猩红血缝切出新画再骤然睁开',
    description: '暗红血脉缠绕的漆黑深渊中央，一只巨眼透视片库剧照，底部为枯骨白指甲划刻渗血片名与高对比骨绯副标',
    aspect: 'dual',
    slots: 4,
    supports_animation: true,
    default_animated: true,
  },
]

export const ASPECT_LABELS: Record<string, string> = {
  poster: '竖版海报',
  wide: '横版剧照',
  dual: '双源混排',
}

export const SORT_BY_OPTIONS = [
  { value: 'Random', label: '随机挑选 (Random)' },
  { value: 'DateCreated', label: '最新入库 (DateCreated)' },
  { value: 'PremiereDate', label: '最新上映 (PremiereDate)' },
]

export const LIB_SORT_BY_OPTIONS = [
  { value: '', label: '跟随全局排序' },
  ...SORT_BY_OPTIONS,
]

export const USE_PRIMARY_OPTIONS = [
  { value: 'auto', label: '按风格自适应 (推荐)' },
  { value: 'true', label: '优先竖版海报 (Primary)' },
  { value: 'false', label: '优先横版剧照 (Backdrop)' },
]

export const RESOLUTION_OPTIONS = [
  { value: '480p', label: '480p (854×480)' },
  { value: '720p', label: '720p (1280×720 · 推荐)' },
  { value: '1080p', label: '1080p (1920×1080)' },
]

export const BG_COLOR_MODE_OPTIONS = [
  { value: 'auto', label: '自适应氛围色 (Auto)' },
  { value: 'image', label: '跟随海报主色调 (Image)' },
  { value: 'custom', label: '固定自定义底色 (Custom)' },
]

export const ANIM_FORMAT_OPTIONS = [
  { value: 'gif', label: 'GIF（通用性最佳）' },
  { value: 'webp', label: 'Animated WebP（画质更高）' },
]

export const ANIM_RESOLUTION_OPTIONS = [
  { value: '320x180', label: '320×180（轻量省流）' },
  { value: '400x225', label: '400×225（均衡推荐）' },
  { value: '480x270', label: '480×270（高清清晰）' },
]

export const ANIM_REDUCE_OPTIONS = [
  { value: 'off', label: '关闭压缩（最高色彩保真）' },
  { value: 'medium', label: '均衡压缩（推荐）' },
  { value: 'strong', label: '强力压缩（最小体积）' },
]

export const CRON_PRESETS = [
  { label: '每天 03:00', value: '0 3 * * *' },
  { label: '每 12 小时', value: '0 */12 * * *' },
  { label: '每周一 04:00', value: '0 4 * * 1' },
  { label: '关闭定时', value: '' },
]

export const ROTATE_CRON_PRESETS = [
  { label: '每天 05:00', value: '0 5 * * *' },
  { label: '每周一 05:00', value: '0 5 * * 1' },
  { label: '每月1日 05:00', value: '0 5 1 * *' },
  { label: '清空', value: '' },
]

export const DEFAULT_CONFIG: WorkshopConfig = {
  enabled: true,
  transfer_monitor: true,
  notify: false,
  cron: '',
  rotate_style: false,
  rotate_cron: '',
  rotate_styles: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16],
  delay: 60,
  selected_servers: [],
  include_libraries: [],
  sort_by: 'Random',
  use_primary: 'auto',
  cover_style: 'animated_1',
  cover_style_base: 'static_1',
  cover_style_variant: 'animated',
  resolution: '720p',
  blur_size: 50,
  color_ratio: 0.8,
  bg_color_mode: 'auto',
  custom_bg_color: '',
  title_scale: 1.0,
  zh_font_preset: 'auto',
  en_font_preset: 'auto',
  zh_font_custom: '',
  en_font_custom: '',
  zh_font_size: 0,
  en_font_size: 0,
  zh_font_offset: 0,
  title_spacing: 0,
  en_line_spacing: 0,
  zh_letter_spacing: 0,
  en_letter_spacing: 0,
  animation_duration: 10,
  animation_fps: 12,
  animation_resolution: '400x225',
  animation_format: 'gif',
  animation_reduce_colors: 'medium',
  animation_image_count: 6,
  save_recent_covers: true,
  covers_history_limit_per_library: 10,
  covers_page_history_limit: 50,
  max_cache_mb: 256,
  custom_dir: '',
  library_overrides: {},
}

export function deepClone<T>(obj: T): T {
  try {
    return JSON.parse(JSON.stringify(obj)) as T
  } catch {
    return obj
  }
}

export function parseStyleNumber(styleId: string | undefined, maxStyles = 16): number {
  const m = String(styleId || '').match(/(\d+)/)
  const num = m ? parseInt(m[1], 10) : 1
  const maxNum = Math.max(16, maxStyles)
  return num >= 1 && num <= maxNum ? num : 1
}

export function isAnimatedStyle(styleId: string | undefined): boolean {
  return String(styleId || '').startsWith('animated_')
}

export function styleIdFor(num: number, animated: boolean): string {
  return `${animated ? 'animated' : 'static'}_${num}`
}

export function styleLabelById(styleId: string | undefined, styles: StyleSpec[] = DEFAULT_STYLES): string {
  const num = parseStyleNumber(styleId, styles.length)
  const spec = styles.find(s => s.number === num) || DEFAULT_STYLES[num - 1]
  const mode = isAnimatedStyle(styleId) ? '动态' : '静态'
  return `${String(num).padStart(2, '0')} ${spec ? spec.name : ''} · ${mode}`
}

export function formatBytes(bytes: number | undefined): string {
  const n = Number(bytes) || 0
  if (n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

export function formatTime(raw: string | undefined | null): string {
  if (!raw) return '从未更新'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return String(raw).slice(0, 16)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function encodeBytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode.apply(null, Array.from(bytes.subarray(i, i + chunk)))
  }
  return btoa(binary)
}

export async function fileToBase64(file: File): Promise<string> {
  const buf = await file.arrayBuffer()
  return encodeBytesToBase64(new Uint8Array(buf))
}

export async function copyTextSafe(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fallback below
    }
  }
  if (typeof document === 'undefined') return false
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.top = '-9999px'
    ta.style.left = '-9999px'
    document.body.appendChild(ta)
    ta.focus()
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}
