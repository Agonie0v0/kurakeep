import type { AppearanceProfile, SharedAppearance } from './theme-presets';
import type {
  APIKeyInfo,
  ActorAvatarProvider,
  ActorAvatarScrapeOptions,
  ActorAvatarScrapeResult,
  ActorAvatarScrapeStatus,
  ActorBatchDeleteResult,
  ActorConflict,
  ActorDetail,
  ActorInput,
  ActorSingleEmbySyncResult,
  ActorSyncResult,
  ActorView,
  ArchiveExtractCapabilities,
  ArchiveExtractInspectPayload,
  ArchiveExtractInspectResponse,
  ArchiveExtractStartPayload,
  AppConfigPatch,
  ArticleConfig,
  ArticleRule,
  ArtworkActionResult,
  AuthMeResponse,
  BackfillAsyncAccepted,
  BackfillOptions,
  BackfillProgress,
  BackfillRunResponse,
  BackfillSummary,
  BackendType,
  BackupItem,
  BackupRestoreResponse,
  BackupsListResponse,
  BgTaskKind,
  BgTaskSnapshot,
  BlockSourceResponse,
  CategoryConfig,
  ConfigImportResponse,
  CreatedAPIKey,
  DashboardResponse,
  PanelResponse,
  DeadlinkScanScope,
  DeadlinksListResponse,
  DeadlinksScanResponse,
  DiagnosticsResponse,
  DirCreateResponse,
  DirListResponse,
  DuplicateGroup,
  DuplicateResolveResponse,
  EmbyBackfillOptions,
  EmbyBrowseMode,
  EmbyBrowseResponse,
  EmbyDeleteItemRequest,
  EmbyDeleteItemResponse,
  EmbyGenresResponse,
  EmbyHomeResponse,
  EmbyItemDetailResponse,
  EmbyItemFlagResponse,
  EmbyRefreshResponse,
  EmbyStatusResponse,
  EmbySyncStatus,
  EmbyTestResponse,
  EmbyVerifyResponse,
  ExplorerCopyPayload,
  ExplorerCopyResponse,
  ExplorerDetailResponse,
  ExplorerDownloadUrlResponse,
  ExplorerListResponse,
  ExplorerMovePayload,
  ExplorerMoveResponse,
  ExplorerOpResponse,
  ExplorerRootsResponse,
  ExplorerSearchResponse,
  ExplorerShareLinkPayload,
  ExplorerUploadResponse,
  HistoryItem,
  HistoryQueryResponse,
  InboxChildrenResponse,
  InboxDismissResponse,
  InboxOrganizeResponse,
  InboxPrepareResponse,
  InboxResponse,
  InboxTargetItem,
  LearnCandidate,
  LibrarySummary,
  LocalDirCreateResponse,
  LocalDirListResponse,
  LogEntry,
  MediaArtworkCropPayload,
  MediaBatchPurgeRequest,
  MediaBatchPurgeResponse,
  MediaBatchResult,
  MediaDetail,
  MediaFolderItemIDsResponse,
  MediaFolderPurgeRequest,
  MediaFolderPurgeResponse,
  MediaFolderSummary,
  MediaFolderTreeResponse,
  MediaItemMetaUpdate,
  MediaItemsQuery,
  MediaItemsResponse,
  MediaProbeResult,
  MediaPurgeRequest,
  MediaPurgeResponse,
  MediaReorganizeOptions,
  MediaReorganizeResult,
  MediaRescrapeOptions,
  MediaRescrapeResult,
  MediaRoot,
  MediaRootInput,
  MediaScanResult,
  MergePreview,
  MisplacedArtworkPreview,
  MisplacedArtworkRepairRequest,
  MisplacedArtworkRepairResult,
  NFODocumentView,
  NotifyConfigPatch,
  NotifyTestResponse,
  OfflineListResponse,
  OfflineRetryPayload,
  OfflineSubmitResponse,
  OrganizePlanRecord,
  P115QRApp,
  P115QRPollRequest,
  P115QRPollResponse,
  P115QRStartResponse,
  PublicAppConfig,
  ReplacementExecutePayload,
  ReplacementExecuteResult,
  ReplacementPlan,
  ReplacementPreviewPayload,
  ReplacementRecord,
  ReplacementRestoreResult,
  ReviewItem,
  RewashExecuteItem,
  RewashExecuteResponse,
  RewashPreviewResponse,
  RouteMode,
  RunActionRecord,
  RunRecord,
  RunRollbackResponse,
  SandboxReplayResponse,
  SandboxResultItem,
  ScrapeJob,
  ScraperConfigPatch,
  ScraperMovieResponse,
  ScraperPluginTestPayload,
  ScraperPluginTestResponse,
  ScraperProvidersResponse,
  ScraperSearchPayload,
  ScraperSearchResponse,
  ScraperTestResponse,
  ScraperURLPayload,
  ScraperURLResponse,
  StorageTestResponse,
  StrmFileContentResponse,
  StrmFileRenameResponse,
  StrmFileWriteResponse,
  StrmFilesDeleteResponse,
  StrmFilesListResponse,
  StrmPreviewRequest,
  StrmPreviewResponse,
  StrmPruneEmptyDirsResponse,
  StrmRotateSecretResponse,
  StrmStatusResponse,
  StrmSyncRequest,
  StrmSyncResult,
  StrmTestPlayRequest,
  StrmTestPlayResponse,
  SubtitleBackfillAllRequest,
  SubtitleBatchMatchRequest,
  SubtitleBatchMatchResponse,
  SubtitleDownloadOptions,
  SubtitleFileView,
  SubtitleOnlinePreview,
  SubtitlePreview,
  SubtitleProvidersResponse,
  SubtitleSearchQuery,
  SubtitleSearchResult,
  SubtitleStandaloneSearchResponse,
  SubtitleTranslateMode,
  SystemStatus,
  SystemVersionInfo,
  TPDBConfigPatch,
  TPDBTestResponse,
  TitleAlias,
  TranslatorConfigPatch,
  TranslatorTestResponse,
  UpdateCheckResponse,
  UpdateState,
  WordsConfig,
} from '../types/api';

export interface ArticleDirectory extends ArticleRule {
  reason: string;
  matched_rule_index?: number;
}

export interface NFODeliveryResult {
  saved_to_db: boolean;
  written_targets?: string[];
  warnings?: string[];
  status: 'synced' | 'partial' | 'cached_only' | 'failed' | string;
  retryable: boolean;
}

export interface MediaDetailWithDelivery extends MediaDetail {
  nfo_delivery?: NFODeliveryResult;
}

export interface MediaRootDeletePreview {
  root_id: number;
  root_name: string;
  backend: string;
  confirm_storage_scope: string;
  confirm_root_path: string;
  confirm_manifest_version: string;
  item_count: number;
  tracked_file_count: number;
  candidate_dir_count: number;
  ops_needed: number;
  max_ops_per_run: number;
  exceeds_budget: boolean;
}

export interface MediaRootDeleteOptions {
  delete_index_items?: boolean;
  delete_files?: boolean;
  confirm?: boolean;
  confirm_storage_scope?: string;
  confirm_root_path?: string;
  confirm_manifest_version?: string;
}

export interface MediaReorganizeResultWithRoot extends MediaReorganizeResult {
  new_root_id?: number;
}

export class ApiError extends Error {
  status: number;
  data?: unknown;
  constructor(status: number, message: string, data?: unknown) {
    super(message);
    this.status = status;
    this.data = data;
  }
}

let onUnauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null) {
  onUnauthorizedHandler = handler;
}

const WRITE_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

async function request<T>(
  path: string,
  init: RequestInit = {},
  options: { skipUnauthorized?: boolean; timeoutMs?: number } = {},
): Promise<T> {
  const method = (init.method ?? 'GET').toUpperCase();
  const headers = new Headers(init.headers);
  if (WRITE_METHODS.has(method) && !headers.has('X-Requested-With')) {
    headers.set('X-Requested-With', 'KuraKeep');
  }
  if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const timeoutMs = options.timeoutMs;
  const hasTimeout = typeof timeoutMs === 'number' && timeoutMs > 0;
  let controller: AbortController | null = null;
  let timerId: number | undefined;
  let timedOut = false;
  const externalSignal = init.signal;
  const onExternalAbort = () => {
    controller?.abort(externalSignal?.reason);
  };

  if (hasTimeout) {
    controller = new AbortController();
    if (externalSignal) {
      if (externalSignal.aborted) {
        controller.abort(externalSignal.reason);
      } else {
        externalSignal.addEventListener('abort', onExternalAbort, { once: true });
      }
    }
    timerId = window.setTimeout(() => {
      timedOut = true;
      controller?.abort();
    }, timeoutMs);
  }

  let res: Response;
  let text: string;
  try {
    res = await fetch(path, {
      credentials: 'include',
      ...init,
      ...(controller ? { signal: controller.signal } : {}),
      headers,
    });
    if (res.status === 401 && !options.skipUnauthorized) {
      onUnauthorizedHandler?.();
    }
    text = await res.text();
  } catch (err) {
    if (timedOut) {
      throw new ApiError(408, '请求超时，请稍后重试');
    }
    throw err;
  } finally {
    if (timerId !== undefined) {
      window.clearTimeout(timerId);
    }
    if (hasTimeout && externalSignal) {
      externalSignal.removeEventListener('abort', onExternalAbort);
    }
  }
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = text;
    }
  }

  if (!res.ok) {
    const errObj =
      parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : null;
    const msg =
      (typeof errObj?.error === 'string' && errObj.error) ||
      (typeof errObj?.message === 'string' && errObj.message) ||
      (typeof parsed === 'string' && parsed) ||
      `HTTP ${res.status}`;
    throw new ApiError(res.status, msg, parsed);
  }

  return parsed as T;
}

