export type MediaType = string;
export type BackendType = 'cd2' | '115';
export type OnScrapeFailPolicy = 'review' | 'fallback_number' | 'skip';
export type RouteMode = string;
export type CoverMode = 'local_strm' | 'cloud' | 'both';

export type PipelineType = 'scrape' | 'clean' | 'archive';
export type ScraperType = '' | 'metatube' | 'tpdb';
export type CategoryColor =
  | 'sky'
  | 'rose'
  | 'amber'
  | 'violet'
  | 'emerald'
  | 'teal'
  | 'indigo'
  | 'slate';
export type MatchBuiltinType =
  | ''
  | 'jav_number'
  | 'chinese'
  | 'western'
  | 'korean'
  | 'anime';

export interface CategoryMatchRule {
  builtin: MatchBuiltinType | string;
  keywords: string[];
  regex: string;
}

export interface CategoryConfig {
  id: string;
  name: string;
  enabled: boolean;
  pipeline: PipelineType;
  scraper: ScraperType;
  inbox_dir: string;
  library_dir: string;
  dir_template: string;
  file_template: string;
  color: CategoryColor;
  cover_enabled?: boolean;
  nfo_enabled?: boolean;
  match_rules: CategoryMatchRule;
}

export interface PublicTPDBConfig {
  enabled: boolean;
  base_url: string;
  api_key_set: boolean;
  api_key_masked: string;
  timeout_sec: number;
}

export interface TPDBConfigPatch {
  enabled?: boolean;
  base_url?: string;
  api_key?: string;
  timeout_sec?: number;
}

export interface TPDBTestResponse {
  ok: boolean;
  message: string;
  sample_title?: string;
}

export type BlockedSourcePolicy = 'review' | 'skip';

export type NavSectionId =
  | 'overview'
  | 'auto-organize'
  | 'article'
  | 'offline'
  | 'inbox'
  | 'review'
  | 'library'
  | 'governance'
  | 'explorer'
  | 'sandbox'
  | 'naming'
  | 'learning'
  | 'logs'
  | 'health'
  | 'settings';

export type CanonicalNavPage = NavSectionId;

export type AutoOrganizeTabId = 'run' | 'routes' | 'schedule' | 'runs';
export type InboxTabId = 'browse' | 'manual' | 'queue' | 'learn' | 'blacklist';
export type GovernanceTabId = 'duplicates' | 'rewash' | 'deadlinks' | 'emby';
export type LabTabId = 'search' | 'sandbox' | 'words' | 'replay' | 'aliases';
export type NamingTabId = 'words' | 'blacklist';
export type LearningTabId = 'learn' | 'aliases';
export type OpsTabId = 'logs' | 'runs' | 'health' | 'backup';
export type HealthTabId = 'health' | 'backup';
export type SettingsTabId =
  | 'appearance'
  | 'storage'
  | 'engine'
  | 'media'
  | 'notify'
  | 'emby'
  | 'system';

export type NavSubTab =
  | AutoOrganizeTabId
  | InboxTabId
  | GovernanceTabId
  | LabTabId
  | NamingTabId
  | LearningTabId
  | OpsTabId
  | HealthTabId
  | SettingsTabId;

export type LegacyNavPage =
  | 'lab'
  | 'ops'
  | 'inbox-browse'
  | 'inbox-queue'
  | 'inbox-blacklist'
  | 'workbench'
  | 'history'
  | 'gov-duplicates'
  | 'gov-rewash'
  | 'gov-deadlinks'
  | 'gov-emby'
  | 'rules'
  | 'rules-words'
  | 'rules-replay'
  | 'rules-learn'
  | 'rules-aliases'
  | 'lab-search'
  | 'lab-sandbox'
  | 'metatube'
  | 'ops-logs'
  | 'ops-runs'
  | 'ops-health'
  | 'ops-backup'
  | 'activity'
  | 'tasks'
  | 'set-storage'
  | 'set-engine'
  | 'set-media'
  | 'set-notify'
  | 'set-emby'
  | 'set-system';

export type NavPage = CanonicalNavPage | LegacyNavPage;

