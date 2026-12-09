import type {
  AppConfigPatch,
  AuthMeResponse,
  DashboardResponse,
  DiagnosticsResult,
  DirListResponse,
  ExplorerListResponse,
  ExplorerOpResponse,
  ExplorerRootsResponse,
  HistoryItem,
  HistoryQueryResponse,
  InboxChildrenResponse,
  InboxDismissResponse,
  InboxOrganizeResponse,
  InboxPrepareResponse,
  InboxResponse,
  InboxTargetItem,
  LibrarySummary,
  LogEntry,
  MetaTubeMovieResponse,
  MetaTubeSearchPayload,
  MetaTubeSearchResponse,
  MetaTubeTestResponse,
  PublicAppConfig,
  ReviewItem,
  RouteMode,
  RunRecord,
  SandboxResultItem,
  StorageTestResponse,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
  WordsConfig,
} from '../types/api';

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

let onUnauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null) {
  onUnauthorizedHandler = handler;
}

async function request<T>(
  path: string,
  init: RequestInit = {},
  options: { skipUnauthorized?: boolean } = {},
): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const res = await fetch(path, {
    credentials: 'include',
    ...init,
    headers,
  });

  if (res.status === 401 && !options.skipUnauthorized) {
    onUnauthorizedHandler?.();
  }

  const text = await res.text();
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
    throw new ApiError(res.status, msg);
  }

  return parsed as T;
}

export const api = {
  // Auth
  authMe: () =>
    request<AuthMeResponse>('/api/auth/me', {}, { skipUnauthorized: true }),
  login: (password: string) =>
    request<{ ok: boolean }>(
      '/api/auth/login',
      { method: 'POST', body: JSON.stringify({ password }) },
      { skipUnauthorized: true },
    ),
  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  changePassword: (old_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify({ old_password, new_password }),
    }),

  // Dashboard & Status
  getStatus: () => request<SystemStatus>('/api/status'),
  getDashboard: () => request<DashboardResponse>('/api/dashboard'),

  // Run & Logs
  triggerRun: (dry_run?: boolean) =>
    request<{ ok: boolean; run_id: number }>('/api/run', {
      method: 'POST',
      body: JSON.stringify(dry_run === undefined ? {} : { dry_run }),
    }),
  cancelRun: () => request<{ ok: boolean }>('/api/run/cancel', { method: 'POST' }),
  getRuns: (limit = 30) => request<{ items: RunRecord[] }>(`/api/runs?limit=${limit}`),
  getLogs: (params: { limit?: number; level?: string; q?: string } = {}) => {
    const sp = new URLSearchParams();
    sp.set('limit', String(params.limit ?? 200));
    if (params.level) sp.set('level', params.level);
    if (params.q) sp.set('q', params.q);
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
  listReview: (status = 'pending') =>
    request<{ items: ReviewItem[] }>(`/api/review?status=${encodeURIComponent(status)}`),
  scanReview: () =>
    request<{ ok: boolean; scanned: number; items: ReviewItem[] }>('/api/review/scan', {
      method: 'POST',
    }),
  rescrapeReview: async (
    id: number,
    payload: {
      number: string;
      type: 'jav' | 'cn';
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

  // Sandbox
  testSandbox: (payload: {
    inputs: string[];
    route_mode: RouteMode;
    live_scrape: boolean;
  }) =>
    request<{ results: SandboxResultItem[] }>('/api/sandbox/test', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // History
  queryHistory: (params: {
    page?: number;
    page_size?: number;
    media_type?: string;
    action?: string;
    q?: string;
    only_live?: boolean;
    actor?: string;
    provider?: string;
    suffix?: string;
  }) => {
    const sp = new URLSearchParams();
    sp.set('page', String(params.page ?? 1));
    sp.set('page_size', String(params.page_size ?? 25));
    if (params.media_type) sp.set('media_type', params.media_type);
    if (params.action) sp.set('action', params.action);
    if (params.q) sp.set('q', params.q);
    if (params.actor) sp.set('actor', params.actor);
    if (params.provider) sp.set('provider', params.provider);
    if (params.suffix) sp.set('suffix', params.suffix);
    sp.set('only_live', params.only_live ? 'true' : 'false');
    return request<HistoryQueryResponse>(`/api/history?${sp.toString()}`);
  },
  exportHistoryUrl: (format: 'csv' | 'json') =>
    `/api/history/export?format=${format}`,
  getLibrarySummary: () => request<LibrarySummary>('/api/library/summary'),

  // Cloud Explorer
  getExplorerRoots: () => request<ExplorerRootsResponse>('/api/explorer/roots'),
  listExplorer: (ref = '') =>
    request<ExplorerListResponse>(
      `/api/explorer/list?ref=${encodeURIComponent(ref)}`,
    ),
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
  deleteExplorer: (ids: string[]) =>
    request<ExplorerOpResponse>('/api/explorer/delete', {
      method: 'POST',
      body: JSON.stringify({ ids }),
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
  runDiagnostics: () =>
    request<DiagnosticsResult>('/api/diagnostics/check', { method: 'POST' }),

  // Config & Words
  getConfig: () => request<PublicAppConfig>('/api/config'),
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

  // Tests & Dirs & Images
  testStorage: () =>
    request<StorageTestResponse>('/api/test/storage', { method: 'POST' }),
  testMetaTube: () =>
    request<MetaTubeTestResponse>('/api/test/metatube', { method: 'POST' }),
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
