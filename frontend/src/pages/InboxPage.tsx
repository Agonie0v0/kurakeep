import { useCallback, useEffect, useRef, useState } from 'react';
import { ChevronRight, FolderOpen, HardDrive, Server } from 'lucide-react';
import { useToast } from '../components/Toast';
import { Button, ConfirmDialog, IconChip } from '../components/ui';
import { api } from '../lib/api';
import { toInboxTargetItem } from '../lib/format';
import type { NavPage, ReviewItem, SystemStatus } from '../types/api';
import { InboxBrowseList } from './inbox/InboxBrowseList';
import { InboxSelectionBar } from './inbox/InboxSelectionBar';
import { InboxSourceBoard } from './inbox/InboxSourceBoard';
import { InboxToolbar } from './inbox/InboxToolbar';
import { ReviewQueueList } from './inbox/ReviewQueueList';
import {
  getConfirmDescription,
  getDraftForReview,
  type ConfirmActionState,
  type DraftEdit,
  type InboxTab,
} from './inbox/types';
import { useInboxBrowse } from './inbox/useInboxBrowse';
import { useReviewQueue } from './inbox/useReviewQueue';

export interface InboxPageProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onPendingCountChange?: (count: number) => void;
  status?: SystemStatus | null;
}

export function InboxPage({ onNavigate, onPendingCountChange, status }: InboxPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<InboxTab>('browse');
  const [pendingCount, setPendingCount] = useState(0);
  const [drafts, setDrafts] = useState<Record<number, DraftEdit>>({});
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

  const setDraft = (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setDrafts((prev) => ({ ...prev, [id]: { ...(prev[id] ?? fallback), ...patch } }));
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

  return (
    <div className="view kk-stack" data-testid="inbox-page">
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
          className="kk-stack"
        >
          {browse.inboxData?.configured && browse.inboxData.inboxes.length > 0 ? (
            <InboxSourceBoard
              inboxes={browse.inboxData.inboxes}
              routeFilter={browse.routeFilter}
              onSelectRoute={browse.setRouteFilter}
            />
          ) : null}
          <InboxBrowseList
            loading={browse.browseLoading} refreshing={browse.inboxRefreshing} hasData={Boolean(browse.inboxData)}
            items={browse.filteredBrowseItems} totalCount={browse.allInboxItems.length}
            dismissedCount={browse.dismissedBrowseCount} showDismissed={browse.showDismissed}
            routeFilter={browse.routeFilter} query={browse.browseQuery} selectedKeys={browse.selectedKeys}
            allSelected={browse.allBrowseSelected} selectAllRef={browse.browseSelectAllRef}
            expandedDirs={browse.expandedDirs} childrenCache={browse.childrenCache}
            expandedPreviews={browse.expandedPreviews} entryBusyMap={browse.entryBusyMap}
            reviewBusyMap={queue.reviewBusyMap} batchBusy={browse.browseBusyGlobal}
            engineRunning={engineRunning} drafts={drafts}
            onClearFilters={() => { browse.setBrowseQuery(''); browse.setRouteFilter('all'); }}
            onShowDismissed={() => browse.setShowDismissed(true)} onRefresh={() => void browse.fetchInbox(true)}
            onToggleSelectAll={browse.toggleBrowseSelectAll} onToggleSelect={browse.toggleBrowseSelect}
            onClearSelection={() => browse.setSelectedKeys(new Set())} onToggleDir={browse.toggleDirExpand}
            onRetryChildren={(dirId) => void browse.loadFolderChildren(dirId, true)}
            onTogglePreview={browse.togglePreviewExpand}
            onPrepareOne={(entry) => void browse.handlePrepareEntries([entry], false)}
            onDryRunOne={(entry) => void browse.executeOrganizeTargets([toInboxTargetItem(entry)], true, entry.source_key)}
            onLiveOrganizeOne={(entry) => openConfirm({ kind: 'inbox-organize', targets: [toInboxTargetItem(entry)], label: entry.source_name })}
            onDismissOne={(entry) => openConfirm({ kind: 'inbox-dismiss', entries: [entry], isBatch: false, label: entry.source_name })}
            onRestoreOne={(entry) => void browse.handleRestoreFromBrowse(entry)}
            onDraftChange={setDraft}
            onRescrape={(review, override, browseKey) => void handleRescrapeReview(review, override, browseKey)}
          />
        </section>
      ) : (
        <section id="inbox-workspace-panel-queue" role="tabpanel" aria-labelledby="inbox-workspace-tab-queue">
          <ReviewQueueList
            loading={queue.queueLoading} scanning={queue.queueScanning} items={queue.filteredQueueItems}
            selectableIds={queue.selectableQueueIds} queueStatus={queue.queueStatus} query={queue.queueQuery}
            selectedIds={queue.selectedReviewIds} allSelected={queue.allQueueSelected}
            selectAllRef={queue.queueSelectAllRef} expandedMap={queue.queueExpanded}
            reviewBusyMap={queue.reviewBusyMap} batchBusy={queue.queueBusyGlobal}
            engineRunning={engineRunning} drafts={drafts}
            onSwitchToBrowse={() => setActiveTab('browse')} onScanAll={() => void queue.handleScanAllReview()}
            onClearQuery={() => queue.setQueueQuery('')} onToggleSelectAll={queue.toggleQueueSelectAll}
            onToggleSelect={queue.toggleQueueSelect} onClearSelection={() => queue.setSelectedReviewIds(new Set())}
            onSetExpanded={queue.setQueueItemExpanded} onDraftChange={setDraft}
            onRescrape={(item, override) => void handleRescrapeReview(item, override)}
            onDryRunOne={(item) => void queue.handleApproveReviewOne(item, true)}
            onLiveApproveOne={(item) => openConfirm({ kind: 'review-approve-one', item })}
            onDismissOne={(item) => openConfirm({ kind: 'review-dismiss-one', item })}
            onRestoreOne={(item) => void queue.handleRestoreReviewOne(item)}
          />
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
