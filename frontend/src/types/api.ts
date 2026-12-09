export type MediaType = 'jav' | 'cn';
export type BackendType = 'cd2' | '115';
export type OnScrapeFailPolicy = 'review' | 'fallback_number' | 'skip';
export type RouteMode = 'mixed' | 'jav' | 'cn';
export type CoverMode = 'local_strm' | 'cloud' | 'both';

export type NavPage =
  | 'overview'
  | 'inbox'
  | 'library'
  | 'explorer'
  | 'lab'
  | 'activity'
  | 'settings'
  // 旧版页面值：兼容既有页面，由后续总装清理
  | 'history'
  | 'sandbox'
  | 'logs';

export interface AuthMeResponse {
  authenticated: boolean;
  default_password: boolean;
}

export interface SystemStatus {
  running: boolean;
  phase: string;
  current_run_id: number;
  processed: number;
  total: number;
  ops_used: number;
  max_ops: number;
  dry_run: boolean;
  scheduler_enabled: boolean;
  next_run_at: string | number | null;
  last_run_at: string | number | null;
  last_error: string;
  backend: string;
  configured: boolean;
  metatube_enabled: boolean;
}

export interface HistoryItem {
  id: number;
  run_id: number;
  ts: number | string;
  dry_run: boolean | number;
  media_type: MediaType | string;
  action: string;
  original_name: string;
  source_path: string;
  jav_number: string;
  jav_provider: string;
  jav_id: string;
  jav_title: string;
  jav_actors: string[];
  jav_cover_url: string;
  jav_suffix: string;
  target_dir: string;
  kept_files: string[];
  deleted_files: string[];
  ai_used: boolean | number;
  message: string;
  cover_file?: string;
  cover_source?: string;
  target_dir_id?: string;
  primary_file_id?: string;
}

export interface DashboardTotals {
  total_ingested: number;
  jav_ingested: number;
  cn_ingested: number;
  pending_review: number;
  deleted_junk: number;
}

export interface DailyStat {
  date: string;
  jav: number;
  cn: number;
  review: number;
}

export interface DashboardResponse {
  status: SystemStatus;
  totals: DashboardTotals;
  daily_14d: DailyStat[];
  recent: HistoryItem[];
  storage_ok: boolean;
  metatube_ok: boolean;
}

export interface RunRecord {
  id: number;
  mode: string;
  trigger: string;
  status: string;
  started_at: number | string;
  finished_at: number | string;
  entries_total: number;
  jav_count: number;
  cn_count: number;
  skipped_count: number;
  review_count: number;
  deleted_count: number;
  ops_used: number;
  ai_calls: number;
  ai_failures: number;
  error_msg: string;
}

export interface LogEntry {
  id: number;
  ts: number | string;
  level: string;
  module: string;
  run_id: number;
  message: string;
}

export interface MovieSearchResult {
  id: string;
  number: string;
  title: string;
  provider: string;
  homepage?: string;
  thumb_url?: string;
  cover_url?: string;
  score?: number;
  actors?: string[];
  release_date?: string;
}

export interface MovieInfo {
  id: string;
  number: string;
  title: string;
  summary?: string;
  provider: string;
  homepage?: string;
  director?: string;
  actors?: string[];
  thumb_url?: string;
  big_thumb_url?: string;
  cover_url?: string;
  big_cover_url?: string;
  maker?: string;
  label?: string;
  series?: string;
  genres?: string[];
  score?: number;
  runtime?: number;
  release_date?: string;
}

export interface ScrapeResultPayload {
  movie?: MovieInfo | null;
  candidates?: MovieSearchResult[];
  // Some responses may serialize flat movie fields + candidates
  id?: string;
  number?: string;
  title?: string;
  provider?: string;
  actors?: string[];
  thumb_url?: string;
  cover_url?: string;
  release_date?: string;
}

export interface ReviewItem {
  id: number;
  source_key: string;
  source_dir: string;
  source_id: string;
  source_name: string;
  is_dir: boolean | number;
  route_hint: string;
  files?: Array<string | { id?: string; name: string; size?: number; is_dir?: boolean }>;
  files_json?: string;
  detected_type: string;
  detected_number: string;
  jav_suffix: string;
  part_label?: string;
  has_chinese_sub?: boolean;
  is_uncensored?: boolean;
  reason: string;
  status: string;
  manual_number: string;
  manual_type: string;
  scraped?: ScrapeResultPayload | null;
  scraped_json?: string;
  preview_target_dir: string;
  preview_files?: string[];
  preview_files_json?: string;
  deleted_files?: string[];
  deleted_files_json?: string;
  created_at: number | string;
  updated_at: number | string;
}

export interface InboxTargetItem {
  source_id: string;
  source_name: string;
  inbox_ref: string;
  route_hint: RouteMode | string;
  is_dir: boolean;
  size?: number;
  mtime?: number;
}

