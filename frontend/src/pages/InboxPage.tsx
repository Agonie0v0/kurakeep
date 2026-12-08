import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ChevronRight, FolderOpen, HardDrive, Inbox, Server } from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  IconChip,
  type BadgeVariant,
} from '../components/ui';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { api } from '../lib/api';
import { isTruthyFlag, routeShortLabel, toInboxTargetItem } from '../lib/format';
import type { InboxEntry, NavPage, ReviewItem, SystemStatus } from '../types/api';
import { InboxBrowseList } from './inbox/InboxBrowseList';
import {
  EntryTypeChip,
  InboxPreviewPanel,
  InboxUnscrapedInspector,
} from './inbox/InboxPreviewPanel';
import { InboxSelectionBar } from './inbox/InboxSelectionBar';
import { InboxSourceBoard } from './inbox/InboxSourceBoard';
import { InboxToolbar } from './inbox/InboxToolbar';
import { ReviewQueueList } from './inbox/ReviewQueueList';
import {
  getConfirmDescription,
  getDraftForReview,
  routeBadgeVariant,
  type ConfirmActionState,
  type DraftEdit,
  type InboxTab,
} from './inbox/types';
import { useInboxBrowse } from './inbox/useInboxBrowse';
import { useReviewQueue } from './inbox/useReviewQueue';

function getDefaultDraftForEntry(entry: InboxEntry): DraftEdit {
  const type: 'jav' | 'cn' = entry.guess_type === 'cn' ? 'cn' : 'jav';
  const number = (type === 'cn' ? entry.guess_clean_title : entry.guess_number).trim();
  return { type, number };
}

function browseStatusBadge(entry: InboxEntry): { variant: BadgeVariant; text: string } {
  if (entry.review_status === 'dismissed') return { variant: 'neutral', text: '已忽略' };
  if (entry.review && entry.review_status === 'pending') return { variant: 'ok', text: '待入库' };
  if (entry.review_status === 'approved') return { variant: 'brand', text: '已批准' };
  return { variant: 'warn', text: '未刮削' };
}

function reviewStatusBadge(item: ReviewItem): { variant: BadgeVariant; text: string } {
  if (item.status === 'pending') return { variant: 'warn', text: '待确认' };
  if (item.status === 'approved') return { variant: 'ok', text: '已批准' };
  return { variant: 'neutral', text: '已忽略' };
}

export interface InboxPageProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onPendingCountChange?: (count: number) => void;
  status?: SystemStatus | null;
}

