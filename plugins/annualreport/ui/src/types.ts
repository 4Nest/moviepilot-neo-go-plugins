export type SourceID = 'moviepilot' | 'emby' | 'plex'
export type HallMode = 'lumiere' | 'cupertino' | 'criterion'
export type PosterSkin = 'noir' | 'nebula' | 'paper'
export type PosterFormat = 'poster' | 'story'
export type TypographyMood = 'editorial' | 'modern'

export interface AnnualServerUser {
  id: string
  name: string
  is_admin?: boolean
}

export interface AnnualMediaServerOverview {
  name: string
  type: 'emby' | 'jellyfin' | 'plex' | string
  enabled: boolean
  users?: AnnualServerUser[]
}

export interface AnnualNamedCount {
  name: string
  count: number
  seconds?: number
  bytes?: number
  share_pct?: number
  privacy?: boolean
}

export interface AnnualMonthlyPoint {
  month: string
  count: number
  secondary_count?: number
  seconds?: number
  bytes?: number
  top_title?: string
  top_poster_url?: string
}

export interface AnnualTicketMilestone {
  label: string
  date: string
  clock?: string
  title: string
  subtitle?: string
  media_type?: string
  client?: string
  poster_url?: string
  backdrop_url?: string
  duration_min?: number
}

export interface AnnualMediaPosterItem {
  item_id?: string
  tmdb_id?: number
  media_type: 'movie' | 'tv' | string
  title: string
  original_title?: string
  year?: string
  rating?: number
  genres?: string[]
  poster_url?: string
  backdrop_url?: string
  watch_seconds?: number
  play_count?: number
  episode_count?: number
  direct_play_pct?: number
  bitrate_mbps?: number
  size_bytes?: number
  wash_count?: number
  library_name?: string
  added_date?: string
  specs?: string[]
  highlight_note?: string
}

export interface AnnualUserRankItem {
  user_id: string
  user_name: string
  watch_seconds: number
  sessions: number
  active_days?: number
  top_genre?: string
  top_title?: string
  share_pct?: number
}

export interface AnnualTasteProfile {
  top_genres?: AnnualNamedCount[]
  decades?: AnnualNamedCount[]
  top_countries?: AnnualNamedCount[]
  top_studios?: AnnualNamedCount[]
  oldest_year?: number
  oldest_title?: string
  newest_year?: number
  newest_title?: string
  span_years?: number
  top_actors?: AnnualNamedCount[]
  top_directors?: AnnualNamedCount[]
}

export interface AnnualCircadianProfile {
  hourly_sessions: number[]
  hourly_seconds?: number[]
  weekday_sessions: number[]
  weekday_seconds?: number[]
  night_owl_pct: number
  prime_hour: number
  latest_night_ticket?: AnnualTicketMilestone
  first_watch_ticket?: AnnualTicketMilestone
  last_watch_ticket?: AnnualTicketMilestone
}

export interface MetricCell {
  value: string
  unit?: string
  label: string
  sub_note?: string
  privacy?: boolean
}

export interface SpotlightSlide {
  rank_badge: string
  title: string
  original_line: string
  specs: string[]
  story: string
  poster_url: string
  backdrop_url: string
  inline_metrics: MetricCell[]
}

export interface JournalCard {
  tag: string
  title: string
  description: string
  backdrop_url?: string
  poster_url?: string
}

export interface SeasonStamp {
  season_code: string
  season_name: string
  title: string
  meta: string
  poster_url?: string
}

export interface PersonaVerdict {
  code: string
  title: string
  badges: string[]
  summary: string
}

export interface CompanionSpan {
  since_date: string
  days: number
}

export interface EasterEgg {
  key: string
  tag: string
  text: string
  title?: string
}

export interface CreditHighlight {
  key: string
  label: string
  value: string
  privacy?: boolean
}

export interface SharePosterPayload {
  issue_header: string
  seal_stamp: string
  persona_title: string
  persona_quote: string
  hero_badge: string
  posters: string[]
  poster_titles: string[]
  stats: MetricCell[]
  colophon: string
  easter_egg_tag?: string
  easter_egg_text?: string
  companion_days?: number
}

export interface MPAnnualStatsDetail {
  transfer?: {
    total_count: number
    success_count: number
    movie_count: number
    tv_file_count: number
    unique_works: number
    total_bytes: number
    monthly: AnnualMonthlyPoint[]
    daily_counts?: Record<string, number>
    hourly_counts?: number[]
    night_total?: number
    night_ratio?: number
    active_days: number
    max_streak_days: number
    peak_day?: string
    peak_day_count?: number
    storage_flows?: AnnualNamedCount[]
    top_modes?: AnnualNamedCount[]
    top_categories?: AnnualNamedCount[]
    oldest_year?: number
    oldest_title?: string
    newest_year?: number
    newest_title?: string
    latest_night_transfer?: AnnualTicketMilestone
  }
  download?: {
    total_grabs: number
    movie_grabs: number
    tv_grabs: number
    wash_grabs: number
    hourly_counts?: number[]
    night_grabs?: number
    top_groups?: AnnualNamedCount[]
    top_sites?: AnnualNamedCount[]
    top_downloaders?: AnnualNamedCount[]
    channel_requests?: AnnualNamedCount[]
  }
  ecosystem?: {
    companion_since?: string
    companion_days?: number
    workflow_runs?: number
    mcp_active_clients?: number
    enabled_plugins?: number
    oldest_plugin_name?: string
    oldest_plugin_since?: string
  }
  subscribe?: {
    active_count: number
    created_in_period: number
    archived_in_period: number
    best_version_count: number
    avg_vote: number
  }
  sites?: {
    active_site_count: number
    net_upload_bytes: number
    net_download_bytes: number
    net_bonus: number
    total_seeding_count: number
    total_seeding_bytes: number
    site_rankings?: AnnualNamedCount[]
  }
  cloud_strm?: {
    total_strm_files: number
    total_cloud_bytes: number
    total_play_ok: number
    total_runtime_hours: number
    four_k_dovi_pct: number
    resolutions?: AnnualNamedCount[]
    dynamic_ranges?: AnnualNamedCount[]
    containers?: AnnualNamedCount[]
    storage_breakdown?: AnnualNamedCount[]
  }
}

