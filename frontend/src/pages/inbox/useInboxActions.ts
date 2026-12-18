import { useCallback, useRef, useState } from 'react';
import { useToast } from '../../components/Toast';
import { api } from '../../lib/api';
import { toInboxTargetItem } from '../../lib/format';
import type { InboxEntry, InboxTargetItem, ReviewItem } from '../../types/api';

interface UseInboxActionsOptions {
  invalidateInbox: () => void;
  removeOrganized: (sourceIds: Set<string>) => void;
  syncReviewsAndCount: () => Promise<void>;
  mergePreparedReviews: (revMap: Map<string, ReviewItem>) => void;
  removeDismissedSelection: (keys: Set<string>) => void;
}

export function useInboxActions({
  invalidateInbox,
  removeOrganized,
  syncReviewsAndCount,
  mergePreparedReviews,
  removeDismissedSelection,
}: UseInboxActionsOptions) {
  const toast = useToast();
  const previewIds = useRef(new Map<string, number>());
  const [entryBusyMap, setEntryBusyMap] = useState<Record<string, string>>({});
  const [browseBatchBusy, setBrowseBatchBusy] = useState<
    'prepare' | 'dry' | 'live' | 'dismiss' | null
  >(null);

  const setEntryBusy = useCallback((key: string, action?: string) => {
    setEntryBusyMap((prev) => {
      const next = { ...prev };
      if (action) next[key] = action;
      else delete next[key];
      return next;
    });
  }, []);

  const handlePrepareEntries = async (
    entries: InboxEntry[],
    isBatch: boolean,
    scrape = true,
  ) => {
    if (entries.length === 0) return;
    if (isBatch) setBrowseBatchBusy('prepare');
    else setEntryBusy(entries[0]!.source_key, 'prepare');

    try {
      const res = await api.prepareInbox(entries.map(toInboxTargetItem), scrape);
      const revMap = new Map<string, ReviewItem>();
      for (const rev of res.items ?? []) revMap.set(rev.source_key, rev);
      if (revMap.size > 0) mergePreparedReviews(revMap);

      if (res.failed > 0) {
        toast.warning(
          `${scrape ? '在线预览' : '本地预览'}完成：成功 ${res.prepared}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        const firstPreview = res.items?.[0]?.preview_target_dir;
        toast.success(
          entries.length === 1
            ? scrape
              ? '已完成在线预览'
              : '已完成本地预览'
            : `已完成 ${res.prepared} 项${scrape ? '在线预览' : '本地预览'}`,
          entries.length === 1 ? firstPreview || entries[0]!.source_name : undefined,
        );
      }
      await syncReviewsAndCount();
    } catch (err) {
      toast.error(
        scrape ? '在线预览失败' : '本地预览失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (isBatch) setBrowseBatchBusy(null);
      else setEntryBusy(entries[0]!.source_key);
    }
  };

  const executeOrganizeTargets = async (
    targets: InboxTargetItem[],
    dryRun: boolean,
    singleSourceKey?: string,
    scrape = true,
  ) => {
    if (targets.length === 0) return;
    if (singleSourceKey) setEntryBusy(singleSourceKey, dryRun ? 'dry' : 'live');
    else setBrowseBatchBusy(dryRun ? 'dry' : 'live');

    try {
      const items = dryRun ? targets : targets.map((target) => ({
        ...target,
        plan_id: target.plan_id ?? previewIds.current.get(target.source_id),
      }));
      const res = await api.organizeInbox(items, dryRun, scrape);
      if (dryRun) {
        for (const [source, id] of Object.entries(res.plan_ids ?? {})) {
          previewIds.current.set(source, id);
        }
      } else if (res.approved === targets.length) {
        for (const target of targets) previewIds.current.delete(target.source_id);
      }
      if (res.failed > 0) {
        toast.warning(
          `${dryRun ? '模拟整理' : '入库'}完成：成功 ${res.approved}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        const firstTarget = res.records?.[0]?.target_dir;
        toast.success(
          dryRun ? `已完成 ${res.approved} 项模拟整理` : `已入库 ${res.approved} 项`,
          targets.length === 1 ? firstTarget || targets[0]!.source_name : undefined,
        );
      }
      if (!dryRun && res.approved > 0) {
        const approvedIds =
          Array.isArray(res.approved_source_ids) && res.approved_source_ids.length > 0
            ? new Set(res.approved_source_ids)
            : res.approved === targets.length
              ? new Set(targets.map((target) => target.source_id))
              : null;
        if (approvedIds) removeOrganized(approvedIds);
        else invalidateInbox();
      }
      await syncReviewsAndCount();
    } catch (err) {
      toast.error(
        dryRun ? '模拟整理失败' : '入库失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (singleSourceKey) setEntryBusy(singleSourceKey);
      else setBrowseBatchBusy(null);
    }
  };

  const handleDismissEntries = async (entries: InboxEntry[], isBatch: boolean) => {
    if (entries.length === 0) return;
    if (isBatch) setBrowseBatchBusy('dismiss');
    else setEntryBusy(entries[0]!.source_key, 'dismiss');

    try {
      const res = await api.dismissInbox(entries.map(toInboxTargetItem));
      removeDismissedSelection(new Set(entries.map((e) => e.source_key)));
      toast.info(
        `已忽略 ${res.dismissed} 项`,
        entries.length === 1 ? entries[0]!.source_name : undefined,
      );
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (isBatch) setBrowseBatchBusy(null);
      else setEntryBusy(entries[0]!.source_key);
    }
  };

  const handleRestoreFromBrowse = async (entry: InboxEntry) => {
    if (!entry.review_id) {
      await handlePrepareEntries([entry], false);
      return;
    }
    setEntryBusy(entry.source_key, 'restore');
    try {
      await api.restoreReview(entry.review_id);
      toast.success('已恢复为待确认', entry.source_name);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setEntryBusy(entry.source_key);
    }
  };

  return {
    entryBusyMap,
    browseBatchBusy,
    browseBusyGlobal: browseBatchBusy !== null || Object.keys(entryBusyMap).length > 0,
    setEntryBusy,
    handlePrepareEntries,
    executeOrganizeTargets,
    handleDismissEntries,
    handleRestoreFromBrowse,
  };
}
