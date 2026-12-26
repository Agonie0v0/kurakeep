export type MediaType = string;
export type BackendType = 'cd2' | '115' | 'local';
export type OnScrapeFailPolicy = 'review' | 'fallback_number' | 'skip';
export type RouteMode = string;
export type CoverMode = 'local_strm' | 'cloud' | 'both' | 'metadata_dir';
export type ArtworkMode = CoverMode;
export type OverwritePolicy = 'fill_missing' | 'overwrite';
export type OrganizeMode = 'move' | 'copy' | 'hardlink' | 'symlink' | 'inplace' | 'reorganize';
export type TranslatorProvider = 'openai' | 'deepl' | 'deeplx' | 'google' | 'custom';
export type WatermarkPosition = 'top_left' | 'top_right' | 'bottom_left' | 'bottom_right';
export type WatermarkStyle = 'pill' | 'ribbon' | 'minimal';

export type PipelineType = 'scrape' | 'clean' | 'archive';
export type ScraperType = '' | 'builtin' | 'tpdb' | 'stashdb';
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
  translate_title?: boolean;
  organize_mode?: OrganizeMode | string;
  scraper_providers?: string[];
  watermark_override?: boolean;
  extra_fanart_enabled?: boolean;
  trailer_enabled?: boolean;
  subtitle_enabled?: boolean;
  watch_enabled?: boolean;
  watch_interval_sec?: number;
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
  | 'scraper'
  | 'organize'
  | 'review'
  | 'offline'
  | 'library'
  | 'subtitles'
  | 'actors'
  | 'strm'
  | 'maintenance'
  | 'explorer'
  | 'rules'
  | 'ops'
  | 'settings';

export type CanonicalNavPage = NavSectionId;

export type ScraperTabId = 'search' | 'sources' | 'translate' | 'media' | 'openapi';
export type OrganizeTabId = 'run' | 'inbox' | 'routes' | 'schedule' | 'article' | 'runs';
export type LibraryTabId = 'posters' | 'roots' | 'emby' | 'history';
export type SubtitleTabId = 'search' | 'missing' | 'sources' | 'settings';
export type StrmTabId = 'sync' | 'files' | 'config';
export type MaintenanceTabId = 'backfill' | 'replacement' | 'cleanup' | 'rewash' | 'emby';
export type RulesTabId = 'sandbox' | 'words' | 'learning' | 'blacklist' | 'replay';
export type OpsTabId = 'logs' | 'runs' | 'health' | 'backup';
export type SettingsTabId =
  | 'storage'
  | 'organize'
  | 'scraper'
  | 'streaming'
  | 'notify'
  | 'security'
  | 'appearance'
  | 'system'
  | 'engine'
  | 'media'
  | 'emby';

export type SettingsSubSectionId =
  | 'sources'
  | 'translate'
  | 'media'
  | 'emby'
  | 'strm'
  | 'subtitles'
  | 'schedule'
  | 'article'
  | 'routes'
  | 'openapi'
  | 'account'
  | 'update';

export type AutoOrganizeTabId = 'run' | 'routes' | 'schedule' | 'runs';
export type InboxTabId = 'browse' | 'manual' | 'queue' | 'learn' | 'blacklist';
export type GovernanceTabId = 'duplicates' | 'replacement' | 'rewash' | 'deadlinks' | 'emby';
export type CleanupTabId = 'duplicates' | 'deadlinks';
export type LabTabId = 'search' | 'sandbox' | 'words' | 'replay' | 'aliases';
export type NamingTabId = 'words' | 'blacklist';
export type LearningTabId = 'learn' | 'aliases';
export type HealthTabId = 'health' | 'backup';

export type DirtyGuardChecker = () => boolean;
export type RegisterDirtyGuard = (key: string, checker: DirtyGuardChecker) => () => void;

export type NavSubTab =
  | ScraperTabId
  | OrganizeTabId
  | LibraryTabId
  | SubtitleTabId
  | StrmTabId
  | MaintenanceTabId
  | RulesTabId
  | OpsTabId
  | SettingsTabId
  | AutoOrganizeTabId
  | InboxTabId
  | GovernanceTabId
  | LabTabId
  | NamingTabId
  | LearningTabId
  | HealthTabId;

export type LegacyNavPage =
  | 'auto-organize'
  | 'article'
  | 'inbox'
  | 'manual'
  | 'upload'
  | 'history'
  | 'scrape'
  | 'metatube'
  | 'governance'
  | 'sandbox'
  | 'naming'
  | 'learning'
  | 'logs'
  | 'health'
  | 'lab'
  | 'inbox-browse'
  | 'inbox-queue'
  | 'inbox-blacklist'
  | 'workbench'
  | 'gov-duplicates'
  | 'gov-replacement'
  | 'gov-rewash'
  | 'gov-deadlinks'
  | 'gov-emby'
  | 'rules-words'
  | 'rules-replay'
  | 'rules-learn'
  | 'rules-aliases'
  | 'lab-search'
  | 'lab-sandbox'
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
  active_task?: string;
  cancellable?: boolean;
  detail?: string;
  step_current?: number;
  step_total?: number;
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
  scraper_enabled: boolean;
  providers_count: number;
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
  scraper_ok: boolean;
  scraper_enabled: boolean;
  providers_count: number;
}