export function InboxPage({ onNavigate, onPendingCountChange, status }: InboxPageProps) {
  const toast = useToast();
  const isWideSplit = useMediaQuery('(min-width: 1280px)');
  const [activeTab, setActiveTab] = useState<InboxTab>('browse');
  const [pendingCount, setPendingCount] = useState(0);
  const [drafts, setDrafts] = useState<Record<number, DraftEdit>>({});
  const [unscrapedDrafts, setUnscrapedDrafts] = useState<Record<string, DraftEdit>>({});
  const [selectedBrowseKey, setSelectedBrowseKey] = useState<string | null>(null);
  const [selectedReviewId, setSelectedReviewId] = useState<number | null>(null);
  const [confirmState, setConfirmState] = useState<ConfirmActionState | null>(null);
  const [confirmBusy, setConfirmBusy] = useState(false);
  const [confirmError, setConfirmError] = useState('');
  const mountedOnceRef = useRef(false);
  const syncInboxRef = useRef<(byKey: Map<string, ReviewItem>) => void>(() => {});
  const engineRunning = Boolean(status?.running);
  const unconfigured = Boolean(status && !status.configured);

  const publishPendingCount = useCallback((count: number) => {
    setPendingCount(count);
    onPendingCountChange?.(count);
  }, [onPendingCountChange]);

  const syncReviewsAndCount = useCallback(async () => {
    try {
      const res = await api.listReview('all');
      const all = Array.isArray(res.items) ? res.items : [];
      publishPendingCount(all.filter((r) => r.status === 'pending').length);
      const byKey = new Map<string, ReviewItem>();
      for (const rev of all) byKey.set(rev.source_key, rev);
      syncInboxRef.current(byKey);
    } catch { /* ignore background count sync errors */ }
  }, [publishPendingCount]);

  const browse = useInboxBrowse(syncReviewsAndCount);
  const queue = useReviewQueue(publishPendingCount, syncReviewsAndCount);
  syncInboxRef.current = browse.syncInboxWithReviews;

  useEffect(() => {
    if (unconfigured || mountedOnceRef.current) return;
    mountedOnceRef.current = true;
    void browse.fetchInbox(false);
    void syncReviewsAndCount();
  }, [unconfigured, browse.fetchInbox, syncReviewsAndCount]);

  useEffect(() => {
    if (!unconfigured && activeTab === 'queue') void queue.loadQueue(queue.queueStatus);
  }, [unconfigured, activeTab, queue.queueStatus, queue.loadQueue]);

  const activeBrowseEntry = useMemo(() => {
    const list = browse.filteredBrowseItems;
    if (list.length === 0) return null;
    if (selectedBrowseKey) {
      const matched = list.find((it) => it.source_key === selectedBrowseKey);
      if (matched) return matched;
    }
    return list[0] ?? null;
  }, [browse.filteredBrowseItems, selectedBrowseKey]);

  const activeReviewItem = useMemo(() => {
    const list = queue.filteredQueueItems;
    if (list.length === 0) return null;
    if (selectedReviewId !== null) {
      const matched = list.find((it) => it.id === selectedReviewId);
      if (matched) return matched;
    }
    return list[0] ?? null;
  }, [queue.filteredQueueItems, selectedReviewId]);

  useEffect(() => {
    const list = browse.filteredBrowseItems;
    if (list.length === 0) {
      if (selectedBrowseKey !== null) setSelectedBrowseKey(null);
      return;
    }
    if (!selectedBrowseKey || !list.some((it) => it.source_key === selectedBrowseKey)) {
      setSelectedBrowseKey(list[0]!.source_key);
    }
  }, [browse.filteredBrowseItems, selectedBrowseKey]);

  useEffect(() => {
    const list = queue.filteredQueueItems;
    if (list.length === 0) {
      if (selectedReviewId !== null) setSelectedReviewId(null);
      return;
    }
    if (selectedReviewId === null || !list.some((it) => it.id === selectedReviewId)) {
      setSelectedReviewId(list[0]!.id);
    }
  }, [queue.filteredQueueItems, selectedReviewId]);

  const setDraft = (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setDrafts((prev) => ({ ...prev, [id]: { ...(prev[id] ?? fallback), ...patch } }));
  };

  const setUnscrapedDraft = (sourceKey: string, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setUnscrapedDrafts((prev) => ({ ...prev, [sourceKey]: { ...(prev[sourceKey] ?? fallback), ...patch } }));
  };

  const handlePrepareBrowseEntry = async (entry: InboxEntry) => {
    setSelectedBrowseKey(entry.source_key);
    const defaultDraft = getDefaultDraftForEntry(entry);
    const customDraft = unscrapedDrafts[entry.source_key];
    const hasOverride = Boolean(
      customDraft &&
      (customDraft.type !== defaultDraft.type || customDraft.number.trim() !== defaultDraft.number.trim()),
    );

    if (!hasOverride || !customDraft) {
      await browse.handlePrepareEntries([entry], false);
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
      const nextDraft: DraftEdit = { type: customDraft.type, number: customDraft.number.trim() };
      const updated = await api.rescrapeReview(created.id, nextDraft);
      browse.applyReviewUpdateToInbox(updated);
      setDrafts((prev) => ({ ...prev, [updated.id]: nextDraft }));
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

  const handleRescrapeReview = async (
    item: ReviewItem,
    override?: { provider?: string; movie_id?: string },
    browseKey?: string,
  ) => {
    const draft = getDraftForReview(drafts, item);
    queue.setReviewBusy(item.id, 'rescrape');
    if (browseKey) browse.setEntryBusy(browseKey, 'rescrape');
    try {
      const updated = await api.rescrapeReview(item.id, { number: draft.number.trim(), type: draft.type, ...override });
      queue.updateQueueItem(updated);
      browse.applyReviewUpdateToInbox(updated);
      toast.success(override?.movie_id ? '已切换刮削候选' : '重新刮削完成', updated.preview_target_dir || updated.source_name);
    } catch (err) {
      toast.error('重新刮削失败', err instanceof Error ? err.message : undefined);
    } finally {
      queue.setReviewBusy(item.id);
      if (browseKey) browse.setEntryBusy(browseKey);
    }
  };

  const openConfirm = (next: ConfirmActionState) => {
    setConfirmError('');
    setConfirmState(next);
  };

  const executeConfirm = async () => {
    if (!confirmState) return;
    setConfirmBusy(true);
    setConfirmError('');
    try {
      if (confirmState.kind === 'inbox-organize') {
        const key = confirmState.targets.length === 1
          ? browse.allInboxItems.find((it) => it.source_id === confirmState.targets[0]!.source_id)?.source_key
          : undefined;
        await browse.executeOrganizeTargets(confirmState.targets, false, key);
      } else if (confirmState.kind === 'inbox-dismiss') {
        await browse.handleDismissEntries(confirmState.entries, confirmState.isBatch);
      } else if (confirmState.kind === 'review-approve-one') {
        await queue.handleApproveReviewOne(confirmState.item, false);
      } else if (confirmState.kind === 'review-approve-batch') {
        await queue.handleBatchApproveReview(confirmState.ids, false);
      } else {
        await queue.handleDismissReviewOne(confirmState.item);
      }
      setConfirmState(null);
    } catch (err) {
      setConfirmError(err instanceof Error ? err.message : '操作失败');
    } finally {
      setConfirmBusy(false);
    }
  };

  if (unconfigured || (browse.inboxData && !browse.inboxData.configured)) {
    return (
      <div className="view kk-stack" data-testid="inbox-page">
        <section className="onboarding-card" data-testid="inbox-onboarding">
          <IconChip icon={<HardDrive size={22} />} tone="brand" size="lg" />
          <h2>尚未配置存储</h2>
          <div className="onboarding-steps" aria-label="初始化配置步骤">
            <button
              type="button"
              className="onboarding-step"
              onClick={() => onNavigate?.('settings', 'storage')}
            >
              <IconChip icon={<HardDrive size={14} />} tone="brand" size="sm" />
              <span>存储连接</span>
            </button>
            <ChevronRight size={14} className="muted" aria-hidden="true" />
            <button
              type="button"
              className="onboarding-step"
              onClick={() => onNavigate?.('settings', 'storage')}
            >
              <IconChip icon={<FolderOpen size={14} />} tone="ok" size="sm" />
              <span>收件箱路径</span>
            </button>
            <ChevronRight size={14} className="muted" aria-hidden="true" />
            <button
              type="button"
              className="onboarding-step"
              onClick={() => onNavigate?.('settings', 'metatube')}
            >
              <IconChip icon={<Server size={14} />} tone="coral" size="sm" />
              <span>MetaTube</span>
            </button>
          </div>
          <Button variant="primary" onClick={() => onNavigate?.('settings', 'storage')}>
            配置存储
          </Button>
        </section>
      </div>
    );
  }

  const isDismissConfirm = confirmState?.kind === 'inbox-dismiss' || confirmState?.kind === 'review-dismiss-one';
  const splitPanelStyle = isWideSplit
    ? { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' as const, gap: 12 }
    : { gap: 12 };

  const browseListProps = {
    loading: browse.browseLoading,
    refreshing: browse.inboxRefreshing,
    hasData: Boolean(browse.inboxData),
    items: browse.filteredBrowseItems,
    totalCount: browse.allInboxItems.length,
    dismissedCount: browse.dismissedBrowseCount,
    showDismissed: browse.showDismissed,
    routeFilter: browse.routeFilter,
    query: browse.browseQuery,
    selectedKeys: browse.selectedKeys,
    allSelected: browse.allBrowseSelected,
    selectAllRef: browse.browseSelectAllRef,
    expandedDirs: browse.expandedDirs,
    childrenCache: browse.childrenCache,
    expandedPreviews: browse.expandedPreviews,
    entryBusyMap: browse.entryBusyMap,
    reviewBusyMap: queue.reviewBusyMap,
    batchBusy: browse.browseBusyGlobal,
    engineRunning,
    drafts,
    onClearFilters: () => { browse.setBrowseQuery(''); browse.setRouteFilter('all'); },
    onShowDismissed: () => browse.setShowDismissed(true),
    onRefresh: () => void browse.fetchInbox(true),
    onToggleSelectAll: browse.toggleBrowseSelectAll,
    onToggleSelect: browse.toggleBrowseSelect,
    onClearSelection: () => browse.setSelectedKeys(new Set()),
    onToggleDir: browse.toggleDirExpand,
    onRetryChildren: (dirId: string) => void browse.loadFolderChildren(dirId, true),
    onTogglePreview: browse.togglePreviewExpand,
    onPrepareOne: (entry: InboxEntry) => void handlePrepareBrowseEntry(entry),
    onDryRunOne: (entry: InboxEntry) => void browse.executeOrganizeTargets([toInboxTargetItem(entry)], true, entry.source_key),
    onLiveOrganizeOne: (entry: InboxEntry) => openConfirm({ kind: 'inbox-organize', targets: [toInboxTargetItem(entry)], label: entry.source_name }),
    onDismissOne: (entry: InboxEntry) => openConfirm({ kind: 'inbox-dismiss', entries: [entry], isBatch: false, label: entry.source_name }),
    onRestoreOne: (entry: InboxEntry) => void browse.handleRestoreFromBrowse(entry),
    onDraftChange: setDraft,
    onRescrape: (review: ReviewItem, override?: { provider?: string; movie_id?: string }, browseKey?: string) =>
      void handleRescrapeReview(review, override, browseKey),
  };

  const queueListProps = {
    loading: queue.queueLoading,
    scanning: queue.queueScanning,
    items: queue.filteredQueueItems,
    selectableIds: queue.selectableQueueIds,
    queueStatus: queue.queueStatus,
    query: queue.queueQuery,
    selectedIds: queue.selectedReviewIds,
    allSelected: queue.allQueueSelected,
    selectAllRef: queue.queueSelectAllRef,
    expandedMap: queue.queueExpanded,
    reviewBusyMap: queue.reviewBusyMap,
    batchBusy: queue.queueBusyGlobal,
    engineRunning,
    drafts,
    onSwitchToBrowse: () => setActiveTab('browse'),
    onScanAll: () => void queue.handleScanAllReview(),
    onClearQuery: () => queue.setQueueQuery(''),
    onToggleSelectAll: queue.toggleQueueSelectAll,
    onToggleSelect: queue.toggleQueueSelect,
    onClearSelection: () => queue.setSelectedReviewIds(new Set()),
    onSetExpanded: queue.setQueueItemExpanded,
    onDraftChange: setDraft,
    onRescrape: (item: ReviewItem, override?: { provider?: string; movie_id?: string }) =>
      void handleRescrapeReview(item, override),
    onDryRunOne: (item: ReviewItem) => void queue.handleApproveReviewOne(item, true),
    onLiveApproveOne: (item: ReviewItem) => openConfirm({ kind: 'review-approve-one', item }),
    onDismissOne: (item: ReviewItem) => openConfirm({ kind: 'review-dismiss-one', item }),
    onRestoreOne: (item: ReviewItem) => void queue.handleRestoreReviewOne(item),
  };

  return (
    <div className="view is-full-height" data-testid="inbox-page">
      <InboxToolbar
        activeTab={activeTab} onTabChange={setActiveTab} pendingCount={pendingCount}
        routeFilter={browse.routeFilter} onRouteFilterChange={browse.setRouteFilter}
        routeCounts={browse.routeSummary.counts} routeErrors={browse.routeSummary.errors}
        showDismissed={browse.showDismissed} onShowDismissedChange={browse.setShowDismissed}
        dismissedCount={browse.dismissedBrowseCount} queueStatus={queue.queueStatus}
        onQueueStatusChange={queue.setQueueStatus} queueScanning={queue.queueScanning}
        onScanAll={() => void queue.handleScanAllReview()} engineRunning={engineRunning}
        query={activeTab === 'browse' ? browse.browseQuery : queue.queueQuery}
        onQueryChange={activeTab === 'browse' ? browse.setBrowseQuery : queue.setQueueQuery}
        refreshing={activeTab === 'browse' ? browse.inboxRefreshing : queue.queueLoading}
        refreshDisabled={activeTab === 'browse' ? browse.browseLoading : queue.queueLoading || queue.queueScanning}
        onRefresh={() => (activeTab === 'browse' ? void browse.fetchInbox(true) : void queue.loadQueue(queue.queueStatus))}
      />

      {activeTab === 'browse' ? (
        <section
          id="inbox-workspace-panel-browse"
          role="tabpanel"
          aria-labelledby="inbox-workspace-tab-browse"
          className={isWideSplit ? undefined : 'kk-stack'}
          style={splitPanelStyle}
        >
          {browse.inboxData?.configured && browse.inboxData.inboxes.length > 0 ? (
            <InboxSourceBoard
              inboxes={browse.inboxData.inboxes}
              routeFilter={browse.routeFilter}
              onSelectRoute={browse.setRouteFilter}
            />
          ) : null}

          {isWideSplit ? (
            <div className="split-workbench">
              <div className="split-list">
                <div className="split-scroll">
                  <InboxBrowseList
                    {...browseListProps}
                    splitMode
                    activeKey={activeBrowseEntry?.source_key ?? null}
                    onSelectRow={setSelectedBrowseKey}
                  />
                </div>
              </div>

              <aside
                className="split-detail split-detail--wide"
                data-testid="inbox-inspector"
                aria-label="刮削与整理预览"
              >
                {activeBrowseEntry ? (
                  <>
                    <div className="split-detail-head">
                      <div className="kk-bar-group" style={{ minWidth: 0, flex: '1 1 auto', flexWrap: 'nowrap' }}>
                        <EntryTypeChip isDir={activeBrowseEntry.is_dir} mediaType={activeBrowseEntry.guess_type} />
                        <strong className="kk-truncate" title={activeBrowseEntry.source_name}>
                          {activeBrowseEntry.source_name}
                        </strong>
                      </div>
                      <div className="kk-bar-group" style={{ flexShrink: 0 }}>
                        <Badge variant={routeBadgeVariant(activeBrowseEntry.route_hint)}>
                          {routeShortLabel(activeBrowseEntry.route_hint)}
                        </Badge>
                        {(() => {
                          const statusInfo = browseStatusBadge(activeBrowseEntry);
                          return <Badge variant={statusInfo.variant}>{statusInfo.text}</Badge>;
                        })()}
                      </div>
                    </div>
                    <div className="split-detail-body">
                      {activeBrowseEntry.review ? (
                        <InboxPreviewPanel
                          layout="inspector"
                          review={activeBrowseEntry.review}
                          draft={getDraftForReview(drafts, activeBrowseEntry.review)}
                          busyAction={browse.entryBusyMap[activeBrowseEntry.source_key] || queue.reviewBusyMap[activeBrowseEntry.review.id]}
                          engineRunning={engineRunning}
                          onDraftChange={(patch, fallback) => setDraft(activeBrowseEntry.review!.id, patch, fallback)}
                          onRescrape={(override) => void handleRescrapeReview(activeBrowseEntry.review!, override, activeBrowseEntry.source_key)}
                          onDryRun={() => void browse.executeOrganizeTargets([toInboxTargetItem(activeBrowseEntry)], true, activeBrowseEntry.source_key)}
                          onLiveOrganize={() => openConfirm({ kind: 'inbox-organize', targets: [toInboxTargetItem(activeBrowseEntry)], label: activeBrowseEntry.source_name })}
                          onDismiss={() => openConfirm({ kind: 'inbox-dismiss', entries: [activeBrowseEntry], isBatch: false, label: activeBrowseEntry.source_name })}
                          onRestore={() => void browse.handleRestoreFromBrowse(activeBrowseEntry)}
                        />
                      ) : (
                        <InboxUnscrapedInspector
                          entry={activeBrowseEntry}
                          draft={unscrapedDrafts[activeBrowseEntry.source_key] ?? getDefaultDraftForEntry(activeBrowseEntry)}
                          busyAction={browse.entryBusyMap[activeBrowseEntry.source_key]}
                          engineRunning={engineRunning}
                          childState={activeBrowseEntry.is_dir ? browse.childrenCache[activeBrowseEntry.source_id] : undefined}
                          onDraftChange={(patch, fallback) => setUnscrapedDraft(activeBrowseEntry.source_key, patch, fallback)}
                          onPrepare={() => void handlePrepareBrowseEntry(activeBrowseEntry)}
                          onDryRun={() => void browse.executeOrganizeTargets([toInboxTargetItem(activeBrowseEntry)], true, activeBrowseEntry.source_key)}
                          onLiveOrganize={() => openConfirm({ kind: 'inbox-organize', targets: [toInboxTargetItem(activeBrowseEntry)], label: activeBrowseEntry.source_name })}
                          onDismiss={() => openConfirm({ kind: 'inbox-dismiss', entries: [activeBrowseEntry], isBatch: false, label: activeBrowseEntry.source_name })}
                          onRestore={() => void browse.handleRestoreFromBrowse(activeBrowseEntry)}
                          onInspectChildren={(entry) => void browse.loadFolderChildren(entry.source_id, true)}
                        />
                      )}
                    </div>
                  </>
                ) : (
                  <div className="split-detail-body" style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                    <EmptyState compact icon={<Inbox size={20} />} title="选择左侧条目查看刮削预览" />
                  </div>
                )}
              </aside>
            </div>
          ) : (
            <InboxBrowseList {...browseListProps} />
          )}
        </section>
      ) : (
        <section
          id="inbox-workspace-panel-queue"
          role="tabpanel"
          aria-labelledby="inbox-workspace-tab-queue"
          style={splitPanelStyle}
        >
          {isWideSplit ? (
            <div className="split-workbench">
              <div className="split-list">
                <div className="split-scroll">
                  <ReviewQueueList
                    {...queueListProps}
                    splitMode
                    activeId={activeReviewItem?.id ?? null}
                    onSelectReview={setSelectedReviewId}
                  />
                </div>
              </div>

              <aside
                className="split-detail split-detail--wide"
                data-testid="inbox-inspector"
                aria-label="刮削与整理预览"
              >
                {activeReviewItem ? (
                  <>
                    <div className="split-detail-head">
                      <div className="kk-bar-group" style={{ minWidth: 0, flex: '1 1 auto', flexWrap: 'nowrap' }}>
                        <EntryTypeChip
                          isDir={isTruthyFlag(activeReviewItem.is_dir)}
                          mediaType={(activeReviewItem.manual_type || activeReviewItem.detected_type || 'jav').toLowerCase()}
                        />
                        <strong className="kk-truncate" title={activeReviewItem.source_name}>
                          {activeReviewItem.source_name}
                        </strong>
                      </div>
                      <div className="kk-bar-group" style={{ flexShrink: 0 }}>
                        <Badge variant={routeBadgeVariant(activeReviewItem.route_hint)}>
                          {routeShortLabel(activeReviewItem.route_hint)}
                        </Badge>
                        {(() => {
                          const statusInfo = reviewStatusBadge(activeReviewItem);
                          return <Badge variant={statusInfo.variant}>{statusInfo.text}</Badge>;
                        })()}
                      </div>
                    </div>
                    <div className="split-detail-body">
                      <InboxPreviewPanel
                        layout="inspector"
                        review={activeReviewItem}
                        draft={getDraftForReview(drafts, activeReviewItem)}
                        busyAction={queue.reviewBusyMap[activeReviewItem.id]}
                        engineRunning={engineRunning}
                        onDraftChange={(patch, fallback) => setDraft(activeReviewItem.id, patch, fallback)}
                        onRescrape={(override) => void handleRescrapeReview(activeReviewItem, override)}
                        onDryRun={() => void queue.handleApproveReviewOne(activeReviewItem, true)}
                        onLiveOrganize={() => openConfirm({ kind: 'review-approve-one', item: activeReviewItem })}
                        onDismiss={() => openConfirm({ kind: 'review-dismiss-one', item: activeReviewItem })}
                        onRestore={() => void queue.handleRestoreReviewOne(activeReviewItem)}
                      />
                    </div>
                  </>
                ) : (
                  <div className="split-detail-body" style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                    <EmptyState compact icon={<Inbox size={20} />} title="暂无待确认预览条目" />
                  </div>
                )}
              </aside>
            </div>
          ) : (
            <ReviewQueueList {...queueListProps} />
          )}
        </section>
      )}

      <InboxSelectionBar
        activeTab={activeTab}
        browseCount={browse.selectedKeys.size}
        browseBatchBusy={browse.browseBatchBusy}
        queueCount={queue.selectedReviewIds.size}
        queueBatchBusy={queue.queueBatchBusy}
        engineRunning={engineRunning}
        onClearBrowse={() => browse.setSelectedKeys(new Set())}
        onPrepareBrowse={() => void browse.handlePrepareEntries(browse.selectedBrowseEntries, true)}
        onDryRunBrowse={() => void browse.executeOrganizeTargets(browse.selectedBrowseEntries.map(toInboxTargetItem), true)}
        onLiveBrowse={() => openConfirm({ kind: 'inbox-organize', targets: browse.selectedBrowseEntries.map(toInboxTargetItem), label: `${browse.selectedBrowseEntries.length} 个条目` })}
        onDismissBrowse={() => openConfirm({ kind: 'inbox-dismiss', entries: browse.selectedBrowseEntries, isBatch: true, label: `${browse.selectedBrowseEntries.length} 个条目` })}
        onClearQueue={() => queue.setSelectedReviewIds(new Set())}
        onDryRunQueue={() => void queue.handleBatchApproveReview(Array.from(queue.selectedReviewIds), true)}
        onLiveQueue={() => openConfirm({ kind: 'review-approve-batch', ids: Array.from(queue.selectedReviewIds) })}
      />

      <ConfirmDialog
        open={confirmState !== null} title={isDismissConfirm ? '确认忽略' : '确认正式入库'}
        tone={isDismissConfirm ? 'warning' : 'primary'}
        confirmLabel={isDismissConfirm ? '确认忽略' : '确认正式入库'}
        busyLabel={isDismissConfirm ? '正在忽略…' : '正在执行入库…'}
        busy={confirmBusy} error={confirmError} description={getConfirmDescription(confirmState)}
        onCancel={() => { if (!confirmBusy) { setConfirmState(null); setConfirmError(''); } }}
        onConfirm={() => void executeConfirm()}
      />
    </div>
  );
}