export interface EmbyAnnualStatsDetail {
  server_name?: string
  engine_used?: string
  library_summary: {
    movie_total: number
    series_total: number
    episode_total: number
    library_count: number
  }
  watch_overview: {
    total_watch_seconds: number
    total_sessions: number
    unique_movies: number
    unique_series: number
    watched_episodes: number
    active_days: number
    max_streak_days: number
    peak_day?: string
    peak_day_seconds?: number
    daily_seconds?: Record<string, number>
  }
  playback_tech: {
    direct_play_count: number
    direct_stream_count: number
    transcode_count: number
    direct_rate_pct: number
    top_clients?: AnnualNamedCount[]
    top_devices?: AnnualNamedCount[]
  }
  user_leaderboard?: AnnualUserRankItem[]
}

export interface PlexAnnualStatsDetail {
  server_name?: string
  engine_used?: string
  library_summary: {
    movie_total: number
    series_total: number
    episode_total: number
    added_in_period: number
    total_duration_hours: number
    section_count: number
    section_breakdown?: AnnualNamedCount[]
  }
  watch_overview: {
    total_watch_seconds: number
    total_sessions: number
    unique_movies: number
    unique_series: number
    watched_episodes: number
    active_days: number
    max_streak_days: number
  }
  codec_matrix: {
    four_k_pct: number
    hevc_or_av1_pct: number
    lossless_audio_pct: number
    avg_bitrate_mbps: number
    peak_bitrate_mbps: number
    peak_bitrate_title?: string
    resolutions?: AnnualNamedCount[]
    video_codecs?: AnnualNamedCount[]
    audio_codecs?: AnnualNamedCount[]
    top_devices?: AnnualNamedCount[]
    top_platforms?: AnnualNamedCount[]
  }
  user_leaderboard?: AnnualUserRankItem[]
}

export interface SourceEditionReport {
  source: SourceID
  available: boolean
  has_activity: boolean
  mode_note?: string
  brand_pill: string
  brand_subtitle: string
  server_name?: string
  target_account?: string
  companion?: CompanionSpan
  hero_number: string
  hero_unit: string
  hero_prose: string
  persona: PersonaVerdict
  easter_egg?: EasterEgg
  credits?: CreditHighlight[]
  strip_metrics: MetricCell[]
  spotlights: SpotlightSlide[]
  gallery: AnnualMediaPosterItem[]
  journals: JournalCard[]
  season_stamps: SeasonStamp[]
  tickets: AnnualTicketMilestone[]
  share_poster: SharePosterPayload
  monthly_series: AnnualMonthlyPoint[]
  circadian?: AnnualCircadianProfile
  taste?: AnnualTasteProfile
  mp_detail?: MPAnnualStatsDetail
  emby_detail?: EmbyAnnualStatsDetail
  plex_detail?: PlexAnnualStatsDetail
}

export interface PeriodOption {
  key: string
  label: string
  start_date: string
  end_date: string
}

export interface ViewerContext {
  actor: string
  is_superuser: boolean
  scope: 'global' | 'member' | string
  selected_mp_user?: string
  selected_emby_user?: string
  selected_plex_account?: string
  default_theme: string
  recommended_source: SourceID
  servers?: AnnualMediaServerOverview[]
  mp_users?: string[]
}

export interface AnnualReportBundle {
  generated_at: string
  cached: boolean
  host_supported: boolean
  upgrade_hint?: string
  period: PeriodOption
  available_periods: PeriodOption[]
  viewer: ViewerContext
  editions: Record<SourceID, SourceEditionReport>
}

export interface PluginConfig {
  enabled: boolean
  allow_member_access: boolean
  default_period: string
  default_theme: string
  default_source: string
  cache_minutes: number
  enable_cron_digest: boolean
  cron_expr: string
  notify_channel?: string
  notify_title_prefix: string
  curator_signature?: string
  user_mappings?: Record<string, { emby_user?: string; plex_account?: string }>
}

export interface PluginMountContext {
  pluginId: string
  trustLevel: string
  portalRoot: HTMLElement | null
  proxyBaseUrl: string
  fetch: (input: string, init?: RequestInit) => Promise<Response>
  signUrl: (path: string) => Promise<string>
  toast: {
    success: (title: string, desc?: string) => void
    info: (title: string, desc?: string) => void
    warning: (title: string, desc?: string) => void
    error: (title: string, desc?: string) => void
  }
  navigate: (to: string) => void
  readonly theme: 'light' | 'dark'
  getTheme: () => 'light' | 'dark'
  onThemeChange: (listener: (theme: 'light' | 'dark') => void) => () => void
}
