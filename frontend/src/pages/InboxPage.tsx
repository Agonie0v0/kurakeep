import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Captions,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  ClipboardList,
  Clock,
  Eye,
  File as FileIcon,
  Film,
  Folder,
  FolderOpen,
  FolderSearch,
  Image as ImageIcon,
  Inbox,
  RefreshCw,
  RotateCcw,
  Search,
  Sparkles,
  TestTube2,
  Trash2,
  X,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  Skeleton,
} from '../components/ui';
import { WorkspaceTabs } from '../components/WorkspaceTabs';
import { api } from '../lib/api';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  phaseLabel,
  routeHintLabel,
  routeShortLabel,
  suffixBadgeInfo,
  toInboxTargetItem,
} from '../lib/format';
import type {
  InboxChildItem,
  InboxEntry,
  InboxResponse,
  InboxTargetItem,
  NavPage,
  ReviewItem,
  SystemStatus,
} from '../types/api';

export interface InboxPageProps {
  onNavigate: (page: NavPage, subTab?: string) => void;
  onPendingCountChange: (count: number) => void;
  status: SystemStatus | null;
}

type InboxTab = 'browse' | 'queue';
type RouteFilter = 'all' | 'mixed' | 'jav' | 'cn';
type QueueStatusFilter = 'pending' | 'approved' | 'dismissed' | 'all';

interface DraftEdit {
  number: string;
  type: 'jav' | 'cn';
}

interface ChildCacheEntry {
  loading: boolean;
  items: InboxChildItem[];
  error: string;
}

type ConfirmActionState =
  | {
      kind: 'inbox-organize';
      targets: InboxTargetItem[];
      label: string;
    }
  | {
      kind: 'review-approve-one';
      item: ReviewItem;
    }
  | {
      kind: 'review-approve-batch';
      ids: number[];
    };

function childKindIcon(kind: string) {
  switch (kind) {
    case 'dir':
      return <Folder size={14} style={{ color: 'var(--accent)', flexShrink: 0 }} aria-hidden="true" />;
    case 'video':
      return <Film size={14} style={{ color: 'var(--coral)', flexShrink: 0 }} aria-hidden="true" />;
    case 'subtitle':
      return <Captions size={14} style={{ color: 'var(--emerald)', flexShrink: 0 }} aria-hidden="true" />;
    case 'image':
      return <ImageIcon size={14} style={{ color: 'var(--amber)', flexShrink: 0 }} aria-hidden="true" />;
    default:
      return <FileIcon size={14} style={{ color: 'var(--muted)', flexShrink: 0 }} aria-hidden="true" />;
  }
}

function routeBadgeVariant(routeHint: string): 'coral' | 'brand' | 'neutral' {
  if (routeHint === 'jav') return 'coral';
  if (routeHint === 'cn') return 'brand';
  return 'neutral';
}

function getDraftForReview(
  drafts: Record<number, DraftEdit>,
  item: ReviewItem,
): DraftEdit {
  const existing = drafts[item.id];
  if (existing) return existing;
  const norm = normalizeReviewItem(item);
  return {
    number: norm.effectiveNumber,
    type: norm.effectiveType,
  };
}

interface ReviewPreviewPanelProps {
  review: ReviewItem;
  draft: DraftEdit;
  busyAction?: string;
  engineRunning: boolean;
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (override?: { provider?: string; movie_id?: string }) => void;
  onDryRun: () => void;
  onLiveOrganize: () => void;
  onDismiss: () => void;
  onRestore?: () => void;
}

function ReviewPreviewPanel({
  review,
  draft,
  busyAction,
  engineRunning,
  onDraftChange,
  onRescrape,
  onDryRun,
  onLiveOrganize,
  onDismiss,
  onRestore,
}: ReviewPreviewPanelProps) {
  const norm = normalizeReviewItem(review);
  const currentCandidateKey =
    norm.movie?.provider && norm.movie?.id
      ? `${norm.movie.provider}::${norm.movie.id}`
      : '';
  const suffixInfo = suffixBadgeInfo(review.jav_suffix);
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';

  return (
    <div className="inbox-preview-panel">
      <div className="inbox-preview-head" style={{ flexWrap: 'wrap' }}>
        {norm.effectiveType === 'jav' ? (
          <CoverThumb
            provider={norm.movie?.provider}
            movieId={norm.movie?.id}
            kind="thumb"
          />
        ) : null}

        <div style={{ minWidth: 220, flex: 1, display: 'grid', gap: 6 }}>
          <div className="kk-toolbar-group" style={{ gap: 6 }}>
            <Badge variant={norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'}>
              {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
            </Badge>
            {norm.effectiveNumber ? (
              <Badge variant="coral">{norm.effectiveNumber}</Badge>
            ) : null}
            {suffixInfo ? (
              <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge>
            ) : null}
            {norm.partBadges.map((p) => (
              <Badge key={p} variant="info">
                {p}
              </Badge>
            ))}
            {norm.movie?.provider ? (
              <Badge variant="brand">{norm.movie.provider}</Badge>
            ) : null}
            {norm.movie?.release_date ? (
              <span className="tabular-nums muted" style={{ fontSize: 11.5 }}>
                {norm.movie.release_date}
              </span>
            ) : null}
          </div>

          {norm.effectiveType === 'jav' ? (
            <>
              <p style={{ margin: 0, fontSize: 13.5, fontWeight: 600, color: 'var(--ink)' }}>
                {norm.movie?.title || '尚未刮削到标题（可修改番号后重试）'}
              </p>
              <p className="muted" style={{ margin: 0, fontSize: 12 }}>
                演员：
                {norm.movie?.actors && norm.movie.actors.length > 0
                  ? norm.movie.actors.join('、')
                  : '未知'}
              </p>
            </>
          ) : (
            <p
              className="muted"
              style={{
                margin: 0,
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                fontSize: 12.5,
              }}
            >
              <Sparkles size={14} style={{ color: 'var(--accent)', flexShrink: 0 }} aria-hidden="true" />
              <span>
                当前以「国产洗名」模式处理，可切换为「日区 JAV」并填写番号重新刮削。
              </span>
            </p>
          )}

          {review.reason ? (
            <p
              style={{
                margin: 0,
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                fontSize: 12,
                color: 'var(--amber)',
              }}
            >
              <AlertTriangle size={13} style={{ flexShrink: 0 }} aria-hidden="true" />
              <span>{review.reason}</span>
            </p>
          ) : null}
        </div>
      </div>

      {/* 目标目录与文件预览 */}
      <div className="inbox-preview-files">
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: 6,
            color: 'var(--accent)',
            fontWeight: 600,
            overflowWrap: 'anywhere',
          }}
          className="kk-mono"
        >
          <ArrowRight size={13} style={{ flexShrink: 0 }} aria-hidden="true" />
          <span>{review.preview_target_dir || '（暂无预览路径）'}</span>
        </div>

        {norm.previewFiles.length > 0 ? (
          <div className="kk-file-list" style={{ marginTop: 4 }}>
            {norm.previewFiles.map((pf, idx) => (
              <div key={`${pf}-${idx}`} className="kk-file-pill">
                • {pf}
              </div>
            ))}
          </div>
        ) : norm.files.length > 0 ? (
          <div className="kk-file-list" style={{ marginTop: 4 }}>
            {norm.files.slice(0, 6).map((f, idx) => (
              <div
                key={`${f.name}-${idx}`}
                className="kk-file-pill"
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  gap: 10,
                }}
              >
                <span className="kk-truncate">{f.name}</span>
                <span className="tabular-nums muted" style={{ flexShrink: 0 }}>
                  {formatBytes(f.size)}
                </span>
              </div>
            ))}
          </div>
        ) : null}
      </div>

      {/* 垃圾清理清单警告 */}
      {norm.deletedFiles.length > 0 ? (
        <div
          style={{
            padding: '10px 12px',
            borderRadius: 'var(--radius-control)',
            background: 'var(--danger-soft)',
            border: '1px solid var(--danger-soft-border)',
            color: 'var(--danger)',
            display: 'grid',
            gap: 6,
          }}
        >
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 6,
              fontSize: 12,
              fontWeight: 650,
            }}
          >
            <Trash2 size={13} aria-hidden="true" />
            <span>入库时将清理以下垃圾文件 ({norm.deletedFiles.length})</span>
          </div>
          <div
            className="kk-mono"
            style={{
              display: 'grid',
              gap: 3,
              maxHeight: 110,
              overflowY: 'auto',
              fontSize: 11.5,
            }}
          >
            {norm.deletedFiles.map((df, idx) => (
              <div key={`${df}-${idx}`} style={{ overflowWrap: 'anywhere' }}>
                × {df}
              </div>
            ))}
          </div>
        </div>
      ) : null}

      {/* MetaTube 候选切换按钮组 */}
      {norm.candidates.length > 0 ? (
        <div style={{ display: 'grid', gap: 6 }}>
          <span className="muted" style={{ fontSize: 11.5, fontWeight: 600 }}>
            MetaTube 匹配候选（点击切换）：
          </span>
          <div className="rule-token-list">
            {norm.candidates.map((cand) => {
              const key = `${cand.provider}::${cand.id}`;
              const isCurrent = key === currentCandidateKey;
              return (
                <button
                  key={key}
                  type="button"
                  disabled={isBusy}
                  onClick={() =>
                    onRescrape({ provider: cand.provider, movie_id: cand.id })
                  }
                  className="rule-token-btn"
                  style={
                    isCurrent
                      ? {
                          borderColor: 'var(--accent)',
                          background: 'var(--soft)',
                          color: 'var(--accent)',
                          fontWeight: 650,
                        }
                      : undefined
                  }
                >
                  [{cand.provider}] {cand.number} · {cand.title}
                  {cand.actors?.length ? ` (${cand.actors.slice(0, 2).join('/')})` : ''}
                </button>
              );
            })}
          </div>
        </div>
      ) : null}

      {/* 人工修正与单条操作栏 */}
      <div className="inbox-rescrape-bar">
        <select
          value={draft.type}
          disabled={isBusy}
          aria-label="媒体分类"
          onChange={(e) =>
            onDraftChange({ type: e.target.value as 'jav' | 'cn' }, draft)
          }
          className="kk-select"
          style={{ width: 'auto', minWidth: 112, height: 32, fontSize: 12, padding: '0 10px' }}
        >
          <option value="jav">日区 JAV</option>
          <option value="cn">国产洗名</option>
        </select>

        <input
          type="text"
          value={draft.number}
          disabled={isBusy}
          onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !isBusy) onRescrape();
          }}
          placeholder={draft.type === 'jav' ? '输入番号，如 ABP-123' : '可选标题关键字'}
          aria-label="手动番号或关键字"
          className="kk-input kk-mono"
          style={{ flex: '1 1 160px', minWidth: 140, height: 32, fontSize: 12 }}
        />

        <Button
          size="xs"
          variant="secondary"
          loading={busyAction === 'rescrape'}
          disabled={isBusy}
          onClick={() => onRescrape()}
        >
          <RefreshCw size={12} aria-hidden="true" />
          重新刮削
        </Button>

        <div
          className="kk-toolbar-group"
          style={{ marginLeft: 'auto', gap: 6 }}
        >
          {isPending ? (
            <>
              <Button
                size="xs"
                variant="secondary"
                loading={busyAction === 'dry'}
                disabled={isBusy || engineRunning}
                onClick={onDryRun}
              >
                <TestTube2 size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                干跑
              </Button>
              <Button
                size="xs"
                variant="primary"
                loading={busyAction === 'live'}
                disabled={isBusy || engineRunning}
                onClick={onLiveOrganize}
              >
                <Check size={13} aria-hidden="true" />
                正式入库
              </Button>
              <Button
                size="xs"
                variant="ghost"
                loading={busyAction === 'dismiss'}
                disabled={isBusy}
                onClick={onDismiss}
              >
                <X size={13} aria-hidden="true" />
                忽略
              </Button>
            </>
          ) : review.status === 'dismissed' && onRestore ? (
            <Button
              size="xs"
              variant="secondary"
              loading={busyAction === 'restore'}
              disabled={isBusy}
              onClick={onRestore}
            >
              <RotateCcw size={13} aria-hidden="true" />
              恢复待确认
            </Button>
          ) : null}
        </div>
      </div>
    </div>
  );
}