export interface InboxInfo {
  route: RouteMode | string;
  ref: string;
  id: string;
  count: number;
  error: string;
}

export interface InboxEntry {
  source_key: string;
  source_id: string;
  source_name: string;
  inbox_ref: string;
  inbox_id: string;
  route_hint: RouteMode | string;
  is_dir: boolean;
  size: number;
  mtime: number;
  settling: boolean;
  guess_type: MediaType | string;
  guess_number: string;
  guess_suffix: string;
  guess_clean_title: string;
  review_id: number;
  review_status: string;
  review: ReviewItem | null;
}

export interface InboxResponse {
  backend: BackendType | string;
  configured: boolean;
  refreshed_at: number;
  inboxes: InboxInfo[];
  items: InboxEntry[];
}

export type InboxChildKind = 'dir' | 'video' | 'subtitle' | 'image' | 'other';

export interface InboxChildItem {
  id: string;
  name: string;
  is_dir: boolean;
  size: number;
  mtime: number;
  kind: InboxChildKind | string;
}

export interface InboxChildrenResponse {
  ref: string;
  items: InboxChildItem[];
}

export interface InboxPrepareResponse {
  ok: boolean;
  prepared: number;
  failed: number;
  items: ReviewItem[];
  errors: string[];
}

export interface InboxOrganizeResponse {
  ok: boolean;
  approved: number;
  failed: number;
  records: HistoryItem[];
  errors: string[];
}

export interface InboxDismissResponse {
  ok: boolean;
  dismissed: number;
}

export interface SandboxResultItem {
  input: string;
  media_type?: string;
  type?: string;
  number?: string;
  jav_number?: string;
  suffix?: string;
  part?: string;
  part_label?: string;
  has_chinese_sub?: boolean;
  is_uncensored?: boolean;
  confidence?: string;
  clean_title?: string;
  title?: string;
  scraped_title?: string;
  actors?: string[];
  provider?: string;
  movie_id?: string;
  scrape_error?: string;
  target_dir?: string;
  target_file?: string;
  target_path?: string;
  message?: string;
  error?: string;
  movie?: MovieInfo | null;
}

export interface LibraryCountItem {
  name: string;
  count: number;
}

export interface LibrarySummary {
  /** Top20，按入库数降序 */
  actors: LibraryCountItem[];
  providers: LibraryCountItem[];
  /** 恒含 C / U / UC / none 四个键（C/U 为包含，UC 同时含，none 为无后缀） */
  suffix_counts: Record<string, number>;
  totals: DashboardTotals;
}

export type ExplorerItemKind = 'dir' | 'video' | 'subtitle' | 'image' | 'junk' | 'other';

export interface ExplorerRootItem {
  key: string;
  label: string;
  tag: string;
  ref: string;
  configured: boolean;
}

export interface ExplorerRootsResponse {
  backend: BackendType | string;
  items: ExplorerRootItem[];
}

export interface ExplorerEntry {
  id: string;
  name: string;
  is_dir: boolean;
  size: number;
  mtime: number;
  kind: ExplorerItemKind;
  is_junk: boolean;
}

export interface ExplorerListResponse {
  backend: BackendType | string;
  current: string;
  /** 仅 CD2 可计算；115 后端为空串，需前端自维护面包屑栈 */
  parent: string;
  items: ExplorerEntry[];
}

export interface ExplorerOpResponse {
  ok: boolean;
  error?: string;
  message?: string;
  [key: string]: unknown;
}

export interface MetaTubeSearchPayload {
  query: string;
  provider?: string;
  fallback?: boolean;
}

export interface MetaTubeSearchResponse {
  items: MovieSearchResult[];
}

export interface MetaTubeMovieResponse {
  movie: MovieInfo;
  preview_dir: string;
  preview_file: string;
}

export interface DiagnosticsResult {
  /** unix 秒 */
  checked_at: number;
  storage: { ok: boolean; backend: string; latency_ms: number; message: string };
  metatube_service: {
    ok: boolean;
    providers_count: number;
    latency_ms: number;
    message: string;
  };
  metatube_scrape: {
    ok: boolean;
    provider: string;
    latency_ms: number;
    message: string;
  };
  ffmpeg: { ok: boolean; message: string };
  ai: { enabled: boolean; configured: boolean; model: string; message: string };
  scheduler: {
    enabled: boolean;
    /** unix 秒，无则 0 */
    next_run_at: number;
    last_run_at: number;
  };
}

export interface HistoryQueryResponse {
  items: HistoryItem[];
  total: number;
  page: number;
  page_size: number;
}

export interface PublicMetaTubeConfig {
  enabled: boolean;
  base_url: string;
  token_set: boolean;
  token_masked: string;
  timeout_sec: number;
  translate_title: boolean;
  translate_target: string;
  provider_priority: string[];
  on_scrape_fail: OnScrapeFailPolicy;
}