function extractDownloadFilename(res: Response, fallback: string): string {
  const headerName = res.headers.get('X-Subtitle-Filename')?.trim();
  if (headerName) {
    try {
      return decodeURIComponent(headerName);
    } catch {
      return headerName;
    }
  }
  const cd = res.headers.get('Content-Disposition') || '';
  const utf8Match = cd.match(/filename\*\s*=\s*UTF-8''([^;\r\n]+)/i);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim().replace(/^"|"$/g, ''));
    } catch {
      return utf8Match[1].trim().replace(/^"|"$/g, '');
    }
  }
  const quotedMatch = cd.match(/filename\s*=\s*"([^"]+)"/i);
  if (quotedMatch?.[1]) {
    return quotedMatch[1].trim();
  }
  const plainMatch = cd.match(/filename\s*=\s*([^;\r\n]+)/i);
  if (plainMatch?.[1]) {
    return plainMatch[1].trim().replace(/^"|"$/g, '');
  }
  return fallback || 'subtitle.srt';
}

function triggerBrowserBlobDownload(blob: Blob, filename: string): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined') return;
  const objectUrl = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = objectUrl;
  link.download = filename;
  link.rel = 'noopener';
  link.style.display = 'none';
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  window.setTimeout(() => URL.revokeObjectURL(objectUrl), 1500);
}

