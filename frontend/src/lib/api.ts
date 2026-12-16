import type { AppearanceProfile, SharedAppearance } from './theme-presets';
import type {
  AppConfigPatch,
  ArticleConfig,
  ArticleRule,
  AuthMeResponse,
  BackendType,
  BackupItem,
  BackupRestoreResponse,
  BackupsListResponse,
  BlockSourceResponse,
  CategoryConfig,
  ConfigImportResponse,
  DashboardResponse,
  PanelResponse,
  DeadlinksListResponse,
  DeadlinksScanResponse,
  DiagnosticsResult,
  DirListResponse,
  DuplicateGroup,
  DuplicateResolveResponse,
  EmbyBrowseMode,
  EmbyBrowseResponse,
  EmbyGenresResponse,
  EmbyItemDetailResponse,
  EmbyStatusResponse,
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
  LogEntry,
  MetaTubeMovieResponse,
  MetaTubeSearchPayload,
  MetaTubeSearchResponse,
  MetaTubeTestResponse,
  NotifyConfigPatch,
  NotifyTestResponse,
  OfflineListResponse,
  OfflineRetryPayload,
  OfflineSubmitResponse,
  PublicAppConfig,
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
  StorageTestResponse,
  SystemStatus,
  SystemVersionInfo,
  TPDBTestResponse,
  TitleAlias,
  UpdateCheckResponse,
  UpdateState,
  WordsConfig,
} from '../types/api';

