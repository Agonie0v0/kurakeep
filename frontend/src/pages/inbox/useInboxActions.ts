import { useCallback, useRef, useState } from 'react';
import { useToast } from '../../components/Toast';
import { api } from '../../lib/api';
import { toInboxTargetItem } from '../../lib/format';
import type { BgTaskSnapshot, InboxEntry, InboxTargetItem, ReviewItem, TargetDirMode } from '../../types/api';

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
    targetOverride?: { target_dir?: string; target_dir_mode?: TargetDirMode },
  ) => {
    if (entries.length === 0) return;
    if (isBatch) setBrowseBatchBusy('prepare');
    else setEntryBusy(entries[0]!.source_key, 'prepare');

    try {
      const cleanTargetDir = (targetOverride?.target_dir ?? '').trim();
      const targetItems = entries.map((entry) => {
        const base = toInboxTargetItem(entry);
        if (!cleanTargetDir) return base;
        return {
          ...base,
          target_dir: cleanTargetDir,
          target_dir_mode: targetOverride?.target_dir_mode ?? 'direct',
        };
      });
      const res = await api.prepareInbox(targetItems, scrape);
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
    onTaskStarted?: (snap: BgTaskSnapshot) => void,
  ): Promise<BgTaskSnapshot | null> => {
    if (targets.length === 0) return null;
    if (singleSourceKey) setEntryBusy(singleSourceKey, dryRun ? 'dry' : 'live');
    else setBrowseBatchBusy(dryRun ? 'dry' : 'live');

    try {
      const items = dryRun ? targets : targets.map((target) => ({
        ...target,
        plan_id: target.plan_id ?? previewIds.current.get(target.source_id),
      }));
      const snap = await api.startOrganizeInbox(items, dryRun, scrape);
      onTaskStarted?.(snap);
      toast.info(
        dryRun ? '已在后台启动模拟整理' : '已在后台启动整理入库',
        `共 ${targets.length} 项，可随时切换页面或在进度条点击停止`,
      );
      return snap;
    } catch (err) {
      toast.error(
        dryRun ? '启动模拟整理失败' : '启动入库失败',
        err instanceof Error ? err.message : undefined,
      );
      return null;
    } finally {
      if (singleSourceKey) setEntryBusy(singleSourceKey);
      else setBrowseBatchBusy(null);
    }
  };

  const applyOrganizeFinished = useCallback(
    async (snap: BgTaskSnapshot) => {
      const meta = snap.meta ?? {};
      const isDryRun = Boolean(meta.dry_run);
      const rawPlanIds = meta.plan_ids;
      if (rawPlanIds && typeof rawPlanIds === 'object' && !Array.isArray(rawPlanIds)) {
        for (const [source, id] of Object.entries(rawPlanIds as Record<string, unknown>)) {
          const numId = Number(id);
          if (Number.isFinite(numId) && numId > 0) {
            previewIds.current.set(source, numId);
          }
        }
      }

      if (!isDryRun && snap.succeeded > 0) {
        const rawApproved = meta.approved_source_ids;
        const approvedIds = Array.isArray(rawApproved)
          ? rawApproved.map((v) => String(v)).filter(Boolean)
          : [];
        if (approvedIds.length > 0) {
          for (const sid of approvedIds) previewIds.current.delete(sid);
          removeOrganized(new Set(approvedIds));
        } else {
          previewIds.current.clear();
          invalidateInbox();
        }
      }

      const actionLabel = isDryRun ? '模拟整理' : '整理入库';
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      if (snap.status === 'cancelled') {
        toast.warning(
          `${actionLabel}已停止：已完成 ${snap.succeeded}，失败 ${snap.failed}`,
          snap.message || errDetail,
        );
      } else if (snap.status === 'failed') {
        toast.error(`${actionLabel}失败`, snap.message || errDetail);
      } else if (snap.failed > 0) {
        toast.warning(
          `${actionLabel}完成：成功 ${snap.succeeded}，失败 ${snap.failed}`,
          errDetail,
        );
      } else {
        toast.success(
          isDryRun
            ? `已完成 ${snap.succeeded} 项模拟整理`
            : `已入库 ${snap.succeeded} 项`,
          snap.message || undefined,
        );
      }
      await syncReviewsAndCount();
    },
    [invalidateInbox, removeOrganized, syncReviewsAndCount, toast],
  );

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
    applyOrganizeFinished,
    handleDismissEntries,
    handleRestoreFromBrowse,
  };
}