export interface PanelResponse extends Omit<DashboardResponse, 'storage_ok' | 'scraper_ok'> {
  storage_configured: boolean;
  setup_dismissed?: boolean;
  counts: { pending: number; duplicates: number; deadlinks: number; emby: number; learn: number };
  backend: string;
  scraper_enabled: boolean;
  providers_count: number;
  emby_enabled: boolean;
  categories: CategoryConfig[];
  total_bytes: number;
  count_4k: number;
  total_videos?: number;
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

export interface NumberIdentity {
  original: string;
  canonical: string;
  query_aliases: string[];
  product_id?: string;
  part?: number;
  has_chinese_sub?: boolean;
  is_uncensored?: boolean;
  resolution_tag?: string;
  confidence?: string;
}

export interface FieldCandidate {
  provider: string;
  value: string;
  score?: number;
  reason?: string;
}

export interface FieldTrace {
  field: string;
  provider: string;
  source_url?: string;
  original_value?: string;
  translated_value?: string;
  locked?: boolean;
  reason?: string;
  candidates?: FieldCandidate[];
}

export interface ProviderTrace {
  provider: string;
  query: string;
  ok: boolean;
  latency_ms: number;
  candidate_count: number;
  error?: string;
}

export interface SearchCandidate {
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
  poster_url?: string;
  confidence?: number;
}

export type MovieSearchResult = SearchCandidate;

export interface Movie {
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
  original_number?: string;
  original_title?: string;
  translated_title?: string;
  original_summary?: string;
  translated_summary?: string;
  tags?: string[];
  poster_url?: string;
  hd_poster_url?: string;
  extra_fanart?: string[];
  trailer_url?: string;
  source_ids?: Record<string, string>;
  field_traces?: FieldTrace[];
  locked_fields?: string[];
  warnings?: string[];
}

export type MovieInfo = Movie;

export interface ScrapeResult {
  movie: Movie;
  candidates: SearchCandidate[];
  warnings?: string[];
  traces?: ProviderTrace[];
  conflict: boolean;
  conflict_reason?: string;
  identity: NumberIdentity;
}

export interface ScrapeResultPayload {
  movie?: Movie | null;
  candidates?: SearchCandidate[];
  warnings?: string[];
  traces?: ProviderTrace[];
  conflict?: boolean;
  conflict_reason?: string;
  identity?: NumberIdentity;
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

export interface InboxFileItem {
  id?: string;
  name: string;
  is_dir?: boolean;
  size?: number;
  mtime?: number;
}

export type TargetDirMode = 'direct' | 'nested';

export interface ReviewItem {
  id: number;
  plan_id: number;
  organize_mode?: string;
  plan_status?: string;
  source_key: string;
  source_dir: string;
  source_id: string;
  source_name: string;
  is_dir: boolean | number;
  route_hint: string;
  files?: Array<string | InboxFileItem>;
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
  manual_target_dir?: string;
  manual_target_dir_mode?: TargetDirMode | string;
  scraped?: ScrapeResultPayload | null;
  scraped_json?: string;
  preview_target_dir: string;
  preview_files?: string[];
  preview_files_json?: string;
  deleted_files?: string[];
  deleted_files_json?: string;
  protected_files_json?: string;
  created_at: number | string;
  updated_at: number | string;
}

export interface InboxTargetItem {
  plan_id?: number;
  source_id: string;
  source_name: string;
  inbox_ref: string;
  route_hint: RouteMode | string;
  force_route?: boolean;
  target_dir?: string;
  target_dir_mode?: TargetDirMode;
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
  cached?: boolean;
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
  cached?: boolean;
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
  plan_ids?: Record<string, number>;
  ok: boolean;
  approved: number;
  approved_source_ids?: string[];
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
  resolution_tag?: string;
  custom_suffixes?: string[];
  confidence?: string;
  clean_title?: string;
  title?: string;
  scraped_title?: string;
  original_title?: string;
  translated_title?: string;
  actors?: string[];
  provider?: string;
  movie_id?: string;
  scrape_error?: string;
  target_dir?: string;
  target_file?: string;
  target_path?: string;
  message?: string;
  error?: string;
  movie?: Movie | null;
  field_traces?: FieldTrace[];
  warnings?: string[];
  provider_traces?: ProviderTrace[];
  candidates?: SearchCandidate[];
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

export type ExplorerItemKind = 'dir' | 'video' | 'subtitle' | 'image' | 'archive' | 'junk' | 'other';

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

export interface ArchiveExtractCapabilities {
  available: boolean;
  binary?: string;
  version?: string;
  temp_dir: string;
  free_bytes: number;
  passwords_count: number;
  max_nested_depth: number;
  error?: string;
}

export interface ArchiveExtractVolume {
  id: string;
  name: string;
  size: number;
}

export interface ArchiveExtractInspectPayload {
  parent_ref: string;
  item_id: string;
  item_name: string;
  is_dir?: boolean;
}

export interface ArchiveExtractInspectResponse {
  entry_name: string;
  volumes: ArchiveExtractVolume[];
  total_bytes: number;
  estimated_temp_bytes: number;
  free_bytes: number;
  default_dest_dir: string;
  is_known_archive: boolean;
  is_local_direct: boolean;
}

export interface ArchiveExtractStartPayload {
  parent_ref: string;
  item_id: string;
  item_name: string;
  is_dir?: boolean;
  dest_dir?: string;
  password?: string;
  only_media?: boolean;
  extract_nested?: boolean;
  delete_source?: boolean;
  force_archive?: boolean;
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

export interface ScraperProviderItem {
  id: string;
  name: string;
  kind: 'builtin' | 'custom_plugin' | string;
  enabled: boolean;
  base_url: string;
  default_base_url?: string;
  api_key_set: boolean;
  token_set: boolean;
  cookie_set: boolean;
  timeout_sec: number;
  rate_limit_rps: number;
  plugin_type?: string;
}

export interface ScraperProvidersResponse {
  enabled: boolean;
  provider_priority: string[];
  providers: ScraperProviderItem[];
  custom_plugins: CustomPluginConfig[];
  defaults: {
    provider_priority: string[];
    providers: Record<string, PublicProviderConfig>;
  };
}

export interface ScraperProviderTestResult {
  provider: string;
  ok: boolean;
  message: string;
  latency_ms: number;
  candidates: number;
  sample_number?: string;
  title?: string;
}

export interface ScraperTestResponse {
  ok: boolean;
  provider?: string;
  tested?: number;
  passed?: number;
  message: string;
  result?: ScraperProviderTestResult;
  results: ScraperProviderTestResult[];
}

export interface ScraperSearchPayload {
  query: string;
  provider?: string;
  providers?: string[];
  force?: boolean;
  no_cache?: boolean;
}

export interface ScraperSearchResponse {
  items: SearchCandidate[];
  traces: ProviderTrace[];
}

export interface ScraperMovieResponse {
  movie: Movie;
  preview_dir: string;
  preview_file: string;
  nfo_preview: string;
}

export interface ScraperURLPayload {
  url: string;
  providers?: string[];
  no_cache?: boolean;
}

export interface ScraperURLResponse {
  result: ScrapeResult;
  movie: Movie;
  traces: ProviderTrace[];
  warnings: string[];
  preview_dir: string;
  preview_file: string;
  nfo_preview: string;
}

export interface ScraperPluginTestPayload {
  plugin?: CustomPluginConfig | Record<string, unknown>;
  sample?: string;
  mode?: 'validate' | 'live';
  id?: string;
  name?: string;
  type?: string;
  kind?: string;
  enabled?: boolean;
  base_url?: string;
  url_template?: string;
  allowed_domains?: string[];
  allow_private_hosts?: boolean;
  search_url?: string;
  detail_url?: string;
  method?: string;
  body?: string;
  headers?: Record<string, string>;
  rules?: Record<string, string>;
  results_path?: string;
  search_rules?: Record<string, string>;
  script?: string;
  timeout_sec?: number;
  max_bytes?: number;
  max_requests?: number;
}

export interface ScraperPluginTestResponse {
  ok: boolean;
  valid: boolean;
  error?: string;
  message: string;
  latency_ms?: number;
  candidates?: SearchCandidate[];
  movie?: Movie | null;
}

export interface TranslatorTestResponse {
  ok: boolean;
  provider?: string;
  target_lang?: string;
  original?: string;
  translated?: string;
  latency_ms?: number;
  message: string;
}

export interface DiagnosticsResponse {
  /** unix 秒 */
  checked_at: number;
  cached?: boolean;
  stale?: boolean;
  cache_ttl_sec?: number;
  expires_at?: number;
  storage: { ok: boolean; backend: string; latency_ms: number; message: string };
  scraper: {
    enabled: boolean;
    ok: boolean;
    providers_count: number;
    enabled_sources: string[];
    custom_plugins: number;
    latency_ms: number;
    message: string;
  };
  scraper_providers: ScraperProviderTestResult[];
  translator: {
    enabled: boolean;
    configured: boolean;
    provider: string;
    target_lang: string;
    message: string;
  };
  openapi: {
    enabled: boolean;
    allow_organize_submit: boolean;
    active_keys: number;
    webhook_configured: boolean;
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
  strm?: {
    enabled: boolean;
    ok: boolean;
    status: string;
    output_root: string;
    writable: boolean;
    message: string;
  };
  scheduler: {
    enabled: boolean;
    /** unix 秒，无则 0 */
    next_run_at: number;
    last_run_at: number;
  };
}

export type DiagnosticsResult = DiagnosticsResponse;

export interface HistoryQueryResponse {
  items: HistoryItem[];
  total: number;
  page: number;
  page_size: number;
}

export interface PublicProviderConfig {
  enabled: boolean;
  base_url: string;
  api_key_set: boolean;
  api_key_masked: string;
  token_set: boolean;
  token_masked: string;
  cookie_set: boolean;
  cookie_masked: string;
  timeout_sec: number;
  rate_limit_rps: number;
  headers?: Record<string, string>;
  extra?: Record<string, string>;
}

export interface ProviderConfigPatch {
  enabled?: boolean;
  base_url?: string;
  api_key?: string;
  token?: string;
  cookie?: string;
  timeout_sec?: number;
  rate_limit_rps?: number;
  headers?: Record<string, string>;
  extra?: Record<string, string>;
}

export interface CustomPluginConfig {
  id: string;
  name: string;
  enabled: boolean;
  kind: 'json_rule' | 'script_rule' | string;
  base_url: string;
  url_template: string;
  allowed_domains: string[];
  timeout_sec: number;
  max_bytes: number;
  headers?: Record<string, string>;
  rules?: Record<string, string>;
  script?: string;
}

export interface PublicScraperConfig {
  enabled: boolean;
  timeout_sec: number;
  proxy_url: string;
  user_agent: string;
  on_scrape_fail: OnScrapeFailPolicy;
  cache_ttl_hours: number;
  max_concurrency: number;
  cooldown_sec: number;
  provider_priority: string[];
  field_priorities: Record<string, string[]>;
  providers: Record<string, PublicProviderConfig>;
  custom_plugins: CustomPluginConfig[];
  actor_alias_map: Record<string, string>;
  tag_alias_map: Record<string, string>;
  tag_blacklist: string[];
  actor_blacklist?: string[];
}

export type ScraperConfig = PublicScraperConfig;

export interface ScraperConfigPatch {
  enabled?: boolean;
  timeout_sec?: number;
  proxy_url?: string;
  user_agent?: string;
  on_scrape_fail?: OnScrapeFailPolicy;
  cache_ttl_hours?: number;
  max_concurrency?: number;
  cooldown_sec?: number;
  provider_priority?: string[];
  field_priorities?: Record<string, string[]>;
  providers?: Record<string, ProviderConfigPatch>;
  custom_plugins?: CustomPluginConfig[];
  actor_alias_map?: Record<string, string>;
  tag_alias_map?: Record<string, string>;
  tag_blacklist?: string[];
  actor_blacklist?: string[];
}

export interface PublicTranslatorConfig {
  enabled: boolean;
  provider: TranslatorProvider | string;
  base_url: string;
  api_key_set: boolean;
  api_key_masked: string;
  model: string;
  target_lang: string;
  translate_title: boolean;
  translate_summary: boolean;
  timeout_sec: number;
  preserve_actors: boolean;
  glossary: Record<string, string>;
  custom_method?: string;
  custom_headers?: Record<string, string>;
  custom_body_template?: string;
  custom_response_path?: string;
}

export interface TranslatorConfigPatch {
  enabled?: boolean;
  provider?: TranslatorProvider | string;
  base_url?: string;
  api_key?: string;
  model?: string;
  target_lang?: string;
  translate_title?: boolean;
  translate_summary?: boolean;
  timeout_sec?: number;
  preserve_actors?: boolean;
  glossary?: Record<string, string>;
  custom_method?: string;
  custom_headers?: Record<string, string>;
  custom_body_template?: string;
  custom_response_path?: string;
}

export interface CustomWatermarkRule {
  label: string;
  keywords: string[];
  color?: string;
  enabled: boolean;
}

export type NfoFileMode = 'movie' | 'video';

export interface ArtworkConfig {
  enabled: boolean;
  mode: CoverMode;
  metadata_root: string;
  overwrite_policy: OverwritePolicy;
  download_poster: boolean;
  download_thumb: boolean;
  download_fanart: boolean;
  download_extrafanart: boolean;
  max_extrafanart: number;
  download_trailer: boolean;
  prefer_hd_poster: boolean;
  smart_face_crop: boolean;
  generate_nfo: boolean;
  nfo_file_mode?: NfoFileMode;
  watermark_enabled: boolean;
  watermark_position: WatermarkPosition;
  watermark_style: WatermarkStyle;
  watermark_badges: string[];
  watermark_custom_rules?: CustomWatermarkRule[];
}

export type SubtitleTranslateMode = '' | 'zh-Hans' | 'zh-Hant' | 'bilingual';

export interface CustomSubtitleSource {
  id: string;
  name: string;
  enabled: boolean;
  url_template: string;
  list_path?: string;
  headers?: Record<string, string>;
  field_id?: string;
  field_title?: string;
  field_lang?: string;
  field_filename?: string;
  field_url?: string;
  field_downloads?: string;
}

export interface SubtitleConfig {
  enabled: boolean;
  match_local: boolean;
  online_enabled: boolean;
  online_providers: string[];
  github_token_set?: boolean;
  github_token_masked?: string;
  github_repos?: string[];
  github_raw_base_url?: string;
  local_dirs?: string[];
  subtitlecat_base_url?: string;
  xunlei_base_url?: string;
  custom_sources?: CustomSubtitleSource[];
  preferred_langs: string[];
  auto_backfill: boolean;
  auto_translate?: boolean;
  translate_mode?: SubtitleTranslateMode;
  skip_hardcoded_sub?: boolean;
}

export type PublicSubtitleConfig = SubtitleConfig;

export interface SubtitleConfigPatch {
  enabled?: boolean;
  match_local?: boolean;
  online_enabled?: boolean;
  online_providers?: string[];
  github_token?: string;
  github_repos?: string[];
  github_raw_base_url?: string;
  local_dirs?: string[];
  subtitlecat_base_url?: string;
  xunlei_base_url?: string;
  custom_sources?: CustomSubtitleSource[];
  preferred_langs?: string[];
  auto_backfill?: boolean;
  auto_translate?: boolean;
  translate_mode?: SubtitleTranslateMode;
  skip_hardcoded_sub?: boolean;
}

export interface ReplacementConfig {
  enabled: boolean;
  auto_replace: boolean;
  prefer_subtitle: boolean;
  quality_order: string[];
  min_size_gain_pct: number;
  recycle_dir: string;
  retention_days: number;
  whitelist_numbers: string[];
  link_strm_original: boolean;
}

export interface OpenAPIConfig {
  enabled: boolean;
  default_rate_limit_rpm: number;
  allow_organize_submit: boolean;
  webhook_url: string;
  webhook_secret_set: boolean;
  webhook_secret_masked: string;
}

export type PublicOpenAPIConfig = OpenAPIConfig;

export interface OpenAPIConfigPatch {
  enabled?: boolean;
  default_rate_limit_rpm?: number;
  allow_organize_submit?: boolean;
  webhook_url?: string;
  webhook_secret?: string;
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
  keep_resolution_suffix?: boolean;
  custom_suffix_tokens?: string[];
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
  preview_before_live?: boolean;
  protect_unknown_files?: boolean;
  extract_temp_dir?: string;
  extract_passwords?: string[];
  extract_max_nested_depth?: number;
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
  capture_low_bandwidth?: boolean;
  capture_offset_sec?: number;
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
  webhook_delete_enabled?: boolean;
  webhook_delete_max_ops?: number;
}

export interface EmbyConfigPatch {
  enabled?: boolean;
  base_url?: string;
  api_key?: string;
  path_mappings?: EmbyPathMapping[];
  refresh_delay_sec?: number;
  verify_delay_min?: number;
  webhook_delete_enabled?: boolean;
  webhook_delete_max_ops?: number;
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

export type StrmLayoutMode = 'preserve_category' | 'flat_legacy' | 'prefix_map';
export type StrmContentMode = 'kurakeep_302' | 'path_replace' | 'url_prefix';
export type StrmPlaybackMode = 'redirect' | 'proxy';
export type StrmScheduleSource = 'index' | 'storage';

export interface StrmPrefixRule {
  cloud_prefix: string;
  local_subdir: string;
  content_prefix?: string;
}

export interface StrmExtraSyncDir {
  id: string;
  name: string;
  cloud_dir: string;
  local_subdir: string;
  enabled: boolean;
}

export interface PublicStrmConfig {
  enabled: boolean;
  output_root: string;
  layout_mode: StrmLayoutMode;
  content_mode: StrmContentMode;
  playback_base_url: string;
  playback_mode: StrmPlaybackMode;
  sign_secret_set: boolean;
  sign_secret_masked: string;
  path_replace_from: string;
  path_replace_to: string;
  url_prefix: string;
  url_strip_prefix: string;
  url_encode: boolean;
  sync_subtitles: boolean;
  max_subtitle_mb: number;
  sync_on_ingest: boolean;
  sync_on_lifecycle: boolean;
  clean_orphans: boolean;
  schedule_enabled: boolean;
  schedule_minutes: number;
  schedule_source: StrmScheduleSource;
  schedule_target_dir: string;
  min_video_mb: number;
  exclude_names: string[];
  prefix_rules: StrmPrefixRule[];
  extra_sync_dirs: StrmExtraSyncDir[];
}

export interface StrmConfigPatch {
  enabled?: boolean;
  output_root?: string;
  layout_mode?: StrmLayoutMode | string;
  content_mode?: StrmContentMode | string;
  playback_base_url?: string;
  playback_mode?: StrmPlaybackMode | string;
  sign_secret?: string;
  path_replace_from?: string;
  path_replace_to?: string;
  url_prefix?: string;
  url_strip_prefix?: string;
  url_encode?: boolean;
  sync_subtitles?: boolean;
  max_subtitle_mb?: number;
  sync_on_ingest?: boolean;
  sync_on_lifecycle?: boolean;
  clean_orphans?: boolean;
  schedule_enabled?: boolean;
  schedule_minutes?: number;
  schedule_source?: StrmScheduleSource | string;
  schedule_target_dir?: string;
  min_video_mb?: number;
  exclude_names?: string[];
  prefix_rules?: StrmPrefixRule[];
  extra_sync_dirs?: StrmExtraSyncDir[];
}

export interface PublicAppConfig {
  backend: BackendType;
  cd2_address: string;
  cd2_token_set: boolean;
  cd2_token_masked: string;
  cookies_115_set: boolean;
  cookies_115_masked: string;
  local_root: string;
  mixed_inbox: string;
  article: ArticleConfig;
  jav_inbox: string;
  cn_inbox: string;
  jav_library: string;
  cn_library: string;
  categories?: CategoryConfig[];
  tpdb?: PublicTPDBConfig;
  scraper: PublicScraperConfig;
  translator: PublicTranslatorConfig;
  artwork: ArtworkConfig;
  subtitle: SubtitleConfig;
  replacement: ReplacementConfig;
  openapi: OpenAPIConfig;
  jav: JavConfig;
  engine: EngineConfig;
  ai: PublicAiConfig;
  words: WordsConfig;
  cover: CoverConfig;
  strm?: PublicStrmConfig;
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
  local_root?: string;
  mixed_inbox?: string;
  article?: ArticleConfig;
  jav_inbox?: string;
  cn_inbox?: string;
  jav_library?: string;
  cn_library?: string;
  categories?: CategoryConfig[];
  tpdb?: TPDBConfigPatch;
  scraper?: ScraperConfigPatch;
  translator?: TranslatorConfigPatch;
  artwork?: Partial<ArtworkConfig>;
  subtitle?: SubtitleConfigPatch;
  replacement?: Partial<ReplacementConfig>;
  openapi?: OpenAPIConfigPatch;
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
  strm?: StrmConfigPatch;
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

export interface DirCreateResponse {
  ok: boolean;
  id: string;
  name: string;
  parent: string;
}

export interface LocalDirEntry {
  name: string;
  path: string;
  selectable: boolean;
}

export interface LocalDirListResponse {
  current: string;
  parent: string;
  is_root: boolean;
  can_select: boolean;
  select_disabled_reason?: string;
  can_mkdir: boolean;
  fallback_from?: string;
  items: LocalDirEntry[];
}

export interface LocalDirCreateResponse {
  path: string;
  name: string;
  selectable: boolean;
}

export interface StorageTestResponse {
  ok: boolean;
  backend: string;
  message: string;
  entries?: Array<{ id?: string; name: string; is_dir?: boolean; size?: number }>;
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

export interface ReleaseSummary {
  tag_name: string;
  name: string;
  body: string;
  published_at: string;
  url: string;
  prerelease?: boolean;
}

export interface UpdateCheckResponse {
  current: VersionBuildInfo;
  latest_version: string;
  latest_commit: string;
  latest_short_commit: string;
  latest_message: string;
  latest_body?: string;
  latest_date: string;
  release_url: string;
  commits: CommitSummary[];
  releases?: ReleaseSummary[];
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

export interface RewashPreviewFile {
  rel_sub_dir?: string;
  old_name: string;
  new_name: string;
}

export interface RewashPreviewItem {
  history_id: number;
  dir_id: string;
  old_dir: string;
  new_dir: string;
  old_video: string;
  new_video: string;
  inner_video_changes?: number;
  files?: RewashPreviewFile[];
  conflict: boolean;
  reason: string;
}

export type BgTaskKind =
  | 'rewash'
  | 'strm_sync'
  | 'deadlinks'
  | 'rollback'
  | 'inbox_organize'
  | 'review_approve'
  | 'review_batch_assign'
  | 'archive_extract'
  | 'media_purge'
  | 'media_rescrape'
  | 'media_probe'
  | 'subtitle_backfill';

export type BgTaskStatus = 'idle' | 'running' | 'done' | 'cancelled' | 'failed';

export interface BgTaskSnapshot {
  kind: BgTaskKind | string;
  title?: string;
  running: boolean;
  cancellable: boolean;
  status: BgTaskStatus;
  total: number;
  done: number;
  sub_total?: number;
  sub_done?: number;
  succeeded: number;
  failed: number;
  skipped: number;
  current?: string;
  message?: string;
  errors?: string[];
  started_at?: number;
  finished_at?: number;
  updated_at?: number;
  meta?: Record<string, unknown>;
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
  resolved_ref?: string;
  configured?: boolean;
}

export interface OfflineListResponse {
  supported: boolean;
  configured: boolean;
  backend: BackendType | string;
  targets: OfflineTargetOption[];
  inbox_refs?: string[];
  has_unresolved_inbox?: boolean;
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
  has_primary?: boolean;
  has_backdrop?: boolean;
  item_count?: number;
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
  series_name?: string;
  season_number?: number;
  episode_number?: number;
}

export interface EmbyHomeSection {
  view_id: string;
  view_name: string;
  collection_type?: string;
  total: number;
  items: EmbyBrowseItem[];
}

export interface EmbyHomeResponse {
  configured: boolean;
  server_url?: string;
  views: EmbyLibraryView[];
  resume: EmbyBrowseItem[];
  sections: EmbyHomeSection[];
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

/* ==================== 媒体库、演员、洗版与 OpenAPI 类型 ==================== */

export interface MediaRoot {
  id: number;
  name: string;
  category_id: string;
  backend: BackendType | string;
  root_kind: 'library' | 'inbox' | 'mixed' | string;
  root_path: string;
  organize_mode: OrganizeMode | string;
  status: 'online' | 'offline' | 'error' | string;
  offline_reason: string;
  watch_enabled: boolean;
  watch_interval_sec: number;
  last_scanned_at: number;
  item_count: number;
  total_bytes: number;
  created_at: number;
  updated_at: number;
}

export interface MediaRootInput {
  name?: string;
  category_id: string;
  backend?: BackendType | string;
  root_kind?: 'library' | 'inbox' | 'mixed' | string;
  root_path: string;
  organize_mode?: OrganizeMode | string;
  watch_enabled?: boolean;
  watch_interval_sec?: number;
}

export interface MediaScanResult {
  root_id: number;
  claim_required?: { confirm_storage_scope: string; confirm_root_path: string };
  scanned_at: number;
  discovered_dirs: number;
  created_items: number;
  updated_items: number;
  skipped_unchanged: number;
  offline: boolean;
  offline_reason?: string;
  total_items: number;
  total_bytes: number;
  errors?: string[];
}

export interface ItemScanMeta {
  first_seen_at: number;
  source_mtime: number;
  last_scanned_at: number;
}

export interface MediaItem {
  id: number;
  history_id: number;
  root_id: number;
  item_key: string;
  category_id: string;
  number: string;
  original_number: string;
  title: string;
  original_title: string;
  translated_title: string;
  summary: string;
  original_summary: string;
  translated_summary: string;
  provider: string;
  provider_id: string;
  homepage: string;
  release_date: string;
  year: number;
  runtime: number;
  director: string;
  maker: string;
  label: string;
  series: string;
  genres: string[];
  tags: string[];
  actors: string[];
  user_rating: number;
  user_tags: string[];
  suffix: string;
  quality_tier: string;
  has_subtitle: boolean;
  is_uncensored: boolean;
  is_vr: boolean;
  is_hdr: boolean;
  target_dir: string;
  target_dir_id: string;
  primary_file_id: string;
  file_size: number;
  nfo_xml?: string;
  nfo_updated_at: number;
  locked_fields: string[];
  field_traces_json: string;
  emby_item_id: string;
  emby_status: string;
  link_status: string;
  ingested_at: number;
  created_at: number;
  updated_at: number;
  scan_meta?: ItemScanMeta;
}

export interface MediaVersion {
  id: number;
  media_item_id: number;
  version_key: string;
  label: string;
  quality_tier: string;
  resolution: string;
  codec: string;
  has_subtitle: boolean;
  is_uncensored: boolean;
  is_primary: boolean;
  total_size: number;
  target_dir: string;
  fingerprint: string;
  created_at: number;
  updated_at: number;
}

export interface MediaFile {
  id: number;
  media_item_id: number;
  version_id: number;
  file_key: string;
  kind: 'video' | 'subtitle' | 'nfo' | 'strm' | 'other' | string;
  file_name: string;
  file_path: string;
  storage_file_id: string;
  size: number;
  part: number;
  lang: string;
  fingerprint: string;
  quality_json: string;
  created_at: number;
  updated_at: number;
}

export interface MediaAsset {
  id: number;
  media_item_id: number;
  kind: 'poster' | 'thumb' | 'fanart' | 'extrafanart' | 'trailer' | 'nfo' | 'subtitle' | string;
  asset_key: string;
  source_url: string;
  local_path: string;
  cloud_file_id: string;
  cache_file: string;
  width: number;
  height: number;
  size: number;
  status: 'present' | 'missing' | 'failed' | string;
  provider: string;
  error_msg: string;
  updated_at: number;
}

export interface MediaActorLink {
  actor_id: number;
  name: string;
  role_name: string;
  sort_order: number;
  avatar_url?: string;
  avatar_cache?: string;
}

export interface MediaDetail {
  item: MediaItem;
  versions: MediaVersion[];
  files: MediaFile[];
  assets: MediaAsset[];
  actors: MediaActorLink[];
  field_traces?: FieldTrace[];
  scan_meta: ItemScanMeta;
}

export interface MediaFolderSummary {
  path: string;
  name: string;
  category_id?: string;
  count: number;
}

export interface MediaFolderPreviewItem {
  id: number;
  history_id?: number;
  emby_item_id?: string;
}

export interface MediaFolderNode {
  path: string;
  name: string;
  category_id?: string;
  /** 该目录及其子目录下的递归影片总数 */
  count: number;
  /** 直接位于当前目录下的影片数 */
  direct_count: number;
  /** 直接子文件夹数 */
  child_folder_count: number;
  /** 是否存在下级子文件夹 */
  has_children: boolean;
  /** 用于文件夹卡片封面拼贴的代表影片（最多 4 项） */
  preview_items?: MediaFolderPreviewItem[];
}

export interface MediaFolderBreadcrumb {
  path: string;
  name: string;
}

export interface MediaFolderTreeResponse {
  items: MediaFolderNode[];
  parent: string;
  breadcrumbs: MediaFolderBreadcrumb[];
  direct_item_count: number;
}

export interface MediaFolderItemIDsResponse {
  folder: string;
  item_ids: number[];
  total: number;
}

export interface MediaFolderPurgeRequest {
  folder: string;
  confirm: boolean;
  delete_source_files?: boolean;
  delete_local_strm?: boolean;
  notify_emby?: boolean;
}

export interface MediaFolderPurgeResponse {
  ok: boolean;
  folder: string;
  removed_items: number;
  removed_histories: number;
  source_deleted: boolean;
  strm_deleted: number;
  emby_notified: boolean;
  warnings?: string[];
}

export interface MediaItemsQuery {
  page?: number;
  page_size?: number;
  root_id?: number;
  category_id?: string;
  folder?: string;
  folder_recursive?: boolean;
  q?: string;
  actor?: string;
  tag?: string;
  quality?: string;
  missing_asset_kind?: string;
  has_subtitle?: boolean;
  min_rating?: number;
  sort?: 'random' | '';
  exclude_folders?: boolean;
}

export interface MediaItemsResponse {
  items: MediaItem[];
  total: number;
  page: number;
  page_size: number;
}

export interface MediaItemMetaUpdate {
  number?: string;
  title?: string;
  original_title?: string;
  translated_title?: string;
  summary?: string;
  original_summary?: string;
  translated_summary?: string;
  release_date?: string;
  year?: number;
  runtime?: number;
  director?: string;
  maker?: string;
  label?: string;
  series?: string;
  genres?: string[];
  tags?: string[];
  actors?: string[];
  user_rating?: number;
  user_tags?: string[];
  suffix?: string;
  has_subtitle?: boolean;
  is_uncensored?: boolean;
  is_vr?: boolean;
  is_hdr?: boolean;
  locked_fields?: string[];
  lock_fields?: string[];
  unlock_fields?: string[];
  lock_data?: boolean;
  sync_nfo?: boolean;
}

export interface NFODocumentView {
  item_id: number;
  xml: string;
  document: Record<string, unknown> | null;
}

export interface MediaRescrapeOptions {
  number?: string;
  url?: string;
  provider?: string;
  candidate_id?: string;
  providers?: string[];
  force_providers?: boolean;
  overwrite_policy?: OverwritePolicy | string;
  download_artwork?: boolean;
  write_nfo?: boolean;
  no_cache?: boolean;
}

export interface MediaRescrapeResult {
  item: MediaDetail | null;
  movie: Movie;
  traces?: ProviderTrace[];
  delivered?: string[];
  warnings?: string[];
  conflict?: boolean;
  reason?: string;
  candidates?: SearchCandidate[];
}

export interface MediaReorganizeOptions {
  mode?: OrganizeMode | string;
  target_root_dir?: string;
  dir_template?: string;
  file_template?: string;
  dry_run?: boolean;
}

export interface MediaReorganizeResult {
  item_id: number;
  mode: string;
  dry_run: boolean;
  old_dir: string;
  new_dir: string;
  new_dir_id: string;
  operations: string[];
  warnings?: string[];
}

export interface MediaProbeInfo {
  width?: number;
  height?: number;
  codec?: string;
  bitrate?: number;
  duration?: number;
}

export interface MediaProbeResult {
  item_id: number;
  probed: boolean;
  probe?: MediaProbeInfo;
  quality_tier: string;
  ltx_quality_tier: string;
  evidence?: string[];
  resolution?: string;
  codec?: string;
  bitrate?: number;
  duration?: number;
  error?: string;
}

export type ArtworkCropSource = 'fanart' | 'poster';

export interface MediaArtworkCropPayload {
  x: number;
  y: number;
  w: number;
  h: number;
  source?: ArtworkCropSource;
}

export interface ArtworkActionResult {
  item_id: number;
  delivered?: string[];
  warnings?: string[];
  cache_file?: string;
}

export interface SubtitleFileView {
  id: number;
  media_item_id: number;
  file_name: string;
  file_path: string;
  storage_file_id: string;
  size: number;
  part: number;
  lang: string;
  format?: string;
  translated?: boolean;
  strm_synced?: boolean;
}

export interface SubtitlePreview {
  file: SubtitleFileView;
  encoding: string;
  format: string;
  lines: string[];
  total_lines: number;
  truncated: boolean;
  cues: number;
  text: string;
}

export interface SubtitleSearchQuery {
  number?: string;
  title?: string;
  langs?: string[];
  providers?: string[];
  part?: number;
  year?: number;
}

export interface SubtitleSearchResult {
  Provider: string;
  ID: string;
  Title: string;
  Lang: string;
  Filename: string;
  DownloadURL: string;
  Score: number;
  Downloads: number;
  Format?: string;
  IsTranslated?: boolean;
  SourceLang?: string;
}

export interface SubtitleDownloadOptions {
  part?: number;
  overwrite_policy?: OverwritePolicy | string;
  translate_mode?: SubtitleTranslateMode;
  sync_strm?: boolean;
}

export interface SubtitleProviderInfo {
  id: string;
  name: string;
  category: string; // 'jp_primary' | 'archive' | 'custom'
  enabled: boolean;
  configured: boolean;
  requires_key: boolean;
  description: string;
}

export interface SubtitleProvidersResponse {
  online_enabled: boolean;
  translator_enabled: boolean;
  translator_provider: string;
  auto_translate: boolean;
  translate_mode: SubtitleTranslateMode;
  preferred_langs: string[];
  providers: SubtitleProviderInfo[];
}

export interface SubtitleMatchedMedia {
  id: number;
  number: string;
  title: string;
  category_id: string;
  has_subtitle: boolean;
  target_dir: string;
  year?: number;
}

export interface SubtitleStandaloneSearchResponse {
  items: SubtitleSearchResult[];
  warnings: string[];
  queried_providers: string[];
  number_variants: string[];
  matched_media: SubtitleMatchedMedia[];
}

export interface SubtitleOnlinePreview {
  filename: string;
  encoding: string;
  format: string;
  lines: string[];
  total_lines: number;
  truncated: boolean;
  cues: number;
  size: number;
}

export interface SubtitleBatchMatchRequest {
  item_ids: number[];
  providers?: string[];
  langs?: string[];
  auto_translate?: boolean;
  translate_mode?: SubtitleTranslateMode;
  overwrite_policy?: OverwritePolicy | string;
}

export interface SubtitleBatchMatchItemResult {
  item_id: number;
  number: string;
  title: string;
  status: 'ok' | 'not_found' | 'skipped' | 'failed';
  file_name?: string;
  provider?: string;
  lang?: string;
  translated?: boolean;
  strm_synced?: boolean;
  error?: string;
}

export interface SubtitleBatchMatchResponse {
  total: number;
  succeeded: number;
  failed: number;
  skipped: number;
  results: SubtitleBatchMatchItemResult[];
}

export interface SubtitleBackfillAllRequest {
  category_id?: string;
  root_id?: number;
  providers?: string[];
  langs?: string[];
  auto_translate?: boolean;
  translate_mode?: SubtitleTranslateMode;
  overwrite_policy?: OverwritePolicy | string;
  sync_strm?: boolean;
}

export interface BackfillSummary {
  total_items: number;
  items_missing_core: number;
  missing_by_kind: Record<string, number>;
}

export interface BackfillOptions {
  root_id?: number;
  category_id?: string;
  item_ids?: number[];
  kinds?: string[];
  limit?: number;
  overwrite_policy?: OverwritePolicy | string;
}

export interface BackfillProgress {
  running: boolean;
  total: number;
  done: number;
  succeeded: number;
  partial: number;
  failed: number;
  current?: string;
  started_at?: number;
  finished_at?: number;
}

export interface BackfillRunResult {
  progress: BackfillProgress;
  jobs: ScrapeJob[];
}

export interface BackfillAsyncAccepted {
  ok: boolean;
  accepted: boolean;
  progress: BackfillProgress;
}

export type BackfillRunResponse = BackfillRunResult | BackfillAsyncAccepted;

export interface MisplacedArtworkEntry {
  item_id: number;
  number: string;
  title: string;
  category_id: string;
  misplaced_dir: string;
  target_dir: string;
  target_exists: boolean;
  target_has_strm: boolean;
  files: string[];
  missing_local_poster: boolean;
  can_remove_dir: boolean;
  skip_reason?: string;
}

export interface MisplacedArtworkPreview {
  output_root: string;
  total_items_checked: number;
  misplaced_dirs: number;
  movable_files: number;
  missing_local_posters: number;
  items: MisplacedArtworkEntry[];
  warnings?: string[];
}

export interface MisplacedArtworkRepairRequest {
  root_id?: number;
  category_id?: string;
  item_ids?: number[];
  sync_missing_poster?: boolean;
  overwrite_existing?: boolean;
}

export interface MisplacedArtworkRepairResult {
  output_root: string;
  repaired_items: number;
  moved_files: number;
  skipped_files: number;
  removed_dirs: number;
  posters_synced: number;
  failed_items: number;
  warnings?: string[];
  errors?: string[];
}

export interface MediaBatchItemStatus {
  item_id: number;
  ok: boolean;
  error?: string;
}

export interface MediaBatchResult {
  total: number;
  succeeded: number;
  failed: number;
  results: MediaBatchItemStatus[];
}

export interface MediaPurgeRequest {
  confirm: boolean;
  delete_local_strm?: boolean;
  notify_emby?: boolean;
}

export interface MediaPurgeResponse {
  ok: boolean;
  item_id: number;
  target_dir: string;
  cloud_deleted_files: number;
  cloud_deleted_dirs: number;
  local_deleted_files: number;
  local_deleted_dirs: number;
  emby_notified: boolean;
  warnings?: string[];
}

export interface MediaBatchPurgeRequest {
  item_ids: number[];
  confirm: boolean;
  delete_local_strm?: boolean;
  notify_emby?: boolean;
}

export interface MediaBatchPurgeItemResult {
  item_id: number;
  ok: boolean;
  target_dir?: string;
  cloud_deleted_files?: number;
  local_deleted_files?: number;
  emby_notified?: boolean;
  error?: string;
  warnings?: string[];
}

export interface MediaBatchPurgeResponse {
  ok: boolean;
  total: number;
  succeeded: number;
  failed: number;
  cloud_deleted_files: number;
  local_deleted_files: number;
  items: MediaBatchPurgeItemResult[];
}

export interface ScrapeJob {
  id: number;
  job_key: string;
  media_item_id: number;
  source_key: string;
  number: string;
  item_title?: string;
  target_dir?: string;
  category_id: string;
  status: 'pending' | 'running' | 'done' | 'partial_assets' | 'failed' | 'needs_review' | string;
  step: string;
  failed_step: string;
  attempts: number;
  max_attempts: number;
  error_msg: string;
  traces_json: string;
  result_json: string;
  created_at: number;
  updated_at: number;
  finished_at: number;
}

export interface OrganizePlanRecord {
  id: number;
  run_id: number;
  source_key: string;
  root_id: number;
  category_id: string;
  organize_mode: OrganizeMode | string;
  status: 'planned' | 'approved' | 'applied' | 'skipped' | 'failed' | string;
  source_path: string;
  target_dir: string;
  plan_json: string;
  created_at: number;
  updated_at: number;
}

export interface ActorView {
  id: number;
  name: string;
  normalized_name: string;
  aliases: string[];
  avatar_url: string;
  avatar_cache: string;
  bio: string;
  emby_person_id: string;
  emby_sync_status: string;
  emby_synced_at: number;
  media_count?: number;
  is_male_candidate?: boolean;
  created_at: number;
  updated_at: number;
  tmdb_id: string;
  photos: string[];
}

export interface ActorBatchDeleteResult {
  deleted: number;
  blacklisted?: number;
  affected_movies: number;
  nfo_synced?: number;
  nfo_warnings?: string[];
}

export interface LinkedMovie {
  id: number;
  number: string;
  title: string;
  release_date?: string;
  year?: number;
}

export interface ActorDetail extends ActorView {
  movies: LinkedMovie[];
}

export interface ActorInput {
  id?: number;
  name: string;
  aliases?: string[];
  avatar_url?: string;
  bio?: string;
  tmdb_id?: string;
  photos?: string[];
}

export interface ActorConflict {
  key: string;
  reason: string;
  actors: ActorView[];
}

export interface MergePreview {
  target_id: number;
  source_ids: number[];
  target_name: string;
  merged_aliases: string[];
  avatar_url: string;
  avatar_cache: string;
  bio: string;
  tmdb_id: string;
  photos: string[];
  affected_movies: LinkedMovie[];
  affected_count: number;
}

export interface ActorSyncResult {
  media_scanned: number;
  media_updated: number;
  links_synced: number;
  actors_total: number;
}

export interface EmbyBackfillOptions {
  only_missing?: boolean;
  limit?: number;
  push_to_emby?: boolean;
}

export interface EmbySyncStatus {
  running: boolean;
  total: number;
  done: number;
  synced: number;
  not_found: number;
  failed: number;
  errors: string[];
  started_at: number;
  finished_at: number;
  current: string;
}

export type ActorAvatarProvider = 'gfriends' | 'avbase' | 'javbus';

export interface ActorAvatarScrapeOptions {
  only_missing?: boolean;
  push_to_emby?: boolean;
  limit?: number;
  providers?: ActorAvatarProvider[];
  actor_ids?: number[];
}

export interface ActorAvatarScrapeStatus {
  running: boolean;
  total: number;
  done: number;
  scraped: number;
  emby_pushed?: number;
  not_found: number;
  failed: number;
  errors: string[];
  started_at: number;
  finished_at: number;
  current: string;
  providers?: string[];
}

export interface ActorAvatarScrapeResult {
  ok: boolean;
  matched: boolean;
  emby_pushed?: boolean;
  provider?: string;
  avatar_url?: string;
  message?: string;
  actor?: ActorDetail;
}

export interface ActorSingleEmbySyncResult {
  ok: boolean;
  status: 'synced' | 'not_found' | 'failed' | string;
  pushed: boolean;
  message: string;
  actor: ActorView;
}

export interface EmbyRefreshResponse {
  ok: boolean;
  message?: string;
  item_id?: string;
}

export interface EmbyItemFlagResponse {
  ok: boolean;
  item_id: string;
  played?: boolean;
  favorite?: boolean;
}

export interface EmbyDeleteItemRequest {
  clean_kurakeep?: boolean;
  delete_cloud_source?: boolean;
}

export interface EmbyDeleteItemResponse {
  ok: boolean;
  item_id: string;
  emby_deleted: boolean;
  emby_refresh_triggered?: boolean;
  strm_deleted?: number;
  kurakeep_cleaned: number;
  cloud_deleted: boolean;
  warnings?: string[];
}

export type DeadlinkScanScope = 'batch' | 'unchecked' | 'all';

export interface ReplacementRecord {
  id: number;
  media_item_id: number;
  number: string;
  old_path: string;
  old_file_id: string;
  old_size: number;
  old_quality: string;
  new_path: string;
  new_file_id: string;
  new_size: number;
  new_quality: string;
  recycle_path: string;
  reason: string;
  status: 'replaced' | 'restored' | 'purged' | string;
  expires_at: number;
  restored_at: number;
  created_at: number;
}

export interface ReplacementVideoFile {
  path: string;
  file_id?: string;
  size: number;
  quality?: string;
  has_subtitle: boolean;
  part: number;
}

export interface ReplacementVersion {
  number: string;
  product_id?: string;
  dir: string;
  files: ReplacementVideoFile[];
  assets?: string[];
  asset_ids?: Record<string, string>;
  strm_path?: string;
}

export interface ReplacementScore {
  quality: string;
  rank: number;
  has_subtitle: boolean;
  size: number;
  parts: number[];
}

export interface ReplacementStep {
  action: 'recycle' | 'install' | 'keep' | string;
  kind: 'video' | 'asset' | string;
  name: string;
  from_path: string;
  file_id: string;
  to_dir?: string;
  note?: string;
}

export interface ReplacementPlan {
  storage_scope: string;
  media_item_id: number;
  target_dir: string;
  library_root?: string;
  decision: 'replace' | 'keep' | 'reject' | string;
  reasons: string[];
  steps: ReplacementStep[];
  warnings: string[];
  existing: ReplacementVersion;
  incoming: ReplacementVersion;
  number: string;
  forced: boolean;
  existing_score: ReplacementScore;
  incoming_score: ReplacementScore;
  recycle_root: string;
  strm_original?: string;
}

export interface ReplacementPreviewPayload {
  media_item_id?: number;
  existing?: ReplacementVersion;
  incoming: ReplacementVersion;
  force?: boolean;
  strm_originals?: Record<string, string>;
  library_root?: string;
}

export interface ReplacementExecutePayload {
  plan?: ReplacementPlan;
  media_item_id?: number;
  existing?: ReplacementVersion;
  incoming?: ReplacementVersion;
  force?: boolean;
  library_root?: string;
}

export interface ReplacementMoveEntry {
  kind: string;
  action: string;
  name: string;
  orig_path: string;
  orig_dir: string;
  orig_file_id: string;
  dest_path: string;
  dest_dir: string;
  dest_dir_id?: string;
  moved_id: string;
}

export interface ReplacementExecuteResult {
  media_synced: boolean;
  media_sync_error?: string;
  record_id: number;
  decision: string;
  recycle_dir?: string;
  moves?: ReplacementMoveEntry[];
  record?: ReplacementRecord;
}

export interface ReplacementRestoreResult {
  media_synced: boolean;
  media_sync_error?: string;
  record_id: number;
  restored_moves: ReplacementMoveEntry[];
  moved_aside_to_recycle?: ReplacementMoveEntry[];
  status: string;
}

export interface APIKeyInfo {
  id: number;
  name: string;
  token_prefix: string;
  token_masked: string;
  scopes: string[];
  allowed_dirs: string[];
  rate_limit_rpm: number;
  enabled: boolean;
  last_used_at: number;
  expires_at: number;
  revoked_at: number;
  created_at: number;
  updated_at: number;
}

export interface CreatedAPIKey extends APIKeyInfo {
  token: string;
}

/* ==================== 原生 STRM 与 115 扫码登录接口类型 ==================== */

export interface StrmCacheStats {
  hits: number;
  misses: number;
  size: number;
}

export interface StrmLastSyncSummary {
  source: 'index' | 'storage' | string;
  finished_at: number;
  created: number;
  updated: number;
  unchanged: number;
  removed: number;
  collisions: number;
  errors: number;
  duration_ms: number;
  incomplete?: boolean;
  error?: string;
}

export interface StrmPlayTrace {
  ts: number;
  method: string;
  backend: string;
  filename: string;
  mode: string;
  fallback_reason?: string;
  cached: boolean;
  resolve_ms: number;
  ttfb_ms?: number;
  total_ms: number;
  status: number;
  target_host?: string;
  ua?: string;
  error?: string;
}

export interface StrmPlayMetricsSummary {
  total_requests: number;
  cache_hits: number;
  proxy_fallbacks: number;
  avg_resolve_ms: number;
  avg_ttfb_ms: number;
}

export interface StrmStatusResponse {
  enabled: boolean;
  output_root: string;
  output_root_writable: boolean;
  output_root_error: string;
  strm_file_count: number;
  layout_mode: StrmLayoutMode;
  content_mode: StrmContentMode;
  playback_mode: StrmPlaybackMode;
  sign_secret_set: boolean;
  cache_stats: StrmCacheStats;
  last_sync: StrmLastSyncSummary | null;
  recent_plays?: StrmPlayTrace[];
  play_metrics?: StrmPlayMetricsSummary;
}

export interface StrmPreviewRequest {
  cloud_path?: string;
  cloud_target_dir?: string;
  rel_dir?: string;
  file_name?: string;
  category_id?: string;
  backend?: BackendType | string;
  pick_code?: string;
  file_id?: string;
  strm_override?: StrmConfigPatch;
}

export interface StrmPreviewResponse {
  output_root: string;
  rel_dir: string;
  local_dir: string;
  strm_file_name: string;
  local_strm_path: string;
  strm_content: string;
  warnings: string[];
}

export interface StrmSyncRequest {
  source?: 'index' | 'storage';
  dry_run?: boolean;
  clean_orphans?: boolean;
  target_dir?: string;
  category_id?: string;
  extra_dir_id?: string;
}

export interface StrmSyncStats {
  total_videos: number;
  created: number;
  updated: number;
  unchanged: number;
  skipped_collisions: number;
  subtitles_created: number;
  subtitles_updated: number;
  subtitles_unchanged: number;
  subtitles_skipped: number;
  orphans_removed: number;
  empty_dirs_removed: number;
  errors: number;
}

export interface StrmCollisionCandidate {
  CategoryID?: string;
  CloudTargetDir?: string;
  RelDir?: string;
  CloudFilePath?: string;
  FileID?: string;
  PickCode?: string;
  FileName: string;
  Size: number;
  Mtime: number;
  Backend?: string;
  LocalDir?: string;
  TargetStrmPath?: string;
}

export interface StrmCollisionSkip {
  TargetStrmPath: string;
  Winner: StrmCollisionCandidate;
  Skipped: StrmCollisionCandidate;
  Reason: string;
}

export interface StrmSyncResult {
  output_root: string;
  dry_run: boolean;
  incomplete: boolean;
  stats: StrmSyncStats;
  collisions?: StrmCollisionSkip[];
  warnings?: string[];
}

export interface StrmSyncProgress {
  phase: string;
  current: number;
  total: number;
  target?: string;
  message?: string;
}

export interface StrmTestPlayRequest {
  backend?: BackendType | string;
  file_id?: string;
  pick_code?: string;
  cloud_path?: string;
  user_agent?: string;
}

export interface StrmTestPlayResponse {
  ok: boolean;
  backend: string;
  target_host?: string;
  cached?: boolean;
  expires_at?: number;
  elapsed_ms?: number;
  playback_mode?: StrmPlaybackMode | string;
  error?: string;
}

export interface StrmRotateSecretResponse {
  ok: boolean;
  strm: PublicStrmConfig;
  message: string;
}

export type StrmFileKind = 'dir' | 'strm' | 'subtitle' | 'nfo' | 'image' | 'other';

export interface StrmFileEntry {
  name: string;
  rel_path: string;
  is_dir: boolean;
  kind: StrmFileKind | string;
  size: number;
  mtime: number;
  child_count?: number;
}

export interface StrmFilesStats {
  total_files: number;
  strm_count: number;
  subtitle_count: number;
  nfo_count: number;
  image_count: number;
  dir_count: number;
  total_bytes: number;
}

export interface StrmFilesListResponse {
  enabled: boolean;
  output_root: string;
  exists: boolean;
  writable: boolean;
  current_path: string;
  parent_path: string;
  search_mode: boolean;
  truncated: boolean;
  stats: StrmFilesStats;
  items: StrmFileEntry[];
}

export interface StrmFileContentResponse {
  rel_path: string;
  name: string;
  kind: StrmFileKind | string;
  size: number;
  mtime: number;
  content: string;
  target?: string;
  target_kind?: 'kurakeep_302' | 'http_url' | 'local_path' | string;
  backend?: string;
  ref?: string;
}

export interface StrmFileWriteResponse {
  ok: boolean;
  rel_path: string;
  size: number;
  mtime: number;
  target?: string;
  target_kind?: string;
}

export interface StrmFileRenameResponse {
  ok: boolean;
  old_path: string;
  new_path: string;
  renamed_companions?: string[];
}

export interface StrmFilesDeleteResponse {
  ok: boolean;
  deleted_count: number;
  deleted_paths: string[];
  companion_deleted?: number;
  pruned_dirs?: string[];
  warnings?: string[];
}

export interface StrmPruneEmptyDirsResponse {
  ok: boolean;
  pruned_count: number;
  pruned_dirs: string[];
}

export type P115QRApp =
  | 'tv'
  | 'apple_tv'
  | 'alipaymini'
  | 'wechatmini'
  | 'harmony'
  | 'qharmony'
  | 'os_harmony'
  | 'os_linux'
  | 'os_windows'
  | 'os_mac'
  | 'qandroid'
  | 'qios'
  | 'qipad'
  | 'web'
  | 'android'
  | 'ios'
  | 'ipad'
  | '115android'
  | '115ios'
  | '115ipad';

export interface P115QRStartResponse {
  session_id: string;
  app: P115QRApp | string;
  qr_png_base64: string;
  expires_at: number;
}

export interface P115QRPollRequest {
  session_id: string;
  auto_save?: boolean;
  switch_backend?: boolean;
}

export interface P115QRPollResponse {
  status: 'pending' | 'confirmed' | 'cancelled' | 'expired';
  user_id?: number;
  user_name?: string;
  is_vip?: boolean;
  account_scope?: string;
  saved: boolean;
  cookies_115_set: boolean;
}