export interface ArticleDirectory extends ArticleRule {
  reason: string;
  matched_rule_index?: number;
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

async function request<T>(
  path: string,
  init: RequestInit = {},
  options: { skipUnauthorized?: boolean; timeoutMs?: number } = {},
): Promise<T> {
  const headers = new Headers(init.headers);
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

  // Run & Logs
  triggerRun: (dry_run?: boolean) =>
    request<{ ok: boolean; run_id: number }>('/api/run', {
      method: 'POST',
      body: JSON.stringify(dry_run === undefined ? {} : { dry_run }),
    }),
  cancelRun: () => request<{ ok: boolean }>('/api/run/cancel', { method: 'POST' }),
  getRuns: (limit = 30) => request<{ items: RunRecord[] }>(`/api/runs?limit=${limit}`),
  getLogs: (params: { limit?: number; level?: string; q?: string; run_id?: number } = {}) => {
    const sp = new URLSearchParams();
    sp.set('limit', String(params.limit ?? 200));
    if (params.level) sp.set('level', params.level);
    if (params.q) sp.set('q', params.q);
    if (params.run_id !== undefined && params.run_id > 0) {
      sp.set('run_id', String(params.run_id));
    }
    return request<{ items: LogEntry[] }>(`/api/logs?${sp.toString()}`);
  },

  // On-demand Inbox
  listInbox: (route?: string) => {
    const clean = route?.trim();
    return request<InboxResponse>(
      clean ? `/api/inbox?route=${encodeURIComponent(clean)}` : '/api/inbox',
    );
  },
  listInboxChildren: (ref: string) =>
    request<InboxChildrenResponse>(
      `/api/inbox/children?ref=${encodeURIComponent(ref)}`,
    ),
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
    request<{ ok: boolean; scanned: number; items: ReviewItem[] }>('/api/review/scan', {
      method: 'POST',
    }),
  rescrapeReview: async (
    id: number,
    payload: {
      number: string;
      title?: string;
      type: string;
      provider?: string;
      movie_id?: string;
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
  approveReview: (id: number, dry_run?: boolean) =>
    request<{ ok: boolean; record: HistoryItem }>(`/api/review/${id}/approve`, {
      method: 'POST',
      body: JSON.stringify(dry_run === undefined ? {} : { dry_run }),
    }),
  dismissReview: (id: number) =>
    request<{ ok: boolean }>(`/api/review/${id}/dismiss`, { method: 'POST' }),
  restoreReview: (id: number) =>
    request<{ ok: boolean }>(`/api/review/${id}/restore`, { method: 'POST' }),
  approveReviewBatch: (ids: number[], dry_run?: boolean) =>
    request<{ ok: boolean; approved: number; failed: number; errors: string[] }>(
      '/api/review/approve-batch',
      {
        method: 'POST',
        body: JSON.stringify(
          dry_run === undefined ? { ids } : { ids, dry_run },
        ),
      },
    ),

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
  listDeadlinks: () => request<DeadlinksListResponse>('/api/deadlinks'),
  scanDeadlinks: (limit?: number) =>
    request<DeadlinksScanResponse>('/api/deadlinks/scan', {
      method: 'POST',
      body: JSON.stringify(limit !== undefined ? { limit } : {}),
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

  // Scrape Lab (MetaTube)
  searchMetaTube: (payload: MetaTubeSearchPayload) =>
    request<MetaTubeSearchResponse>('/api/metatube/search', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getMetaTubeMovie: (provider: string, id: string) =>
    request<MetaTubeMovieResponse>(
      `/api/metatube/movie?provider=${encodeURIComponent(provider)}&id=${encodeURIComponent(id)}`,
    ),

  // Diagnostics
  getDiagnostics: () => request<DiagnosticsResult>('/api/diagnostics'),
  runDiagnostics: (force = true) =>
    request<DiagnosticsResult>('/api/diagnostics/check', {
      method: 'POST',
      body: JSON.stringify({ force }),
    }),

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
    }>,
  ) =>
    request<StorageTestResponse>('/api/test/storage', {
      method: 'POST',
      body: JSON.stringify(override ?? {}),
    }),
  testMetaTube: (
    override?: Partial<{
      enabled: boolean;
      base_url: string;
      token: string;
      timeout_sec: number;
      provider_priority: string[];
    }>,
  ) =>
    request<MetaTubeTestResponse>('/api/test/metatube', {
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
  listDirs: (ref = '') =>
    request<DirListResponse>(`/api/dirs?ref=${encodeURIComponent(ref)}`),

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
};

export function buildCnCoverUrl(id: number, bust?: string | number): string {
  const base = `/api/cover/${id}`;
  return bust !== undefined && bust !== '' ? `${base}?v=${encodeURIComponent(String(bust))}` : base;
}

export function buildMetaTubeImageUrl(
  provider?: string,
  id?: string,
  kind: 'primary' | 'thumb' | 'backdrop' = 'thumb',
): string | null {
  if (!provider || !id) return null;
  const sp = new URLSearchParams({ kind, provider, id });
  return `/api/metatube/image?${sp.toString()}`;
}

export function tpdbImageUrl(url?: string | null): string {
  const clean = (url || '').trim();
  if (!clean) return '';
  return `/api/tpdb/image?url=${encodeURIComponent(clean)}`;
}

/** 统一解析 MetaTube / TPDB 封面代理地址 */
export function resolveScrapeImageUrl(options: {
  provider?: string | null;
  movieId?: string | null;
  imageUrl?: string | null;
  kind?: 'primary' | 'thumb' | 'backdrop';
}): string | null {
  const provider = (options.provider || '').trim();
  const providerLower = provider.toLowerCase();
  const rawUrl = (options.imageUrl || '').trim();
  if (providerLower === 'tpdb') {
    return rawUrl ? tpdbImageUrl(rawUrl) : null;
  }
  const movieId = (options.movieId || '').trim();
  if (provider && movieId) {
    return buildMetaTubeImageUrl(provider, movieId, options.kind ?? 'thumb');
  }
  if (rawUrl) {
    if (
      /^https?:\/\//i.test(rawUrl) &&
      (rawUrl.toLowerCase().includes('theporndb.net') ||
        rawUrl.toLowerCase().includes('metadataapi.net'))
    ) {
      return tpdbImageUrl(rawUrl);
    }
    return rawUrl;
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
