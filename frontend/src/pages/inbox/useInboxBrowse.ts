import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useToast } from '../../components/Toast';
import { api } from '../../lib/api';
import { normalizeReviewItem } from '../../lib/format';
import type { InboxEntry, InboxResponse, ReviewItem } from '../../types/api';
import type { ChildCacheEntry, RouteFilter, TypeFilter } from './types';
import { useInboxActions } from './useInboxActions';

export function useInboxBrowse(
  syncReviewsAndCount: () => Promise<void>,
  typeFilter: TypeFilter = 'all',
) {
  const toast = useToast();
  const [inboxData, setInboxData] = useState<InboxResponse | null>(null);
  const [browseLoading, setBrowseLoading] = useState(false);
  const [browseError, setBrowseError] = useState('');
  const [inboxRefreshing, setInboxRefreshing] = useState(false);
  const [routeFilter, setRouteFilter] = useState<RouteFilter>('all');
  const [browseQuery, setBrowseQuery] = useState('');
  const [showDismissed, setShowDismissed] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());
  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});
  const [childrenCache, setChildrenCache] = useState<Record<string, ChildCacheEntry>>({});
  const [expandedPreviews, setExpandedPreviews] = useState<Record<string, boolean>>({});
  const browseSelectAllRef = useRef<HTMLInputElement | null>(null);
  const fetchSeqRef = useRef(0);
  const readingRef = useRef(false);
  const childrenPending = useRef(new Set<string>());

  const resetChildren = useCallback(() => {
    childrenPending.current.clear();
    setExpandedDirs({});
    setChildrenCache({});
  }, []);

  // 整理可能只部分成功。旧目录失效后由用户决定何时再次读取。
  const invalidateInbox = useCallback(() => {
    fetchSeqRef.current += 1;
    readingRef.current = false;
    setInboxData(null);
    setBrowseLoading(false);
    setInboxRefreshing(false);
    setBrowseError('');
    setSelectedKeys(new Set());
    setExpandedPreviews({});
    resetChildren();
  }, [resetChildren]);

  const loadCachedInbox = useCallback(async () => {
    if (readingRef.current) return;
    const seq = ++fetchSeqRef.current;
    try {
      const res = await api.listInbox({ cacheOnly: true });
      if (seq !== fetchSeqRef.current) return;
      if (res.cached || res.refreshed_at > 0) {
        setInboxData(res);
        setBrowseError('');
        setSelectedKeys((prev) => {
          if (prev.size === 0) return prev;
          const valid = new Set(res.items.map((it) => it.source_key));
          return new Set(Array.from(prev).filter((k) => valid.has(k)));
        });
      }
    } catch {
      /* 静默忽略缓存读取失败，用户仍可手动点击读取收件箱 */
    }
  }, []);

  const fetchInbox = useCallback(
    async (isManualRefresh: boolean) => {
      if (readingRef.current) return;
      readingRef.current = true;
      const seq = ++fetchSeqRef.current;
      setBrowseError('');
      resetChildren();
      if (isManualRefresh) setInboxRefreshing(true);
      else setBrowseLoading(true);
      try {
        const res = await api.listInbox({ refresh: true });
        if (seq !== fetchSeqRef.current) return;
        setInboxData(res);
        setSelectedKeys((prev) => {
          if (prev.size === 0) return prev;
          const valid = new Set(res.items.map((it) => it.source_key));
          return new Set(Array.from(prev).filter((k) => valid.has(k)));
        });
      } catch (err) {
        if (seq !== fetchSeqRef.current) return;
        const message = err instanceof Error ? err.message : '读取收件箱失败';
        setBrowseError(message);
        if (isManualRefresh) toast.error('刷新收件箱失败', message);
      } finally {
        if (seq === fetchSeqRef.current) {
          readingRef.current = false;
          setBrowseLoading(false);
          setInboxRefreshing(false);
        }
      }
    },
    [toast, resetChildren],
  );

  const syncInboxWithReviews = useCallback((byKey: Map<string, ReviewItem>) => {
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
          return { ...item, review_id: matched.id, review_status: matched.status, review: matched };
        }),
      };
    });
  }, []);

  const applyReviewUpdateToInbox = useCallback((updated: ReviewItem) => {
    setInboxData((prev) => {
      if (!prev) return prev;
      return {
        ...prev,
        items: prev.items.map((it) =>
          it.review_id === updated.id || it.source_key === updated.source_key
            ? { ...it, review_id: updated.id, review_status: updated.status, review: updated }
            : it,
        ),
      };
    });
  }, []);

  const mergePreparedReviews = useCallback((revMap: Map<string, ReviewItem>) => {
    setInboxData((prev) => {
      if (!prev) return prev;
      return {
        ...prev,
        items: prev.items.map((it) => {
          const updated = revMap.get(it.source_key);
          return updated
            ? { ...it, review_id: updated.id, review_status: updated.status, review: updated }
            : it;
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
  }, []);

  const removeDismissedSelection = useCallback((keys: Set<string>) => {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      keys.forEach((k) => next.delete(k));
      return next;
    });
    setExpandedPreviews((prev) => {
      const next = { ...prev };
      keys.forEach((k) => {
        delete next[k];
      });
      return next;
    });
  }, []);

  const removeOrganized = useCallback((sourceIds: Set<string>) => {
    setInboxData((prev) => {
      if (!prev) return prev;
      const removed = new Map<string, number>();
      const items = prev.items.filter((item) => {
        if (!sourceIds.has(item.source_id)) return true;
        removed.set(item.inbox_ref, (removed.get(item.inbox_ref) ?? 0) + 1);
        return false;
      });
      const inboxes = prev.inboxes.map((box) => ({
        ...box,
        count: Math.max(0, box.count - (removed.get(box.ref) ?? 0)),
      }));
      return { ...prev, items, inboxes };
    });
  }, []);

  const actions = useInboxActions({
    invalidateInbox,
    removeOrganized,
    syncReviewsAndCount,
    mergePreparedReviews,
    removeDismissedSelection,
  });

  const allInboxItems = inboxData?.items ?? [];
  const dismissedBrowseCount = useMemo(
    () => allInboxItems.filter((it) => it.review_status === 'dismissed').length,
    [allInboxItems],
  );

  const routeSummary = useMemo(() => {
    const counts: Record<RouteFilter, number> = { all: 0 };
    const errors: Record<RouteFilter, boolean> = { all: false };
    for (const box of inboxData?.inboxes ?? []) {
      counts.all = (counts.all ?? 0) + box.count;
      const route = (box.route || '').trim().toLowerCase();
      if (route) {
        counts[route] = (counts[route] ?? 0) + box.count;
        if (box.error) errors[route] = true;
      }
      if (box.error) errors.all = true;
    }
    return { counts, errors };
  }, [inboxData]);

  const filteredBrowseItems = useMemo(() => {
    const q = browseQuery.trim().toLowerCase();
    return allInboxItems.filter((item) => {
      if (!showDismissed && item.review_status === 'dismissed') return false;
      if (routeFilter !== 'all' && item.route_hint !== routeFilter) return false;
      const norm = item.review ? normalizeReviewItem(item.review) : null;
      const type = norm ? norm.effectiveType : (item.guess_type || '').trim().toLowerCase();
      if (typeFilter === 'unclassified') {
        if (type !== '') return false;
      } else if (typeFilter !== 'all') {
        if (type !== typeFilter) return false;
      }
      if (!q) return true;
      return (
        item.source_name.toLowerCase().includes(q) ||
        item.guess_number.toLowerCase().includes(q) ||
        item.guess_clean_title.toLowerCase().includes(q) ||
        (norm?.effectiveNumber ?? '').toLowerCase().includes(q) ||
        (norm?.movie?.title ?? '').toLowerCase().includes(q)
      );
    });
  }, [allInboxItems, showDismissed, routeFilter, typeFilter, browseQuery]);

  useEffect(() => {
    setSelectedKeys((prev) => {
      if (prev.size === 0) return prev;
      const visible = new Set(filteredBrowseItems.map((it) => it.source_key));
      let changed = false;
      const next = new Set<string>();
      for (const k of prev) {
        if (visible.has(k)) next.add(k);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [filteredBrowseItems]);

  const selectedBrowseEntries = useMemo(
    () => filteredBrowseItems.filter((it) => selectedKeys.has(it.source_key)),
    [filteredBrowseItems, selectedKeys],
  );

  const allBrowseSelected =
    filteredBrowseItems.length > 0 &&
    filteredBrowseItems.every((it) => selectedKeys.has(it.source_key));
  const someBrowseSelected =
    filteredBrowseItems.some((it) => selectedKeys.has(it.source_key)) && !allBrowseSelected;

  useEffect(() => {
    if (browseSelectAllRef.current) browseSelectAllRef.current.indeterminate = someBrowseSelected;
  }, [someBrowseSelected]);

  const toggleBrowseSelectAll = () => {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      for (const it of filteredBrowseItems) {
        if (allBrowseSelected) next.delete(it.source_key);
        else next.add(it.source_key);
      }
      return next;
    });
  };

  const toggleBrowseSelect = (sourceKey: string) => {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(sourceKey)) next.delete(sourceKey);
      else next.add(sourceKey);
      return next;
    });
  };

  const togglePreviewExpand = (sourceKey: string) => {
    setExpandedPreviews((prev) => ({ ...prev, [sourceKey]: !prev[sourceKey] }));
  };

  const loadFolderChildren = async (dirId: string, force = false) => {
    const existing = childrenCache[dirId];
    if (readingRef.current || childrenPending.current.has(dirId)) return;
    if (!force && existing && !existing.error) return;
    const seq = fetchSeqRef.current;
    childrenPending.current.add(dirId);
    setChildrenCache((prev) => ({ ...prev, [dirId]: { loading: true, items: existing?.items ?? [], error: '' } }));
    try {
      const res = await api.listInboxChildren(dirId, force);
      if (seq !== fetchSeqRef.current) return;
      setChildrenCache((prev) => ({
        ...prev,
        [dirId]: { loading: false, items: Array.isArray(res.items) ? res.items : [], error: '' },
      }));
    } catch (err) {
      if (seq !== fetchSeqRef.current) return;
      setChildrenCache((prev) => ({
        ...prev,
        [dirId]: { loading: false, items: [], error: err instanceof Error ? err.message : '读取子目录失败' },
      }));
    } finally {
      if (seq === fetchSeqRef.current) childrenPending.current.delete(dirId);
    }
  };

  const toggleDirExpand = (entry: InboxEntry) => {
    if (!entry.is_dir || readingRef.current) return;
    const willExpand = !expandedDirs[entry.source_id];
    setExpandedDirs((prev) => ({ ...prev, [entry.source_id]: willExpand }));
    if (willExpand && !childrenCache[entry.source_id]) void loadFolderChildren(entry.source_id);
  };

  return {
    inboxData, allInboxItems, browseLoading, inboxRefreshing, browseError, invalidateInbox, removeOrganized,
    routeFilter, setRouteFilter, browseQuery, setBrowseQuery,
    showDismissed, setShowDismissed, selectedKeys, setSelectedKeys,
    expandedDirs, childrenCache, expandedPreviews, browseSelectAllRef,
    dismissedBrowseCount, routeSummary, filteredBrowseItems,
    selectedBrowseEntries, allBrowseSelected, loadCachedInbox, fetchInbox,
    syncInboxWithReviews, applyReviewUpdateToInbox, toggleBrowseSelectAll,
    toggleBrowseSelect, togglePreviewExpand, loadFolderChildren, toggleDirExpand,
    ...actions,
  };
}
