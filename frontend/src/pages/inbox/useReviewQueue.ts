import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useToast } from '../../components/Toast';
import { api } from '../../lib/api';
import { normalizeReviewItem } from '../../lib/format';
import type { BgTaskSnapshot, ReviewItem } from '../../types/api';
import type { QueueStatusFilter, TypeFilter } from './types';

export function useReviewQueue(
  publishPendingCount: (count: number) => void,
  syncReviewsAndCount: () => Promise<void>,
  typeFilter: TypeFilter = 'all',
) {
  const toast = useToast();
  const [queueItems, setQueueItems] = useState<ReviewItem[]>([]);
  const [queueStatus, setQueueStatus] = useState<QueueStatusFilter>('pending');
  const [queueQuery, setQueueQuery] = useState('');
  const [queueLoading, setQueueLoading] = useState(false);
  const [queueScanning, setQueueScanning] = useState(false);
  const [selectedReviewIds, setSelectedReviewIds] = useState<Set<number>>(new Set());
  const [queueExpanded, setQueueExpanded] = useState<Record<number, boolean>>({});
  const [reviewBusyMap, setReviewBusyMap] = useState<Record<number, string>>({});
  const [queueBatchBusy, setQueueBatchBusy] = useState<'dry' | 'live' | null>(null);
  const [batchAssignBusy, setBatchAssignBusy] = useState(false);
  const queueSelectAllRef = useRef<HTMLInputElement | null>(null);
  const queueStatusRef = useRef<QueueStatusFilter>(queueStatus);
  queueStatusRef.current = queueStatus;
  const loadSeqRef = useRef(0);
  const scanningRef = useRef(false);

  const setReviewBusy = useCallback((id: number, action?: string) => {
    setReviewBusyMap((prev) => {
      const next = { ...prev };
      if (action) next[id] = action;
      else delete next[id];
      return next;
    });
  }, []);

  const updateQueueItem = useCallback((updated: ReviewItem) => {
    setQueueItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
  }, []);

  const loadQueue = useCallback(
    async (targetStatus = queueStatus) => {
      const seq = ++loadSeqRef.current;
      setQueueLoading(true);
      try {
        const res = await api.listReview(targetStatus);
        if (seq !== loadSeqRef.current) return;
        const list = Array.isArray(res.items) ? res.items : [];
        setQueueItems(list);
        setSelectedReviewIds(new Set());
        if (targetStatus === 'pending') publishPendingCount(list.length);
        else void syncReviewsAndCount();
      } catch (err) {
        if (seq !== loadSeqRef.current) return;
        toast.error('加载待确认队列失败', err instanceof Error ? err.message : undefined);
      } finally {
        if (seq === loadSeqRef.current) {
          setQueueLoading(false);
        }
      }
    },
    [queueStatus, publishPendingCount, syncReviewsAndCount, toast],
  );

  const handleScanAllReview = async () => {
    if (scanningRef.current || queueLoading) return;
    scanningRef.current = true;
    const seq = ++loadSeqRef.current;
    setQueueScanning(true);
    try {
      const res = await api.scanReview();
      if (seq !== loadSeqRef.current) return;
      setQueueStatus('pending');
      const list = Array.isArray(res.items) ? res.items : [];
      setQueueItems(list);
      publishPendingCount(list.length);
      setSelectedReviewIds(new Set());
      const scannedCount = res.scanned ?? list.length;
      const prunedCount = res.pruned ?? 0;
      toast.success(
        '扫描完成',
        prunedCount > 0
          ? `新增或更新 ${scannedCount} 项，已自动清理 ${prunedCount} 条云盘已删记录`
          : `新增或更新 ${scannedCount} 项`,
      );
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      toast.error('扫描失败', err instanceof Error ? err.message : undefined);
    } finally {
      scanningRef.current = false;
      setQueueScanning(false);
    }
  };

  const handleApproveReviewOne = async (item: ReviewItem, dryRun: boolean) => {
    setReviewBusy(item.id, dryRun ? 'dry' : 'live');
    try {
      const res = await api.approveReview(item.id, dryRun, item.plan_id);
      toast.success(
        dryRun ? '模拟整理完成' : '已确认入库',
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
      toast.error('入库失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const handleDismissReviewOne = async (item: ReviewItem) => {
    setReviewBusy(item.id, 'dismiss');
    try {
      await api.dismissReview(item.id);
      toast.info('已忽略该项目', item.source_name);
      if (queueStatus === 'pending') setQueueItems((prev) => prev.filter((it) => it.id !== item.id));
      else await loadQueue(queueStatus);
      setSelectedReviewIds((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const handleRestoreReviewOne = async (item: ReviewItem) => {
    setReviewBusy(item.id, 'restore');
    try {
      await api.restoreReview(item.id);
      toast.success('已恢复待确认状态', item.source_name);
      await loadQueue(queueStatus);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const planVersions = () => Object.fromEntries(queueItems.map((item) => [item.id, item.plan_id]));

  const handleBatchApproveReview = async (
    ids: number[],
    dryRun: boolean,
    versions = planVersions(),
    onTaskStarted?: (snap: BgTaskSnapshot) => void,
  ): Promise<BgTaskSnapshot | null> => {
    if (ids.length === 0) return null;
    setQueueBatchBusy(dryRun ? 'dry' : 'live');
    try {
      const snap = await api.startApproveReviewBatch(ids, dryRun, versions);
      onTaskStarted?.(snap);
      toast.info(
        dryRun ? '已在后台启动批量模拟整理' : '已在后台启动批量入库',
        `共 ${ids.length} 条，可随时切换页面或在进度条点击停止`,
      );
      return snap;
    } catch (err) {
      toast.error(
        dryRun ? '启动批量模拟整理失败' : '启动批量入库失败',
        err instanceof Error ? err.message : undefined,
      );
      return null;
    } finally {
      setQueueBatchBusy(null);
    }
  };

  const applyBatchApproveFinished = useCallback(
    async (snap: BgTaskSnapshot) => {
      const isDryRun = Boolean(snap.meta?.dry_run);
      const actionLabel = isDryRun ? '批量模拟整理' : '批量入库';
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      if (snap.status === 'cancelled') {
        toast.warning(
          `${actionLabel}已停止：成功 ${snap.succeeded}，失败 ${snap.failed}`,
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
            ? `已完成 ${snap.succeeded} 条模拟整理`
            : `已入库 ${snap.succeeded} 条`,
          snap.message || undefined,
        );
      }
      await loadQueue(queueStatusRef.current);
      await syncReviewsAndCount();
    },
    [loadQueue, syncReviewsAndCount, toast],
  );

  const handleBatchAssignCategory = async (
    ids: number[],
    categoryId: string,
    onTaskStarted?: (snap: BgTaskSnapshot) => void,
  ): Promise<BgTaskSnapshot | null> => {
    const trimmedCategory = categoryId.trim();
    if (ids.length === 0 || !trimmedCategory) return null;
    setBatchAssignBusy(true);
    try {
      const snap = await api.startBatchAssignReview(ids, trimmedCategory);
      onTaskStarted?.(snap);
      toast.info(
        '已在后台批量设置分类并生成计划',
        `共 ${ids.length} 条，完成后将自动刷新列表`,
      );
      return snap;
    } catch (err) {
      toast.error(
        '启动批量设置分类失败',
        err instanceof Error ? err.message : undefined,
      );
      return null;
    } finally {
      setBatchAssignBusy(false);
    }
  };

  const handleBatchReplanReview = async (
    ids: number[],
    onTaskStarted?: (snap: BgTaskSnapshot) => void,
  ): Promise<BgTaskSnapshot | null> => {
    if (ids.length === 0) return null;
    setBatchAssignBusy(true);
    try {
      const snap = await api.startBatchReplanReview(ids);
      onTaskStarted?.(snap);
      toast.info(
        '已在后台按最新规则重算计划',
        `共 ${ids.length} 条，完成后将自动刷新列表`,
      );
      return snap;
    } catch (err) {
      toast.error(
        '启动重算计划失败',
        err instanceof Error ? err.message : undefined,
      );
      return null;
    } finally {
      setBatchAssignBusy(false);
    }
  };

  const applyBatchAssignFinished = useCallback(
    async (snap: BgTaskSnapshot) => {
      const isReplan = snap.meta?.mode === 'replan';
      const label = isReplan ? '重算计划' : '批量设置分类';
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      const parts = [`成功 ${snap.succeeded}`];
      if (snap.skipped > 0) parts.push(`跳过 ${snap.skipped}`);
      if (snap.failed > 0) parts.push(`失败 ${snap.failed}`);
      const summary = parts.join('，');
      if (snap.status === 'cancelled') {
        toast.warning(`${label}已停止：${summary}`, snap.message || errDetail);
      } else if (snap.status === 'failed') {
        toast.error(`${label}失败`, snap.message || errDetail);
      } else if (snap.failed > 0) {
        toast.warning(`${label}完成：${summary}`, errDetail);
      } else {
        toast.success(`${label}完成：${summary}`, snap.message || undefined);
      }
      await loadQueue(queueStatusRef.current);
      await syncReviewsAndCount();
    },
    [loadQueue, syncReviewsAndCount, toast],
  );

  const filteredQueueItems = useMemo(() => {
    const q = queueQuery.trim().toLowerCase();
    return queueItems.filter((it) => {
      const norm = normalizeReviewItem(it);
      if (typeFilter === 'unclassified') {
        if (norm.effectiveType !== '') return false;
      } else if (typeFilter !== 'all' && norm.effectiveType !== typeFilter) {
        return false;
      }
      if (!q) return true;
      return (
        it.source_name.toLowerCase().includes(q) ||
        it.source_dir.toLowerCase().includes(q) ||
        norm.effectiveNumber.toLowerCase().includes(q) ||
        (norm.movie?.title ?? '').toLowerCase().includes(q) ||
        (it.preview_target_dir ?? '').toLowerCase().includes(q)
      );
    });
  }, [queueItems, queueQuery, typeFilter]);

  const selectableQueueIds = useMemo(
    () => filteredQueueItems.filter((it) => it.status === 'pending').map((it) => it.id),
    [filteredQueueItems],
  );

  const readyQueueIds = useMemo(
    () =>
      filteredQueueItems
        .filter(
          (it) =>
            it.status === 'pending' &&
            it.plan_status !== 'draft' &&
            (it.plan_id ?? 0) > 0 &&
            normalizeReviewItem(it).previewFiles.length > 0,
        )
        .map((it) => it.id),
    [filteredQueueItems],
  );

  const readyQueueIdSet = useMemo(() => new Set(readyQueueIds), [readyQueueIds]);

  const draftQueueCount = useMemo(
    () =>
      filteredQueueItems.filter(
        (it) => it.status === 'pending' && !readyQueueIdSet.has(it.id),
      ).length,
    [filteredQueueItems, readyQueueIdSet],
  );

  useEffect(() => {
    setSelectedReviewIds((prev) => {
      if (prev.size === 0) return prev;
      const allowed = new Set(selectableQueueIds);
      let changed = false;
      const next = new Set<number>();
      for (const id of prev) {
        if (allowed.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [selectableQueueIds]);

  const visibleSelectedReviewIds = useMemo(() => {
    const allowed = new Set(selectableQueueIds);
    return Array.from(selectedReviewIds).filter((id) => allowed.has(id));
  }, [selectableQueueIds, selectedReviewIds]);

  const allQueueSelected =
    selectableQueueIds.length > 0 && selectableQueueIds.every((id) => selectedReviewIds.has(id));
  const someQueueSelected =
    selectableQueueIds.some((id) => selectedReviewIds.has(id)) && !allQueueSelected;

  useEffect(() => {
    if (queueSelectAllRef.current) queueSelectAllRef.current.indeterminate = someQueueSelected;
  }, [someQueueSelected]);

  const toggleQueueSelectAll = () => {
    setSelectedReviewIds((prev) => {
      const next = new Set(prev);
      for (const id of selectableQueueIds) {
        if (allQueueSelected) next.delete(id);
        else next.add(id);
      }
      return next;
    });
  };

  const toggleQueueSelect = (id: number) => {
    setSelectedReviewIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const setQueueItemExpanded = (id: number, open: boolean) => {
    setQueueExpanded((prev) => ({ ...prev, [id]: open }));
  };

  return {
    queueItems, queueStatus, setQueueStatus, queueQuery, setQueueQuery,
    queueLoading, queueScanning, selectedReviewIds, setSelectedReviewIds,
    queueExpanded, reviewBusyMap, queueBatchBusy, batchAssignBusy,
    queueBusyGlobal:
      queueBatchBusy !== null || batchAssignBusy || Object.keys(reviewBusyMap).length > 0,
    queueSelectAllRef,
    filteredQueueItems, selectableQueueIds, readyQueueIds, readyQueueIdSet, draftQueueCount,
    visibleSelectedReviewIds, allQueueSelected,
    setReviewBusy, updateQueueItem, loadQueue, handleScanAllReview,
    handleApproveReviewOne, handleDismissReviewOne, handleRestoreReviewOne,
    handleBatchApproveReview, applyBatchApproveFinished,
    handleBatchAssignCategory, handleBatchReplanReview, applyBatchAssignFinished,
    planVersions, toggleQueueSelectAll, toggleQueueSelect, setQueueItemExpanded,
  };
}