export function InboxPage({
  onNavigate,
  onPendingCountChange,
  status,
}: InboxPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<InboxTab>('browse');
  const [pendingCount, setPendingCount] = useState(0);

  // Browse tab state
  const [inboxData, setInboxData] = useState<InboxResponse | null>(null);
  const [browseLoading, setBrowseLoading] = useState(true);
  const [inboxRefreshing, setInboxRefreshing] = useState(false);
  const [routeFilter, setRouteFilter] = useState<RouteFilter>('all');
  const [browseQuery, setBrowseQuery] = useState('');
  const [showDismissed, setShowDismissed] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());
  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});
  const [childrenCache, setChildrenCache] = useState<Record<string, ChildCacheEntry>>({});
  const [expandedPreviews, setExpandedPreviews] = useState<Record<string, boolean>>({});
  const [entryBusyMap, setEntryBusyMap] = useState<Record<string, string>>({});
  const [browseBatchBusy, setBrowseBatchBusy] = useState<
    'prepare' | 'dry' | 'live' | 'dismiss' | null
  >(null);

  // Queue tab state
  const [queueItems, setQueueItems] = useState<ReviewItem[]>([]);
  const [queueStatus, setQueueStatus] = useState<QueueStatusFilter>('pending');
  const [queueQuery, setQueueQuery] = useState('');
  const [queueLoading, setQueueLoading] = useState(false);
  const [queueScanning, setQueueScanning] = useState(false);
  const [selectedReviewIds, setSelectedReviewIds] = useState<Set<number>>(new Set());
  const [queueExpanded, setQueueExpanded] = useState<Record<number, boolean>>({});
  const [reviewBusyMap, setReviewBusyMap] = useState<Record<number, string>>({});
  const [queueBatchBusy, setQueueBatchBusy] = useState<'dry' | 'live' | null>(null);

  // Shared review drafts & confirmation modal
  const [drafts, setDrafts] = useState<Record<number, DraftEdit>>({});
  const [confirmState, setConfirmState] = useState<ConfirmActionState | null>(null);
  const [confirmBusy, setConfirmBusy] = useState(false);
  const [confirmError, setConfirmError] = useState('');

  const browseSelectAllRef = useRef<HTMLInputElement | null>(null);
  const queueSelectAllRef = useRef<HTMLInputElement | null>(null);
  const mountedInboxOnceRef = useRef(false);

  const engineRunning = Boolean(status?.running);

  const publishPendingCount = useCallback(
    (count: number) => {
      setPendingCount(count);
      onPendingCountChange(count);
    },
    [onPendingCountChange],
  );

  // Pure local SQLite sync: never triggers cloud ListDir or MetaTube
  const syncReviewsAndCount = useCallback(async () => {
    try {
      const res = await api.listReview('all');
      const allReviews = Array.isArray(res.items) ? res.items : [];
      const pendingTotal = allReviews.filter((r) => r.status === 'pending').length;
      publishPendingCount(pendingTotal);

      const byKey = new Map<string, ReviewItem>();
      for (const rev of allReviews) {
        byKey.set(rev.source_key, rev);
      }

      setInboxData((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          items: prev.items.map((item) => {
            const matched = byKey.get(item.source_key);
            if (!matched) {
              return item.review || item.review_id
                ? { ...item, review_id: 0, review_status: '', review: null }
                : item;
            }
            return {
              ...item,
              review_id: matched.id,
              review_status: matched.status,
              review: matched,
            };
          }),
        };
      });
    } catch {
      // Ignore background count sync failures
    }
  }, [publishPendingCount]);

  const fetchInbox = useCallback(
    async (isManualRefresh: boolean) => {
      if (isManualRefresh) {
        setInboxRefreshing(true);
      } else {
        setBrowseLoading(true);
      }
      try {
        const res = await api.listInbox();
        setInboxData(res);
        setSelectedKeys((prev) => {
          if (prev.size === 0) return prev;
          const valid = new Set(res.items.map((it) => it.source_key));
          const next = new Set<string>();
          prev.forEach((k) => {
            if (valid.has(k)) next.add(k);
          });
          return next;
        });
      } catch (err) {
        toast.error('加载收件箱列表失败', err instanceof Error ? err.message : undefined);
      } finally {
        setBrowseLoading(false);
        setInboxRefreshing(false);
      }
    },
    [toast],
  );

  const loadQueue = useCallback(
    async (targetStatus = queueStatus) => {
      setQueueLoading(true);
      try {
        const res = await api.listReview(targetStatus);
        const list = Array.isArray(res.items) ? res.items : [];
        setQueueItems(list);
        setSelectedReviewIds(new Set());
        if (targetStatus === 'pending') {
          publishPendingCount(list.length);
        } else {
          void syncReviewsAndCount();
        }
      } catch (err) {
        toast.error('加载待确认队列失败', err instanceof Error ? err.message : undefined);
      } finally {
        setQueueLoading(false);
      }
    },
    [queueStatus, publishPendingCount, syncReviewsAndCount, toast],
  );

  // Strict single initial mount fetch: 1 shallow ListDir per configured inbox, 0 MetaTube
  useEffect(() => {
    if (mountedInboxOnceRef.current) return;
    mountedInboxOnceRef.current = true;
    void fetchInbox(false);
    void syncReviewsAndCount();
  }, [fetchInbox, syncReviewsAndCount]);

  // Load queue when user switches to queue tab or changes status filter
  useEffect(() => {
    if (activeTab === 'queue') {
      void loadQueue(queueStatus);
    }
  }, [activeTab, queueStatus, loadQueue]);

  const setDraft = (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setDrafts((prev) => ({
      ...prev,
      [id]: { ...(prev[id] ?? fallback), ...patch },
    }));
  };

  // Derived browse data
  const allInboxItems = inboxData?.items ?? [];
  const dismissedBrowseCount = useMemo(
    () => allInboxItems.filter((it) => it.review_status === 'dismissed').length,
    [allInboxItems],
  );

  const routeSummary = useMemo(() => {
    const inboxes = inboxData?.inboxes ?? [];
    const routes: RouteFilter[] = ['all', 'mixed', 'jav', 'cn'];
    const counts: Record<RouteFilter, number> = { all: 0, mixed: 0, jav: 0, cn: 0 };
    const errors: Record<RouteFilter, boolean> = {
      all: false,
      mixed: false,
      jav: false,
      cn: false,
    };

    for (const box of inboxes) {
      counts.all += box.count;
      if (box.route === 'mixed' || box.route === 'jav' || box.route === 'cn') {
        counts[box.route] += box.count;
        if (box.error) errors[box.route] = true;
      }
      if (box.error) errors.all = true;
    }

    return { routes, counts, errors };
  }, [inboxData]);

  const filteredBrowseItems = useMemo(() => {
    const q = browseQuery.trim().toLowerCase();
    return allInboxItems.filter((item) => {
      if (!showDismissed && item.review_status === 'dismissed') return false;
      if (routeFilter !== 'all' && item.route_hint !== routeFilter) return false;
      if (!q) return true;
      const reviewNorm = item.review ? normalizeReviewItem(item.review) : null;
      return (
        item.source_name.toLowerCase().includes(q) ||
        item.guess_number.toLowerCase().includes(q) ||
        item.guess_clean_title.toLowerCase().includes(q) ||
        (reviewNorm?.effectiveNumber ?? '').toLowerCase().includes(q) ||
        (reviewNorm?.movie?.title ?? '').toLowerCase().includes(q)
      );
    });
  }, [allInboxItems, showDismissed, routeFilter, browseQuery]);

  const selectedBrowseEntries = useMemo(() => {
    const keySet = selectedKeys;
    return allInboxItems.filter((it) => keySet.has(it.source_key));
  }, [allInboxItems, selectedKeys]);

  const allBrowseSelected =
    filteredBrowseItems.length > 0 &&
    filteredBrowseItems.every((it) => selectedKeys.has(it.source_key));
  const someBrowseSelected =
    filteredBrowseItems.some((it) => selectedKeys.has(it.source_key)) &&
    !allBrowseSelected;

  useEffect(() => {
    if (browseSelectAllRef.current) {
      browseSelectAllRef.current.indeterminate = someBrowseSelected;
    }
  }, [someBrowseSelected]);

  const toggleBrowseSelectAll = () => {
    if (allBrowseSelected) {
      setSelectedKeys((prev) => {
        const next = new Set(prev);
        for (const it of filteredBrowseItems) next.delete(it.source_key);
        return next;
      });
    } else {
      setSelectedKeys((prev) => {
        const next = new Set(prev);
        for (const it of filteredBrowseItems) next.add(it.source_key);
        return next;
      });
    }
  };

  const toggleBrowseSelect = (sourceKey: string) => {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(sourceKey)) next.delete(sourceKey);
      else next.add(sourceKey);
      return next;
    });
  };

  const loadFolderChildren = async (dirId: string, force = false) => {
    const existing = childrenCache[dirId];
    if (!force && existing && (existing.loading || (!existing.error && existing.items.length >= 0))) {
      return;
    }
    setChildrenCache((prev) => ({
      ...prev,
      [dirId]: { loading: true, items: existing?.items ?? [], error: '' },
    }));
    try {
      const res = await api.listInboxChildren(dirId);
      setChildrenCache((prev) => ({
        ...prev,
        [dirId]: {
          loading: false,
          items: Array.isArray(res.items) ? res.items : [],
          error: '',
        },
      }));
    } catch (err) {
      setChildrenCache((prev) => ({
        ...prev,
        [dirId]: {
          loading: false,
          items: [],
          error: err instanceof Error ? err.message : '读取子目录失败',
        },
      }));
    }
  };

  const toggleDirExpand = (entry: InboxEntry) => {
    if (!entry.is_dir) return;
    const willExpand = !expandedDirs[entry.source_id];
    setExpandedDirs((prev) => ({ ...prev, [entry.source_id]: willExpand }));
    if (willExpand && !childrenCache[entry.source_id]) {
      void loadFolderChildren(entry.source_id);
    }
  };

  // Browse Actions
  const handlePrepareEntries = async (entries: InboxEntry[], isBatch: boolean) => {
    if (entries.length === 0) return;
    const targets = entries.map(toInboxTargetItem);
    if (isBatch) {
      setBrowseBatchBusy('prepare');
    } else {
      const only = entries[0]!;
      setEntryBusyMap((m) => ({ ...m, [only.source_key]: 'prepare' }));
    }
    try {
      const res = await api.prepareInbox(targets, true);
      const revMap = new Map<string, ReviewItem>();
      for (const rev of res.items ?? []) {
        revMap.set(rev.source_key, rev);
      }

      if (revMap.size > 0) {
        setInboxData((prev) => {
          if (!prev) return prev;
          return {
            ...prev,
            items: prev.items.map((it) => {
              const updated = revMap.get(it.source_key);
              if (!updated) return it;
              return {
                ...it,
                review_id: updated.id,
                review_status: updated.status,
                review: updated,
              };
            }),
          };
        });
        setExpandedPreviews((prev) => {
          const next = { ...prev };
          revMap.forEach((_, key) => {
            next[key] = true;
          });
          return next;
        });
      }

      if (res.failed > 0) {
        toast.warning(
          `刮削预览完成：成功 ${res.prepared}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        const firstPreview = res.items?.[0]?.preview_target_dir;
        toast.success(
          entries.length === 1
            ? '已完成刮削预览'
            : `已完成 ${res.prepared} 项刮削预览`,
          entries.length === 1 ? firstPreview || entries[0]!.source_name : undefined,
        );
      }
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('刮削预览失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (isBatch) {
        setBrowseBatchBusy(null);
      } else {
        const only = entries[0]!;
        setEntryBusyMap((m) => {
          const next = { ...m };
          delete next[only.source_key];
          return next;
        });
      }
    }
  };

  const executeOrganizeTargets = async (
    targets: InboxTargetItem[],
    dryRun: boolean,
    singleSourceKey?: string,
  ) => {
    if (targets.length === 0) return;
    if (singleSourceKey) {
      setEntryBusyMap((m) => ({
        ...m,
        [singleSourceKey]: dryRun ? 'dry' : 'live',
      }));
    } else {
      setBrowseBatchBusy(dryRun ? 'dry' : 'live');
    }

    try {
      const res = await api.organizeInbox(targets, dryRun, true);
      if (res.failed > 0) {
        toast.warning(
          `${dryRun ? '干跑模拟' : '正式入库'}完成：成功 ${res.approved}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        const firstTarget = res.records?.[0]?.target_dir;
        toast.success(
          dryRun
            ? `已完成 ${res.approved} 项干跑模拟`
            : `已正式入库 ${res.approved} 项`,
          targets.length === 1 ? firstTarget || targets[0]!.source_name : undefined,
        );
      }

      if (!dryRun && res.approved > 0) {
        setSelectedKeys(new Set());
        await fetchInbox(true);
      }
      await syncReviewsAndCount();
    } catch (err) {
      toast.error(
        dryRun ? '干跑模拟失败' : '正式入库失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (singleSourceKey) {
        setEntryBusyMap((m) => {
          const next = { ...m };
          delete next[singleSourceKey];
          return next;
        });
      } else {
        setBrowseBatchBusy(null);
      }
    }
  };

  const handleDismissEntries = async (entries: InboxEntry[], isBatch: boolean) => {
    if (entries.length === 0) return;
    const targets = entries.map(toInboxTargetItem);
    if (isBatch) {
      setBrowseBatchBusy('dismiss');
    } else {
      const only = entries[0]!;
      setEntryBusyMap((m) => ({ ...m, [only.source_key]: 'dismiss' }));
    }

    try {
      const res = await api.dismissInbox(targets);
      const dismissedKeys = new Set(entries.map((e) => e.source_key));
      setSelectedKeys((prev) => {
        const next = new Set(prev);
        dismissedKeys.forEach((k) => next.delete(k));
        return next;
      });
      setExpandedPreviews((prev) => {
        const next = { ...prev };
        dismissedKeys.forEach((k) => {
          delete next[k];
        });
        return next;
      });
      toast.info(
        `已忽略 ${res.dismissed} 项`,
        entries.length === 1 ? entries[0]!.source_name : undefined,
      );
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (isBatch) {
        setBrowseBatchBusy(null);
      } else {
        const only = entries[0]!;
        setEntryBusyMap((m) => {
          const next = { ...m };
          delete next[only.source_key];
          return next;
        });
      }
    }
  };

  const handleRestoreFromBrowse = async (entry: InboxEntry) => {
    if (!entry.review_id) {
      await handlePrepareEntries([entry], false);
      return;
    }
    setEntryBusyMap((m) => ({ ...m, [entry.source_key]: 'restore' }));
    try {
      await api.restoreReview(entry.review_id);
      toast.success('已恢复为待确认', entry.source_name);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setEntryBusyMap((m) => {
        const next = { ...m };
        delete next[entry.source_key];
        return next;
      });
    }
  };

  // Shared ReviewItem operations (used by both Browse inline preview and Queue tab)
  const handleRescrapeReview = async (
    item: ReviewItem,
    override?: { provider?: string; movie_id?: string },
    browseKey?: string,
  ) => {
    const draft = getDraftForReview(drafts, item);
    setReviewBusyMap((m) => ({ ...m, [item.id]: 'rescrape' }));
    if (browseKey) setEntryBusyMap((m) => ({ ...m, [browseKey]: 'rescrape' }));
    try {
      const updated = await api.rescrapeReview(item.id, {
        number: draft.number.trim(),
        type: draft.type,
        ...override,
      });
      setQueueItems((prev) => prev.map((it) => (it.id === item.id ? updated : it)));
      setInboxData((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          items: prev.items.map((it) =>
            it.review_id === item.id || it.source_key === updated.source_key
              ? {
                  ...it,
                  review_id: updated.id,
                  review_status: updated.status,
                  review: updated,
                }
              : it,
          ),
        };
      });
      toast.success(
        override?.movie_id ? '已切换刮削候选' : '重新刮削完成',
        updated.preview_target_dir || updated.source_name,
      );
    } catch (err) {
      toast.error('重新刮削失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
      if (browseKey) {
        setEntryBusyMap((m) => {
          const next = { ...m };
          delete next[browseKey];
          return next;
        });
      }
    }
  };

  const handleScanAllReview = async () => {
    setQueueScanning(true);
    try {
      const res = await api.scanReview();
      setQueueStatus('pending');
      const list = Array.isArray(res.items) ? res.items : [];
      setQueueItems(list);
      publishPendingCount(list.length);
      setSelectedReviewIds(new Set());
      toast.success(
        '全量扫描预览完成',
        `新发现 / 更新 ${res.scanned ?? list.length} 条待确认项目`,
      );
    } catch (err) {
      toast.error('全量扫描失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQueueScanning(false);
    }
  };

  const handleApproveReviewOne = async (item: ReviewItem, dryRun: boolean) => {
    setReviewBusyMap((m) => ({ ...m, [item.id]: dryRun ? 'dry' : 'live' }));
    try {
      const res = await api.approveReview(item.id, dryRun);
      toast.success(
        dryRun ? '已执行预演确认' : '已正式批准入库',
        res.record?.target_dir || item.preview_target_dir || item.source_name,
      );
      if (!dryRun) {
        setQueueItems((prev) => prev.filter((it) => it.id !== item.id));
        setSelectedReviewIds((prev) => {
          const next = new Set(prev);
          next.delete(item.id);
          return next;
        });
        await syncReviewsAndCount();
      }
    } catch (err) {
      toast.error('批准操作失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleDismissReviewOne = async (item: ReviewItem) => {
    setReviewBusyMap((m) => ({ ...m, [item.id]: 'dismiss' }));
    try {
      await api.dismissReview(item.id);
      toast.info('已忽略该项目', item.source_name);
      if (queueStatus === 'pending') {
        setQueueItems((prev) => prev.filter((it) => it.id !== item.id));
      } else {
        await loadQueue(queueStatus);
      }
      setSelectedReviewIds((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleRestoreReviewOne = async (item: ReviewItem) => {
    setReviewBusyMap((m) => ({ ...m, [item.id]: 'restore' }));
    try {
      await api.restoreReview(item.id);
      toast.success('已恢复待确认状态', item.source_name);
      await loadQueue(queueStatus);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleBatchApproveReview = async (ids: number[], dryRun: boolean) => {
    if (ids.length === 0) return;
    setQueueBatchBusy(dryRun ? 'dry' : 'live');
    try {
      const res = await api.approveReviewBatch(ids, dryRun);
      if (res.failed > 0) {
        toast.warning(
          `批量处理完成：成功 ${res.approved}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        toast.success(
          dryRun ? `已完成 ${res.approved} 条预演` : `已正式入库 ${res.approved} 条`,
        );
      }
      await loadQueue(queueStatus);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('批量批准失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQueueBatchBusy(null);
    }
  };

  // Derived Queue data
  const filteredQueueItems = useMemo(() => {
    const q = queueQuery.trim().toLowerCase();
    if (!q) return queueItems;
    return queueItems.filter((it) => {
      const norm = normalizeReviewItem(it);
      return (
        it.source_name.toLowerCase().includes(q) ||
        it.source_dir.toLowerCase().includes(q) ||
        norm.effectiveNumber.toLowerCase().includes(q) ||
        (norm.movie?.title ?? '').toLowerCase().includes(q) ||
        (it.preview_target_dir ?? '').toLowerCase().includes(q)
      );
    });
  }, [queueItems, queueQuery]);

  const selectableQueueIds = useMemo(
    () =>
      filteredQueueItems
        .filter((it) => it.status === 'pending')
        .map((it) => it.id),
    [filteredQueueItems],
  );

  const allQueueSelected =
    selectableQueueIds.length > 0 &&
    selectableQueueIds.every((id) => selectedReviewIds.has(id));
  const someQueueSelected =
    selectableQueueIds.some((id) => selectedReviewIds.has(id)) &&
    !allQueueSelected;

  useEffect(() => {
    if (queueSelectAllRef.current) {
      queueSelectAllRef.current.indeterminate = someQueueSelected;
    }
  }, [someQueueSelected]);

  const toggleQueueSelectAll = () => {
    if (allQueueSelected) {
      setSelectedReviewIds((prev) => {
        const next = new Set(prev);
        for (const id of selectableQueueIds) next.delete(id);
        return next;
      });
    } else {
      setSelectedReviewIds((prev) => {
        const next = new Set(prev);
        for (const id of selectableQueueIds) next.add(id);
        return next;
      });
    }
  };

  const toggleQueueSelect = (id: number) => {
    setSelectedReviewIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const handleConfirmExecute = async () => {
    if (!confirmState) return;
    setConfirmBusy(true);
    setConfirmError('');
    try {
      if (confirmState.kind === 'inbox-organize') {
        const singleKey =
          confirmState.targets.length === 1
            ? allInboxItems.find(
                (it) => it.source_id === confirmState.targets[0]!.source_id,
              )?.source_key
            : undefined;
        await executeOrganizeTargets(confirmState.targets, false, singleKey);
      } else if (confirmState.kind === 'review-approve-one') {
        await handleApproveReviewOne(confirmState.item, false);
      } else if (confirmState.kind === 'review-approve-batch') {
        await handleBatchApproveReview(confirmState.ids, false);
      }
      setConfirmState(null);
    } catch (err) {
      setConfirmError(err instanceof Error ? err.message : '操作失败');
    } finally {
      setConfirmBusy(false);
    }
  };

  const browseBusyGlobal = browseBatchBusy !== null;
  const queueBusyGlobal = queueBatchBusy !== null;

  return (
    <div className="view">
      <header className="kk-page-head">
        <div>
          <h1 className="kk-page-title">待整理工作台</h1>
          <p className="kk-page-sub">
            按需浏览云端收件箱并懒加载子目录，确认刮削预览后再精准干跑或正式入库
          </p>
        </div>

        <div className="kk-page-actions">
          {engineRunning ? (
            <span className="status-dot-label is-running">
              <span className="status-dot" aria-hidden="true" />
              整理任务运行中 · {phaseLabel(status?.phase ?? '')}
            </span>
          ) : null}
          <Button
            size="sm"
            variant="secondary"
            onClick={() => onNavigate('overview')}
          >
            状态总览
          </Button>
        </div>
      </header>

      <div style={{ marginBottom: 16 }}>
        <WorkspaceTabs
          id="inbox-workspace"
          label="待整理工作区模式"
          tabs={[
            ['browse', '收件箱浏览', FolderOpen],
            ['queue', '待确认队列', ClipboardList],
          ]}
          active={activeTab}
          change={setActiveTab}
          badges={{ queue: String(pendingCount) }}
        />
      </div>

      {/* ==================== Tab 1: 收件箱浏览 ==================== */}
      {activeTab === 'browse' ? (
        <section
          id="inbox-workspace-panel-browse"
          role="tabpanel"
          aria-labelledby="inbox-workspace-tab-browse"
        >
          {/* 配置收件箱摘要条 */}
          {inboxData?.configured && inboxData.inboxes.length > 0 ? (
            <div className="inbox-summary-strip" aria-label="收件箱来源状态">
              {inboxData.inboxes.map((box) => (
                <div
                  key={`${box.route}-${box.ref}`}
                  className={`inbox-route-chip${box.error ? ' is-error' : ''}`}
                >
                  <Badge variant={routeBadgeVariant(box.route)}>
                    {routeShortLabel(box.route)}
                  </Badge>
                  <span className="kk-mono kk-truncate" style={{ maxWidth: 220 }}>
                    {box.ref}
                  </span>
                  {box.error ? (
                    <span
                      style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 4,
                        fontWeight: 600,
                      }}
                    >
                      <AlertTriangle size={12} aria-hidden="true" />
                      {box.error}
                    </span>
                  ) : (
                    <span className="tabular-nums muted">{box.count} 项</span>
                  )}
                </div>
              ))}
            </div>
          ) : null}

          {/* 浏览器工具栏 */}
          <div className="kk-toolbar">
            <div className="kk-toolbar-group">
              <div className="kk-pill-group" role="group" aria-label="按收件箱路由筛选">
                {(
                  [
                    ['all', '全部'],
                    ['mixed', '混合'],
                    ['jav', '日区'],
                    ['cn', '国产'],
                  ] as const
                ).map(([key, label]) => {
                  const hasErr = routeSummary.errors[key];
                  const cnt = routeSummary.counts[key];
                  return (
                    <button
                      key={key}
                      type="button"
                      className={`kk-pill${routeFilter === key ? ' active' : ''}`}
                      aria-pressed={routeFilter === key}
                      onClick={() => setRouteFilter(key)}
                    >
                      {hasErr ? (
                        <span
                          className="status-dot"
                          style={{ background: 'var(--danger)' }}
                          title="该路由存在读取异常"
                          aria-hidden="true"
                        />
                      ) : null}
                      <span>{label}</span>
                      <span className="tabular-nums muted" style={{ fontSize: 11 }}>
                        {cnt}
                      </span>
                    </button>
                  );
                })}
              </div>

              <div className="kk-search">
                <Search aria-hidden="true" />
                <input
                  type="text"
                  value={browseQuery}
                  onChange={(e) => setBrowseQuery(e.target.value)}
                  placeholder="搜索名称、番号或洗名..."
                  aria-label="搜索收件箱条目"
                />
                {browseQuery ? (
                  <button
                    type="button"
                    className="icon-button"
                    style={{ width: 22, height: 22 }}
                    aria-label="清空搜索"
                    onClick={() => setBrowseQuery('')}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                ) : null}
              </div>

              <label className="kk-check-label">
                <input
                  type="checkbox"
                  checked={showDismissed}
                  onChange={(e) => setShowDismissed(e.target.checked)}
                />
                <span>
                  显示已忽略
                  {dismissedBrowseCount > 0 ? ` (${dismissedBrowseCount})` : ''}
                </span>
              </label>
            </div>

            <div className="kk-toolbar-group">
              <span className="muted" style={{ fontSize: 11.5 }}>
                浅层刷新 · 不触发刮削
                {inboxData?.refreshed_at
                  ? ` · ${formatShortTime(inboxData.refreshed_at)}`
                  : ''}
              </span>
              <Button
                size="sm"
                variant="secondary"
                loading={inboxRefreshing}
                disabled={browseLoading}
                onClick={() => void fetchInbox(true)}
              >
                <RefreshCw
                  size={14}
                  className={inboxRefreshing ? 'kk-spin' : undefined}
                  aria-hidden="true"
                />
                刷新目录
              </Button>
            </div>
          </div>

          {/* 列表区 */}
          {browseLoading && !inboxData ? (
            <div className="inbox-list">
              {[0, 1, 2, 3, 4].map((idx) => (
                <div key={idx} className="inbox-row">
                  <Skeleton style={{ width: 18, height: 18 }} />
                  <div style={{ display: 'grid', gap: 8 }}>
                    <Skeleton style={{ width: '52%', height: 18 }} />
                    <Skeleton style={{ width: '34%', height: 13 }} />
                  </div>
                  <Skeleton style={{ width: 140, height: 28 }} />
                </div>
              ))}
            </div>
          ) : inboxData && !inboxData.configured ? (
            <EmptyState
              icon={<FolderOpen size={20} />}
              title="尚未配置存储后端与收件箱路径"
              description="请先在「系统设置 → 存储与目录」中完成 CD2 / 115 凭据与收件箱、媒体库路径配置，保存后即可浏览待整理内容。"
              actions={
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onNavigate('settings', 'storage')}
                >
                  前往存储设置
                </Button>
              }
            />
          ) : filteredBrowseItems.length === 0 ? (
            <EmptyState
              icon={<Inbox size={20} />}
              title={
                browseQuery || routeFilter !== 'all'
                  ? '没有符合当前筛选的收件箱条目'
                  : allInboxItems.length > 0 && !showDismissed
                    ? '当前收件箱条目均已忽略'
                    : '收件箱为空'
              }
              description={
                allInboxItems.length > 0 && !showDismissed && dismissedBrowseCount > 0
                  ? `有 ${dismissedBrowseCount} 个条目已标记为忽略，开启「显示已忽略」即可查看或恢复。`
                  : '云端收件箱暂未发现新的待整理文件或目录，可点击「刷新目录」执行一次浅层同步。'
              }
              actions={
                <>
                  {allInboxItems.length > 0 && !showDismissed && dismissedBrowseCount > 0 ? (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => setShowDismissed(true)}
                    >
                      显示已忽略 ({dismissedBrowseCount})
                    </Button>
                  ) : null}
                  {browseQuery || routeFilter !== 'all' ? (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setBrowseQuery('');
                        setRouteFilter('all');
                      }}
                    >
                      清除筛选
                    </Button>
                  ) : null}
                  <Button
                    size="sm"
                    variant="primary"
                    loading={inboxRefreshing}
                    onClick={() => void fetchInbox(true)}
                  >
                    <RefreshCw size={14} aria-hidden="true" />
                    刷新目录
                  </Button>
                </>
              }
            />
          ) : (
            <div className="inbox-list">
              {/* 全选行 */}
              <div
                className="inbox-row"
                style={{
                  background: 'var(--subtle)',
                  paddingTop: 9,
                  paddingBottom: 9,
                  alignItems: 'center',
                }}
              >
                <div className="inbox-row-check" style={{ paddingTop: 0 }}>
                  <input
                    ref={browseSelectAllRef}
                    type="checkbox"
                    checked={allBrowseSelected}
                    onChange={toggleBrowseSelectAll}
                    aria-label="全选当前收件箱条目"
                  />
                </div>
                <div className="inbox-row-body">
                  <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--ink)' }}>
                    {allBrowseSelected ? '取消全选当前列表' : '全选当前列表'}{' '}
                    <span className="tabular-nums muted">
                      ({filteredBrowseItems.length} 项)
                    </span>
                  </span>
                </div>
                <div className="inbox-row-actions">
                  {selectedKeys.size > 0 ? (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => setSelectedKeys(new Set())}
                    >
                      清空已选 ({selectedKeys.size})
                    </Button>
                  ) : (
                    <span className="muted" style={{ fontSize: 11.5 }}>
                      勾选条目可批量刮削、干跑或正式入库
                    </span>
                  )}
                </div>
              </div>

              {filteredBrowseItems.map((entry) => {
                const isSelected = selectedKeys.has(entry.source_key);
                const isExpanded = Boolean(expandedDirs[entry.source_id]);
                const childState = childrenCache[entry.source_id];
                const hasPendingReview = Boolean(
                  entry.review && entry.review_status === 'pending',
                );
                const isPreviewOpen = Boolean(
                  hasPendingReview && expandedPreviews[entry.source_key],
                );
                const isDismissed = entry.review_status === 'dismissed';
                const rowBusy = entryBusyMap[entry.source_key];
                const isRowBusy = Boolean(rowBusy) || browseBusyGlobal;
                const guessSuffix = suffixBadgeInfo(entry.guess_suffix);

                const statusLabel = isDismissed
                  ? { cls: 'is-dismissed', text: '已忽略' }
                  : hasPendingReview
                    ? { cls: 'is-ready', text: '已刮削待入库' }
                    : entry.review_status === 'approved'
                      ? { cls: 'is-approved', text: '已批准' }
                      : { cls: 'is-idle', text: '未刮削' };

                return (
                  <div
                    key={entry.source_key}
                    className={`inbox-row${isSelected ? ' selected' : ''}${entry.settling ? ' is-settling' : ''}`}
                  >
                    <div className="inbox-row-check">
                      <input
                        type="checkbox"
                        checked={isSelected}
                        onChange={() => toggleBrowseSelect(entry.source_key)}
                        aria-label={`选择 ${entry.source_name}`}
                      />
                    </div>

                    <div className="inbox-row-body">
                      <div className="inbox-row-head">
                        {entry.is_dir ? (
                          <button
                            type="button"
                            className="icon-button"
                            style={{ width: 26, height: 26 }}
                            aria-expanded={isExpanded}
                            aria-label={isExpanded ? '收起子目录' : '展开子目录'}
                            onClick={() => toggleDirExpand(entry)}
                          >
                            {isExpanded ? (
                              <ChevronDown size={15} aria-hidden="true" />
                            ) : (
                              <ChevronRight size={15} aria-hidden="true" />
                            )}
                          </button>
                        ) : (
                          <span
                            style={{
                              width: 26,
                              height: 26,
                              display: 'inline-flex',
                              alignItems: 'center',
                              justifyContent: 'center',
                              color: 'var(--muted)',
                            }}
                            aria-hidden="true"
                          >
                            <Film size={14} />
                          </span>
                        )}

                        <span className="inbox-row-title">{entry.source_name}</span>

                        <Badge variant={routeBadgeVariant(entry.route_hint)}>
                          {routeShortLabel(entry.route_hint)}
                        </Badge>

                        {/* 零网络本地猜测徽标 */}
                        {entry.guess_type === 'jav' ? (
                          <>
                            <Badge variant={entry.guess_number ? 'coral' : 'neutral'}>
                              {entry.guess_number || '未识别番号'}
                            </Badge>
                            {guessSuffix ? (
                              <Badge variant={guessSuffix.variant}>
                                {guessSuffix.text}
                              </Badge>
                            ) : null}
                          </>
                        ) : (
                          <Badge variant="brand">
                            {entry.guess_clean_title
                              ? `国产洗名 -> ${entry.guess_clean_title}`
                              : '国产洗名'}
                          </Badge>
                        )}

                        {entry.settling ? (
                          <Badge variant="warn">
                            <Clock size={11} aria-hidden="true" />
                            静置中
                          </Badge>
                        ) : null}

                        <span className={`status-dot-label ${statusLabel.cls}`}>
                          <span className="status-dot" aria-hidden="true" />
                          {statusLabel.text}
                        </span>
                      </div>

                      <div className="inbox-row-meta">
                        <span className="tabular-nums">
                          {entry.is_dir && entry.size <= 0
                            ? '文件夹'
                            : formatBytes(entry.size)}
                        </span>
                        <span className="tabular-nums">
                          修改于 {formatShortTime(entry.mtime)}
                        </span>
                        <span className="kk-mono kk-truncate" style={{ maxWidth: 260 }}>
                          {entry.inbox_ref}
                        </span>
                        {entry.review?.preview_target_dir ? (
                          <span
                            className="kk-mono kk-truncate"
                            style={{ color: 'var(--accent)', maxWidth: 320 }}
                          >
                            → {entry.review.preview_target_dir}
                          </span>
                        ) : null}
                      </div>
                    </div>

                    {/* 行快捷操作 */}
                    <div className="inbox-row-actions">
                      {isDismissed ? (
                        <Button
                          size="xs"
                          variant="secondary"
                          loading={rowBusy === 'restore'}
                          disabled={isRowBusy}
                          onClick={() => void handleRestoreFromBrowse(entry)}
                        >
                          <RotateCcw size={13} aria-hidden="true" />
                          恢复
                        </Button>
                      ) : hasPendingReview ? (
                        <>
                          <Button
                            size="xs"
                            variant="secondary"
                            onClick={() =>
                              setExpandedPreviews((prev) => ({
                                ...prev,
                                [entry.source_key]: !prev[entry.source_key],
                              }))
                            }
                          >
                            {isPreviewOpen ? (
                              <ChevronUp size={13} aria-hidden="true" />
                            ) : (
                              <Eye size={13} aria-hidden="true" />
                            )}
                            {isPreviewOpen ? '收起预览' : '预览详情'}
                          </Button>
                          <Button
                            size="xs"
                            variant="secondary"
                            loading={rowBusy === 'dry'}
                            disabled={isRowBusy || engineRunning}
                            onClick={() =>
                              void executeOrganizeTargets(
                                [toInboxTargetItem(entry)],
                                true,
                                entry.source_key,
                              )
                            }
                          >
                            <TestTube2 size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                            干跑
                          </Button>
                          <Button
                            size="xs"
                            variant="primary"
                            loading={rowBusy === 'live'}
                            disabled={isRowBusy || engineRunning}
                            onClick={() => {
                              setConfirmError('');
                              setConfirmState({
                                kind: 'inbox-organize',
                                targets: [toInboxTargetItem(entry)],
                                label: entry.source_name,
                              });
                            }}
                          >
                            <Check size={13} aria-hidden="true" />
                            正式入库
                          </Button>
                          <Button
                            size="xs"
                            variant="ghost"
                            loading={rowBusy === 'dismiss'}
                            disabled={isRowBusy}
                            onClick={() => void handleDismissEntries([entry], false)}
                          >
                            <X size={13} aria-hidden="true" />
                            忽略
                          </Button>
                        </>
                      ) : (
                        <>
                          <Button
                            size="xs"
                            variant="secondary"
                            loading={rowBusy === 'prepare'}
                            disabled={isRowBusy}
                            onClick={() => void handlePrepareEntries([entry], false)}
                          >
                            <FolderSearch size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                            刮削预览
                          </Button>
                          <Button
                            size="xs"
                            variant="ghost"
                            loading={rowBusy === 'dismiss'}
                            disabled={isRowBusy}
                            onClick={() => void handleDismissEntries([entry], false)}
                          >
                            <X size={13} aria-hidden="true" />
                            忽略
                          </Button>
                        </>
                      )}
                    </div>

                    {/* 懒加载子目录列表 */}
                    {entry.is_dir && isExpanded ? (
                      <div className="inbox-children">
                        {childState?.loading ? (
                          <div style={{ display: 'grid', gap: 6 }}>
                            <Skeleton style={{ height: 22, width: '65%' }} />
                            <Skeleton style={{ height: 22, width: '48%' }} />
                          </div>
                        ) : childState?.error ? (
                          <div
                            style={{
                              display: 'flex',
                              alignItems: 'center',
                              justifyContent: 'space-between',
                              gap: 10,
                              fontSize: 12,
                              color: 'var(--danger)',
                            }}
                          >
                            <span>读取子目录失败：{childState.error}</span>
                            <Button
                              size="xs"
                              variant="secondary"
                              onClick={() => void loadFolderChildren(entry.source_id, true)}
                            >
                              重试
                            </Button>
                          </div>
                        ) : !childState || childState.items.length === 0 ? (
                          <span className="muted" style={{ fontSize: 12 }}>
                            该目录为空
                          </span>
                        ) : (
                          childState.items.map((child) => (
                            <div key={child.id || child.name} className="inbox-child-item">
                              <span
                                style={{
                                  display: 'inline-flex',
                                  alignItems: 'center',
                                  gap: 8,
                                  minWidth: 0,
                                }}
                              >
                                {childKindIcon(child.kind)}
                                <span className="kk-mono kk-truncate">{child.name}</span>
                              </span>
                              <span
                                className="tabular-nums muted"
                                style={{ fontSize: 11.5, flexShrink: 0 }}
                              >
                                {child.is_dir ? '目录' : formatBytes(child.size)}
                              </span>
                            </div>
                          ))
                        )}
                      </div>
                    ) : null}

                    {/* 内联刮削预览与人工修正面板 */}
                    {isPreviewOpen && entry.review ? (
                      <ReviewPreviewPanel
                        review={entry.review}
                        draft={getDraftForReview(drafts, entry.review)}
                        busyAction={rowBusy || reviewBusyMap[entry.review.id]}
                        engineRunning={engineRunning}
                        onDraftChange={(patch, fallback) =>
                          setDraft(entry.review!.id, patch, fallback)
                        }
                        onRescrape={(override) =>
                          void handleRescrapeReview(
                            entry.review!,
                            override,
                            entry.source_key,
                          )
                        }
                        onDryRun={() =>
                          void executeOrganizeTargets(
                            [toInboxTargetItem(entry)],
                            true,
                            entry.source_key,
                          )
                        }
                        onLiveOrganize={() => {
                          setConfirmError('');
                          setConfirmState({
                            kind: 'inbox-organize',
                            targets: [toInboxTargetItem(entry)],
                            label: entry.source_name,
                          });
                        }}
                        onDismiss={() => void handleDismissEntries([entry], false)}
                      />
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </section>
      ) : null}

      {/* ==================== Tab 2: 待确认队列 ==================== */}
      {activeTab === 'queue' ? (
        <section
          id="inbox-workspace-panel-queue"
          role="tabpanel"
          aria-labelledby="inbox-workspace-tab-queue"
        >
          <div className="kk-toolbar">
            <div className="kk-toolbar-group">
              <div className="kk-pill-group" role="group" aria-label="按队列状态筛选">
                {(
                  [
                    ['pending', '待确认'],
                    ['approved', '已批准'],
                    ['dismissed', '已忽略'],
                    ['all', '全部'],
                  ] as const
                ).map(([key, label]) => (
                  <button
                    key={key}
                    type="button"
                    className={`kk-pill${queueStatus === key ? ' active' : ''}`}
                    aria-pressed={queueStatus === key}
                    onClick={() => setQueueStatus(key)}
                  >
                    {label}
                  </button>
                ))}
              </div>

              <div className="kk-search">
                <Search aria-hidden="true" />
                <input
                  type="text"
                  value={queueQuery}
                  onChange={(e) => setQueueQuery(e.target.value)}
                  placeholder="搜索文件名、番号或片名..."
                  aria-label="搜索待确认队列"
                />
                {queueQuery ? (
                  <button
                    type="button"
                    className="icon-button"
                    style={{ width: 22, height: 22 }}
                    aria-label="清空搜索"
                    onClick={() => setQueueQuery('')}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            </div>

            <div className="kk-toolbar-group">
              <Button
                size="sm"
                variant="secondary"
                disabled={queueLoading || queueScanning}
                onClick={() => void loadQueue(queueStatus)}
              >
                <RefreshCw
                  size={14}
                  className={queueLoading ? 'kk-spin' : undefined}
                  aria-hidden="true"
                />
                刷新列表
              </Button>

              <Button
                size="sm"
                variant="secondary"
                loading={queueScanning}
                disabled={engineRunning}
                onClick={() => void handleScanAllReview()}
              >
                <FolderSearch size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                全量扫描预览
              </Button>
              <span className="muted" style={{ fontSize: 11.5 }}>
                将遍历所有子目录并逐一刮削
              </span>
            </div>
          </div>

          {queueLoading && queueItems.length === 0 ? (
            <div className="inbox-list">
              {[0, 1, 2].map((idx) => (
                <div key={idx} className="inbox-row">
                  <Skeleton style={{ width: 18, height: 18 }} />
                  <div style={{ display: 'grid', gap: 8 }}>
                    <Skeleton style={{ width: '58%', height: 18 }} />
                    <Skeleton style={{ width: '100%', height: 110 }} />
                  </div>
                </div>
              ))}
            </div>
          ) : filteredQueueItems.length === 0 ? (
            <EmptyState
              icon={<Inbox size={20} />}
              title={
                queueQuery
                  ? '未找到匹配的待确认项目'
                  : queueStatus === 'pending'
                    ? '待确认队列为空'
                    : '当前筛选下暂无记录'
              }
              description="可在「收件箱浏览」中精准勾选条目点击「刮削预览」，或使用右上角「全量扫描预览」（将遍历所有子目录并逐一刮削）。"
              actions={
                <>
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => setActiveTab('browse')}
                  >
                    返回收件箱浏览
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    loading={queueScanning}
                    disabled={engineRunning}
                    onClick={() => void handleScanAllReview()}
                  >
                    <FolderSearch size={14} aria-hidden="true" />
                    全量扫描预览
                  </Button>
                  {queueQuery ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => setQueueQuery('')}
                    >
                      清除筛选
                    </Button>
                  ) : null}
                </>
              }
            />
          ) : (
            <div className="inbox-list">
              {selectableQueueIds.length > 0 ? (
                <div
                  className="inbox-row"
                  style={{
                    background: 'var(--subtle)',
                    paddingTop: 9,
                    paddingBottom: 9,
                    alignItems: 'center',
                  }}
                >
                  <div className="inbox-row-check" style={{ paddingTop: 0 }}>
                    <input
                      ref={queueSelectAllRef}
                      type="checkbox"
                      checked={allQueueSelected}
                      onChange={toggleQueueSelectAll}
                      aria-label="全选待确认项目"
                    />
                  </div>
                  <div className="inbox-row-body">
                    <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--ink)' }}>
                      {allQueueSelected ? '取消全选待确认项' : '全选待确认项'}{' '}
                      <span className="tabular-nums muted">
                        ({selectableQueueIds.length} 项)
                      </span>
                    </span>
                  </div>
                  <div className="inbox-row-actions">
                    {selectedReviewIds.size > 0 ? (
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => setSelectedReviewIds(new Set())}
                      >
                        清空已选 ({selectedReviewIds.size})
                      </Button>
                    ) : null}
                  </div>
                </div>
              ) : null}

              {filteredQueueItems.map((item) => {
                const norm = normalizeReviewItem(item);
                const draft = getDraftForReview(drafts, item);
                const rowBusy = reviewBusyMap[item.id];
                const isPending = item.status === 'pending';
                const checked = selectedReviewIds.has(item.id);
                const suffixInfo = suffixBadgeInfo(item.jav_suffix);
                const isExpanded = queueExpanded[item.id] ?? isPending;

                const statusCls =
                  item.status === 'pending'
                    ? 'is-pending'
                    : item.status === 'approved'
                      ? 'is-approved'
                      : 'is-dismissed';
                const statusText =
                  item.status === 'pending'
                    ? '待确认'
                    : item.status === 'approved'
                      ? '已批准'
                      : '已忽略';

                return (
                  <div
                    key={item.id}
                    className={`inbox-row${checked ? ' selected' : ''}`}
                  >
                    <div className="inbox-row-check">
                      {isPending ? (
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => toggleQueueSelect(item.id)}
                          aria-label={`选择 ${item.source_name}`}
                        />
                      ) : null}
                    </div>

                    <div className="inbox-row-body">
                      <div className="inbox-row-head">
                        <span className="inbox-row-title">{item.source_name}</span>
                        <Badge variant={norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'}>
                          {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
                        </Badge>
                        {norm.effectiveNumber ? (
                          <Badge variant="coral">{norm.effectiveNumber}</Badge>
                        ) : null}
                        {suffixInfo ? (
                          <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge>
                        ) : null}
                        {norm.partBadges.map((p) => (
                          <Badge key={p} variant="info">
                            {p}
                          </Badge>
                        ))}
                        <Badge variant="neutral">{routeHintLabel(item.route_hint)}</Badge>
                        <span className={`status-dot-label ${statusCls}`}>
                          <span className="status-dot" aria-hidden="true" />
                          {statusText}
                        </span>
                      </div>

                      <div className="inbox-row-meta">
                        <span className="kk-mono kk-truncate" style={{ maxWidth: 320 }}>
                          所在目录：{item.source_dir || '—'}
                        </span>
                        <span className="tabular-nums">
                          更新于 {formatShortTime(item.updated_at)}
                        </span>
                      </div>
                    </div>

                    <div className="inbox-row-actions">
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() =>
                          setQueueExpanded((prev) => ({
                            ...prev,
                            [item.id]: !isExpanded,
                          }))
                        }
                      >
                        {isExpanded ? (
                          <ChevronUp size={13} aria-hidden="true" />
                        ) : (
                          <ChevronDown size={13} aria-hidden="true" />
                        )}
                        {isExpanded ? '收起' : '展开详情'}
                      </Button>

                      {item.status === 'dismissed' ? (
                        <Button
                          size="xs"
                          variant="secondary"
                          loading={rowBusy === 'restore'}
                          disabled={Boolean(rowBusy) || queueBusyGlobal}
                          onClick={() => void handleRestoreReviewOne(item)}
                        >
                          <RotateCcw size={13} aria-hidden="true" />
                          恢复待确认
                        </Button>
                      ) : isPending ? (
                        <>
                          <Button
                            size="xs"
                            variant="secondary"
                            loading={rowBusy === 'dry'}
                            disabled={Boolean(rowBusy) || queueBusyGlobal || engineRunning}
                            onClick={() => void handleApproveReviewOne(item, true)}
                          >
                            <TestTube2 size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                            干跑
                          </Button>
                          <Button
                            size="xs"
                            variant="primary"
                            loading={rowBusy === 'live'}
                            disabled={Boolean(rowBusy) || queueBusyGlobal || engineRunning}
                            onClick={() => {
                              setConfirmError('');
                              setConfirmState({ kind: 'review-approve-one', item });
                            }}
                          >
                            <Check size={13} aria-hidden="true" />
                            正式入库
                          </Button>
                          <Button
                            size="xs"
                            variant="ghost"
                            loading={rowBusy === 'dismiss'}
                            disabled={Boolean(rowBusy) || queueBusyGlobal}
                            onClick={() => void handleDismissReviewOne(item)}
                          >
                            <X size={13} aria-hidden="true" />
                            忽略
                          </Button>
                        </>
                      ) : null}
                    </div>

                    {isExpanded ? (
                      <ReviewPreviewPanel
                        review={item}
                        draft={draft}
                        busyAction={rowBusy}
                        engineRunning={engineRunning}
                        onDraftChange={(patch, fallback) =>
                          setDraft(item.id, patch, fallback)
                        }
                        onRescrape={(override) =>
                          void handleRescrapeReview(item, override)
                        }
                        onDryRun={() => void handleApproveReviewOne(item, true)}
                        onLiveOrganize={() => {
                          setConfirmError('');
                          setConfirmState({ kind: 'review-approve-one', item });
                        }}
                        onDismiss={() => void handleDismissReviewOne(item)}
                        onRestore={() => void handleRestoreReviewOne(item)}
                      />
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </section>
      ) : null}

      {/* 底部悬浮 Liquid Glass 批量操作胶囊栏 — 收件箱浏览 */}
      {activeTab === 'browse' && selectedKeys.size > 0 ? (
        <div className="selection-bar" role="region" aria-label="已选收件箱条目批量操作">
          <span>
            已选 <b>{selectedKeys.size}</b> 项
          </span>
          <div>
            <Button
              size="xs"
              variant="ghost"
              disabled={browseBusyGlobal}
              onClick={() => setSelectedKeys(new Set())}
            >
              取消选择
            </Button>
            <Button
              size="xs"
              variant="secondary"
              loading={browseBatchBusy === 'prepare'}
              disabled={browseBusyGlobal}
              onClick={() => void handlePrepareEntries(selectedBrowseEntries, true)}
            >
              <FolderSearch size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              刮削预览
            </Button>
            <Button
              size="xs"
              variant="secondary"
              loading={browseBatchBusy === 'dry'}
              disabled={browseBusyGlobal || engineRunning}
              onClick={() =>
                void executeOrganizeTargets(
                  selectedBrowseEntries.map(toInboxTargetItem),
                  true,
                )
              }
            >
              <TestTube2 size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              干跑模拟
            </Button>
            <Button
              size="xs"
              variant="primary"
              loading={browseBatchBusy === 'live'}
              disabled={browseBusyGlobal || engineRunning}
              onClick={() => {
                setConfirmError('');
                setConfirmState({
                  kind: 'inbox-organize',
                  targets: selectedBrowseEntries.map(toInboxTargetItem),
                  label: `${selectedBrowseEntries.length} 个选中条目`,
                });
              }}
            >
              <CheckCheck size={13} aria-hidden="true" />
              正式入库
            </Button>
            <Button
              size="xs"
              variant="ghost"
              loading={browseBatchBusy === 'dismiss'}
              disabled={browseBusyGlobal}
              onClick={() => void handleDismissEntries(selectedBrowseEntries, true)}
            >
              <X size={13} aria-hidden="true" />
              忽略
            </Button>
          </div>
        </div>
      ) : null}

      {/* 底部悬浮 Liquid Glass 批量操作胶囊栏 — 待确认队列 */}
      {activeTab === 'queue' && selectedReviewIds.size > 0 ? (
        <div className="selection-bar" role="region" aria-label="已选待确认队列批量操作">
          <span>
            已选 <b>{selectedReviewIds.size}</b> 项
          </span>
          <div>
            <Button
              size="xs"
              variant="ghost"
              disabled={queueBusyGlobal}
              onClick={() => setSelectedReviewIds(new Set())}
            >
              取消选择
            </Button>
            <Button
              size="xs"
              variant="secondary"
              loading={queueBatchBusy === 'dry'}
              disabled={queueBusyGlobal || engineRunning}
              onClick={() =>
                void handleBatchApproveReview(Array.from(selectedReviewIds), true)
              }
            >
              <TestTube2 size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              批量干跑
            </Button>
            <Button
              size="xs"
              variant="primary"
              loading={queueBatchBusy === 'live'}
              disabled={queueBusyGlobal || engineRunning}
              onClick={() => {
                setConfirmError('');
                setConfirmState({
                  kind: 'review-approve-batch',
                  ids: Array.from(selectedReviewIds),
                });
              }}
            >
              <CheckCheck size={13} aria-hidden="true" />
              批量正式入库
            </Button>
          </div>
        </div>
      ) : null}

      {/* 正式入库二次确认弹窗 */}
      <ConfirmDialog
        open={confirmState !== null}
        title="确认正式入库"
        tone="primary"
        confirmLabel="确认正式入库"
        busyLabel="正在执行入库…"
        busy={confirmBusy}
        error={confirmError}
        description={
          confirmState?.kind === 'inbox-organize'
            ? `确定要将「${confirmState.label}」正式整理并移动到云端媒体库吗？`
            : confirmState?.kind === 'review-approve-one'
              ? `确定要正式批准入库「${confirmState.item.source_name}」吗？`
              : confirmState?.kind === 'review-approve-batch'
                ? `确定要批量正式入库所选的 ${confirmState.ids.length} 个待确认项目吗？`
                : ''
        }
        detail="正式入库将按当前规则在云端重命名、移动主视频并清理推广垃圾文件；如尚未确认预览效果，建议先执行「干跑模拟」。"
        onCancel={() => {
          if (!confirmBusy) {
            setConfirmState(null);
            setConfirmError('');
          }
        }}
        onConfirm={() => void handleConfirmExecute()}
      />
    </div>
  );
}