export const api = {
  // Auth
  authMe: () =>
    request<AuthMeResponse>(
      '/api/auth/me',
      {},
      { skipUnauthorized: true, timeoutMs: 10_000 },
    ),
  login: (username: string, password: string) =>
    request<{ ok: boolean; username?: string }>(
      '/api/auth/login',
      { method: 'POST', body: JSON.stringify({ username, password }) },
      { skipUnauthorized: true },
    ),
  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  changePassword: (
    old_password: string,
    new_password?: string,
    username?: string,
  ) => {
    const payload: {
      old_password: string;
      new_password?: string;
      username?: string;
    } = { old_password };
    if (new_password !== undefined && new_password !== '') {
      payload.new_password = new_password;
    }
    if (username !== undefined && username.trim() !== '') {
      payload.username = username.trim();
    }
    return request<{
      ok: boolean;
      username?: string;
      default_password?: boolean;
      default_credentials?: boolean;
    }>('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  // Dashboard & Status
  getStatus: (signal?: AbortSignal) => request<SystemStatus>('/api/status', { signal }, { timeoutMs: 8_000 }),
  getDashboard: () => request<DashboardResponse>('/api/dashboard'),
  getPanel: (signal?: AbortSignal) => request<PanelResponse>('/api/panel', { signal }),
  setSetupWizardState: (dismissed: boolean) =>
    request<{ setup_dismissed: boolean }>('/api/setup/state', {
      method: 'POST',
      body: JSON.stringify({ dismissed }),
    }),

  // Run & Logs
  triggerRun: (dry_run?: boolean) =>
    request<{ ok: boolean; run_id: number }>('/api/run', {
      method: 'POST',
      body: JSON.stringify(dry_run === undefined ? {} : { dry_run }),
    }),
  cancelRun: () => request<{ ok: boolean }>('/api/run/cancel', { method: 'POST' }),
  getRuns: (limit = 30) => request<{ items: RunRecord[] }>(`/api/runs?limit=${limit}`),
  getLogs: (params: {
    limit?: number;
    level?: string;
    module?: string;
    q?: string;
    run_id?: number;
    before_id?: number;
  } = {}) => {
    const sp = new URLSearchParams();
    sp.set('limit', String(params.limit ?? 500));
    if (params.level) sp.set('level', params.level);
    if (params.module) sp.set('module', params.module);
    if (params.q) sp.set('q', params.q);
    if (params.run_id !== undefined && params.run_id > 0) {
      sp.set('run_id', String(params.run_id));
    }
    if (params.before_id !== undefined && params.before_id > 0) {
      sp.set('before_id', String(params.before_id));
    }
    return request<{ items: LogEntry[] }>(`/api/logs?${sp.toString()}`);
  },

  // On-demand Inbox
  listInbox: (
    opts?:
      | string
      | { route?: string; cacheOnly?: boolean; preferCache?: boolean; refresh?: boolean },
  ) => {
    const params = new URLSearchParams();
    if (typeof opts === 'string') {
      const clean = opts.trim();
      if (clean) params.set('route', clean);
    } else if (opts) {
      const clean = opts.route?.trim();
      if (clean) params.set('route', clean);
      if (opts.cacheOnly) params.set('cache_only', '1');
      if (opts.preferCache) params.set('prefer_cache', '1');
      if (opts.refresh) params.set('refresh', '1');
    }
    const qs = params.toString();
    return request<InboxResponse>(qs ? `/api/inbox?${qs}` : '/api/inbox');
  },
  listInboxChildren: (ref: string, refresh = false) => {
    const params = new URLSearchParams({ ref });
    if (refresh) params.set('refresh', '1');
    return request<InboxChildrenResponse>(`/api/inbox/children?${params.toString()}`);
  },
  prepareInbox: (items: InboxTargetItem[], scrape = true) =>
    request<InboxPrepareResponse>('/api/inbox/prepare', {
      method: 'POST',
      body: JSON.stringify({ items, scrape }),
    }),
  organizeInbox: (items: InboxTargetItem[], dryRun: boolean, scrape = true) =>
    request<InboxOrganizeResponse>('/api/inbox/organize', {
      method: 'POST',
      body: JSON.stringify({ items, dry_run: dryRun, scrape }),
    }),
  startOrganizeInbox: (items: InboxTargetItem[], dryRun: boolean, scrape = true) =>
    request<BgTaskSnapshot>('/api/inbox/organize/start', {
      method: 'POST',
      body: JSON.stringify({ items, dry_run: dryRun, scrape }),
    }),
  dismissInbox: (items: InboxTargetItem[]) =>
    request<InboxDismissResponse>('/api/inbox/dismiss', {
      method: 'POST',
      body: JSON.stringify({ items }),
    }),

  // Review / Workbench
  listReview: (status = 'pending', limit?: number) =>
    request<{ items: ReviewItem[] }>(
      `/api/review?status=${encodeURIComponent(status)}${limit ? `&limit=${limit}` : ''}`,
    ),
  scanReview: () =>
    request<{ ok: boolean; scanned: number; pruned?: number; items: ReviewItem[] }>('/api/review/scan', {
      method: 'POST',
    }),
  startBatchAssignReview: (ids: number[], type: string, title?: string) =>
    request<BgTaskSnapshot>('/api/review/batch-assign/start', {
      method: 'POST',
      body: JSON.stringify({ ids, type, ...(title !== undefined ? { title } : {}) }),
    }),
  startBatchReplanReview: (ids: number[]) =>
    request<BgTaskSnapshot>('/api/review/batch-assign/start', {
      method: 'POST',
      body: JSON.stringify({ ids, replan: true }),
    }),
  rescrapeReview: async (
    id: number,
    payload: {
      plan_id?: number;
      number?: string;
      title?: string;
      type?: string;
      provider?: string;
      movie_id?: string;
      url?: string;
      providers?: string[];
      locked_fields?: string[];
      target_dir?: string;
      target_dir_mode?: 'direct' | 'nested' | '';
    },
  ): Promise<ReviewItem> => {
    const res = await request<ReviewItem | { item: ReviewItem }>(
      `/api/review/${id}/rescrape`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    );
    if (res && typeof res === 'object' && 'item' in res && res.item) {
      return res.item;
    }
    return res as ReviewItem;
  },
  blockReviewSource: (id: number, source?: string) =>
    request<BlockSourceResponse>(`/api/review/${id}/block-source`, {
      method: 'POST',
      body: JSON.stringify(source ? { source } : {}),
    }),
  approveReview: (id: number, dry_run: boolean, plan_id: number) =>
    request<{ ok: boolean; record: HistoryItem }>(`/api/review/${id}/approve`, {
      method: 'POST',
      body: JSON.stringify({ dry_run, plan_id }),
    }),
  dismissReview: (id: number) =>
    request<{ ok: boolean }>(`/api/review/${id}/dismiss`, { method: 'POST' }),
  restoreReview: (id: number) =>
    request<{ ok: boolean }>(`/api/review/${id}/restore`, { method: 'POST' }),
  approveReviewBatch: (ids: number[], dry_run: boolean, plan_ids: Record<number, number>) =>
    request<{ ok: boolean; approved: number; failed: number; errors: string[] }>(
      '/api/review/approve-batch',
      {
        method: 'POST',
        body: JSON.stringify({ ids, dry_run, plan_ids }),
      },
    ),
  startApproveReviewBatch: (ids: number[], dry_run: boolean, plan_ids: Record<number, number>) =>
    request<BgTaskSnapshot>('/api/review/approve-batch/start', {
      method: 'POST',
      body: JSON.stringify({ ids, dry_run, plan_ids }),
    }),

  // Sandbox & Replay
  testSandbox: (payload: {
    inputs: string[];
    route_mode: RouteMode;
    live_scrape: boolean;
  }) =>
    request<{ results: SandboxResultItem[] }>('/api/sandbox/test', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  replaySandbox: (payload: { limit?: number; words?: Partial<WordsConfig> }) =>
    request<SandboxReplayResponse>('/api/sandbox/replay', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Learn Candidates & Title Aliases
  listLearnCandidates: (status = 'pending', minHits?: number) => {
    const sp = new URLSearchParams();
    sp.set('status', status);
    if (minHits !== undefined && minHits > 0) {
      sp.set('min_hits', String(minHits));
    }
    return request<{ items: LearnCandidate[] }>(
      `/api/learn/candidates?${sp.toString()}`,
    );
  },
  acceptLearnCandidate: (id: number) =>
    request<{ ok: boolean }>(`/api/learn/candidates/${id}/accept`, {
      method: 'POST',
    }),
  rejectLearnCandidate: (id: number) =>
    request<{ ok: boolean }>(`/api/learn/candidates/${id}/reject`, {
      method: 'POST',
    }),
  listAliases: () => request<{ items: TitleAlias[] }>('/api/aliases'),
  createAlias: (pattern: string, canonical: string) =>
    request<{ item: TitleAlias }>('/api/aliases', {
      method: 'POST',
      body: JSON.stringify({ pattern, canonical }),
    }),
  deleteAlias: (id: number) =>
    request<{ ok: boolean }>(`/api/aliases/${id}`, { method: 'DELETE' }),

  // Governance: Duplicates, Rewash, Deadlinks, Emby
  scanDuplicates: () =>
    request<{ ok: boolean; groups: number }>('/api/duplicates/scan', {
      method: 'POST',
    }),
  listDuplicates: (status = 'pending') =>
    request<{ items: DuplicateGroup[] }>(
      `/api/duplicates?status=${encodeURIComponent(status)}`,
    ),
  resolveDuplicate: (
    id: number,
    payload: { action: 'keep_selected' | 'keep_all'; keep_ids?: number[] },
  ) =>
    request<DuplicateResolveResponse>(`/api/duplicates/${id}/resolve`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  previewRewash: (dir_ref?: string) =>
    request<RewashPreviewResponse>('/api/library/rewash/preview', {
      method: 'POST',
      body: JSON.stringify(dir_ref ? { dir_ref } : {}),
    }),
  executeRewash: (payload: { dir_ref?: string; items: RewashExecuteItem[] }) =>
    request<RewashExecuteResponse>('/api/library/rewash/execute', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  startRewash: (payload: { dir_ref?: string; items: RewashExecuteItem[] }) =>
    request<BgTaskSnapshot>('/api/library/rewash/start', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listDeadlinks: () => request<DeadlinksListResponse>('/api/deadlinks'),
  scanDeadlinks: (limit?: number, scope?: DeadlinkScanScope) =>
    request<DeadlinksScanResponse>('/api/deadlinks/scan', {
      method: 'POST',
      body: JSON.stringify({
        ...(limit !== undefined ? { limit } : {}),
        ...(scope ? { scope } : {}),
      }),
    }),
  startDeadlinksScan: (limit?: number, scope?: DeadlinkScanScope) =>
    request<BgTaskSnapshot>('/api/deadlinks/scan/start', {
      method: 'POST',
      body: JSON.stringify({
        ...(limit !== undefined ? { limit } : {}),
        ...(scope ? { scope } : {}),
      }),
    }),
  cleanDeadlink: (id: number) =>
    request<{ ok: boolean }>(`/api/deadlinks/${id}/clean`, { method: 'POST' }),
  testEmby: (
    override?: Partial<{ enabled: boolean; base_url: string; api_key: string }>,
  ) =>
    request<EmbyTestResponse>('/api/test/emby', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),
  getEmbyStatus: () => request<EmbyStatusResponse>('/api/emby/status'),
  verifyEmby: (payload: { history_ids?: number[]; refresh?: boolean } = {}) =>
    request<EmbyVerifyResponse>('/api/emby/verify', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Run Actions & Rollback
  listRunActions: (id: number) =>
    request<{ items: RunActionRecord[] }>(`/api/runs/${id}/actions`),
  rollbackRun: (id: number) =>
    request<RunRollbackResponse>(`/api/runs/${id}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ confirm: true }),
    }),
  startRollbackRun: (id: number) =>
    request<BgTaskSnapshot>(`/api/runs/${id}/rollback/start`, {
      method: 'POST',
      body: JSON.stringify({ confirm: true }),
    }),

  // Unified Background Tasks (status / cancel / dismiss)
  getBgTaskStatus: (kind: BgTaskKind | string) =>
    request<BgTaskSnapshot>(`/api/tasks/bg?kind=${encodeURIComponent(kind)}`),
  listBgTasks: () => request<{ items: BgTaskSnapshot[] }>('/api/tasks/bg'),
  cancelBgTask: (kind: BgTaskKind | string) =>
    request<{ ok: boolean; cancelled?: boolean; task?: BgTaskSnapshot }>(
      `/api/tasks/bg/${encodeURIComponent(kind)}/cancel`,
      { method: 'POST' },
    ),
  dismissBgTask: (kind: BgTaskKind | string) =>
    request<{ ok: boolean }>(`/api/tasks/bg/${encodeURIComponent(kind)}`, {
      method: 'DELETE',
    }),

  // System Backups & Config Migration
  listBackups: () => request<BackupsListResponse>('/api/system/backups'),
  createBackup: () =>
    request<{ ok: boolean; item: BackupItem }>('/api/system/backups', {
      method: 'POST',
    }),
  backupDownloadUrl: (name: string) =>
    `/api/system/backups/${encodeURIComponent(name)}/download`,
  restoreBackup: (name: string) =>
    request<BackupRestoreResponse>(
      `/api/system/backups/${encodeURIComponent(name)}/restore`,
      {
        method: 'POST',
        body: JSON.stringify({ confirm: true }),
      },
    ),
  deleteBackup: (name: string) =>
    request<{ ok: boolean }>(
      `/api/system/backups/${encodeURIComponent(name)}`,
      { method: 'DELETE' },
    ),
  exportConfigUrl: (scope: 'all' | 'words' = 'all', includeSecrets = false) =>
    `/api/config/export?scope=${encodeURIComponent(scope)}&include_secrets=${includeSecrets ? 'true' : 'false'}`,
  importConfig: (mode: 'words_only' | 'full', data: unknown) =>
    request<ConfigImportResponse>('/api/config/import', {
      method: 'POST',
      body: JSON.stringify({ mode, data }),
    }),
  testNotify: (override?: NotifyConfigPatch) =>
    request<NotifyTestResponse>('/api/test/notify', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),

  // History
  getHistoryItem: (id: number, signal?: AbortSignal) =>
    request<HistoryItem>(`/api/history/${encodeURIComponent(String(id))}`, { signal }),
  queryHistory: (params: {
    run_id?: number;
    page?: number;
    page_size?: number;
    media_type?: string;
    action?: string;
    q?: string;
    only_live?: boolean;
    actor?: string;
    provider?: string;
    suffix?: string;
    quality?: string;
    link_status?: string;
    emby_status?: string;
    suspect_only?: boolean;
    min_rating?: number;
    tag?: string;
    sort?: 'random' | '';
  }, signal?: AbortSignal) => {
    const sp = new URLSearchParams();
    sp.set('page', String(params.page ?? 1));
    sp.set('page_size', String(params.page_size ?? 25));
    if (params.run_id !== undefined) sp.set('run_id', String(params.run_id));
    if (params.media_type) sp.set('media_type', params.media_type);
    if (params.action) sp.set('action', params.action);
    if (params.q) sp.set('q', params.q);
    if (params.actor) sp.set('actor', params.actor);
    if (params.provider) sp.set('provider', params.provider);
    if (params.suffix) sp.set('suffix', params.suffix);
    if (params.quality) sp.set('quality', params.quality);
    if (params.link_status) sp.set('link_status', params.link_status);
    if (params.emby_status) sp.set('emby_status', params.emby_status);
    if (params.suspect_only) sp.set('suspect_only', 'true');
    if (params.min_rating !== undefined && params.min_rating > 0) {
      sp.set('min_rating', String(params.min_rating));
    }
    if (params.tag) sp.set('tag', params.tag);
    if (params.sort) sp.set('sort', params.sort);
    sp.set('only_live', params.only_live ? 'true' : 'false');
    return request<HistoryQueryResponse>(`/api/history?${sp.toString()}`, { signal });
  },
  exportHistoryUrl: (format: 'csv' | 'json') =>
    `/api/history/export?format=${format}`,
  getLibrarySummary: (signal?: AbortSignal) => request<LibrarySummary>('/api/library/summary', { signal }),
  updateHistoryMeta: (
    id: number,
    payload: { user_rating?: number; user_tags?: string[] },
  ) =>
    request<{ ok: boolean; item: HistoryItem }>(`/api/history/${id}/meta`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  // Offline Download
  listOfflineTasks: (sync = false) =>
    request<OfflineListResponse>(
      sync ? '/api/offline/tasks?sync=1' : '/api/offline/tasks',
      {},
      { timeoutMs: sync ? 30_000 : 10_000 },
    ),
  addOfflineTasks: (payload: {
    urls: string[];
    torrents?: File[];
    target_dir?: string;
  }) => {
    const urls = (payload.urls ?? []).map((u) => u.trim()).filter(Boolean);
    const torrents = (payload.torrents ?? []).filter(Boolean);
    const targetDir = payload.target_dir?.trim() || '';
    if (torrents.length > 0) {
      const fd = new FormData();
      if (targetDir) fd.append('target_dir', targetDir);
      if (urls.length > 0) fd.append('urls', urls.join('\n'));
      for (const file of torrents) {
        fd.append('torrents', file);
      }
      return request<OfflineSubmitResponse>('/api/offline/tasks', {
        method: 'POST',
        body: fd,
      });
    }
    return request<OfflineSubmitResponse>('/api/offline/tasks', {
      method: 'POST',
      body: JSON.stringify({
        urls,
        ...(targetDir ? { target_dir: targetDir } : {}),
      }),
    });
  },
  deleteOfflineTasks: (params: {
    hashes?: string[];
    scope?: string;
    delete_files?: boolean;
  }) => {
    const sp = new URLSearchParams();
    if (params.hashes && params.hashes.length > 0) {
      sp.set('hash', params.hashes.join(','));
    }
    if (params.scope) {
      sp.set('scope', params.scope);
    }
    if (params.delete_files) {
      sp.set('delete_files', 'true');
    }
    const qs = sp.toString();
    return request<{ ok: boolean; deleted?: number }>(
      qs ? `/api/offline/tasks?${qs}` : '/api/offline/tasks',
      { method: 'DELETE' },
    );
  },
  retryOfflineTask: (payload: OfflineRetryPayload) =>
    request<{ ok: boolean; message?: string }>('/api/offline/tasks/retry', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Emby Library Browse
  browseEmbyLibrary: (
    params: {
      mode?: EmbyBrowseMode;
      parent_id?: string;
      q?: string;
      limit?: number;
      start?: number;
      sort_by?: string;
      sort_order?: string;
      filter?: string;
      genre?: string;
      name_starts_with?: string;
      person?: string;
    } = {},
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    if (params.mode) sp.set('mode', params.mode);
    if (params.parent_id) sp.set('parent_id', params.parent_id);
    if (params.q) sp.set('q', params.q);
    if (params.limit !== undefined) sp.set('limit', String(params.limit));
    if (params.start !== undefined) sp.set('start', String(params.start));
    if (params.sort_by) sp.set('sort_by', params.sort_by);
    if (params.sort_order) sp.set('sort_order', params.sort_order);
    if (params.filter) sp.set('filter', params.filter);
    if (params.genre) sp.set('genre', params.genre);
    if (params.name_starts_with) sp.set('name_starts_with', params.name_starts_with);
    if (params.person) sp.set('person', params.person);
    const qs = sp.toString();
    return request<EmbyBrowseResponse>(
      qs ? `/api/emby/library?${qs}` : '/api/emby/library',
      { signal },
    );
  },
  getEmbyHome: (signal?: AbortSignal) =>
    request<EmbyHomeResponse>('/api/emby/home', { signal }),
  getEmbyItemDetail: (id: string) =>
    request<EmbyItemDetailResponse>(`/api/emby/items/${encodeURIComponent(id)}`),
  getEmbyGenres: (parentId?: string, signal?: AbortSignal) => {
    const clean = (parentId || '').trim();
    return request<EmbyGenresResponse>(
      clean
        ? `/api/emby/genres?parent_id=${encodeURIComponent(clean)}`
        : '/api/emby/genres',
      { signal },
    );
  },
  refreshEmbyLibrary: (libraryId?: string) =>
    request<EmbyRefreshResponse>('/api/emby/refresh', {
      method: 'POST',
      body: JSON.stringify(libraryId?.trim() ? { library_id: libraryId.trim() } : {}),
    }),
  setEmbyItemPlayed: (id: string, played: boolean) =>
    request<EmbyItemFlagResponse>(`/api/emby/items/${encodeURIComponent(id)}/played`, {
      method: 'POST',
      body: JSON.stringify({ played }),
    }),
  setEmbyItemFavorite: (id: string, favorite: boolean) =>
    request<EmbyItemFlagResponse>(`/api/emby/items/${encodeURIComponent(id)}/favorite`, {
      method: 'POST',
      body: JSON.stringify({ favorite }),
    }),
  refreshEmbyItem: (
    id: string,
    opts?: { replace_metadata?: boolean; replace_images?: boolean },
  ) =>
    request<EmbyRefreshResponse>(`/api/emby/items/${encodeURIComponent(id)}/refresh`, {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  deleteEmbyItem: (id: string, opts?: EmbyDeleteItemRequest) =>
    request<EmbyDeleteItemResponse>(`/api/emby/items/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      body: JSON.stringify(opts ?? { clean_kurakeep: true, delete_cloud_source: false }),
    }),
  buildEmbyImageUrl: (
    id: string,
    kind: 'Primary' | 'Backdrop' | 'Thumb' = 'Primary',
    maxWidth?: number,
  ): string => buildEmbyImageUrl(id, kind, maxWidth),

  // Cloud Explorer
  getExplorerRoots: () => request<ExplorerRootsResponse>('/api/explorer/roots'),
  listExplorer: (ref = '', force = false) => {
    const sp = new URLSearchParams();
    sp.set('ref', ref);
    sp.set('force', force ? '1' : '0');
    return request<ExplorerListResponse>(`/api/explorer/list?${sp.toString()}`);
  },
  mkdirExplorer: (parent_ref: string, name: string) =>
    request<ExplorerOpResponse>('/api/explorer/mkdir', {
      method: 'POST',
      body: JSON.stringify({ parent_ref, name }),
    }),
  renameExplorer: (id: string, new_name: string) =>
    request<ExplorerOpResponse>('/api/explorer/rename', {
      method: 'POST',
      body: JSON.stringify({ id, new_name }),
    }),
  deleteExplorer: (refs: string[], permanent = false) =>
    request<ExplorerOpResponse>('/api/explorer/delete', {
      method: 'POST',
      body: JSON.stringify(permanent ? { refs, permanent: true } : { refs }),
    }),
  moveExplorer: (payload: ExplorerMovePayload) =>
    request<ExplorerMoveResponse>('/api/explorer/move', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  copyExplorer: (payload: ExplorerCopyPayload) =>
    request<ExplorerCopyResponse>('/api/explorer/copy', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  searchExplorer: (params: {
    ref: string;
    q: string;
    fuzzy?: boolean;
    force?: boolean;
  }) => {
    const sp = new URLSearchParams();
    sp.set('ref', params.ref);
    sp.set('q', params.q);
    sp.set('fuzzy', params.fuzzy === false ? '0' : '1');
    sp.set('force', params.force ? '1' : '0');
    return request<ExplorerSearchResponse>(`/api/explorer/search?${sp.toString()}`);
  },
  getExplorerDetail: (ref: string, force = false) => {
    const sp = new URLSearchParams();
    sp.set('ref', ref);
    sp.set('force', force ? '1' : '0');
    return request<ExplorerDetailResponse>(`/api/explorer/detail?${sp.toString()}`);
  },
  getExplorerDownloadUrl: (ref: string, name?: string) => {
    const cleanName = (name || '').trim();
    const nameParam = cleanName ? `&name=${encodeURIComponent(cleanName)}` : '';
    return request<ExplorerDownloadUrlResponse>(
      `/api/explorer/download?ref=${encodeURIComponent(ref)}&mode=url${nameParam}`,
    );
  },
  buildExplorerDownloadStreamUrl: (ref: string, name?: string) => {
    const cleanName = (name || '').trim();
    const nameParam = cleanName ? `&name=${encodeURIComponent(cleanName)}` : '';
    return `/api/explorer/download?ref=${encodeURIComponent(ref)}&mode=stream${nameParam}`;
  },
  uploadExplorerFile: (parent_ref: string, file: File) => {
    const fd = new FormData();
    fd.append('parent_ref', parent_ref);
    fd.append('file', file);
    return request<ExplorerUploadResponse>('/api/explorer/upload', {
      method: 'POST',
      body: fd,
    });
  },
  addExplorerShareLink: (payload: ExplorerShareLinkPayload) =>
    request<ExplorerOpResponse>('/api/explorer/share-link', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  syncExplorer: (ref: string) =>
    request<ExplorerOpResponse>('/api/explorer/sync', {
      method: 'POST',
      body: JSON.stringify({ ref }),
    }),
  getExtractCapabilities: () =>
    request<ArchiveExtractCapabilities>('/api/explorer/extract/capabilities'),
  inspectExplorerExtract: (payload: ArchiveExtractInspectPayload) =>
    request<ArchiveExtractInspectResponse>('/api/explorer/extract/inspect', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  startExplorerExtract: (payload: ArchiveExtractStartPayload) =>
    request<BgTaskSnapshot>('/api/explorer/extract/start', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Built-in multi-source scraper and translator
  listScraperProviders: () =>
    request<ScraperProvidersResponse>('/api/scraper/providers'),
  testScraper: (
    override?: {
      provider?: string;
      sample?: string;
      scraper?: ScraperConfigPatch;
      tpdb?: TPDBConfigPatch;
      proxy_url?: string;
      timeout_sec?: number;
      providers?: ScraperConfigPatch['providers'];
    },
  ) =>
    request<ScraperTestResponse>('/api/scraper/test', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),
  searchScraper: (payload: ScraperSearchPayload) =>
    request<ScraperSearchResponse>('/api/scraper/search', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getScraperMovie: (provider: string, id: string, noCache = false) => {
    const sp = new URLSearchParams({ provider, id });
    if (noCache) sp.set('no_cache', '1');
    return request<ScraperMovieResponse>(`/api/scraper/movie?${sp.toString()}`);
  },
  scrapeScraperUrl: (payload: ScraperURLPayload) =>
    request<ScraperURLResponse>('/api/scraper/url', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  testScraperPlugin: (payload: ScraperPluginTestPayload) =>
    request<ScraperPluginTestResponse>('/api/scraper/plugins/test', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  clearScraperCache: (provider?: string) =>
    request<{ ok: boolean; deleted: number }>('/api/scraper/cache/clear', {
      method: 'POST',
      body: JSON.stringify(provider ? { provider } : {}),
    }),
  testTranslator: (
    payload?: {
      text?: string;
      actors?: string[];
      translator?: TranslatorConfigPatch;
    } & TranslatorConfigPatch,
  ) =>
    request<TranslatorTestResponse>('/api/translator/test', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),

  // Media library
  listMediaRoots: (params?: { category_id?: string; backend?: string }) => {
    const sp = new URLSearchParams();
    if (params?.category_id) sp.set('category_id', params.category_id);
    if (params?.backend) sp.set('backend', params.backend);
    const qs = sp.toString();
    return request<{ items: MediaRoot[] }>(qs ? `/api/media/roots?${qs}` : '/api/media/roots');
  },
  createMediaRoot: (input: MediaRootInput) =>
    request<MediaRoot>('/api/media/roots', {
      method: 'POST',
      body: JSON.stringify(input),
    }),
  updateMediaRoot: (id: number, input: Partial<MediaRootInput>) =>
    request<MediaRoot>(`/api/media/roots/${id}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    }),
  prepareDeleteMediaRoot: (id: number) =>
    request<MediaRootDeletePreview>(`/api/media/roots/${id}/delete-preview`),
  deleteMediaRoot: (id: number, opts?: MediaRootDeleteOptions) =>
    request<{ ok: boolean }>(`/api/media/roots/${id}`, {
      method: 'DELETE',
      body: JSON.stringify(opts ?? {}),
    }),
  scanMediaRoot: (id: number, claim?: MediaScanResult['claim_required']) =>
    request<MediaScanResult>(`/api/media/roots/${id}/scan`, {
      method: 'POST',
      body: claim ? JSON.stringify(claim) : undefined,
    }),
  listMediaFolders: (
    params?: { category_id?: string; root_id?: number },
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    if (params?.category_id) sp.set('category_id', params.category_id);
    if (params?.root_id !== undefined && params.root_id > 0) {
      sp.set('root_id', String(params.root_id));
    }
    const qs = sp.toString();
    return request<{ items: MediaFolderSummary[] }>(
      qs ? `/api/media/folders?${qs}` : '/api/media/folders',
      { signal },
    );
  },
  listMediaFolderTree: (
    params?: { parent?: string; category_id?: string; root_id?: number },
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    sp.set('mode', 'tree');
    if (params?.parent) sp.set('parent', params.parent);
    if (params?.category_id) sp.set('category_id', params.category_id);
    if (params?.root_id !== undefined && params.root_id > 0) {
      sp.set('root_id', String(params.root_id));
    }
    return request<MediaFolderTreeResponse>(`/api/media/folders?${sp.toString()}`, { signal });
  },
  getMediaFolderItemIds: (
    params: { folder: string; category_id?: string; root_id?: number },
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    sp.set('folder', params.folder);
    if (params.category_id) sp.set('category_id', params.category_id);
    if (params.root_id !== undefined && params.root_id > 0) {
      sp.set('root_id', String(params.root_id));
    }
    return request<MediaFolderItemIDsResponse>(`/api/media/folders/item-ids?${sp.toString()}`, {
      signal,
    });
  },
  purgeMediaFolder: (payload: MediaFolderPurgeRequest) =>
    request<MediaFolderPurgeResponse>('/api/media/folders/purge', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listMediaItems: (params: MediaItemsQuery = {}, signal?: AbortSignal) => {
    const sp = new URLSearchParams();
    sp.set('page', String(params.page ?? 1));
    sp.set('page_size', String(params.page_size ?? 25));
    if (params.root_id !== undefined && params.root_id > 0) sp.set('root_id', String(params.root_id));
    if (params.category_id) sp.set('category_id', params.category_id);
    if (params.folder) sp.set('folder', params.folder);
    if (params.folder_recursive) sp.set('folder_recursive', 'true');
    if (params.q) sp.set('q', params.q);
    if (params.actor) sp.set('actor', params.actor);
    if (params.tag) sp.set('tag', params.tag);
    if (params.quality) sp.set('quality', params.quality);
    if (params.missing_asset_kind) sp.set('missing_asset_kind', params.missing_asset_kind);
    if (params.has_subtitle !== undefined) sp.set('has_subtitle', params.has_subtitle ? 'true' : 'false');
    if (params.min_rating !== undefined && params.min_rating > 0) {
      sp.set('min_rating', String(params.min_rating));
    }
    if (params.sort) sp.set('sort', params.sort);
    if (params.exclude_folders) sp.set('exclude_folders', 'true');
    return request<MediaItemsResponse>(`/api/media/items?${sp.toString()}`, { signal });
  },
  getMediaItem: (id: number, signal?: AbortSignal) =>
    request<MediaDetailWithDelivery>(`/api/media/items/${id}`, { signal }),
  updateMediaItem: (id: number, patch: MediaItemMetaUpdate) =>
    request<MediaDetailWithDelivery>(`/api/media/items/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  deleteMediaItem: (id: number) =>
    request<{ ok: boolean }>(`/api/media/items/${id}`, { method: 'DELETE' }),
  purgeMediaItem: (id: number, body: MediaPurgeRequest) =>
    request<MediaPurgeResponse>(`/api/media/items/${id}/purge`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getMediaItemNFO: (id: number) =>
    request<NFODocumentView>(`/api/media/items/${id}/nfo`),
  updateMediaItemNFO: (id: number, xml: string) =>
    request<MediaDetailWithDelivery>(`/api/media/items/${id}/nfo`, {
      method: 'PUT',
      body: JSON.stringify({ xml }),
    }),
  rescrapeMediaItem: (id: number, opts?: MediaRescrapeOptions) =>
    request<MediaRescrapeResult>(`/api/media/items/${id}/rescrape`, {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  reorganizeMediaItem: (id: number, opts?: MediaReorganizeOptions) =>
    request<MediaReorganizeResultWithRoot>(`/api/media/items/${id}/reorganize`, {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  probeMediaItem: (id: number) =>
    request<MediaProbeResult>(`/api/media/items/${id}/probe`, {
      method: 'POST',
    }),
  cropMediaArtwork: (id: number, crop: MediaArtworkCropPayload) =>
    request<ArtworkActionResult>(`/api/media/items/${id}/artwork/crop`, {
      method: 'POST',
      body: JSON.stringify(crop),
    }),
  watermarkMediaArtwork: (
    id: number,
    opts?: { badges?: string[]; position?: string; style?: string },
  ) =>
    request<ArtworkActionResult>(`/api/media/items/${id}/artwork/watermark`, {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  uploadMediaArtworkFile: (id: number, kind: string, file: File) => {
    const fd = new FormData();
    fd.append('kind', kind);
    fd.append('file', file);
    return request<ArtworkActionResult>(`/api/media/items/${id}/artwork/upload`, {
      method: 'POST',
      body: fd,
    });
  },
  uploadMediaArtworkUrl: (id: number, kind: string, image_url: string) =>
    request<ArtworkActionResult>(`/api/media/items/${id}/artwork/upload`, {
      method: 'POST',
      body: JSON.stringify({ kind, image_url }),
    }),
  listMediaSubtitles: (id: number) =>
    request<{ items: SubtitleFileView[] }>(`/api/media/items/${id}/subtitles`),
  getMediaSubtitle: (id: number, assetId: number, maxLines?: number) =>
    request<SubtitlePreview>(
      `/api/media/items/${id}/subtitles/${assetId}${maxLines ? `?max_lines=${maxLines}` : ''}`,
    ),
  updateMediaSubtitle: (id: number, assetId: number, text: string) =>
    request<SubtitleFileView>(`/api/media/items/${id}/subtitles/${assetId}`, {
      method: 'PUT',
      body: JSON.stringify({ text }),
    }),
  searchMediaSubtitles: (id: number, query?: SubtitleSearchQuery) =>
    request<{ items: SubtitleSearchResult[]; warnings: string[] }>(
      `/api/media/items/${id}/subtitles/search`,
      {
        method: 'POST',
        body: JSON.stringify(query ?? {}),
      },
    ),
  downloadMediaSubtitle: (
    id: number,
    payload: SubtitleDownloadOptions & {
      result?: SubtitleSearchResult;
    } & Partial<{
      provider: string;
      id: string;
      title: string;
      lang: string;
      filename: string;
      download_url: string;
      score: number;
      downloads: number;
    }>,
  ) =>
    request<SubtitleFileView>(`/api/media/items/${id}/subtitles/download`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Standalone Subtitle Center
  getSubtitleProviders: () =>
    request<SubtitleProvidersResponse>('/api/subtitles/providers'),
  searchSubtitles: (query: SubtitleSearchQuery) =>
    request<SubtitleStandaloneSearchResponse>(
      '/api/subtitles/search',
      {
        method: 'POST',
        body: JSON.stringify(query ?? {}),
      },
      { timeoutMs: 60_000 },
    ),
  previewOnlineSubtitle: (payload: {
    result: SubtitleSearchResult;
    max_lines?: number;
  }) =>
    request<SubtitleOnlinePreview>(
      '/api/subtitles/preview',
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
      { timeoutMs: 45_000 },
    ),
  downloadSubtitleFile: async (payload: {
    result: SubtitleSearchResult;
    translate_mode?: SubtitleTranslateMode;
    preferred_filename?: string;
  }): Promise<{ blob: Blob; filename: string }> => {
    const res = await fetch('/api/subtitles/download-file', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'fetch',
      },
      body: JSON.stringify(payload),
    });
    if (res.status === 401) {
      onUnauthorizedHandler?.();
    }
    if (!res.ok) {
      const text = await res.text();
      let parsed: unknown = null;
      if (text) {
        try {
          parsed = JSON.parse(text);
        } catch {
          parsed = text;
        }
      }
      const errObj =
        parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : null;
      const msg =
        (typeof errObj?.error === 'string' && errObj.error) ||
        (typeof errObj?.message === 'string' && errObj.message) ||
        (typeof parsed === 'string' && parsed) ||
        `HTTP ${res.status}`;
      throw new ApiError(res.status, msg, parsed);
    }
    const blob = await res.blob();
    const fallbackName =
      payload.preferred_filename?.trim() ||
      payload.result.Filename?.trim() ||
      'subtitle.srt';
    const filename = extractDownloadFilename(res, fallbackName);
    triggerBrowserBlobDownload(blob, filename);
    return { blob, filename };
  },
  batchMatchSubtitles: (payload: SubtitleBatchMatchRequest) =>
    request<SubtitleBatchMatchResponse>(
      '/api/subtitles/batch-match',
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
      { timeoutMs: 300_000 },
    ),
  startSubtitleBackfillAll: (payload?: SubtitleBackfillAllRequest) =>
    request<BgTaskSnapshot>('/api/subtitles/backfill-all/start', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),
  getBackfillSummary: (params?: { root_id?: number; category_id?: string }) => {
    const sp = new URLSearchParams();
    if (params?.root_id) sp.set('root_id', String(params.root_id));
    if (params?.category_id) sp.set('category_id', params.category_id);
    const qs = sp.toString();
    return request<BackfillSummary>(
      qs ? `/api/media/backfill/summary?${qs}` : '/api/media/backfill/summary',
    );
  },
  runBackfill: (opts?: BackfillOptions & { async?: boolean }) =>
    request<BackfillRunResponse>(
      '/api/media/backfill/run',
      {
        method: 'POST',
        body: JSON.stringify(opts ?? {}),
      },
    ),
  startBackfillRun: (opts?: BackfillOptions) =>
    request<BackfillAsyncAccepted>(
      '/api/media/backfill/run',
      {
        method: 'POST',
        body: JSON.stringify({ ...(opts ?? {}), async: true }),
      },
    ),
  getBackfillStatus: () => request<BackfillProgress>('/api/media/backfill/status'),
  previewMisplacedArtwork: (params?: { root_id?: number; category_id?: string }) => {
    const sp = new URLSearchParams();
    if (params?.root_id) sp.set('root_id', String(params.root_id));
    if (params?.category_id) sp.set('category_id', params.category_id);
    const qs = sp.toString();
    return request<MisplacedArtworkPreview>(
      qs ? `/api/media/backfill/misplaced/preview?${qs}` : '/api/media/backfill/misplaced/preview',
    );
  },
  repairMisplacedArtwork: (body?: MisplacedArtworkRepairRequest) =>
    request<MisplacedArtworkRepairResult>('/api/media/backfill/misplaced/repair', {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  batchRescrapeMedia: (item_ids: number[], options?: MediaRescrapeOptions) =>
    request<MediaBatchResult>('/api/media/batch/rescrape', {
      method: 'POST',
      body: JSON.stringify({ item_ids, ...(options ? { options } : {}) }),
    }),
  startBatchRescrapeMedia: (item_ids: number[], options?: MediaRescrapeOptions) =>
    request<BgTaskSnapshot>('/api/media/batch/rescrape/start', {
      method: 'POST',
      body: JSON.stringify({ item_ids, ...(options ? { options } : {}) }),
    }),
  batchProbeMedia: (item_ids: number[]) =>
    request<MediaBatchResult>('/api/media/batch/probe', {
      method: 'POST',
      body: JSON.stringify({ item_ids }),
    }),
  startBatchProbeMedia: (item_ids: number[]) =>
    request<BgTaskSnapshot>('/api/media/batch/probe/start', {
      method: 'POST',
      body: JSON.stringify({ item_ids }),
    }),
  batchPurgeMedia: (body: MediaBatchPurgeRequest) =>
    request<MediaBatchPurgeResponse>('/api/media/batch/purge', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  startBatchPurgeMedia: (body: MediaBatchPurgeRequest) =>
    request<BgTaskSnapshot>('/api/media/batch/purge/start', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  listScrapeJobs: (params?: { status?: string; limit?: number }) => {
    const sp = new URLSearchParams();
    if (params?.status) sp.set('status', params.status);
    if (params?.limit) sp.set('limit', String(params.limit));
    const qs = sp.toString();
    return request<{ items: ScrapeJob[] }>(qs ? `/api/scrape/jobs?${qs}` : '/api/scrape/jobs');
  },
  clearScrapeJobs: (status?: string) => {
    const clean = (status || '').trim();
    const qs = clean ? `?status=${encodeURIComponent(clean)}` : '';
    return request<{ ok: boolean; deleted: number }>(`/api/scrape/jobs${qs}`, { method: 'DELETE' });
  },
  retryScrapeJob: (id: number) =>
    request<ScrapeJob>(`/api/scrape/jobs/${id}/retry`, { method: 'POST' }),
  listOrganizePlans: (params?: { run_id?: number; source_key?: string; limit?: number }) => {
    const sp = new URLSearchParams();
    if (params?.run_id) sp.set('run_id', String(params.run_id));
    if (params?.source_key) sp.set('source_key', params.source_key);
    if (params?.limit) sp.set('limit', String(params.limit));
    const qs = sp.toString();
    return request<{ items: OrganizePlanRecord[] }>(
      qs ? `/api/organize/plans?${qs}` : '/api/organize/plans',
    );
  },
  approveOrganizePlan: (id: number) =>
    request<{ ok: boolean; record: HistoryItem }>(`/api/organize/plans/${id}/approve`, {
      method: 'POST',
    }),

  // Actor management
  syncActors: () => request<ActorSyncResult>('/api/actors/sync', { method: 'POST' }),
  listActors: (params?: { q?: string; sync_status?: string; limit?: number; offset?: number }) => {
    const sp = new URLSearchParams();
    if (params?.q) sp.set('q', params.q);
    if (params?.sync_status) sp.set('sync_status', params.sync_status);
    if (params?.limit !== undefined) sp.set('limit', String(params.limit));
    if (params?.offset !== undefined) sp.set('offset', String(params.offset));
    const qs = sp.toString();
    return request<{ items: ActorView[] }>(qs ? `/api/actors?${qs}` : '/api/actors');
  },
  upsertActor: (input: ActorInput) =>
    request<ActorView>('/api/actors', {
      method: 'POST',
      body: JSON.stringify(input),
    }),
  getActor: (id: number) => request<ActorDetail>(`/api/actors/${id}`),
  patchActor: (id: number, patch: Partial<Omit<ActorInput, 'id'>>) =>
    request<ActorView>(`/api/actors/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  deleteActor: (
    id: number,
    opts?: { removeFromMedia?: boolean; addToBlacklist?: boolean },
  ) => {
    const sp = new URLSearchParams();
    if (opts?.removeFromMedia) sp.set('remove_from_media', '1');
    if (opts?.addToBlacklist) sp.set('add_to_blacklist', '1');
    const qs = sp.toString();
    return request<{ ok: boolean; blacklisted?: number }>(
      qs ? `/api/actors/${id}?${qs}` : `/api/actors/${id}`,
      { method: 'DELETE' },
    );
  },
  batchDeleteActors: (
    ids: number[],
    removeFromMedia = true,
    addToBlacklist = false,
  ) =>
    request<ActorBatchDeleteResult>('/api/actors/batch-delete', {
      method: 'POST',
      body: JSON.stringify({
        ids,
        remove_from_media: removeFromMedia,
        add_to_blacklist: addToBlacklist,
      }),
    }),
  listActorConflicts: () => request<{ items: ActorConflict[] }>('/api/actors/conflicts'),
  previewActorMerge: (target_id: number, source_ids: number[]) =>
    request<MergePreview>('/api/actors/merge/preview', {
      method: 'POST',
      body: JSON.stringify({ target_id, source_ids }),
    }),
  mergeActors: (target_id: number, source_ids: number[]) =>
    request<{ ok: boolean; preview: MergePreview }>('/api/actors/merge', {
      method: 'POST',
      body: JSON.stringify({ target_id, source_ids }),
    }),
  startActorEmbySync: (opts?: EmbyBackfillOptions) =>
    request<EmbySyncStatus>('/api/actors/emby-sync', {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  getActorEmbySyncStatus: () => request<EmbySyncStatus>('/api/actors/emby-sync/status'),
  cancelActorEmbySync: () =>
    request<{ ok: boolean; status: EmbySyncStatus }>('/api/actors/emby-sync/cancel', {
      method: 'POST',
    }),
  scrapeActorAvatar: (
    id: number,
    opts?: { providers?: ActorAvatarProvider[]; force?: boolean; push_to_emby?: boolean },
  ) =>
    request<ActorAvatarScrapeResult>(`/api/actors/${id}/scrape-avatar`, {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  syncSingleActorEmby: (id: number, pushToEmby = true) =>
    request<ActorSingleEmbySyncResult>(`/api/actors/${id}/emby-sync`, {
      method: 'POST',
      body: JSON.stringify({ push_to_emby: pushToEmby }),
    }),
  startActorAvatarScrape: (opts?: ActorAvatarScrapeOptions) =>
    request<ActorAvatarScrapeStatus>('/api/actors/avatar-scrape', {
      method: 'POST',
      body: JSON.stringify(opts ?? {}),
    }),
  getActorAvatarScrapeStatus: () =>
    request<ActorAvatarScrapeStatus>('/api/actors/avatar-scrape/status'),
  cancelActorAvatarScrape: () =>
    request<{ ok: boolean; status: ActorAvatarScrapeStatus }>(
      '/api/actors/avatar-scrape/cancel',
      { method: 'POST' },
    ),

  // Replacement management
  listReplacementRecords: (params?: {
    status?: string;
    media_item_id?: number;
    limit?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params?.status) sp.set('status', params.status);
    if (params?.media_item_id) sp.set('media_item_id', String(params.media_item_id));
    if (params?.limit) sp.set('limit', String(params.limit));
    const qs = sp.toString();
    return request<{ items: ReplacementRecord[] }>(
      qs ? `/api/replacement/records?${qs}` : '/api/replacement/records',
    );
  },
  previewReplacement: (payload: ReplacementPreviewPayload) =>
    request<ReplacementPlan>('/api/replacement/preview', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  executeReplacement: (payload: ReplacementExecutePayload) =>
    request<ReplacementExecuteResult>('/api/replacement/execute', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  restoreReplacement: (id: number) =>
    request<ReplacementRestoreResult>(`/api/replacement/records/${id}/restore`, {
      method: 'POST',
    }),

  // Open API Key Management
  listAPIKeys: () => request<{ items: APIKeyInfo[] }>('/api/open-api/keys'),
  createAPIKey: (payload: {
    name: string;
    scopes: string[];
    allowed_dirs?: string[];
    rate_limit_rpm?: number;
    expires_at?: number;
  }) =>
    request<CreatedAPIKey>('/api/open-api/keys', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteAPIKey: (id: number, mode?: 'delete' | 'revoke') =>
    request<{ ok: boolean }>(
      `/api/open-api/keys/${id}${mode === 'revoke' ? '?mode=revoke' : ''}`,
      { method: 'DELETE' },
    ),

  // Diagnostics
  getDiagnostics: () => request<DiagnosticsResponse>('/api/diagnostics'),
  runDiagnostics: (force = true, probe_scraper = false) =>
    request<DiagnosticsResponse>('/api/diagnostics/check', {
      method: 'POST',
      body: JSON.stringify({ force, probe_scraper }),
    }),
  exportDiagnosticsUrl: () => '/api/diagnostics/export',

  // Config & Words
  getConfig: () => request<PublicAppConfig>('/api/config'),
  getAppearance: (signal: AbortSignal) =>
    request<AppearanceProfile>('/api/appearance', { signal, cache: 'no-store' }, { timeoutMs: 10000 }),
  updateAppearance: (initial: SharedAppearance | undefined, changes: Partial<SharedAppearance>) =>
    request<AppearanceProfile>('/api/appearance', {
      method: 'PATCH',
      body: JSON.stringify({ initial, changes }),
      keepalive: true,
    }, { timeoutMs: 10000 }),
  updateConfig: (patch: AppConfigPatch) =>
    request<PublicAppConfig>('/api/config', {
      method: 'PUT',
      body: JSON.stringify(patch),
    }),
  getWords: () => request<WordsConfig>('/api/words'),
  updateWords: (words: WordsConfig) =>
    request<WordsConfig>('/api/words', {
      method: 'PUT',
      body: JSON.stringify(words),
    }),
  resetWords: () => request<WordsConfig>('/api/words/reset', { method: 'POST' }),

  // Tests & Dirs & Images & Presets
  listArticleDirectories: (payload: { article: ArticleConfig; categories: CategoryConfig[] }, signal?: AbortSignal) =>
    request<{ items: ArticleDirectory[] }>('/api/article/directories', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    }, { timeoutMs: 120_000 }),
  classifyArticle: (payload: {
    section: string;
    category: string;
    name: string;
    article: ArticleConfig;
    categories: CategoryConfig[];
  }, signal?: AbortSignal) =>
    request<{ target: string; number: string; reason: string }>('/api/article/classify', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    }),
  getCategoryPresets: () =>
    request<{ items: CategoryConfig[] }>('/api/categories/presets'),
  testStorage: (
    override?: Partial<{
      backend: BackendType;
      cd2_address: string;
      cd2_token: string;
      cookies_115: string;
      local_root: string;
    }>,
  ) =>
    request<StorageTestResponse>('/api/test/storage', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),
  testTPDB: (
    override?: Partial<{ base_url: string; api_key: string; timeout_sec: number }>,
  ) =>
    request<TPDBTestResponse>('/api/test/tpdb', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),
  listDirs: (ref = '', override?: { backend?: string }) =>
    override?.backend
      ? request<DirListResponse>('/api/dirs', {
          method: 'POST',
          body: JSON.stringify({ ref, backend: override.backend }),
        })
      : request<DirListResponse>(`/api/dirs?ref=${encodeURIComponent(ref)}`),
  createDir: (
    parentRef: string,
    name: string,
    override?: { backend?: string },
  ) =>
    request<DirCreateResponse>('/api/dirs/mkdir', {
      method: 'POST',
      body: JSON.stringify({
        parent_ref: parentRef,
        name,
        ...(override?.backend ? { backend: override.backend } : {}),
      }),
    }),
  listLocalDirs: (dirPath = '', opts?: { fallback?: boolean }) => {
    const sp = new URLSearchParams();
    if (dirPath) sp.set('path', dirPath);
    if (opts?.fallback) sp.set('fallback', '1');
    const qs = sp.toString();
    return request<LocalDirListResponse>(
      qs ? `/api/local/dirs?${qs}` : '/api/local/dirs',
    );
  },
  createLocalDir: (parent: string, name: string) =>
    request<LocalDirCreateResponse>('/api/local/dirs', {
      method: 'POST',
      body: JSON.stringify({ parent, name }),
    }),

  // System Version & Self-Update
  getVersion: () => request<SystemVersionInfo>('/api/system/version'),
  checkUpdate: (force = false) =>
    request<UpdateCheckResponse>(`/api/system/update/check?force=${force ? 'true' : 'false'}`),
  applyUpdate: (force = false) =>
    request<{ ok: boolean; state: UpdateState }>('/api/system/update/apply', {
      method: 'POST',
      body: JSON.stringify({ force }),
    }),

  // CN Cover Management
  captureHistoryCover: (id: number, timestamp_sec?: number) =>
    request<{ ok: boolean; item: HistoryItem }>(`/api/history/${id}/cover/capture`, {
      method: 'POST',
      body: JSON.stringify(
        timestamp_sec !== undefined && !Number.isNaN(timestamp_sec)
          ? { timestamp_sec }
          : {},
      ),
    }),
  uploadHistoryCoverFile: (id: number, file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return request<{ ok: boolean; item: HistoryItem }>(`/api/history/${id}/cover/upload`, {
      method: 'POST',
      body: fd,
    });
  },
  uploadHistoryCoverUrl: (id: number, image_url: string) =>
    request<{ ok: boolean; item: HistoryItem }>(`/api/history/${id}/cover/upload`, {
      method: 'POST',
      body: JSON.stringify({ image_url }),
    }),

  // Native STRM & 115 QR Login
  getStrmStatus: () => request<StrmStatusResponse>('/api/strm/status'),
  previewStrm: (req: StrmPreviewRequest) =>
    request<StrmPreviewResponse>('/api/strm/preview', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  syncStrm: (req: StrmSyncRequest = {}) =>
    request<StrmSyncResult>(
      '/api/strm/sync',
      {
        method: 'POST',
        body: JSON.stringify(req),
      },
      { timeoutMs: 300_000 },
    ),
  startStrmSync: (req: StrmSyncRequest = {}) =>
    request<BgTaskSnapshot>('/api/strm/sync/start', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  testStrmPlay: (req: StrmTestPlayRequest) =>
    request<StrmTestPlayResponse>('/api/strm/test-play', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  rotateStrmSecret: () =>
    request<StrmRotateSecretResponse>('/api/strm/rotate-secret', {
      method: 'POST',
    }),
  listStrmFiles: (
    params?: { path?: string; q?: string; type?: string },
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    if (params?.path) sp.set('path', params.path);
    if (params?.q) sp.set('q', params.q);
    if (params?.type && params.type !== 'all') sp.set('type', params.type);
    const qs = sp.toString();
    return request<StrmFilesListResponse>(
      qs ? `/api/strm/files?${qs}` : '/api/strm/files',
      { signal },
    );
  },
  readStrmFileContent: (filePath: string) =>
    request<StrmFileContentResponse>(
      `/api/strm/files/content?path=${encodeURIComponent(filePath)}`,
    ),
  writeStrmFileContent: (filePath: string, content: string) =>
    request<StrmFileWriteResponse>('/api/strm/files/content', {
      method: 'PUT',
      body: JSON.stringify({ path: filePath, content }),
    }),
  renameStrmFile: (filePath: string, newName: string, renameCompanions = true) =>
    request<StrmFileRenameResponse>('/api/strm/files/rename', {
      method: 'POST',
      body: JSON.stringify({
        path: filePath,
        new_name: newName,
        rename_companions: renameCompanions,
      }),
    }),
  deleteStrmFiles: (payload: {
    paths: string[];
    delete_companions?: boolean;
    prune_empty_dirs?: boolean;
  }) =>
    request<StrmFilesDeleteResponse>('/api/strm/files/delete', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  pruneEmptyStrmDirs: () =>
    request<StrmPruneEmptyDirsResponse>('/api/strm/files/prune-empty', {
      method: 'POST',
    }),
  startP115QRLogin: (app: P115QRApp = 'tv') =>
    request<P115QRStartResponse>('/api/storage/115/qr/start', {
      method: 'POST',
      body: JSON.stringify({ app }),
    }),
  pollP115QRLogin: (req: P115QRPollRequest) =>
    request<P115QRPollResponse>('/api/storage/115/qr/poll', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
};

export function buildCnCoverUrl(id: number, bust?: string | number): string {
  const base = `/api/cover/${id}`;
  return bust !== undefined && bust !== '' ? `${base}?v=${encodeURIComponent(String(bust))}` : base;
}

export function buildMediaArtworkUrl(
  itemId: number,
  kind: 'poster' | 'thumb' | 'fanart' | 'extrafanart' | 'trailer' | 'nfo' | string = 'poster',
  bust?: string | number,
): string {
  const base = `/api/media/items/${itemId}/artwork/${encodeURIComponent(kind)}`;
  return bust !== undefined && bust !== '' ? `${base}?v=${encodeURIComponent(String(bust))}` : base;
}

export function buildMediaStreamUrl(
  itemId: number,
  opts?: { kind?: string; transcode?: boolean; seek?: number },
): string {
  const sp = new URLSearchParams();
  if (opts?.kind) sp.set('kind', opts.kind);
  if (opts?.transcode) sp.set('transcode', '1');
  if (opts?.seek !== undefined && opts.seek > 0) sp.set('seek', String(opts.seek));
  const qs = sp.toString();
  return qs ? `/api/media/items/${itemId}/stream?${qs}` : `/api/media/items/${itemId}/stream`;
}

export function buildEmbyStreamUrl(
  embyItemId: string,
  opts?: { transcode?: boolean; seek?: number },
): string {
  const sp = new URLSearchParams();
  if (opts?.transcode) sp.set('transcode', '1');
  if (opts?.seek !== undefined && opts.seek > 0) sp.set('seek', String(opts.seek));
  const qs = sp.toString();
  const base = `/api/emby/items/${encodeURIComponent(embyItemId.trim())}/stream`;
  return qs ? `${base}?${qs}` : base;
}

export function buildHistoryStreamUrl(
  historyId: number,
  opts?: { transcode?: boolean; seek?: number },
): string {
  const sp = new URLSearchParams();
  if (opts?.transcode) sp.set('transcode', '1');
  if (opts?.seek !== undefined && opts.seek > 0) sp.set('seek', String(opts.seek));
  const qs = sp.toString();
  const base = `/api/history/${historyId}/stream`;
  return qs ? `${base}?${qs}` : base;
}

export function buildActorAvatarUrl(id: number, bust?: string | number): string {
  const base = `/api/actors/${id}/avatar`;
  return bust !== undefined && bust !== '' ? `${base}?v=${encodeURIComponent(String(bust))}` : base;
}

export function buildScraperImageUrl(options: {
  url?: string | null;
  provider?: string | null;
  id?: string | null;
  kind?: 'poster' | 'primary' | 'thumb' | 'cover' | 'backdrop' | 'fanart';
}): string | null {
  const rawUrl = (options.url || '').trim();
  if (rawUrl) {
    return `/api/scraper/image?url=${encodeURIComponent(rawUrl)}`;
  }
  const provider = (options.provider || '').trim();
  const id = (options.id || '').trim();
  if (!provider || !id) return null;
  const sp = new URLSearchParams({
    provider,
    id,
    kind: options.kind ?? 'thumb',
  });
  return `/api/scraper/image?${sp.toString()}`;
}

export function tpdbImageUrl(url?: string | null): string {
  const clean = (url || '').trim();
  if (!clean) return '';
  return `/api/tpdb/image?url=${encodeURIComponent(clean)}`;
}

/** 统一解析内置刮削源 / TPDB 封面代理地址 */
export function resolveScrapeImageUrl(options: {
  provider?: string | null;
  movieId?: string | null;
  imageUrl?: string | null;
  kind?: 'poster' | 'primary' | 'thumb' | 'cover' | 'backdrop' | 'fanart';
}): string | null {
  const provider = (options.provider || '').trim();
  const providerLower = provider.toLowerCase();
  const rawUrl = (options.imageUrl || '').trim();
  if (providerLower === 'tpdb') {
    return rawUrl ? tpdbImageUrl(rawUrl) : null;
  }
  const movieId = (options.movieId || '').trim();
  if (rawUrl) {
    if (
      /^https?:\/\//i.test(rawUrl) &&
      (rawUrl.toLowerCase().includes('theporndb.net') ||
        rawUrl.toLowerCase().includes('metadataapi.net'))
    ) {
      return tpdbImageUrl(rawUrl);
    }
    if (rawUrl.startsWith('/api/')) {
      return rawUrl;
    }
    return buildScraperImageUrl({ url: rawUrl });
  }
  if (provider && movieId) {
    return buildScraperImageUrl({ provider, id: movieId, kind: options.kind ?? 'thumb' });
  }
  return null;
}

export function buildEmbyImageUrl(
  id?: string | null,
  kind: 'Primary' | 'Backdrop' | 'Thumb' = 'Primary',
  maxWidth?: number,
): string {
  const clean = (id || '').trim();
  if (!clean) return '';
  const base = `/api/emby/items/${encodeURIComponent(clean)}/image/${kind}`;
  if (typeof maxWidth === 'number' && maxWidth > 0) {
    return `${base}?maxWidth=${Math.round(maxWidth)}`;
  }
  return base;
}

export const getSubtitleProviders = api.getSubtitleProviders;
export const searchSubtitles = api.searchSubtitles;
export const previewOnlineSubtitle = api.previewOnlineSubtitle;
export const downloadSubtitleFile = api.downloadSubtitleFile;
export const batchMatchSubtitles = api.batchMatchSubtitles;
export const startSubtitleBackfillAll = api.startSubtitleBackfillAll;