export interface AuthMeResponse {
  authenticated: boolean;
  default_password: boolean;
  default_credentials?: boolean;
  username?: string;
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
  file_size?: number;
  quality_tier?: string;
  quality_json?: string;
  fingerprint?: string;
  suspect_reason?: string;
  last_checked_at?: number | string;
  link_status?: string;
  emby_status?: string;
  user_rating?: number;
  user_tags?: string[];
  emby_item_id?: string;
}

export interface DashboardTotals {
  total_ingested: number;
  jav_ingested: number;
  cn_ingested: number;
  pending_review: number;
  deleted_junk: number;
  by_category?: Record<string, number>;
}

export interface DailyStat {
  date: string;
  jav: number;
  cn: number;
  review: number;
  by_category?: Record<string, number>;
}

export interface DashboardResponse {
  status: SystemStatus;
  totals: DashboardTotals;
  daily_14d: DailyStat[];
  recent: HistoryItem[];
  storage_ok: boolean;
  metatube_ok: boolean;
}

export interface PanelResponse extends Omit<DashboardResponse, 'storage_ok' | 'metatube_ok'> {
  storage_configured: boolean;
  counts: { pending: number; duplicates: number; deadlinks: number; emby: number; learn: number };
  backend: string;
  metatube_enabled: boolean;
  emby_enabled: boolean;
  categories: CategoryConfig[];
  total_bytes: number;
  count_4k: number;
}