export interface JavConfig {
  dir_template: string;
  file_template: string;
  max_actors: number;
  multi_actor_label: string;
  unknown_actor_label: string;
  max_title_len: number;
  keep_multi_parts: boolean;
  keep_subtitles: boolean;
  keep_chinese_suffix: boolean;
  keep_uncensored_suffix: boolean;
}

export interface EngineConfig {
  dry_run: boolean;
  scheduler_enabled: boolean;
  poll_seconds: number;
  min_video_mb: number;
  op_delay_min_sec: number;
  op_delay_max_sec: number;
  max_ops_per_run: number;
  max_items_per_run: number;
  settle_minutes: number;
}

export interface PublicAiConfig {
  enabled: boolean;
  base_url: string;
  api_key_set: boolean;
  api_key_masked: string;
  model: string;
  assist_jav_number: boolean;
}

export interface WordsConfig {
  ad_words: string[];
  bracket_hints: string[];
  tech_tokens: string[];
}

export interface CoverConfig {
  enabled: boolean;
  mode: CoverMode;
  local_strm_root: string;
  prefer_bundled_image: boolean;
  capture_enabled: boolean;
  capture_percents: number[];
  generate_fanart: boolean;
  cd2_http_base_url: string;
  local_mount_prefix: string;
}

export interface PublicAppConfig {
  backend: BackendType;
  cd2_address: string;
  cd2_token_set: boolean;
  cd2_token_masked: string;
  cookies_115_set: boolean;
  cookies_115_masked: string;
  mixed_inbox: string;
  jav_inbox: string;
  cn_inbox: string;
  jav_library: string;
  cn_library: string;
  metatube: PublicMetaTubeConfig;
  jav: JavConfig;
  engine: EngineConfig;
  ai: PublicAiConfig;
  words: WordsConfig;
  cover: CoverConfig;
}

export interface AppConfigPatch {
  backend?: BackendType;
  cd2_address?: string;
  cd2_token?: string;
  cookies_115?: string;
  mixed_inbox?: string;
  jav_inbox?: string;
  cn_inbox?: string;
  jav_library?: string;
  cn_library?: string;
  metatube?: {
    enabled?: boolean;
    base_url?: string;
    token?: string;
    timeout_sec?: number;
    translate_title?: boolean;
    translate_target?: string;
    provider_priority?: string[];
    on_scrape_fail?: OnScrapeFailPolicy;
  };
  jav?: Partial<JavConfig>;
  engine?: Partial<EngineConfig>;
  ai?: {
    enabled?: boolean;
    base_url?: string;
    api_key?: string;
    model?: string;
    assist_jav_number?: boolean;
  };
  words?: Partial<WordsConfig>;
  cover?: Partial<CoverConfig>;
}

export interface DirEntryItem {
  id: string;
  name: string;
}

export interface DirListResponse {
  current: string;
  items: DirEntryItem[];
}

export interface StorageTestResponse {
  ok: boolean;
  backend: string;
  message: string;
  entries?: Array<{ id?: string; name: string; is_dir?: boolean; size?: number }>;
}

export interface MetaTubeTestResponse {
  ok: boolean;
  version?: string;
  movie_providers?: Record<string, string> | string[];
  actor_providers?: Record<string, string> | string[];
  message: string;
  scrape_ok?: boolean;
  scrape_provider?: string;
  scrape_title?: string;
  scrape_latency_ms?: number;
  scrape_message?: string;
}

export interface VersionBuildInfo {
  version: string;
  commit: string;
  short_commit: string;
  build_time: string;
  repo: string;
  go_version: string;
}

export interface CommitSummary {
  sha: string;
  short_sha: string;
  message: string;
  date: string;
  url: string;
}

export interface UpdateState {
  status: 'idle' | 'pulling' | 'recreating' | 'restarting' | 'succeeded' | 'failed';
  percent: number;
  stage: string;
  detail: string;
  target_image?: string;
  error?: string;
  started_at?: number;
  updated_at?: number;
}

export interface SystemVersionInfo {
  current: VersionBuildInfo;
  in_docker: boolean;
  docker_socket_available: boolean;
  docker_socket_path: string;
  can_self_update: boolean;
  container_name: string;
  current_image: string;
  ffmpeg_available: boolean;
  state: UpdateState;
}

export interface UpdateCheckResponse {
  current: VersionBuildInfo;
  latest_version: string;
  latest_commit: string;
  latest_short_commit: string;
  latest_message: string;
  latest_date: string;
  release_url: string;
  commits: CommitSummary[];
  update_available: boolean;
  is_dev: boolean;
  in_docker: boolean;
  docker_socket_available: boolean;
  docker_socket_path: string;
  can_self_update: boolean;
  container_name: string;
  current_image: string;
  ffmpeg_available: boolean;
  update_command: string;
  checked_at: number;
  error?: string;
}
