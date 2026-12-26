import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { ArrowLeft, ArrowUp, FileArchive, FolderOpen, HardDrive, Inbox, RefreshCw, RotateCw, X } from 'lucide-react';
import {
  ArchiveExtractModal,
  type ArchiveExtractTarget,
} from '../components/ArchiveExtractModal';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { InlineTaskProgress, useBgTask } from '../components/InlineTaskProgress';
import { OrganizeProgressCard } from '../components/OrganizeProgressCard';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  Modal,
  PageHeader,
  SearchInput,
  SectionTabs,
  Segmented,
  Stack,
  Toggle,
  type BadgeVariant,
} from '../components/ui';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { api } from '../lib/api';
import { getCategoryMeta, useCategories } from '../lib/categories';
import { notifyConfigUpdated } from '../lib/configSync';
import { formatShortTime, normalizeReviewItem, toInboxTargetItem } from '../lib/format';
import { spawnSparkles } from '../lib/prism-bus';
import '../styles/organize-progress.css';
import '../styles/organize-workbench.css';
import '../styles/stitch-ingest.css';
import type {
  CategoryConfig,
  InboxEntry,
  InboxTabId,
  LogEntry,
  NavPage,
  ReviewItem,
  SystemStatus,
  TargetDirMode,
} from '../types/api';
import { BlacklistView } from './inbox/BlacklistView';
import { InboxBrowseList } from './inbox/InboxBrowseList';
import { entryMediaType } from './inbox/InboxBrowseRow';
import {
  InboxPreviewPanel,
  InboxUnscrapedInspector,
  isArchiveEntryName,
} from './inbox/InboxPreviewPanel';
import { InboxSelectionBar } from './inbox/InboxSelectionBar';
import { InboxSourceBoard } from './inbox/InboxSourceBoard';
import { InboxToolbar } from './inbox/InboxToolbar';
import { ManualDirTab } from './inbox/ManualDirTab';
import { ReviewQueueList } from './inbox/ReviewQueueList';
import {
  combineSuffixParts,
  getConfirmDescription,
  getDraftForReview,
  hasPendingReviewEdits,
  isNumberScrapeCategory,
  matchesRawSourceName,
  reviewNeedsPlanBuild,
  splitSuffixParts,
  type ConfirmActionState,
  type DraftEdit,
  type InboxSubRoute,
  type InboxTab,
  type QueueStatusFilter,
  type RescrapeOverride,
  type TypeFilter,
} from './inbox/types';
import type { ProviderOptionItem } from './inbox/InboxPreviewPanel';
import { useInboxBrowse } from './inbox/useInboxBrowse';
import { useReviewQueue } from './inbox/useReviewQueue';
import { LearnTab } from './rules/LearnTab';

function getDefaultDraftForEntry(
  entry: InboxEntry,
  categories?: readonly CategoryConfig[],
): DraftEdit {
  const type = (entry.guess_type || '').trim().toLowerCase();
  const isUnclassified = type === '';
  const isNumberScrape =
    !isUnclassified &&
    (categories
      ? isNumberScrapeCategory(getCategoryMeta(categories, type))
      : type === 'jav');
  const guessParts = splitSuffixParts(entry.guess_suffix);
  return {
    type,
    number: entry.guess_number.trim(),
    title: isUnclassified || isNumberScrape ? '' : (entry.guess_clean_title || '').trim(),
    suffix: guessParts.base,
    extra_suffix: guessParts.extra,
  };
}

function browseStatusBadge(entry: InboxEntry): { variant: BadgeVariant; text: string } {
  if (entry.review_status === 'dismissed') return { variant: 'neutral', text: '已忽略' };
  if (entry.review && entry.review_status === 'pending') return { variant: 'warn', text: '待确认' };
  if (entry.review_status === 'approved') return { variant: 'ok', text: '已批准' };
  return { variant: 'neutral', text: '未刮削' };
}

function reviewStatusBadge(item: ReviewItem): { variant: BadgeVariant; text: string } {
  if (item.status === 'pending') return { variant: 'warn', text: '待确认' };
  if (item.status === 'approved') return { variant: 'ok', text: '已批准' };
  return { variant: 'neutral', text: '已忽略' };
}

const QUEUE_STATUS_OPTIONS: readonly { value: QueueStatusFilter; label: string }[] = [
  { value: 'pending', label: '待确认' },
  { value: 'approved', label: '已批准' },
  { value: 'dismissed', label: '已忽略' },
  { value: 'all', label: '全部状态' },
];