export interface RunRecord {
  id: number;
  mode: string;
  trigger: string;
  status: string;
  started_at: number | string;
  finished_at: number | string;
  entries_total: number;
  ingested_count?: number;
  category_counts?: Record<string, number>;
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
  manual_title?: string;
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
  force_route?: boolean;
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

export interface ActorStat {
  name: string;
  count: number;
  total_size: number;
  avg_rating: number;
  sample_codes: string[];
  cover_history_id?: number;
  cover_provider?: string;
  cover_movie_id?: string;
}

export interface StorageBucket {
  key: string;
  label: string;
  count: number;
  total_bytes: number;
}

export interface LibrarySummary {
  /** Top20，按入库数降序 */
  actors: LibraryCountItem[];
  providers: LibraryCountItem[];
  /** 恒含 C / U / UC / none 四个键（C/U 为包含，UC 同时含，none 为无后缀） */
  suffix_counts: Record<string, number>;
  quality_counts?: Record<string, number>;
  totals: DashboardTotals;
  total_bytes?: number;
  actor_stats?: ActorStat[];
  storage_ledger?: StorageBucket[];
  tags?: LibraryCountItem[];
}

export type ExplorerItemKind = 'dir' | 'video' | 'subtitle' | 'image' | 'junk' | 'other';

export interface ExplorerRootItem {
  key: string;
  label: string;
  tag: string;
  ref: string;
  configured: boolean;
  category_id?: string;
}

export interface ExplorerRootsResponse {
  backend: BackendType | string;
  items: ExplorerRootItem[];
}

export interface ExplorerCapabilities {
  can_search?: boolean;
  can_offline_download?: boolean;
  can_add_share_link?: boolean;
  can_delete_permanently?: boolean;
  can_sync_from_cloud?: boolean;
  can_copy?: boolean;
  can_move?: boolean;
  can_upload?: boolean;
  can_download?: boolean;
  read_only?: boolean;
}

export interface ExplorerSpaceInfo {
  total_space: number;
  used_space: number;
  free_space: number;
}

export interface ExplorerBreadcrumb {
  ref: string;
  label?: string;
  name?: string;
}

export interface ExplorerEntry {
  id: string;
  name: string;
  is_dir: boolean;
  size: number;
  mtime: number;
  kind: ExplorerItemKind;
  is_junk: boolean;
  can_delete_permanently?: boolean;
  read_only?: boolean;
  has_detail?: boolean;
  full_path?: string;
}

export interface ExplorerListResponse {
  backend: BackendType | string;
  current?: string;
  /** 仅 CD2 可计算；115 后端为空串，需前端自维护面包屑栈 */
  parent?: string;
  ref?: string;
  parent_ref?: string;
  breadcrumbs?: Array<ExplorerBreadcrumb | string>;
  items: ExplorerEntry[];
  capabilities?: ExplorerCapabilities;
  space?: ExplorerSpaceInfo;
}

export type ExplorerConflictPolicy = 'overwrite' | 'rename' | 'skip';

export interface ExplorerMovePayload {
  refs: string[];
  dest_ref: string;
  conflict_policy?: ExplorerConflictPolicy;
  move_across_clouds?: boolean;
}

export interface ExplorerMoveResponse {
  ok: boolean;
  moved: number;
  error?: string;
  message?: string;
}

export interface ExplorerCopyPayload {
  refs: string[];
  dest_ref: string;
  conflict_policy?: ExplorerConflictPolicy;
}

export interface ExplorerCopyResponse {
  ok: boolean;
  copied: number;
  error?: string;
  message?: string;
}

export interface ExplorerSearchResponse {
  backend: BackendType | string;
  ref: string;
  query: string;
  items: ExplorerEntry[];
}

export interface ExplorerDetailProperties {
  total_file_count: number;
  total_folder_count: number;
  total_size: number;
  is_faved: boolean;
  is_shared: boolean;
  original_path: string;
}

export interface ExplorerDetailResponse {
  id: string;
  name: string;
  full_path: string;
  is_dir: boolean;
  size: number;
  create_time: number | string;
  mod_time: number | string;
  access_time: number | string;
  cloud_name?: string;
  read_only?: boolean;
  hashes?: Record<string, string>;
  detail?: ExplorerDetailProperties;
}

export interface ExplorerDownloadUrlResponse {
  url: string;
  name: string;
  direct: boolean;
}

export interface ExplorerUploadResponse {
  ok: boolean;
  path: string;
  name: string;
  size: number;
  error?: string;
  message?: string;
}

export interface ExplorerShareLinkPayload {
  parent_ref: string;
  url: string;
  password?: string;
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
  cached?: boolean;
  stale?: boolean;
  cache_ttl_sec?: number;
  expires_at?: number;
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
  notify?: { enabled: boolean; configured: boolean; channels: string[]; message: string };
  emby?: { enabled: boolean; configured: boolean; ok: boolean; message: string };
  tpdb?: {
    enabled: boolean;
    configured: boolean;
    ok: boolean;
    latency_ms?: number;
    message: string;
  };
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
  blocked_source_policy?: BlockedSourcePolicy;
  duplicate_intercept?: boolean;
  cross_run_backoff?: boolean;
  backoff_max_multiplier?: number;
  diagnostics_cache_min?: number;
  auto_organize_offline?: boolean;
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
  normalize_simplified?: boolean;
  blocked_sources?: string[];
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
  generate_nfo?: boolean;
  anti_fake_enabled?: boolean;
}

export interface BackupConfig {
  enabled: boolean;
  hour: number;
  keep_count: number;
}

export interface PublicNotifyConfig {
  enabled: boolean;
  notify_on_success: boolean;
  notify_on_error: boolean;
  skip_empty_run: boolean;
  skip_dry_run: boolean;
  proxy_url: string;
  telegram_enabled: boolean;
  telegram_bot_token_set: boolean;
  telegram_bot_token_masked: string;
  telegram_chat_id: string;
  telegram_base_url: string;
  telegram_polling_enabled: boolean;
  telegram_allowed_chat_ids: string;
  bark_enabled: boolean;
  bark_url: string;
  bark_key_set: boolean;
  bark_key_masked: string;
  webhook_enabled: boolean;
  webhook_url: string;
  webhook_secret_set: boolean;
  webhook_secret_masked: string;
}

export interface NotifyConfigPatch {
  enabled?: boolean;
  notify_on_success?: boolean;
  notify_on_error?: boolean;
  skip_empty_run?: boolean;
  skip_dry_run?: boolean;
  proxy_url?: string;
  telegram_enabled?: boolean;
  telegram_bot_token?: string;
  telegram_chat_id?: string;
  telegram_base_url?: string;
  telegram_polling_enabled?: boolean;
  telegram_allowed_chat_ids?: string;
  bark_enabled?: boolean;
  bark_url?: string;
  bark_key?: string;
  webhook_enabled?: boolean;
  webhook_url?: string;
  webhook_secret?: string;
}

export interface EmbyPathMapping {
  cloud_prefix: string;
  emby_prefix: string;
}

export interface PublicEmbyConfig {
  enabled: boolean;
  base_url: string;
  api_key_set: boolean;
  api_key_masked: string;
  path_mappings: EmbyPathMapping[];
  refresh_delay_sec: number;
  verify_delay_min: number;
}

export interface EmbyConfigPatch {
  enabled?: boolean;
  base_url?: string;
  api_key?: string;
  path_mappings?: EmbyPathMapping[];
  refresh_delay_sec?: number;
  verify_delay_min?: number;
}

export interface DeadlinkConfig {
  enabled: boolean;
  interval_days: number;
  batch_limit: number;
}

export interface ArticleRule {
  section: string;
  category: string;
  target: string;
}

export interface ArticleConfig {
  inbox: string;
  rules: ArticleRule[];
}

export interface PublicAppConfig {
  backend: BackendType;
  cd2_address: string;
  cd2_token_set: boolean;
  cd2_token_masked: string;
  cookies_115_set: boolean;
  cookies_115_masked: string;
  mixed_inbox: string;
  article: ArticleConfig;
  jav_inbox: string;
  cn_inbox: string;
  jav_library: string;
  cn_library: string;
  categories?: CategoryConfig[];
  metatube: PublicMetaTubeConfig;
  tpdb?: PublicTPDBConfig;
  jav: JavConfig;
  engine: EngineConfig;
  ai: PublicAiConfig;
  words: WordsConfig;
  cover: CoverConfig;
  backup?: BackupConfig;
  notify?: PublicNotifyConfig;
  emby?: PublicEmbyConfig;
  deadlink?: DeadlinkConfig;
}

export interface AppConfigPatch {
  backend?: BackendType;
  cd2_address?: string;
  cd2_token?: string;
  cookies_115?: string;
  mixed_inbox?: string;
  article?: ArticleConfig;
  jav_inbox?: string;
  cn_inbox?: string;
  jav_library?: string;
  cn_library?: string;
  categories?: CategoryConfig[];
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
  tpdb?: TPDBConfigPatch;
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
  backup?: Partial<BackupConfig>;
  notify?: NotifyConfigPatch;
  emby?: EmbyConfigPatch;
  deadlink?: Partial<DeadlinkConfig>;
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

/* ==================== KuraKeep v1.0.0 新增接口类型 ==================== */

export interface BlockSourceResponse {
  ok: boolean;
  source: string;
  blocked_sources: string[];
}

export interface SandboxReplayItem {
  id: number;
  original_name: string;
  old_title: string;
  new_title: string;
  changed: boolean;
}

export interface SandboxReplayResponse {
  total: number;
  changed: number;
  items: SandboxReplayItem[];
}

export interface LearnCandidate {
  id: number;
  token: string;
  target_list: string;
  hits: number;
  sample_raw: string;
  status: string;
  updated_at: number | string;
}

export interface TitleAlias {
  id: number;
  pattern: string;
  canonical: string;
  hits: number;
  created_at: number | string;
}

export interface DuplicateGroup {
  id: number;
  fingerprint: string;
  media_type: MediaType | string;
  status: string;
  recommended_id: number;
  updated_at: number | string;
  records: HistoryItem[];
}

export interface DuplicateResolveResponse {
  ok: boolean;
  deleted: number;
  errors?: string[];
}

export interface RewashPreviewItem {
  history_id: number;
  dir_id: string;
  old_dir: string;
  new_dir: string;
  old_video: string;
  new_video: string;
  conflict: boolean;
  reason: string;
}

export interface RewashPreviewResponse {
  dir_ref: string;
  total: number;
  will_rename: number;
  conflicts: number;
  items: RewashPreviewItem[];
}

export interface RewashExecuteItem {
  history_id: number;
  dir_id: string;
  old_dir: string;
  new_dir: string;
}

export interface RewashExecuteResponse {
  ok: boolean;
  renamed: number;
  skipped: number;
  errors: string[];
}

export interface DeadlinksListResponse {
  items: HistoryItem[];
  checked_count: number;
  total_ingested: number;
}

export interface DeadlinksScanResponse {
  ok: boolean;
  checked: number;
  missing: number;
  stopped_early: boolean;
  message: string;
}

export interface EmbyTestResponse {
  ok: boolean;
  server_name?: string;
  version?: string;
  message: string;
}

export interface EmbyStatusResponse {
  configured: boolean;
  synced: number;
  missing: number;
  pending: number;
  items: HistoryItem[];
}

export interface EmbyVerifyResponse {
  ok: boolean;
  checked: number;
  synced: number;
  missing: number;
}

export interface RunActionRecord {
  id: number;
  run_id: number;
  history_id: number;
  seq: number;
  action_type: string;
  backend: string;
  src_id: string;
  dst_id: string;
  old_name: string;
  new_name: string;
  parent_id: string;
  status: string;
  created_at: number | string;
}

export interface RunRollbackResponse {
  ok: boolean;
  reverted: number;
  failed: number;
  errors: string[];
  note: string;
}

export interface BackupItem {
  name: string;
  size: number;
  created_at: number | string;
}

export interface BackupsListResponse {
  items: BackupItem[];
  backup_dir: string;
  enabled: boolean;
  hour: number;
  keep_count: number;
}

export interface BackupRestoreResponse {
  ok: boolean;
  pre_restore_backup: string;
  message: string;
}

export interface ConfigImportResponse {
  ok: boolean;
  pre_import_backup: string;
  config: PublicAppConfig;
}

export interface NotifyTestChannelResult {
  channel: string;
  ok: boolean;
  message: string;
}

export interface NotifyTestResponse {
  ok: boolean;
  results: NotifyTestChannelResult[];
}

/* ==================== 离线下载与 Emby 浏览接口类型 ==================== */

export interface OfflineTask {
  info_hash: string;
  name: string;
  size: number;
  status: number;
  status_text: 'running' | 'done' | 'failed' | string;
  percent: number;
  url: string;
  file_id: string;
  dir_id: string;
  add_time: number;
  update_time: number;
  save_path?: string;
  cloud_name?: string;
  cloud_account_id?: string;
  parent_id?: string;
}

export interface OfflineQuotaInfo {
  total?: number;
  used?: number;
  left?: number;
}

export interface OfflineRetryPayload {
  info_hash?: string;
  url?: string;
  save_path?: string;
  cloud_name?: string;
  cloud_account_id?: string;
  parent_id?: string;
}

export interface OfflineTargetOption {
  key: string;
  label: string;
  ref: string;
  configured?: boolean;
}

export interface OfflineListResponse {
  supported: boolean;
  configured: boolean;
  backend: BackendType | string;
  targets: OfflineTargetOption[];
  tasks: OfflineTask[];
  synced_at?: number;
  from_cache?: boolean;
  quota_total?: number;
  quota_remain?: number;
  quota?: OfflineQuotaInfo;
  message?: string;
  error?: string;
}

export interface OfflineSubmitResponse {
  ok: boolean;
  submitted: number;
  hashes: string[];
  torrents?:
    | number
    | Array<
        | string
        | {
            filename?: string;
            name?: string;
            info_hash?: string;
            magnet_url?: string;
            magnet?: string;
          }
      >;
  message?: string;
}

export interface EmbyLibraryView {
  id: string;
  name: string;
  collection_type?: string;
}

export type EmbyBrowseMode = 'movies' | 'folders' | 'actors';

export interface EmbyBrowsePerson {
  id?: string;
  name: string;
  role?: string;
  type?: string;
}

export interface EmbyAncestorNode {
  id: string;
  name: string;
  type: string;
}

export interface EmbyBrowseItem {
  id: string;
  name: string;
  original_title?: string;
  type?: string;
  production_year?: number;
  path?: string;
  size?: number;
  width?: number;
  height?: number;
  quality_tier?: string;
  actors?: string[];
  tags?: string[];
  community_rating?: number;
  user_rating?: number;
  watched?: boolean;
  has_primary?: boolean;
  has_backdrop?: boolean;
  date_created?: string;
  web_url?: string;
  is_folder?: boolean;
  child_count?: number;
  overview?: string;
  runtime_minutes?: number;
  studios?: string[];
  premiere_date?: string;
  is_favorite?: boolean;
  playback_pct?: number;
  video_codec?: string;
  container?: string;
  people?: EmbyBrowsePerson[];
  parent_id?: string;
}

export interface EmbyBrowseResponse {
  configured: boolean;
  server_url?: string;
  views: EmbyLibraryView[];
  items: EmbyBrowseItem[];
  total: number;
}

export interface EmbyItemDetailResponse {
  configured: boolean;
  server_url: string;
  item: EmbyBrowseItem;
  ancestors: EmbyAncestorNode[];
}

export interface EmbyGenresResponse {
  configured: boolean;
  items: string[];
}