export interface InboxPageProps {
  embedded?: boolean;
  activeSubTab?: InboxTabId;
  activeTab?: InboxTabId;
  subRoute?: InboxSubRoute;
  onTabChange?: (tab: InboxTabId) => void;
  counts?: {
    pendingCount?: number;
    learnCount?: number;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onPendingCountChange?: (count: number) => void;
  onLearnCountChange?: (count: number) => void;
  status?: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  onCancelRun?: () => Promise<void> | void;
  /** 从概览跳转待确认时，自动选中该条 */
  focusReviewId?: number;
  /** 后台整理完成时的外部刷新信号 */
  refreshNonce?: number;
}

export function InboxPage({
  embedded = false,
  activeSubTab,
  activeTab: activeTabProp,
  subRoute,
  onTabChange,
  counts,
  onNavigate,
  onPendingCountChange,
  onLearnCountChange,
  status,
  liveLogs,
  sseConnected,
  onCancelRun,
  focusReviewId,
  refreshNonce = 0,
}: InboxPageProps) {
  const toast = useToast();
  const { categories, getMeta } = useCategories();
  const isWide = useMediaQuery('(min-width: 1200px)');
  const isMobileViewport = useMediaQuery('(max-width: 1023px)');
  const [mobileInspectorOpen, setMobileInspectorOpen] = useState(false);
  const [localTab, setLocalTab] = useState<InboxTabId>(() =>
    activeSubTab ?? activeTabProp ?? subRoute ?? (focusReviewId ? 'queue' : 'browse'),
  );
  const resolvedTab: InboxTabId = activeSubTab ?? activeTabProp ?? subRoute ?? localTab;
  const activeTab: InboxTab = resolvedTab === 'queue' ? 'queue' : 'browse';

  const [typeFilter, setTypeFilter] = useState<TypeFilter>('all');
  const [browseScrapeEnabled, setBrowseScrapeEnabled] = useState(true);
  const [browseBatchTargetDir, setBrowseBatchTargetDir] = useState('');
  const [browseBatchTargetDirMode, setBrowseBatchTargetDirMode] = useState<TargetDirMode>('direct');
  const [browseBatchTargetPickerOpen, setBrowseBatchTargetPickerOpen] = useState(false);
  const [pendingCount, setPendingCount] = useState(counts?.pendingCount ?? 0);
  const [syncedPendingOnce, setSyncedPendingOnce] = useState(false);
  const [drafts, setDrafts] = useState<Record<number, DraftEdit>>({});
  const [unscrapedDrafts, setUnscrapedDrafts] = useState<Record<string, DraftEdit>>({});
  const [selectedBrowseKey, setSelectedBrowseKey] = useState<string | null>(null);
  const [selectedReviewId, setSelectedReviewId] = useState<number | null>(focusReviewId ?? null);
  const [confirmState, setConfirmState] = useState<ConfirmActionState | null>(null);
  const [confirmSkippedDrafts, setConfirmSkippedDrafts] = useState(0);
  const [confirmBusy, setConfirmBusy] = useState(false);
  const confirming = useRef(false);
  const [confirmError, setConfirmError] = useState('');
  const browseScrollRef = useRef<HTMLDivElement | null>(null);
  const [showBrowseBackToTop, setShowBrowseBackToTop] = useState(false);
  const [liveOrganize, setLiveOrganize] = useState<{
    label: string;
    startedAtMs: number;
  } | null>(null);
  const [blockTarget, setBlockTarget] = useState<ReviewItem | null>(null);
  const [blockSourceInput, setBlockSourceInput] = useState('');
  const [blockBusy, setBlockBusy] = useState(false);
  const [extractTarget, setExtractTarget] = useState<ArchiveExtractTarget | null>(null);
  const [scraperProviders, setScraperProviders] = useState<ProviderOptionItem[]>([]);
  const reviewSyncSeq = useRef(0);
  const syncInboxRef = useRef<(byKey: Map<string, ReviewItem>) => void>(() => {});
  const inspectorRef = useRef<HTMLElement>(null);
  const lastApprovePointRef = useRef<{ x: number; y: number } | null>(null);
  const engineRunning = Boolean(status?.running);
  const unconfigured = Boolean(status && !status.configured);

  const captureApprovePoint = useCallback((event?: MouseEvent<HTMLElement>) => {
    if (event) {
      if (event.clientX > 0 || event.clientY > 0) {
        lastApprovePointRef.current = { x: event.clientX, y: event.clientY };
        return;
      }
      const rect = event.currentTarget.getBoundingClientRect();
      lastApprovePointRef.current = {
        x: Math.round(rect.left + rect.width / 2),
        y: Math.round(rect.top + rect.height / 2),
      };
    }
  }, []);

  const triggerApprovalSparkles = useCallback(() => {
    if (typeof window === 'undefined') return;
    const pt = lastApprovePointRef.current ?? {
      x: Math.round(window.innerWidth / 2),
      y: Math.round(window.innerHeight * 0.44),
    };
    spawnSparkles(pt.x, pt.y);
  }, []);

  useEffect(() => {
    if (!confirmState) return;
    const onPointerDown = (e: PointerEvent) => {
      if (e.clientX > 0 || e.clientY > 0) {
        lastApprovePointRef.current = { x: e.clientX, y: e.clientY };
      }
    };
    window.addEventListener('pointerdown', onPointerDown, true);
    return () => window.removeEventListener('pointerdown', onPointerDown, true);
  }, [confirmState]);

  useEffect(() => {
    if (focusReviewId !== undefined) {
      setSelectedReviewId(focusReviewId);
    }
  }, [focusReviewId]);

  useEffect(() => {
    if (activeSubTab) setLocalTab(activeSubTab);
    else if (activeTabProp) setLocalTab(activeTabProp);
    else if (subRoute) setLocalTab(subRoute);
  }, [activeSubTab, activeTabProp, subRoute]);

  useEffect(() => {
    if (unconfigured) return;
    let cancelled = false;
    void api
      .listScraperProviders()
      .then((res) => {
        if (cancelled || !Array.isArray(res?.providers)) return;
        setScraperProviders(
          res.providers.map((p) => ({
            id: p.id,
            name: p.name || p.id,
            enabled: Boolean(p.enabled),
          })),
        );
      })
      .catch(() => {
        // Fallback provider list inside InboxPreviewPanel remains available
      });
    return () => {
      cancelled = true;
    };
  }, [unconfigured]);

  const handleTabChange = useCallback(
    (next: InboxTabId) => {
      setLocalTab(next);
      if (onTabChange) onTabChange(next);
      else if (!embedded) onNavigate?.('inbox', next);
    },
    [embedded, onNavigate, onTabChange],
  );

  const publishPendingCount = useCallback(
    (count: number) => {
      setPendingCount(count);
      setSyncedPendingOnce(true);
      onPendingCountChange?.(count);
    },
    [onPendingCountChange],
  );

  const syncReviewsAndCount = useCallback(async () => {
    const seq = ++reviewSyncSeq.current;
    try {
      const res = await api.listReview('all');
      if (seq !== reviewSyncSeq.current) return;
      const all = Array.isArray(res.items) ? res.items : [];
      publishPendingCount(all.filter((r) => r.status === 'pending').length);
      const byKey = new Map<string, ReviewItem>();
      for (const rev of all) byKey.set(rev.source_key, rev);
      syncInboxRef.current(byKey);
    } catch {
      /* ignore background count sync errors */
    }
  }, [publishPendingCount]);

  const browse = useInboxBrowse(syncReviewsAndCount, typeFilter);
  const queue = useReviewQueue(publishPendingCount, syncReviewsAndCount, typeFilter);
  syncInboxRef.current = browse.syncInboxWithReviews;

  const inboxOrganizeTask = useBgTask('inbox_organize', {
    enabled: !unconfigured && resolvedTab !== 'manual',
    onFinished: (snap) => {
      void browse.applyOrganizeFinished(snap).then(() => {
        if (activeTab === 'queue') {
          void queue.loadQueue(queue.queueStatus);
        }
      });
    },
  });

  const reviewApproveTask = useBgTask('review_approve', {
    enabled: !unconfigured,
    onFinished: (snap) => {
      const rawApproved = snap.meta?.approved_source_ids;
      if (!snap.meta?.dry_run && Array.isArray(rawApproved) && rawApproved.length > 0) {
        browse.removeOrganized(new Set(rawApproved.map(String).filter(Boolean)));
      }
      if (!snap.meta?.dry_run && snap.succeeded > 0) {
        triggerApprovalSparkles();
      }
      void queue.applyBatchApproveFinished(snap);
    },
  });

  const reviewBatchAssignTask = useBgTask('review_batch_assign', {
    enabled: !unconfigured,
    onFinished: (snap) => {
      void queue.applyBatchAssignFinished(snap);
    },
  });

  const archiveExtractTask = useBgTask('archive_extract', {
    enabled: !unconfigured && resolvedTab !== 'manual',
    onFinished: () => {
      void browse.fetchInbox(true);
      void syncReviewsAndCount();
    },
  });

  // 首次进入手动整理页时自动读取后端收件箱缓存（0 次网盘请求）。
  const cacheHydratedRef = useRef(false);
  useEffect(() => {
    if (unconfigured || resolvedTab !== 'browse') return;
    if (cacheHydratedRef.current) return;
    cacheHydratedRef.current = true;
    void browse.loadCachedInbox();
  }, [unconfigured, resolvedTab, browse.loadCachedInbox]);

  // 切换页面与任务完成只同步本地记录与后端缓存，不主动请求云盘。
  useEffect(() => {
    if (!unconfigured && resolvedTab === 'queue') void queue.loadQueue(queue.queueStatus);
  }, [resolvedTab, unconfigured, queue.queueStatus, queue.loadQueue, refreshNonce]);

  const prevRefreshNonceRef = useRef(refreshNonce);
  useEffect(() => {
    if (prevRefreshNonceRef.current === refreshNonce) return;
    prevRefreshNonceRef.current = refreshNonce;
    if (!unconfigured && resolvedTab !== 'queue' && browse.inboxData) {
      void browse.loadCachedInbox();
      void syncReviewsAndCount();
    }
  }, [refreshNonce, unconfigured, resolvedTab, syncReviewsAndCount, browse.inboxData, browse.loadCachedInbox]);

  const activeBrowseEntry = useMemo(() => {
    const list = browse.filteredBrowseItems;
    if (list.length === 0) return null;
    if (selectedBrowseKey) {
      const matched = list.find((it) => it.source_key === selectedBrowseKey);
      if (matched) return matched;
    }
    return list[0] ?? null;
  }, [browse.filteredBrowseItems, selectedBrowseKey]);

  const archiveBrowseItems = useMemo(
    () =>
      browse.filteredBrowseItems.filter(
        (entry) => !entry.is_dir && isArchiveEntryName(entry.source_name),
      ),
    [browse.filteredBrowseItems],
  );

  const activeReviewItem = useMemo(() => {
    const list = queue.filteredQueueItems;
    if (list.length === 0) return null;
    if (selectedReviewId !== null) {
      const matched = list.find((it) => it.id === selectedReviewId);
      if (matched) return matched;
    }
    return list[0] ?? null;
  }, [queue.filteredQueueItems, selectedReviewId]);

  const queueTypeCounts = useMemo(() => {
    const counts: Record<string, number> = { all: queue.queueItems.length, unclassified: 0 };
    for (const item of queue.queueItems) {
      const t = normalizeReviewItem(item).effectiveType;
      if (!t) counts.unclassified = (counts.unclassified ?? 0) + 1;
      else counts[t] = (counts[t] ?? 0) + 1;
    }
    return counts;
  }, [queue.queueItems]);

  const queueFilterOptions = useMemo(() => {
    const opts: { value: TypeFilter; label: string }[] = [
      { value: 'all', label: `全部 (${queueTypeCounts.all ?? 0})` },
    ];
    const seen = new Set<string>(['all', 'unclassified']);
    for (const cat of categories) {
      seen.add(cat.id);
      const cnt = queueTypeCounts[cat.id] ?? 0;
      if (cat.enabled || cnt > 0 || typeFilter === cat.id) {
        opts.push({ value: cat.id, label: `${cat.name} (${cnt})` });
      }
    }
    for (const key of Object.keys(queueTypeCounts)) {
      if (seen.has(key)) continue;
      seen.add(key);
      opts.push({
        value: key,
        label: `${getMeta(key).name} (${queueTypeCounts[key] ?? 0})`,
      });
    }
    if ((queueTypeCounts.unclassified ?? 0) > 0 || typeFilter === 'unclassified') {
      opts.push({ value: 'unclassified', label: `待分类 (${queueTypeCounts.unclassified ?? 0})` });
    }
    return opts;
  }, [categories, getMeta, queueTypeCounts, typeFilter]);

  const revealInspector = useCallback(() => {
    if (!isWide) {
      inspectorRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  }, [isWide]);

  const handleSelectBrowse = (key: string, reveal?: boolean) => {
    setSelectedBrowseKey(key);
    if (isMobileViewport) {
      setMobileInspectorOpen(true);
    } else if (reveal) {
      revealInspector();
    }
  };

  const handleSelectReview = (id: number, reveal?: boolean) => {
    setSelectedReviewId(id);
    if (isMobileViewport) {
      setMobileInspectorOpen(true);
    } else if (reveal) {
      revealInspector();
    }
  };

  useEffect(() => {
    setMobileInspectorOpen(false);
  }, [resolvedTab, isMobileViewport]);

  useEffect(() => {
    if (!mobileInspectorOpen || !isMobileViewport) return;
    if (activeTab === 'queue') {
      if (
        !activeReviewItem ||
        (selectedReviewId !== null &&
          !queue.filteredQueueItems.some((it) => it.id === selectedReviewId))
      ) {
        setMobileInspectorOpen(false);
        setSelectedReviewId(null);
      }
      return;
    }
    if (
      !activeBrowseEntry ||
      (selectedBrowseKey !== null &&
        !browse.filteredBrowseItems.some((it) => it.source_key === selectedBrowseKey))
    ) {
      setMobileInspectorOpen(false);
      setSelectedBrowseKey(null);
    }
  }, [
    mobileInspectorOpen,
    isMobileViewport,
    activeTab,
    activeReviewItem,
    selectedReviewId,
    queue.filteredQueueItems,
    activeBrowseEntry,
    selectedBrowseKey,
    browse.filteredBrowseItems,
  ]);

  useEffect(() => {
    if (!mobileInspectorOpen || !isMobileViewport) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (confirmState !== null || blockTarget !== null || extractTarget !== null) return;
      e.preventDefault();
      setMobileInspectorOpen(false);
    };
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [mobileInspectorOpen, isMobileViewport, confirmState, blockTarget, extractTarget]);

  const setDraft = (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setDrafts((prev) => ({ ...prev, [id]: { ...(prev[id] ?? fallback), ...patch } }));
  };

  const setUnscrapedDraft = (sourceKey: string, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setUnscrapedDrafts((prev) => ({ ...prev, [sourceKey]: { ...(prev[sourceKey] ?? fallback), ...patch } }));
  };

  const hasUnscrapedDraftOverride = (entry: InboxEntry): boolean => {
    const defaultDraft = getDefaultDraftForEntry(entry, categories);
    const customDraft = unscrapedDrafts[entry.source_key];
    return Boolean(
      customDraft &&
        (customDraft.type !== defaultDraft.type ||
          customDraft.number.trim() !== defaultDraft.number.trim() ||
          customDraft.title.trim() !== defaultDraft.title.trim() ||
          (customDraft.target_dir ?? '').trim() !== '' ||
          combineSuffixParts(
            customDraft.suffix ?? defaultDraft.suffix,
            customDraft.extra_suffix ?? defaultDraft.extra_suffix,
          ) !== combineSuffixParts(defaultDraft.suffix, defaultDraft.extra_suffix)),
    );
  };

  const buildRescrapePayload = (
    draft: DraftEdit,
    fallbackSuffix: string | undefined,
    override?: RescrapeOverride,
    rawSourceName?: string,
  ) => {
    const effectiveType = (override?.type ?? draft.type).trim();
    const catMeta = getMeta(effectiveType);
    const isUnclassified = !effectiveType;
    const isNumberScrape = !isUnclassified && isNumberScrapeCategory(catMeta);
    const isCleanOrArchive = !isUnclassified && catMeta.pipeline !== 'scrape';
    const fallbackParts = splitSuffixParts(fallbackSuffix);
    const fullSuffix = combineSuffixParts(
      draft.suffix ?? fallbackParts.base,
      draft.extra_suffix ?? fallbackParts.extra,
    );
    const rawNum = (override?.number ?? draft.number).trim();
    let effectiveNum = rawNum;
    if (isNumberScrape && rawNum) {
      // If user explicitly typed extra trailing tags in the number field (e.g. "sone-666-C-4K-LTX"),
      // preserve their input and only append missing suffix tokens without duplicating them.
      const baseNum = rawNum.replace(/-(?:UC|CU|U|C)$/i, '');
      const hasExplicitExtras =
        /-(?:8K|4K|2K|1080P|720P|480P|[A-Z0-9]{2,})(?:$|-)/i.test(
          baseNum.replace(/^[A-Za-z0-9]+[-_ ]?\d+/, ''),
        );
      if (hasExplicitExtras) {
        const extraParts = fullSuffix
          .replace(/^-+/, '')
          .split('-')
          .filter(Boolean);
        let merged = rawNum;
        for (const tok of extraParts) {
          const esc = tok.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
          if (!new RegExp(`(?:^|[-_\\s])${esc}(?:$|[-_\\s])`, 'i').test(merged)) {
            merged = `${merged}-${tok}`;
          }
        }
        effectiveNum = merged;
      } else {
        effectiveNum = fullSuffix ? `${baseNum}${fullSuffix}` : baseNum;
      }
    }
    const rawManualTitle = (override?.title ?? draft.title).trim();
    const manualTitle =
      isCleanOrArchive &&
      rawManualTitle &&
      matchesRawSourceName(rawManualTitle, rawSourceName)
        ? ''
        : rawManualTitle;
    const scrapeUrl = (override?.url ?? draft.url ?? '').trim();
    const providers = (override?.providers ?? draft.providers ?? [])
      .map((p) => p.trim())
      .filter(Boolean);
    const rawLockedFields =
      override?.locked_fields !== undefined
        ? override.locked_fields
        : draft.locked_fields;
    const lockedFields =
      rawLockedFields !== undefined
        ? Array.from(
            new Set(rawLockedFields.map((f) => f.trim()).filter(Boolean)),
          )
        : undefined;
    const targetDir = (
      override?.target_dir !== undefined
        ? override.target_dir
        : (draft.target_dir ?? '')
    ).trim();
    const rawTargetDirMode =
      override?.target_dir_mode !== undefined
        ? override.target_dir_mode
        : draft.target_dir_mode;
    const targetDirMode: 'direct' | 'nested' | '' = targetDir
      ? rawTargetDirMode === 'nested'
        ? 'nested'
        : 'direct'
      : '';

    return {
      catMeta,
      isNumberScrape,
      isCleanOrArchive,
      payload: {
        number: effectiveNum,
        title: manualTitle ? manualTitle : undefined,
        type: effectiveType,
        provider: override?.provider,
        movie_id: override?.movie_id,
        url: scrapeUrl || undefined,
        providers: providers.length > 0 ? providers : undefined,
        ...(lockedFields !== undefined ? { locked_fields: lockedFields } : {}),
        target_dir: targetDir,
        target_dir_mode: targetDirMode,
      },
    };
  };

  const handlePrepareBrowseEntry = async (entry: InboxEntry) => {
    setSelectedBrowseKey(entry.source_key);
    const customDraft = unscrapedDrafts[entry.source_key];
    const hasOverride = hasUnscrapedDraftOverride(entry);

    if (!hasOverride || !customDraft) {
      await browse.handlePrepareEntries([entry], false, browseScrapeEnabled);
      return;
    }

    browse.setEntryBusy(entry.source_key, 'prepare');
    try {
      const prep = await api.prepareInbox([toInboxTargetItem(entry)], false);
      const created = prep.items?.[0];
      if (!created) {
        toast.warning('刮削预览未生成条目', prep.errors?.slice(0, 3).join('；'));
        return;
      }
      const nextDraft: DraftEdit = {
        type: customDraft.type,
        number: customDraft.number.trim(),
        title: customDraft.title.trim(),
        suffix: customDraft.suffix,
        extra_suffix: customDraft.extra_suffix,
        target_dir: customDraft.target_dir,
        target_dir_mode: customDraft.target_dir_mode,
      };
      const { payload } = buildRescrapePayload(
        nextDraft,
        entry.guess_suffix,
        undefined,
        entry.source_name,
      );
      const updated = await api.rescrapeReview(created.id, { ...payload, plan_id: created.plan_id });
      browse.applyReviewUpdateToInbox(updated);
      setDrafts((prev) => {
        if (!(updated.id in prev)) return prev;
        const next = { ...prev };
        delete next[updated.id];
        return next;
      });
      setUnscrapedDrafts((prev) => {
        const next = { ...prev };
        delete next[entry.source_key];
        return next;
      });
      toast.success('已完成刮削预览', updated.preview_target_dir || updated.source_name);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('刮削预览失败', err instanceof Error ? err.message : undefined);
    } finally {
      browse.setEntryBusy(entry.source_key);
    }
  };

  const applyReviewRescrape = async (
    item: ReviewItem,
    override?: RescrapeOverride,
    browseKey?: string,
    silentToast = false,
  ): Promise<ReviewItem> => {
    const draft = getDraftForReview(drafts, item, categories);
    const { catMeta, isCleanOrArchive, payload } = buildRescrapePayload(
      draft,
      item.jav_suffix,
      override,
      item.source_name,
    );
    queue.setReviewBusy(item.id, 'rescrape');
    if (browseKey) browse.setEntryBusy(browseKey, 'rescrape');
    try {
      const updated = await api.rescrapeReview(item.id, { ...payload, plan_id: item.plan_id });
      queue.updateQueueItem(updated);
      browse.applyReviewUpdateToInbox(updated);
      setDrafts((prev) => {
        const next = { ...prev };
        delete next[item.id];
        return next;
      });
      if (!silentToast) {
        toast.success(
          override?.target_dir === ''
            ? '已恢复默认目标库'
            : override?.target_dir !== undefined
              ? '已更新目标文件夹'
              : override?.target_dir_mode !== undefined
                ? '已切换目标目录模式'
                : payload.url
                  ? '已按指定链接重新刮削'
                  : override?.movie_id
                    ? '已切换刮削候选'
                    : override?.type && isCleanOrArchive
                      ? `已转为「${catMeta.name}」并更新预览`
                      : isCleanOrArchive
                        ? `已应用${catMeta.name}标题`
                        : '重新刮削完成',
          updated.preview_target_dir || updated.source_name,
        );
      }
      return updated;
    } catch (err) {
      if (!silentToast) {
        toast.error(
          isCleanOrArchive ? '应用标题失败' : '重新刮削失败',
          err instanceof Error ? err.message : undefined,
        );
      }
      throw err;
    } finally {
      queue.setReviewBusy(item.id);
      if (browseKey) browse.setEntryBusy(browseKey);
    }
  };

  const handleRescrapeReview = async (
    item: ReviewItem,
    override?: RescrapeOverride,
    browseKey?: string,
  ) => {
    try {
      await applyReviewRescrape(item, override, browseKey, false);
    } catch {
      // toast already handled in applyReviewRescrape
    }
  };

  const handleApproveReviewWithDraft = async (
    item: ReviewItem,
    dryRun: boolean,
    browseKey?: string,
    rethrow = false,
  ) => {
    const currentDraft = getDraftForReview(drafts, item, categories);
    const needsRescrape = hasPendingReviewEdits(item, currentDraft, categories);
    const needsPlanBuild = reviewNeedsPlanBuild(item, currentDraft, categories);
    let targetItem = item;
    try {
      if (needsRescrape || needsPlanBuild) {
        targetItem = await applyReviewRescrape(item, undefined, browseKey, true);
        if (
          targetItem.plan_status === 'draft' ||
          !targetItem.plan_id ||
          targetItem.plan_id <= 0
        ) {
          const msg =
            targetItem.reason ||
            '当前条目尚未生成可执行的整理计划，请核对目标分类设置或点击「扫描收件箱」';
          if (rethrow) {
            throw new Error(msg);
          }
          toast.error(dryRun ? '试运行失败' : '批准操作失败', msg);
          return;
        }
        if (!dryRun) {
          toast.info(
            needsRescrape
              ? '已更新预览，请核对后再次确认入库'
              : '已生成整理计划，请核对目标路径与文件明细后再次确认入库',
            targetItem.preview_target_dir || targetItem.source_name,
          );
          return;
        }
      }
      const busyLabel = dryRun ? 'dry' : 'live';
      queue.setReviewBusy(targetItem.id, busyLabel);
      if (browseKey) browse.setEntryBusy(browseKey, busyLabel);
      try {
        const res = await api.approveReview(targetItem.id, dryRun, targetItem.plan_id);
        toast.success(
          dryRun ? '试运行完成' : '已确认入库',
          res.record?.target_dir || targetItem.preview_target_dir || targetItem.source_name,
        );
        if (!dryRun) {
          triggerApprovalSparkles();
          if (isMobileViewport) {
            setMobileInspectorOpen(false);
          }
          if (browseKey) {
            browse.removeOrganized(new Set([targetItem.source_id]));
          }
          if (activeTab === 'queue') {
            await queue.loadQueue(queue.queueStatus);
          }
          await syncReviewsAndCount();
        }
      } finally {
        queue.setReviewBusy(targetItem.id);
        if (browseKey) browse.setEntryBusy(browseKey);
      }
    } catch (err) {
      if (!rethrow) {
        toast.error(
          dryRun ? '试运行失败' : '批准操作失败',
          err instanceof Error ? err.message : undefined,
        );
      } else {
        throw err;
      }
    }
  };

  const handleBatchDryRunQueue = async (ids: number[]) => {
    if (ids.length === 0) return;
    const latestPlanVersions: Record<number, number> = { ...queue.planVersions() };
    const idSet = new Set(ids);
    const itemsToBuild = queue.queueItems.filter((it) => {
      if (!idSet.has(it.id)) return false;
      const draft = getDraftForReview(drafts, it, categories);
      return (
        hasPendingReviewEdits(it, draft, categories) ||
        reviewNeedsPlanBuild(it, draft, categories)
      );
    });
    const builtReadyIds = new Set<number>();
    for (const it of itemsToBuild) {
      try {
        const updated = await applyReviewRescrape(it, undefined, undefined, true);
        latestPlanVersions[updated.id] = updated.plan_id;
        if (
          updated.plan_status !== 'draft' &&
          (updated.plan_id ?? 0) > 0 &&
          normalizeReviewItem(updated).previewFiles.length > 0
        ) {
          builtReadyIds.add(updated.id);
        }
      } catch {
        // 忽略单条重算异常，避免阻塞其他条目；后续批处理会返回明确失败原因
      }
    }
    const runnableIds = ids.filter(
      (id) => queue.readyQueueIdSet.has(id) || builtReadyIds.has(id),
    );
    if (runnableIds.length === 0) {
      toast.warning(
        `所选 ${ids.length} 条尚未生成整理计划`,
        '请先在下方选择目标分类点「设为分类」生成计划',
      );
      return;
    }
    if (runnableIds.length < ids.length) {
      toast.info(
        `已自动跳过 ${ids.length - runnableIds.length} 条未就绪草稿`,
        `仅对已就绪的 ${runnableIds.length} 条执行试运行`,
      );
    }
    await queue.handleBatchApproveReview(
      runnableIds,
      true,
      latestPlanVersions,
      reviewApproveTask.adopt,
    );
  };

  const handleOrganizeUnscrapedWithDraft = async (
    entry: InboxEntry,
    dryRun: boolean,
    rethrow = false,
  ) => {
    const customDraft =
      unscrapedDrafts[entry.source_key] ?? getDefaultDraftForEntry(entry, categories);
    const busyLabel = dryRun ? 'dry' : 'live';
    browse.setEntryBusy(entry.source_key, busyLabel);
    try {
      const prep = await api.prepareInbox([toInboxTargetItem(entry)], false);
      const created = prep.items?.[0];
      if (!created) {
        throw new Error(prep.errors?.slice(0, 3).join('；') || '未能创建待整理条目');
      }
      const nextDraft: DraftEdit = {
        type: customDraft.type,
        number: customDraft.number.trim(),
        title: customDraft.title.trim(),
        suffix: customDraft.suffix,
        extra_suffix: customDraft.extra_suffix,
        target_dir: customDraft.target_dir,
        target_dir_mode: customDraft.target_dir_mode,
      };
      const { payload } = buildRescrapePayload(
        nextDraft,
        entry.guess_suffix,
        undefined,
        entry.source_name,
      );
      const updated = await api.rescrapeReview(created.id, { ...payload, plan_id: created.plan_id });
      browse.applyReviewUpdateToInbox(updated);
      setDrafts((prev) => {
        if (!(updated.id in prev)) return prev;
        const next = { ...prev };
        delete next[updated.id];
        return next;
      });
      setUnscrapedDrafts((prev) => {
        const next = { ...prev };
        delete next[entry.source_key];
        return next;
      });

      if (dryRun) {
        const res = await api.approveReview(updated.id, true, updated.plan_id);
        toast.success('试运行完成', res.record?.target_dir || updated.preview_target_dir || updated.source_name);
      } else {
        toast.info('已生成预览，请核对后确认入库', updated.preview_target_dir || updated.source_name);
      }
      await syncReviewsAndCount();
    } catch (err) {
      if (!rethrow) {
        toast.error(
          dryRun ? '试运行失败' : '入库失败',
          err instanceof Error ? err.message : undefined,
        );
      } else {
        throw err;
      }
    } finally {
      browse.setEntryBusy(entry.source_key);
    }
  };

  const handleConfirmBlockSource = async () => {
    if (!blockTarget) return;
    setBlockBusy(true);
    queue.setReviewBusy(blockTarget.id, 'block');
    try {
      const res = await api.blockReviewSource(
        blockTarget.id,
        blockSourceInput.trim() || undefined,
      );
      notifyConfigUpdated('inbox-block-source');
      toast.success(
        '已忽略并屏蔽来源',
        res.source ? `已将「${res.source}」加入来源黑名单` : '来源黑名单已更新',
      );
      setBlockTarget(null);
      setBlockSourceInput('');
      if (isMobileViewport) {
        setMobileInspectorOpen(false);
      }
      await Promise.all([
        queue.loadQueue(queue.queueStatus),
        syncReviewsAndCount(),
      ]);
    } catch (err) {
      toast.error('屏蔽来源失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBlockBusy(false);
      queue.setReviewBusy(blockTarget.id);
    }
  };

  const openConfirm = (next: ConfirmActionState, skippedDrafts = 0) => {
    setConfirmError('');
    setConfirmSkippedDrafts(skippedDrafts);
    setConfirmState(next);
  };

  const requestLiveOrganizeBrowseEntry = (entry: InboxEntry) => {
    setSelectedBrowseKey(entry.source_key);
    if (
      entry.review &&
      (entry.review_status === 'pending' || entry.review.status === 'pending')
    ) {
      const entryDraft = getDraftForReview(drafts, entry.review, categories);
      openConfirm({
        kind: 'review-approve-one',
        item: entry.review,
        browseKey: entry.source_key,
        hasPendingEdits:
          hasPendingReviewEdits(entry.review, entryDraft, categories) ||
          reviewNeedsPlanBuild(entry.review, entryDraft, categories),
      });
      return;
    }
    if (!entry.review && hasUnscrapedDraftOverride(entry)) {
      openConfirm({ kind: 'inbox-unscraped-with-draft', entry });
      return;
    }
    openConfirm({
      kind: 'inbox-organize',
      targets: [toInboxTargetItem(entry)],
      label: entry.source_name,
    });
  };

  const executeConfirm = async () => {
    if (!confirmState || confirming.current) return;
    const action = confirmState;
    const isAsyncBgConfirm =
      action.kind === 'inbox-organize' ||
      action.kind === 'review-approve-batch';
    const isSyncOrganizeConfirm =
      action.kind === 'inbox-unscraped-with-draft' ||
      action.kind === 'review-approve-one';

    confirming.current = true;
    setConfirmError('');

    if (isAsyncBgConfirm) {
      setConfirmBusy(true);
      try {
        if (action.kind === 'inbox-organize') {
          const key =
            action.targets.length === 1
              ? browse.allInboxItems.find((it) => it.source_id === action.targets[0]!.source_id)
                  ?.source_key
              : undefined;
          const snap = await browse.executeOrganizeTargets(
            action.targets,
            false,
            key,
            browseScrapeEnabled,
            inboxOrganizeTask.adopt,
          );
          if (snap) {
            browse.setSelectedKeys(new Set());
            if (isMobileViewport) {
              setMobileInspectorOpen(false);
            }
          }
        } else {
          const snap = await queue.handleBatchApproveReview(
            action.ids,
            false,
            action.planIds,
            reviewApproveTask.adopt,
          );
          if (snap) {
            queue.setSelectedReviewIds(new Set());
          }
        }
        setConfirmState(null);
      } catch (err) {
        toast.error('启动整理失败', err instanceof Error ? err.message : '操作失败');
        setConfirmState(null);
      } finally {
        confirming.current = false;
        setConfirmBusy(false);
      }
      return;
    }

    if (isSyncOrganizeConfirm) {
      const actionLabel =
        action.kind === 'inbox-unscraped-with-draft'
          ? `正在整理 ${action.entry.source_name}`
          : `正在整理 ${action.item.source_name}`;
      setConfirmState(null);
      setLiveOrganize({ label: actionLabel, startedAtMs: Date.now() });
      try {
        if (action.kind === 'inbox-unscraped-with-draft') {
          await handleOrganizeUnscrapedWithDraft(action.entry, false, false);
        } else {
          await handleApproveReviewWithDraft(
            action.item,
            false,
            action.browseKey,
            false,
          );
        }
      } catch (err) {
        toast.error('整理失败', err instanceof Error ? err.message : '操作失败');
      } finally {
        confirming.current = false;
        setLiveOrganize(null);
      }
      return;
    }

    setConfirmBusy(true);
    try {
      if (action.kind === 'inbox-dismiss') {
        await browse.handleDismissEntries(action.entries, action.isBatch);
      } else {
        await queue.handleDismissReviewOne(action.item);
      }
      setConfirmState(null);
      if (isMobileViewport) {
        setMobileInspectorOpen(false);
      }
    } catch (err) {
      setConfirmError(err instanceof Error ? err.message : '操作失败');
    } finally {
      confirming.current = false;
      setConfirmBusy(false);
    }
  };

  const goExplorer = () => onNavigate?.('explorer');
  const effectivePendingCount = syncedPendingOnce
    ? pendingCount
    : (counts?.pendingCount ?? pendingCount);
  const [localLearnCount, setLocalLearnCount] = useState(0);
  const handleLearnCountChange = useCallback(
    (count: number) => {
      setLocalLearnCount(count);
      onLearnCountChange?.(count);
    },
    [onLearnCountChange],
  );
  const learnCount = counts?.learnCount ?? localLearnCount;

  const sectionTabsEl = (
    <div className="ow-tabs-wrap">
      <SectionTabs<InboxTabId>
        id="inbox"
        label="整理工作区标签"
        className="prism-seg-glass"
        active={resolvedTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'browse', label: '收件箱清单' },
          { id: 'manual', label: '手动指定目录' },
          {
            id: 'queue',
            label: '待确认',
            badge: effectivePendingCount,
            warn: effectivePendingCount > 0,
          },
          { id: 'learn', label: '学习建议', badge: learnCount },
          { id: 'blacklist', label: '来源黑名单' },
        ]}
      />
    </div>
  );

  const manualWorkspaceTabsEl = (
    <SectionTabs<InboxTabId>
      id="inbox"
      label="手动整理页签"
      className="prism-seg-glass"
      active={resolvedTab === 'manual' ? 'manual' : 'browse'}
      onChange={handleTabChange}
      tabs={[
        { id: 'browse', label: '收件箱清单' },
        { id: 'manual', label: '手动指定目录' },
      ]}
    />
  );

  if (resolvedTab === 'learn') {
    return (
      <>
        {!embedded ? <PageHeader title="学习与别名" /> : null}
        {sectionTabsEl}
        <LearnTab onCountChange={handleLearnCountChange} />
      </>
    );
  }

  if (resolvedTab === 'blacklist') {
    return (
      <>
        {!embedded ? <PageHeader title="来源黑名单" /> : null}
        {sectionTabsEl}
        <BlacklistView embedded />
      </>
    );
  }

  // ---------- 未配置存储 ----------
  if (unconfigured || (browse.inboxData && !browse.inboxData.configured)) {
    return (
      <>
        {!embedded ? <PageHeader title={activeTab === 'queue' ? '待确认' : '手动整理'} /> : null}
        <section className="panel prism-glass-panel" data-testid="inbox-onboarding">
          <div className="panel-body u-grid u-justify-items-center u-center-text u-p-5">
            <HardDrive size={28} aria-hidden="true" className="u-accent" />
            <h2 className="t-section">尚未配置存储</h2>
            <Button variant="primary" onClick={() => onNavigate?.('settings', 'storage')}>
              配置存储
            </Button>
          </div>
        </section>
      </>
    );
  }

  const isDismissConfirm =
    confirmState?.kind === 'inbox-dismiss' || confirmState?.kind === 'review-dismiss-one';

  const browseSelected = browse.selectedBrowseEntries;
  const queueSelectedIds = queue.visibleSelectedReviewIds;
  const browseReady = browse.filteredBrowseItems.filter(
    (it) => it.review && it.review_status === 'pending',
  );
  const queueCanApproveVisible =
    queue.queueStatus === 'pending' || queue.queueStatus === 'all';
  const queueReadyVisibleIds = queueCanApproveVisible ? queue.readyQueueIds : [];
  const bulkHasSelection =
    activeTab === 'browse' ? browseSelected.length > 0 : queueSelectedIds.length > 0;
  const bulkCount =
    activeTab === 'browse'
      ? bulkHasSelection
        ? browseSelected.length
        : browseReady.length
      : bulkHasSelection
        ? queueSelectedIds.length
        : queueReadyVisibleIds.length;
  const bgOrganizeRunning =
    inboxOrganizeTask.running ||
    reviewApproveTask.running ||
    reviewBatchAssignTask.running;
  const bulkBusy = browse.browseBusyGlobal || queue.queueBusyGlobal || liveOrganize !== null;

  const confirmDescription = (() => {
    if (!confirmState) return '';
    if (confirmState.kind === 'review-approve-batch') {
      if (confirmState.isAllVisible && queue.draftQueueCount > 0) {
        return `当前未勾选特定条目，确定批量入库已就绪的 ${confirmState.ids.length} 条吗？（当前列表另有 ${queue.draftQueueCount} 条未就绪草稿将自动跳过）`;
      }
      if (!confirmState.isAllVisible && confirmSkippedDrafts > 0) {
        return `确定仅批量入库已就绪的 ${confirmState.ids.length} 条吗？（将自动跳过所选中的 ${confirmSkippedDrafts} 条未就绪草稿，请先为其批量设置分类生成计划）`;
      }
    }
    return getConfirmDescription(confirmState);
  })();

  const progressCardEl = (
    <>
      {inboxOrganizeTask.task ||
      reviewApproveTask.task ||
      reviewBatchAssignTask.task ||
      archiveExtractTask.task ? (
        <Stack gap="2" style={{ marginBottom: '0.75rem' }}>
          <InlineTaskProgress
            task={inboxOrganizeTask.task}
            cancelling={inboxOrganizeTask.cancelling}
            onCancel={() => void inboxOrganizeTask.cancel()}
            onDismiss={() => void inboxOrganizeTask.dismiss()}
            unitLabel="项"
          />
          <InlineTaskProgress
            task={reviewApproveTask.task}
            cancelling={reviewApproveTask.cancelling}
            onCancel={() => void reviewApproveTask.cancel()}
            onDismiss={() => void reviewApproveTask.dismiss()}
            unitLabel="条"
          />
          <InlineTaskProgress
            task={reviewBatchAssignTask.task}
            cancelling={reviewBatchAssignTask.cancelling}
            onCancel={() => void reviewBatchAssignTask.cancel()}
            onDismiss={() => void reviewBatchAssignTask.dismiss()}
            unitLabel="条"
          />
          <InlineTaskProgress
            task={archiveExtractTask.task}
            cancelling={archiveExtractTask.cancelling}
            onCancel={() => void archiveExtractTask.cancel()}
            onDismiss={() => void archiveExtractTask.dismiss()}
            unitLabel="个文件"
          />
        </Stack>
      ) : null}
      <OrganizeProgressCard
        status={status}
        liveLogs={liveLogs}
        inFlight={liveOrganize !== null}
        actionLabel={liveOrganize?.label}
        startedAtMs={liveOrganize?.startedAtMs ?? null}
        sseConnected={sseConnected}
        onCancelRun={onCancelRun}
      />
    </>
  );

  const requestBatchLiveQueue = (
    ids: number[],
    event?: MouseEvent<HTMLButtonElement>,
  ) => {
    captureApprovePoint(event);
    if (ids.length === 0) return;
    const readyIds = ids.filter((id) => queue.readyQueueIdSet.has(id));
    const draftCount = ids.length - readyIds.length;
    if (readyIds.length === 0) {
      toast.warning(
        `所选 ${ids.length} 条尚未生成整理计划`,
        '请先在下方选择目标分类点「设为分类」生成计划',
      );
      return;
    }
    openConfirm(
      {
        kind: 'review-approve-batch',
        planIds: queue.planVersions(),
        ids: readyIds,
        isAllVisible: false,
      },
      draftCount,
    );
  };

  const handleBulkApprove = (event?: MouseEvent<HTMLButtonElement>) => {
    captureApprovePoint(event);
    if (activeTab === 'browse') {
      if (bulkCount === 0) return;
      const entries = bulkHasSelection ? browseSelected : browseReady;
      openConfirm({
        kind: 'inbox-organize',
        targets: entries.map(toInboxTargetItem),
        label: bulkHasSelection
          ? `选中的 ${entries.length} 项`
          : `当前列表全部 ${entries.length} 个可入库项`,
        isAllVisible: !bulkHasSelection,
      });
    } else if (bulkHasSelection) {
      requestBatchLiveQueue(queueSelectedIds, event);
    } else {
      if (queueReadyVisibleIds.length === 0) return;
      openConfirm({
        kind: 'review-approve-batch',
        planIds: queue.planVersions(),
        ids: queueReadyVisibleIds,
        isAllVisible: true,
      });
    }
  };

  const handleRescan = () => {
    if (activeTab === 'browse') void browse.fetchInbox(Boolean(browse.inboxData));
    else void queue.handleScanAllReview();
  };
  const rescanBusy =
    activeTab === 'browse' ? browse.inboxRefreshing || browse.browseLoading : queue.queueLoading || queue.queueScanning;

  const visibleCount =
    activeTab === 'browse' ? browse.filteredBrowseItems.length : queue.filteredQueueItems.length;

  const inboxMetaText = browse.inboxData?.refreshed_at
    ? `实时查看云盘收件箱，支持直接整理或转入待确认 · ${visibleCount} 项 · ${browse.inboxData.cached ? '缓存于' : '同步于'} ${formatShortTime(browse.inboxData.refreshed_at)}`
    : `实时查看云盘收件箱，支持直接整理或转入待确认 · ${visibleCount} 项`;

  const queueMetaText = (() => {
    if (effectivePendingCount <= 0) {
      return '仅展示需人工分类/核对的条目，可在左侧勾选批量改分类';
    }
    if (queueCanApproveVisible && queue.draftQueueCount > 0) {
      return `${effectivePendingCount} 条待核对 · 已就绪 ${queue.readyQueueIds.length} / 待设分类或草稿 ${queue.draftQueueCount}（可在左侧勾选批量改分类）`;
    }
    return `${effectivePendingCount} 条待核对（仅展示需人工分类/核对的条目，可在左侧勾选批量改分类）`;
  })();

  const handleBrowseScroll = useCallback(() => {
    const el = browseScrollRef.current;
    const next = Boolean(el && el.scrollTop > 240);
    setShowBrowseBackToTop((prev) => (prev === next ? prev : next));
  }, []);

  useEffect(() => {
    handleBrowseScroll();
  }, [handleBrowseScroll, browse.filteredBrowseItems.length, resolvedTab]);

  const scrollBrowseToTop = () => {
    browseScrollRef.current?.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const embeddedModeBar = embedded ? (
    <div className="ow-toolbar" role="region" aria-label="手动整理模式">
      <div className="ow-toolbar-group">
        <Segmented<InboxTabId>
          ariaLabel="手动整理模式"
          value={resolvedTab === 'manual' ? 'manual' : 'browse'}
          onChange={handleTabChange}
          options={[
            { value: 'browse', label: '收件箱清单' },
            { value: 'manual', label: '手动指定目录' },
          ]}
        />
        {resolvedTab === 'browse' && browse.inboxData ? (
          <span className="t-meta tnum">{inboxMetaText}</span>
        ) : null}
      </div>
      {resolvedTab === 'browse' && browse.inboxData ? (
        <div className="ow-toolbar-group">
          <Button data-testid="inbox-refresh" size="sm" loading={rescanBusy} disabled={bulkBusy} onClick={handleRescan}>
            <RefreshCw size={14} aria-hidden="true" />
            刷新收件箱
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={browse.browseBatchBusy === 'live'}
            disabled={bulkCount === 0 || engineRunning || bgOrganizeRunning || rescanBusy || bulkBusy}
            onClick={handleBulkApprove}
          >
            {bulkCount > 0
              ? bulkHasSelection
                ? `整理选中 ${bulkCount}`
                : `整理全部 ${bulkCount}`
              : '开始整理'}
          </Button>
        </div>
      ) : null}
    </div>
  ) : null;

  // ---------- 待确认专用 38% : 62% Master-Detail 工作台 (Stitch Screen 4) ----------
  if (activeTab === 'queue') {
    const item = activeReviewItem;
    const norm = item ? normalizeReviewItem(item) : null;
    const inspectorTitle = item
      ? `${norm?.effectiveNumber || getMeta(norm?.effectiveType || '').name} · ${item.source_name}`
      : '审核详情';
    const inspectorBadge = item ? reviewStatusBadge(item) : null;
    const selectedIdSet = new Set(queue.visibleSelectedReviewIds);
    const replanCandidateIds = queue.filteredQueueItems
      .filter((it) => {
        if (it.status !== 'pending') return false;
        const effType = (it.manual_type || it.detected_type || '').trim();
        if (!effType) return false;
        if (selectedIdSet.size > 0 && !selectedIdSet.has(it.id)) return false;
        return true;
      })
      .map((it) => it.id);
    const replanBusy = queue.batchAssignBusy || reviewBatchAssignTask.running;

    const reviewInspectorPanel = item ? (
      <InboxPreviewPanel
        mode="review"
        review={item}
        draft={getDraftForReview(drafts, item, categories)}
        backend={status?.backend || browse.inboxData?.backend}
        busyAction={queue.reviewBusyMap[item.id] || (bulkBusy || rescanBusy ? 'pending' : undefined)}
        engineRunning={engineRunning}
        availableProviders={scraperProviders}
        onDraftChange={(patch, fallback) => setDraft(item.id, patch, fallback)}
        onRescrape={(override) => void handleRescrapeReview(item, override)}
        onNavigateSettings={onNavigate ? () => onNavigate('organize', 'routes') : undefined}
        onDryRun={() => void handleApproveReviewWithDraft(item, true)}
        onLiveOrganize={(event) => {
          captureApprovePoint(event);
          const itemDraft = getDraftForReview(drafts, item, categories);
          openConfirm({
            kind: 'review-approve-one',
            item,
            hasPendingEdits:
              hasPendingReviewEdits(item, itemDraft, categories) ||
              reviewNeedsPlanBuild(item, itemDraft, categories),
          });
        }}
        onDismiss={() => openConfirm({ kind: 'review-dismiss-one', item })}
        onBlockSource={() => {
          setBlockSourceInput('');
          setBlockTarget(item);
        }}
        onRestore={() => void queue.handleRestoreReviewOne(item)}
      />
    ) : null;

    return (
      <div className="stitch-view">
        {embedded ? (
          <>
            <h2 className="sr-only">待确认</h2>
            {embeddedModeBar}
          </>
        ) : (
          <PageHeader
            title="待确认"
            meta={queueMetaText}
          />
        )}

        {progressCardEl}

        <div className="stitch-review-topbar">
          <div className="stitch-review-topbar-left">
            <Segmented<TypeFilter>
              ariaLabel="按类型筛选"
              value={typeFilter}
              onChange={setTypeFilter}
              options={queueFilterOptions}
            />
            <select
              className="input is-sm u-ctl-sm"
              value={queue.queueStatus}
              aria-label="按队列状态筛选"
              onChange={(e) => queue.setQueueStatus(e.target.value as QueueStatusFilter)}
            >
              {QUEUE_STATUS_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
            <SearchInput
              size="sm"
              className="u-ctl-lg"
              inputClassName="u-w-full"
              value={queue.queueQuery}
              onChange={queue.setQueueQuery}
              placeholder="搜索文件名、番号或片名…"
              aria-label="搜索待确认队列"
            />
          </div>

          <div className="stitch-review-topbar-right">
            {queue.queueStatus === 'pending' && replanCandidateIds.length > 0 ? (
              <Button
                size="sm"
                variant="secondary"
                data-testid="review-replan-btn"
                loading={replanBusy}
                disabled={engineRunning || bulkBusy || rescanBusy || replanBusy}
                title="按最新命名与合集归并规则重新生成整理计划（跳过未分类条目）"
                onClick={() =>
                  void queue.handleBatchReplanReview(
                    replanCandidateIds,
                    reviewBatchAssignTask.adopt,
                  )
                }
              >
                <RotateCw size={13} aria-hidden="true" />
                {selectedIdSet.size > 0 ? `重算计划 (${replanCandidateIds.length})` : '重算计划'}
              </Button>
            ) : null}
            <Button
              size="sm"
              data-testid="inbox-refresh"
              loading={rescanBusy}
              disabled={engineRunning || bulkBusy}
              onClick={handleRescan}
            >
              <RefreshCw size={13} aria-hidden="true" />
              扫描收件箱
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={queue.queueBatchBusy === 'live'}
              disabled={bulkCount === 0 || engineRunning || bgOrganizeRunning || rescanBusy || bulkBusy}
              title={
                !bulkHasSelection && queueReadyVisibleIds.length === 0 && queue.draftQueueCount > 0
                  ? '当前条目均为待分类/草稿，请先勾选并批量设置分类或单独生成计划'
                  : undefined
              }
              onClick={handleBulkApprove}
            >
              {bulkHasSelection
                ? `整理选中 ${bulkCount}`
                : bulkCount > 0
                  ? `整理已就绪 ${bulkCount}`
                  : queue.draftQueueCount > 0
                    ? '整理已就绪 0'
                    : '开始整理'}
            </Button>
          </div>
        </div>

        <div className={item && !isMobileViewport ? 'stitch-split-review' : undefined} data-testid="inbox-page">
          <div id="inbox-workspace-panel-queue" role="tabpanel">
            <ReviewQueueList
              loading={queue.queueLoading}
              items={queue.filteredQueueItems}
              selectableIds={queue.selectableQueueIds}
              queueStatus={queue.queueStatus}
              query={queue.queueQuery}
              typeFiltered={typeFilter !== 'all'}
              activeId={activeReviewItem?.id ?? null}
              selectedIds={queue.selectedReviewIds}
              allSelected={queue.allQueueSelected}
              selectAllRef={queue.queueSelectAllRef}
              reviewBusyMap={queue.reviewBusyMap}
              batchBusy={bulkBusy || rescanBusy}
              onSelectReview={handleSelectReview}
              onSwitchToBrowse={() => handleTabChange('browse')}
              onClearQuery={() => queue.setQueueQuery('')}
              onResetFilters={() => {
                queue.setQueueQuery('');
                setTypeFilter('all');
              }}
              onToggleSelectAll={queue.toggleQueueSelectAll}
              onToggleSelect={queue.toggleQueueSelect}
              onClearSelection={() => queue.setSelectedReviewIds(new Set())}
              onLiveApproveOne={(it) => {
                const itDraft = getDraftForReview(drafts, it, categories);
                openConfirm({
                  kind: 'review-approve-one',
                  item: it,
                  hasPendingEdits:
                    hasPendingReviewEdits(it, itDraft, categories) ||
                    reviewNeedsPlanBuild(it, itDraft, categories),
                });
              }}
              onDismissOne={(it) => openConfirm({ kind: 'review-dismiss-one', item: it })}
              onRestoreOne={(it) => void queue.handleRestoreReviewOne(it)}
            />
          </div>

          {item && !isMobileViewport ? (
            <section
              ref={inspectorRef}
              className={`stitch-review-detail${isWide ? ' is-sticky' : ''}`}
              data-testid="inbox-inspector"
              aria-label="待确认审核工作台"
            >
              <header className="stitch-card-head-lined">
                <h2 className="stitch-card-title trunc" title={inspectorTitle}>
                  {inspectorTitle}
                </h2>
                {inspectorBadge ? <Badge variant={inspectorBadge.variant}>{inspectorBadge.text}</Badge> : null}
              </header>

              {reviewInspectorPanel}
            </section>
          ) : null}
        </div>

        {isMobileViewport && mobileInspectorOpen && item && typeof document !== 'undefined'
          ? createPortal(
              <div
                className="stitch-mobile-inspector-backdrop"
                role="presentation"
                onClick={(e) => {
                  if (e.target === e.currentTarget) setMobileInspectorOpen(false);
                }}
              >
                <section
                  className="stitch-mobile-inspector-sheet"
                  role="dialog"
                  aria-modal="true"
                  aria-label="待确认审核详情"
                  data-testid="inbox-inspector"
                >
                  <header className="stitch-mobile-inspector-head">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="u-shrink-0"
                      onClick={() => setMobileInspectorOpen(false)}
                    >
                      <ArrowLeft size={15} aria-hidden="true" />
                      返回列表
                    </Button>
                    <div className="stitch-mobile-inspector-title-wrap">
                      <h2 className="stitch-mobile-inspector-title trunc" title={inspectorTitle}>
                        {inspectorTitle}
                      </h2>
                      {inspectorBadge ? (
                        <Badge variant={inspectorBadge.variant}>{inspectorBadge.text}</Badge>
                      ) : null}
                    </div>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="btn-icon u-shrink-0"
                      aria-label="关闭审核详情"
                      onClick={() => setMobileInspectorOpen(false)}
                    >
                      <X size={16} aria-hidden="true" />
                    </Button>
                  </header>
                  {reviewInspectorPanel}
                </section>
              </div>,
              document.body,
            )
          : null}

        <InboxSelectionBar
          activeTab="queue"
          disabled={bulkBusy || rescanBusy || bgOrganizeRunning}
          browseCount={0}
          browseBatchBusy={null}
          queueCount={queueSelectedIds.length}
          queueBatchBusy={queue.queueBatchBusy}
          queueAssignBusy={queue.batchAssignBusy || reviewBatchAssignTask.running}
          categories={categories}
          engineRunning={engineRunning}
          onClearBrowse={() => {}}
          onPrepareBrowse={() => {}}
          onDryRunBrowse={() => {}}
          onLiveBrowse={() => {}}
          onDismissBrowse={() => {}}
          onClearQueue={() => queue.setSelectedReviewIds(new Set())}
          onBatchAssignQueue={(categoryId) => {
            void queue
              .handleBatchAssignCategory(
                queueSelectedIds,
                categoryId,
                reviewBatchAssignTask.adopt,
              )
              .then((snap) => {
                if (snap) queue.setSelectedReviewIds(new Set());
              });
          }}
          onDryRunQueue={() => void handleBatchDryRunQueue(queueSelectedIds)}
          onLiveQueue={(event) => requestBatchLiveQueue(queueSelectedIds, event)}
        />

        <ConfirmDialog
          open={confirmState !== null}
          title={isDismissConfirm ? '确认忽略' : '确认整理'}
          tone={isDismissConfirm ? 'warning' : 'primary'}
          confirmLabel={isDismissConfirm ? '确认忽略' : '开始整理'}
          busyLabel={isDismissConfirm ? '正在忽略…' : '正在入库…'}
          busy={confirmBusy}
          error={confirmError}
          description={confirmDescription}
          onCancel={() => {
            if (!confirmBusy) {
              setConfirmState(null);
              setConfirmSkippedDrafts(0);
              setConfirmError('');
            }
          }}
          onConfirm={() => void executeConfirm()}
        />

        {blockTarget ? (
          <Modal
            title="忽略并屏蔽来源"
            onClose={() => {
              if (!blockBusy) setBlockTarget(null);
            }}
            footer={
              <>
                <Button variant="ghost" disabled={blockBusy} onClick={() => setBlockTarget(null)}>
                  取消
                </Button>
                <Button
                  variant="danger"
                  loading={blockBusy}
                  onClick={() => void handleConfirmBlockSource()}
                >
                  确认忽略并屏蔽
                </Button>
              </>
            }
          >
            <Stack gap="3">
              <p className="t-meta u-m-0">
                将忽略「<span className="mono">{blockTarget.source_name}</span>」，并把来源特征写入来源黑名单。
              </p>
              <label className="kk-field">
                <span className="t-label">
                  屏蔽特征（可选，留空自动提取域名或发布组）
                </span>
                <input
                  type="text"
                  className="input mono"
                  value={blockSourceInput}
                  disabled={blockBusy}
                  placeholder="例如 98tang.cc 或 spam@（留空自动提取）"
                  onChange={(e) => setBlockSourceInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !blockBusy) void handleConfirmBlockSource();
                  }}
                />
              </label>
            </Stack>
          </Modal>
        ) : null}
      </div>
    );
  }

  // ---------- 指定任意云盘目录手动整理 (resolvedTab === 'manual') ----------
  if (resolvedTab === 'manual') {
    return (
      <>
        {!embedded ? (
          <PageHeader
            title="手动整理"
            views={manualWorkspaceTabsEl}
          />
        ) : embeddedModeBar}
        <ManualDirTab
          backend={status?.backend || browse.inboxData?.backend}
          engineRunning={engineRunning}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onCancelRun={onCancelRun}
          onNavigate={onNavigate}
          onPendingSync={syncReviewsAndCount}
          onRefreshComplete={browse.loadCachedInbox}
        />
      </>
    );
  }

  if (!browse.inboxData) {
    return (
      <>
        {!embedded ? (
          <PageHeader
            title="手动整理"
            meta="实时查看云盘收件箱，支持直接整理或转入待确认"
            views={manualWorkspaceTabsEl}
          />
        ) : embeddedModeBar}
        {progressCardEl}
        <section className="panel prism-glass-panel" data-testid="inbox-page" aria-busy={rescanBusy}>
          <EmptyState
            icon={<Inbox size={22} />}
            title={browse.browseError ? '读取收件箱失败' : '选择要整理的文件'}
            description={browse.browseError || undefined}
            actions={
              <>
                <Button variant="primary" data-testid="inbox-refresh" loading={rescanBusy} onClick={handleRescan}>
                  <FolderOpen size={15} aria-hidden="true" />
                  {browse.browseError ? '重试' : '读取收件箱'}
                </Button>
                <Button onClick={goExplorer}>云盘文件</Button>
              </>
            }
          />
        </section>
      </>
    );
  }

  // ---------- 收件箱浏览工作台 (activeTab === 'browse') ----------
  let inspectorTitle = '详情';
  let inspectorBadge: { variant: BadgeVariant; text: string } | null = null;
  let inspectorBody: ReactNode = (
    <div className="panel-body t-meta u-center-text">
      当前筛选下没有待处理条目
    </div>
  );

  if (activeBrowseEntry) {
    const entry = activeBrowseEntry;
    const norm = entry.review ? normalizeReviewItem(entry.review) : null;
    const browseType = entryMediaType(entry);
    const code =
      norm?.effectiveNumber ||
      entry.guess_number ||
      getMeta(browseType).name;
    inspectorTitle = `${code} 详情`;
    inspectorBadge = browseStatusBadge(entry);
    inspectorBody = entry.review ? (
      <InboxPreviewPanel
        mode="browse"
        review={entry.review}
        draft={getDraftForReview(drafts, entry.review, categories)}
        backend={status?.backend || browse.inboxData?.backend}
        busyAction={browse.entryBusyMap[entry.source_key] || queue.reviewBusyMap[entry.review.id] || (bulkBusy || rescanBusy ? 'pending' : undefined)}
        engineRunning={engineRunning}
        availableProviders={scraperProviders}
        onDraftChange={(patch, fallback) => setDraft(entry.review!.id, patch, fallback)}
        onRescrape={(override) => void handleRescrapeReview(entry.review!, override, entry.source_key)}
        onNavigateSettings={onNavigate ? () => onNavigate('organize', 'routes') : undefined}
        onDryRun={() =>
          void handleApproveReviewWithDraft(entry.review!, true, entry.source_key)
        }
        onLiveOrganize={(event) => {
          captureApprovePoint(event);
          requestLiveOrganizeBrowseEntry(entry);
        }}
        onDismiss={() =>
          openConfirm({
            kind: 'inbox-dismiss',
            entries: [entry],
            isBatch: false,
            label: entry.source_name,
          })
        }
        onBlockSource={() => {
          setBlockSourceInput('');
          setBlockTarget(entry.review!);
        }}
        onRestore={() => void browse.handleRestoreFromBrowse(entry)}
      />
    ) : (
      <InboxUnscrapedInspector
        entry={entry}
        draft={unscrapedDrafts[entry.source_key] ?? getDefaultDraftForEntry(entry, categories)}
        backend={status?.backend || browse.inboxData?.backend}
        busyAction={browse.entryBusyMap[entry.source_key] || (bulkBusy || rescanBusy ? 'pending' : undefined)}
        engineRunning={engineRunning}
        childState={entry.is_dir ? browse.childrenCache[entry.source_id] : undefined}
        onDraftChange={(patch, fallback) => setUnscrapedDraft(entry.source_key, patch, fallback)}
        onPrepare={() => void handlePrepareBrowseEntry(entry)}
        onDryRun={() => {
          if (hasUnscrapedDraftOverride(entry)) {
            void handleOrganizeUnscrapedWithDraft(entry, true);
          } else {
            void browse.executeOrganizeTargets(
              [toInboxTargetItem(entry)],
              true,
              entry.source_key,
              browseScrapeEnabled,
              inboxOrganizeTask.adopt,
            );
          }
        }}
        onLiveOrganize={(event) => {
          captureApprovePoint(event);
          requestLiveOrganizeBrowseEntry(entry);
        }}
        onDismiss={() =>
          openConfirm({
            kind: 'inbox-dismiss',
            entries: [entry],
            isBatch: false,
            label: entry.source_name,
          })
        }
        onRestore={() => void browse.handleRestoreFromBrowse(entry)}
        onInspectChildren={(e) => void browse.loadFolderChildren(e.source_id, true)}
        onExtractArchive={(t) => setExtractTarget(t)}
      />
    );
  }

  return (
    <>
      {!embedded ? (
        <PageHeader
          title="手动整理"
          meta={inboxMetaText}
          views={manualWorkspaceTabsEl}
          actions={
            <>
              <Button data-testid="inbox-refresh" loading={rescanBusy} disabled={bulkBusy} onClick={handleRescan}>
                <RefreshCw size={14} aria-hidden="true" />
                刷新收件箱
              </Button>
              <Button
                variant="primary"
                loading={browse.browseBatchBusy === 'live'}
                disabled={bulkCount === 0 || engineRunning || bgOrganizeRunning || rescanBusy || bulkBusy}
                onClick={handleBulkApprove}
              >
                {bulkCount > 0
                  ? bulkHasSelection
                    ? `整理选中 ${bulkCount}`
                    : `整理全部 ${bulkCount}`
                  : '开始整理'}
              </Button>
            </>
          }
        />
      ) : embeddedModeBar}

      {progressCardEl}

      <div
        className={`prism-inbox-grid${browse.inboxData?.configured ? '' : ' is-two-col'}`}
        data-testid="inbox-page"
      >
        {browse.inboxData?.configured ? (
          <div className="prism-inbox-source-col">
            <InboxSourceBoard
              inboxes={browse.inboxData.inboxes}
              routeFilter={browse.routeFilter}
              onSelectRoute={(route) => browse.setRouteFilter(route)}
              onOpenExplorer={goExplorer}
            />
          </div>
        ) : null}

        <section className="panel prism-glass-panel">
          <div className="stitch-browse-toolbar-row">
            <InboxToolbar
              activeTab="browse"
              routeFilter={browse.routeFilter}
              routeCounts={browse.routeSummary.counts}
              onRouteFilterChange={browse.setRouteFilter}
              onClearRouteFilter={() => browse.setRouteFilter('all')}
              typeFilter={typeFilter}
              onTypeFilterChange={setTypeFilter}
              showDismissed={browse.showDismissed}
              onShowDismissedChange={browse.setShowDismissed}
              dismissedCount={browse.dismissedBrowseCount}
              queueStatus={queue.queueStatus}
              onQueueStatusChange={queue.setQueueStatus}
              queueScanning={queue.queueScanning}
              onScanAll={() => void queue.handleScanAllReview()}
              engineRunning={engineRunning}
              query={browse.browseQuery}
              onQueryChange={browse.setBrowseQuery}
            />
            <div className="stitch-browse-scrape-toggle">
              {showBrowseBackToTop ? (
                <Button
                  size="xs"
                  variant="ghost"
                  title="回到列表顶部"
                  onClick={scrollBrowseToTop}
                >
                  <ArrowUp size={13} aria-hidden="true" />
                  顶部
                </Button>
              ) : null}
              <Toggle
                checked={browseScrapeEnabled}
                onChange={setBrowseScrapeEnabled}
                disabled={engineRunning || bulkBusy}
                ariaLabel="在线刮削"
                label="在线刮削"
              />
            </div>
          </div>

          <div
            id="inbox-workspace-panel-browse"
            role="tabpanel"
            ref={browseScrollRef}
            className="prism-browse-scroll"
            onScroll={handleBrowseScroll}
          >
            {archiveBrowseItems.length > 0 ? (
              <div
                className="u-flex u-items-center u-gap-2 u-wrap"
                data-testid="inbox-archive-quick-bar"
                style={{
                  padding: '0.5rem 0.75rem',
                  borderBottom: '1px solid var(--prism-hairline, var(--line-soft))',
                }}
              >
                <span className="t-meta u-inline-flex u-items-center u-gap-1 u-shrink-0">
                  <FileArchive size={13} className="u-accent" aria-hidden="true" />
                  压缩包快捷解压 ({archiveBrowseItems.length})
                </span>
                {archiveBrowseItems.slice(0, 5).map((entry) => (
                  <Button
                    key={entry.source_key}
                    size="xs"
                    variant="secondary"
                    title={`解压 ${entry.source_name}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      setSelectedBrowseKey(entry.source_key);
                      setExtractTarget({
                        parentRef: entry.inbox_ref,
                        itemId: entry.source_id,
                        itemName: entry.source_name,
                        isDir: false,
                        forceArchive: false,
                      });
                    }}
                  >
                    <FileArchive size={12} aria-hidden="true" />
                    <span className="trunc" style={{ maxWidth: 160 }}>
                      {entry.source_name}
                    </span>
                    <span>解压</span>
                  </Button>
                ))}
                {archiveBrowseItems.length > 5 ? (
                  <span className="t-meta">
                    其余 {archiveBrowseItems.length - 5} 个可在选中后于右侧详情面板解压
                  </span>
                ) : null}
              </div>
            ) : null}
            <InboxBrowseList
              loading={browse.browseLoading}
              refreshing={browse.inboxRefreshing}
              hasData={Boolean(browse.inboxData)}
              items={browse.filteredBrowseItems}
              totalCount={browse.allInboxItems.length}
              dismissedCount={browse.dismissedBrowseCount}
              showDismissed={browse.showDismissed}
              routeFilter={browse.routeFilter}
              typeFiltered={typeFilter !== 'all'}
              query={browse.browseQuery}
              activeKey={activeBrowseEntry?.source_key ?? null}
              selectedKeys={browse.selectedKeys}
              allSelected={browse.allBrowseSelected}
              selectAllRef={browse.browseSelectAllRef}
              expandedDirs={browse.expandedDirs}
              childrenCache={browse.childrenCache}
              entryBusyMap={browse.entryBusyMap}
              batchBusy={bulkBusy || rescanBusy}
              engineRunning={engineRunning}
              onSelectRow={handleSelectBrowse}
              onClearFilters={() => {
                browse.setBrowseQuery('');
                browse.setRouteFilter('all');
                setTypeFilter('all');
              }}
              onShowDismissed={() => browse.setShowDismissed(true)}
              onRefresh={() => void browse.fetchInbox(true)}
              onToggleSelectAll={browse.toggleBrowseSelectAll}
              onToggleSelect={browse.toggleBrowseSelect}
              onClearSelection={() => browse.setSelectedKeys(new Set())}
              onToggleDir={browse.toggleDirExpand}
              onRetryChildren={(dirId) => void browse.loadFolderChildren(dirId, true)}
              onPrepareOne={(entry) => void handlePrepareBrowseEntry(entry)}
              onLiveOrganizeOne={(entry) => requestLiveOrganizeBrowseEntry(entry)}
              onDismissOne={(entry) =>
                openConfirm({
                  kind: 'inbox-dismiss',
                  entries: [entry],
                  isBatch: false,
                  label: entry.source_name,
                })
              }
              onRestoreOne={(entry) => void browse.handleRestoreFromBrowse(entry)}
            />
          </div>
        </section>

        {!isMobileViewport ? (
          <section
            ref={inspectorRef}
            className={`panel prism-glass-panel prism-inbox-inspector${isWide ? ' is-sticky' : ''}`}
            data-testid="inbox-inspector"
            aria-label="详情面板"
          >
            <header className="panel-head u-shrink-0">
              <div className="panel-title">
                <h2 className="t-section trunc" title={inspectorTitle}>
                  {inspectorTitle}
                </h2>
              </div>
              {inspectorBadge ? <Badge variant={inspectorBadge.variant}>{inspectorBadge.text}</Badge> : null}
            </header>
            {inspectorBody}
          </section>
        ) : null}
      </div>

      {isMobileViewport && mobileInspectorOpen && activeBrowseEntry && typeof document !== 'undefined'
        ? createPortal(
            <div
              className="stitch-mobile-inspector-backdrop"
              role="presentation"
              onClick={(e) => {
                if (e.target === e.currentTarget) setMobileInspectorOpen(false);
              }}
            >
              <section
                className="stitch-mobile-inspector-sheet"
                role="dialog"
                aria-modal="true"
                aria-label="条目详情"
                data-testid="inbox-inspector"
              >
                <header className="stitch-mobile-inspector-head">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="u-shrink-0"
                    onClick={() => setMobileInspectorOpen(false)}
                  >
                    <ArrowLeft size={15} aria-hidden="true" />
                    返回列表
                  </Button>
                  <div className="stitch-mobile-inspector-title-wrap">
                    <h2 className="stitch-mobile-inspector-title trunc" title={inspectorTitle}>
                      {inspectorTitle}
                    </h2>
                    {inspectorBadge ? (
                      <Badge variant={inspectorBadge.variant}>{inspectorBadge.text}</Badge>
                    ) : null}
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="btn-icon u-shrink-0"
                    aria-label="关闭详情面板"
                    onClick={() => setMobileInspectorOpen(false)}
                  >
                    <X size={16} aria-hidden="true" />
                  </Button>
                </header>
                {inspectorBody}
              </section>
            </div>,
            document.body,
          )
        : null}

      <InboxSelectionBar
        activeTab="browse"
        disabled={bulkBusy || rescanBusy}
        browseCount={browse.selectedBrowseEntries.length}
        browseBatchBusy={browse.browseBatchBusy}
        browseTargetDir={browseBatchTargetDir}
        browseTargetDirMode={browseBatchTargetDirMode}
        onPickBrowseTargetDir={() => setBrowseBatchTargetPickerOpen(true)}
        onToggleBrowseTargetDirMode={() =>
          setBrowseBatchTargetDirMode((prev) => (prev === 'nested' ? 'direct' : 'nested'))
        }
        onClearBrowseTargetDir={() => {
          setBrowseBatchTargetDir('');
          setBrowseBatchTargetDirMode('direct');
        }}
        queueCount={0}
        queueBatchBusy={null}
        engineRunning={engineRunning}
        onClearBrowse={() => browse.setSelectedKeys(new Set())}
        onPrepareBrowse={() =>
          void browse.handlePrepareEntries(
            browse.selectedBrowseEntries,
            true,
            browseScrapeEnabled,
            browseBatchTargetDir.trim()
              ? {
                  target_dir: browseBatchTargetDir.trim(),
                  target_dir_mode: browseBatchTargetDirMode,
                }
              : undefined,
          )
        }
        onDryRunBrowse={() =>
          void browse.executeOrganizeTargets(
            browse.selectedBrowseEntries.map((entry) => {
              const base = toInboxTargetItem(entry);
              const dir = browseBatchTargetDir.trim();
              return dir
                ? { ...base, target_dir: dir, target_dir_mode: browseBatchTargetDirMode }
                : base;
            }),
            true,
            undefined,
            browseScrapeEnabled,
            inboxOrganizeTask.adopt,
          )
        }
        onLiveBrowse={() => {
          const dir = browseBatchTargetDir.trim();
          const targets = browse.selectedBrowseEntries.map((entry) => {
            const base = toInboxTargetItem(entry);
            return dir
              ? { ...base, target_dir: dir, target_dir_mode: browseBatchTargetDirMode }
              : base;
          });
          openConfirm({
            kind: 'inbox-organize',
            targets,
            label: dir
              ? `选中的 ${browse.selectedBrowseEntries.length} 项 → ${dir}（${
                  browseBatchTargetDirMode === 'nested' ? '按规则建子目录' : '直接放入此目录'
                }）`
              : `选中的 ${browse.selectedBrowseEntries.length} 项`,
            isAllVisible: false,
          });
        }}
        onDismissBrowse={() =>
          openConfirm({
            kind: 'inbox-dismiss',
            entries: browse.selectedBrowseEntries,
            isBatch: true,
            label: `${browse.selectedBrowseEntries.length} 个条目`,
          })
        }
        onClearQueue={() => {}}
        onDryRunQueue={() => {}}
        onLiveQueue={() => {}}
      />

      <DirPickerDialog
        open={browseBatchTargetPickerOpen}
        title="选择批量整理目标文件夹"
        backend={status?.backend || browse.inboxData?.backend || 'cd2'}
        initialRef={
          browseBatchTargetDir ||
          categories.find((c) => c.enabled && c.library_dir)?.library_dir ||
          ''
        }
        onClose={() => setBrowseBatchTargetPickerOpen(false)}
        onSelect={(ref) => {
          setBrowseBatchTargetPickerOpen(false);
          const nextDir = ref.trim();
          if (nextDir) setBrowseBatchTargetDir(nextDir);
        }}
      />

      <ConfirmDialog
        open={confirmState !== null}
        title={isDismissConfirm ? '确认忽略' : '确认整理'}
        tone={isDismissConfirm ? 'warning' : 'primary'}
        confirmLabel={isDismissConfirm ? '确认忽略' : '开始整理'}
        busyLabel={isDismissConfirm ? '正在忽略…' : '正在入库…'}
        busy={confirmBusy}
        error={confirmError}
        description={getConfirmDescription(confirmState)}
        onCancel={() => {
          if (!confirmBusy) {
            setConfirmState(null);
            setConfirmError('');
          }
        }}
        onConfirm={() => void executeConfirm()}
      />

      <ArchiveExtractModal
        open={extractTarget !== null}
        target={extractTarget}
        backend={status?.backend || browse.inboxData?.backend}
        onClose={() => setExtractTarget(null)}
        onStarted={(snap) => archiveExtractTask.adopt(snap)}
      />

      {blockTarget ? (
        <Modal
          title="忽略并屏蔽来源"
          onClose={() => {
            if (!blockBusy) setBlockTarget(null);
          }}
          footer={
            <>
              <Button variant="ghost" disabled={blockBusy} onClick={() => setBlockTarget(null)}>
                取消
              </Button>
              <Button
                variant="danger"
                loading={blockBusy}
                onClick={() => void handleConfirmBlockSource()}
              >
                确认忽略并屏蔽
              </Button>
            </>
          }
        >
          <Stack gap="3">
            <p className="t-meta u-m-0">
              将忽略「<span className="mono">{blockTarget.source_name}</span>」，并把来源特征写入来源黑名单。
            </p>
            <label className="kk-field">
              <span className="t-label">
                屏蔽特征（可选，留空自动提取域名或发布组）
              </span>
              <input
                type="text"
                className="input mono"
                value={blockSourceInput}
                disabled={blockBusy}
                placeholder="例如 98tang.cc 或 spam@（留空自动提取）"
                onChange={(e) => setBlockSourceInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !blockBusy) void handleConfirmBlockSource();
                }}
              />
            </label>
          </Stack>
        </Modal>
      ) : null}
    </>
  );
}
