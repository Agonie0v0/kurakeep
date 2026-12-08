import { useCallback, useEffect, useState } from 'react';
import {
  ArrowRight, ChevronLeft, ChevronRight, Clapperboard, Clock, Download,
  History as HistoryIcon, Layers, LayoutGrid, LayoutList, RefreshCw, Search,
  Trash2, TrendingUp, Video, X,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { HistoryDetailContent, HistoryDetailDrawer } from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import { Badge, Button, EmptyState, IconChip, Skeleton } from '../components/ui';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { api, buildCnCoverUrl } from '../lib/api';
import { actionLabel, formatShortTime, isTruthyFlag, safeParseJsonArray } from '../lib/format';
import type { DashboardResponse, HistoryItem, NavPage } from '../types/api';

export interface HistoryPageProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type ViewMode = 'list' | 'gallery';

const PAGE_SIZE = 25;
const MEDIA_FILTERS = [['', '全部'], ['jav', '日区'], ['cn', '国产']] as const;
const ACTION_OPTIONS = [
  ['', '全部动作'], ['ingested', '已入库'], ['review', '待确认'],
  ['skipped', '已跳过'], ['dismissed', '已忽略'], ['error', '异常'],
] as const;

function actionBadgeVariant(action: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  if (action === 'ingested') return 'ok';
  if (action === 'error') return 'danger';
  if (action === 'review') return 'warn';
  return 'neutral';
}

function pathTail(targetDir: string | undefined, fallback: string): string {
  const raw = (targetDir || '').trim();
  if (!raw) return fallback || '—';
  const parts = raw.split(/[\\/]+/).filter(Boolean);
  if (parts.length <= 2) return raw;
  return `…/${parts.slice(-2).join('/')}`;
}

function renderItemCover(item: HistoryItem, bust?: number) {
  const isJav = item.media_type === 'jav';
  const alt = item.jav_title || item.original_name;
  const fallbackLabel = item.jav_number || (isJav ? 'JAV' : 'CN');
  if (isJav && item.jav_provider && item.jav_id) {
    return (
      <CoverThumb
        provider={item.jav_provider}
        movieId={item.jav_id}
        kind="thumb"
        alt={alt}
        fallbackLabel={fallbackLabel}
      />
    );
  }
  if (!isJav && item.cover_file) {
    const bustKey = bust ? `${item.cover_file}-${bust}` : item.cover_file;
    return <CoverThumb src={buildCnCoverUrl(item.id, bustKey)} alt={alt} fallbackLabel={fallbackLabel} />;
  }
  return <CoverThumb alt={alt} fallbackLabel={fallbackLabel} />;
}

export function HistoryPage({ onNavigate }: HistoryPageProps) {
  const toast = useToast();
  const isWideSplit = useMediaQuery('(min-width: 1280px)');
  const [dashboard, setDashboard] = useState<DashboardResponse | null>(null);
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [viewMode, setViewMode] = useState<ViewMode>('list');
  const [mediaType, setMediaType] = useState<'' | 'jav' | 'cn'>('');
  const [action, setAction] = useState('');
  const [onlyLive, setOnlyLive] = useState(false);
  const [queryInput, setQueryInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [loading, setLoading] = useState(true);
  const [selected, setSelected] = useState<HistoryItem | null>(null);
  const [drawerItem, setDrawerItem] = useState<HistoryItem | null>(null);
  const [coverBusts, setCoverBusts] = useState<Record<number, number>>({});

  const loadDashboard = useCallback(async () => {
    try {
      setDashboard(await api.getDashboard());
    } catch {
      // keep history list usable if stats fail
    }
  }, []);

  const loadHistory = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.queryHistory({
        page, page_size: PAGE_SIZE, media_type: mediaType, action, q: appliedQuery, only_live: onlyLive,
      });
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      toast.error('查询入库历史失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [page, mediaType, action, appliedQuery, onlyLive, toast]);

  useEffect(() => { void loadDashboard(); }, [loadDashboard]);
  useEffect(() => { void loadHistory(); }, [loadHistory]);
  useEffect(() => {
    const trimmed = queryInput.trim();
    if (trimmed === appliedQuery) return;
    const timer = window.setTimeout(() => { setPage(1); setAppliedQuery(trimmed); }, 280);
    return () => window.clearTimeout(timer);
  }, [queryInput, appliedQuery]);

  useEffect(() => {
    if (items.length === 0) {
      setSelected(null);
      return;
    }
    setSelected((prev) => {
      if (prev) {
        const matched = items.find((it) => it.id === prev.id);
        if (matched) return matched;
      }
      return isWideSplit ? items[0]! : null;
    });
  }, [items, isWideSplit]);

  useEffect(() => {
    if (isWideSplit && viewMode === 'list') {
      setDrawerItem(null);
    }
  }, [isWideSplit, viewMode]);

  const handleItemUpdated = useCallback((updated: HistoryItem) => {
    setCoverBusts((prev) => ({ ...prev, [updated.id]: Date.now() }));
    setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
    setSelected((prev) => (prev?.id === updated.id ? updated : prev));
    setDrawerItem((prev) => (prev?.id === updated.id ? updated : prev));
  }, []);

  const activeSelected =
    selected && items.some((it) => it.id === selected.id)
      ? items.find((it) => it.id === selected.id) ?? selected
      : items[0] ?? null;

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const hasActiveFilters = Boolean(mediaType || action || onlyLive || appliedQuery);
  const resetFilters = () => {
    setMediaType(''); setAction(''); setOnlyLive(false);
    setQueryInput(''); setAppliedQuery(''); setPage(1);
  };

  const totals = dashboard?.totals ?? {
    total_ingested: 0, jav_ingested: 0, cn_ingested: 0, pending_review: 0, deleted_junk: 0,
  };
  const series = (dashboard?.daily_14d ?? []).slice(-14);
  const maxDay = Math.max(4, ...series.map((d) => Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0)));

  const ingestedBase = Math.max(1, totals.total_ingested);
  const reviewBase = Math.max(1, totals.total_ingested + totals.pending_review);
  const junkBase = Math.max(1, totals.total_ingested + totals.deleted_junk);

  const kpiCards = [
    {
      key: 'total',
      label: '总入库',
      val: totals.total_ingested,
      icon: <Layers size={14} />,
      tone: 'brand' as const,
      meterClass: 'is-brand',
      pct: totals.total_ingested > 0 ? 100 : 0,
      clickable: false,
    },
    {
      key: 'jav',
      label: '日区 JAV',
      val: totals.jav_ingested,
      icon: <Clapperboard size={14} />,
      tone: 'coral' as const,
      meterClass: 'is-coral',
      pct: totals.jav_ingested > 0 ? Math.max(8, Math.round((totals.jav_ingested / ingestedBase) * 100)) : 0,
      clickable: false,
    },
    {
      key: 'cn',
      label: '国产洗名',
      val: totals.cn_ingested,
      icon: <Video size={14} />,
      tone: 'ok' as const,
      meterClass: 'is-ok',
      pct: totals.cn_ingested > 0 ? Math.max(8, Math.round((totals.cn_ingested / ingestedBase) * 100)) : 0,
      clickable: false,
    },
    {
      key: 'review',
      label: '待确认',
      val: totals.pending_review,
      icon: <Clock size={14} />,
      tone: 'warn' as const,
      meterClass: 'is-warn',
      pct: totals.pending_review > 0 ? Math.max(12, Math.round((totals.pending_review / reviewBase) * 100)) : 0,
      clickable: Boolean(onNavigate),
    },
    {
      key: 'junk',
      label: '清理垃圾',
      val: totals.deleted_junk,
      icon: <Trash2 size={14} />,
      tone: 'violet' as const,
      meterClass: 'is-coral',
      pct: totals.deleted_junk > 0 ? Math.max(10, Math.round((totals.deleted_junk / junkBase) * 100)) : 0,
      clickable: false,
    },
  ] as const;

  const renderListRow = (item: HistoryItem) => {
    const isJav = item.media_type === 'jav';
    const isDry = isTruthyFlag(item.dry_run);
    const keptCount = safeParseJsonArray(item.kept_files).length;
    const delCount = safeParseJsonArray(item.deleted_files).length;
    const isRowActive = isWideSplit ? activeSelected?.id === item.id : drawerItem?.id === item.id;
    return (
      <button
        key={item.id}
        type="button"
        onClick={() => {
          setSelected(item);
          if (!isWideSplit) setDrawerItem(item);
        }}
        className={`kk-list-row${isRowActive ? ' is-active' : ''}${isDry ? ' is-dim' : ''}`}
      >
        {renderItemCover(item, coverBusts[item.id])}

        <div className="kk-list-main">
          <div className="kk-bar-group">
            <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>{isJav ? '日区' : '国产'}</Badge>
            {item.jav_number ? <Badge variant="coral">{item.jav_number}</Badge> : null}
            {item.jav_suffix ? <Badge variant="neutral">{item.jav_suffix}</Badge> : null}
            <Badge variant={actionBadgeVariant(item.action)}>{actionLabel(item.action)}</Badge>
            {isDry ? <Badge variant="warn">干跑</Badge> : null}
            <strong className="kk-truncate">{item.jav_title || item.original_name}</strong>
          </div>

          <div className="kk-bar-group kk-bar-meta">
            <span className="kk-mono kk-truncate">{item.original_name}</span>
            <ArrowRight size={12} aria-hidden="true" />
            <span className="kk-mono kk-truncate">{item.target_dir || item.message || '—'}</span>
          </div>
        </div>

        <div className="kk-bar-group kk-bar-meta">
          <span className="tabular-nums">保留 {keptCount}</span>
          {delCount > 0 ? (
            <Badge variant="danger"><Trash2 size={11} aria-hidden="true" />清理 {delCount}</Badge>
          ) : null}
          <span className="tabular-nums">{formatShortTime(item.ts)}</span>
          <ChevronRight size={15} aria-hidden="true" />
        </div>
      </button>
    );
  };

  const renderPagination = (inSplit = false) => (
    <div
      className="kk-bar"
      data-testid="history-pagination"
      style={inSplit ? { padding: '10px 16px', borderTop: '1px solid var(--line-soft)', flexShrink: 0 } : { flexShrink: 0 }}
    >
      <span className="kk-bar-meta tabular-nums">共 {total} 条 · 第 {page} / {totalPages} 页</span>
      <div className="kk-bar-group">
        <Button size="xs" variant="secondary" disabled={page <= 1} onClick={() => setPage((p) => Math.max(1, p - 1))}>
          <ChevronLeft size={14} aria-hidden="true" />上一页
        </Button>
        <Button size="xs" variant="secondary" disabled={page >= totalPages} onClick={() => setPage((p) => Math.min(totalPages, p + 1))}>
          下一页<ChevronRight size={14} aria-hidden="true" />
        </Button>
      </div>
    </div>
  );

  return (
    <div className="view" data-testid="history-page">
      <section className="history-kpi-grid" data-testid="history-stat-strip" aria-label="入库统计摘要">
        {kpiCards.map((card) => {
          const inner = (
            <>
              <div className="history-kpi-head">
                <span>{card.label}</span>
                <IconChip icon={card.icon} tone={card.tone} size="sm" />
              </div>
              <strong className="history-kpi-value tabular-nums">{card.val}</strong>
              <div className="bento-meter">
                <div className={`bento-meter-fill ${card.meterClass}`} style={{ width: `${card.pct}%` }} />
              </div>
            </>
          );
          return card.clickable && onNavigate ? (
            <button
              key={card.key}
              type="button"
              className="history-kpi-card is-interactive"
              onClick={() => onNavigate('inbox')}
            >
              {inner}
            </button>
          ) : (
            <div key={card.key} className="history-kpi-card">
              {inner}
            </div>
          );
        })}

        <div className="history-kpi-card">
          <div className="history-kpi-head">
            <span>14 天走势</span>
            <IconChip icon={<TrendingUp size={14} />} tone="brand" size="sm" />
          </div>
          <div className="history-spark-bars" role="img" aria-label="近 14 天入库走势">
            {series.length > 0
              ? series.map((day) => {
                  const jav = Math.max(0, day.jav || 0);
                  const cn = Math.max(0, day.cn || 0);
                  const sum = jav + cn;
                  const heightPct = sum > 0 ? Math.max(14, Math.round((sum / maxDay) * 100)) : 0;
                  return (
                    <span
                      key={day.date}
                      className={`history-spark-bar${sum === 0 ? ' is-empty' : ''}`}
                      style={sum > 0 ? { height: `${heightPct}%` } : undefined}
                      title={`${day.date} · 日区 ${jav} · 国产 ${cn} · 待确认 ${day.review}`}
                    />
                  );
                })
              : Array.from({ length: 14 }, (_, idx) => (
                  <span key={idx} className="history-spark-bar is-empty" />
                ))}
          </div>
        </div>
      </section>

      <div className="kk-bar" data-testid="history-toolbar">
        <div className="kk-bar-group">
          <div className="kk-pill-group" role="group" aria-label="视图模式">
            <button
              type="button"
              className={`kk-pill${viewMode === 'list' ? ' active' : ''}`}
              aria-pressed={viewMode === 'list'}
              onClick={() => setViewMode('list')}
            >
              <LayoutList size={13} aria-hidden="true" />列表
            </button>
            <button
              type="button"
              className={`kk-pill${viewMode === 'gallery' ? ' active' : ''}`}
              aria-pressed={viewMode === 'gallery'}
              onClick={() => setViewMode('gallery')}
            >
              <LayoutGrid size={13} aria-hidden="true" />画廊
            </button>
          </div>

          <div className="kk-pill-group" role="group" aria-label="媒体分类筛选">
            {MEDIA_FILTERS.map(([val, label]) => (
              <button
                key={val || 'all'}
                type="button"
                className={`kk-pill${mediaType === val ? ' active' : ''}`}
                aria-pressed={mediaType === val}
                onClick={() => { setMediaType(val); setPage(1); }}
              >
                {label}
              </button>
            ))}
          </div>

          <select value={action} onChange={(e) => { setAction(e.target.value); setPage(1); }} aria-label="动作类型过滤" className="kk-select">
            {ACTION_OPTIONS.map(([val, label]) => <option key={val || 'all'} value={val}>{label}</option>)}
          </select>

          <label className="kk-check-label">
            <input type="checkbox" checked={onlyLive} onChange={(e) => { setOnlyLive(e.target.checked); setPage(1); }} />
            <span>仅正式</span>
          </label>
        </div>

        <div className="kk-bar-group">
          <div className="kk-search">
            <Search aria-hidden="true" />
            <input
              type="text"
              value={queryInput}
              onChange={(e) => setQueryInput(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') { setPage(1); setAppliedQuery(queryInput.trim()); } }}
              placeholder="搜原名、番号或目标路径..."
              aria-label="搜索入库历史"
            />
            {queryInput ? (
              <button type="button" className="icon-button" aria-label="清空搜索" onClick={() => { setQueryInput(''); if (appliedQuery) { setAppliedQuery(''); setPage(1); } }}>
                <X size={13} aria-hidden="true" />
              </button>
            ) : null}
          </div>

          <Button size="sm" variant="ghost" onClick={() => void Promise.all([loadDashboard(), loadHistory()])} disabled={loading}>
            <RefreshCw size={14} className={loading ? 'kk-spin' : undefined} aria-hidden="true" />刷新
          </Button>
          <a href={api.exportHistoryUrl('csv')} download="kurakeep-history.csv" className="secondary kk-btn-sm">
            <Download size={13} aria-hidden="true" />CSV
          </a>
          <a href={api.exportHistoryUrl('json')} download="kurakeep-history.json" className="secondary kk-btn-sm">
            <Download size={13} aria-hidden="true" />JSON
          </a>
        </div>
      </div>

      {loading && items.length === 0 ? (
        viewMode === 'gallery' ? (
          <div className="split-scroll">
            <div className="history-gallery-grid" data-testid="history-gallery-loading">
              {[0, 1, 2, 3, 4, 5].map((idx) => (
                <div key={idx} className="history-poster-card">
                  <div className="history-poster-media">
                    <Skeleton style={{ width: '100%', height: '100%' }} />
                  </div>
                  <div className="history-poster-body kk-stack">
                    <Skeleton style={{ width: '56%', height: 16 }} />
                    <Skeleton style={{ width: '82%', height: 14 }} />
                  </div>
                </div>
              ))}
            </div>
          </div>
        ) : isWideSplit ? (
          <div className="split-workbench" data-testid="history-list-loading">
            <div className="split-list">
              <div className="split-scroll">
                {[0, 1, 2, 3].map((idx) => (
                  <div key={idx} className="kk-list-row">
                    <Skeleton style={{ width: 92, height: 60 }} />
                    <div className="kk-bar-spacer kk-stack">
                      <Skeleton style={{ width: '48%', height: 18 }} />
                      <Skeleton style={{ width: '72%', height: 14 }} />
                    </div>
                    <Skeleton style={{ width: 90, height: 22 }} />
                  </div>
                ))}
              </div>
            </div>
            <aside className="split-detail" aria-label="正在加载详情">
              <div className="split-detail-body kk-stack">
                <Skeleton style={{ width: '60%', height: 22 }} />
                <Skeleton style={{ width: '100%', height: 120 }} />
                <Skeleton style={{ width: '100%', height: 84 }} />
              </div>
            </aside>
          </div>
        ) : (
          <div className="kk-list" data-testid="history-list-loading">
            {[0, 1, 2, 3].map((idx) => (
              <div key={idx} className="kk-list-row">
                <Skeleton style={{ width: 92, height: 60 }} />
                <div className="kk-bar-spacer kk-stack">
                  <Skeleton style={{ width: '48%', height: 18 }} />
                  <Skeleton style={{ width: '72%', height: 14 }} />
                </div>
                <Skeleton style={{ width: 90, height: 22 }} />
              </div>
            ))}
          </div>
        )
      ) : items.length === 0 ? (
        <EmptyState
          icon={<HistoryIcon size={20} />}
          title="暂无历史记录"
          actions={
            <>
              {hasActiveFilters ? <Button size="sm" variant="secondary" onClick={resetFilters}>重置筛选</Button> : null}
              {onNavigate ? <Button size="sm" variant="primary" onClick={() => onNavigate('inbox')}>前往待整理</Button> : null}
            </>
          }
        />
      ) : viewMode === 'gallery' ? (
        <>
          <div className="split-scroll">
            <div className="history-gallery-grid" data-testid="history-gallery">
              {items.map((item) => {
                const isJav = item.media_type === 'jav';
                const isDry = isTruthyFlag(item.dry_run);
                const title = item.jav_title || item.original_name;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => {
                      setSelected(item);
                      setDrawerItem(item);
                    }}
                    className={`history-poster-card${drawerItem?.id === item.id ? ' is-active' : ''}${isDry ? ' is-dim' : ''}`}
                  >
                    <div className="history-poster-media">
                      {renderItemCover(item, coverBusts[item.id])}
                      <Badge variant={actionBadgeVariant(item.action)} className="history-poster-badge">
                        {actionLabel(item.action)}
                      </Badge>
                    </div>

                    <div className="history-poster-body">
                      <div className="kk-bar-group">
                        <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>{isJav ? '日区' : '国产'}</Badge>
                        {item.jav_number ? <Badge variant="coral">{item.jav_number}</Badge> : null}
                        {item.jav_suffix ? <Badge variant="neutral">{item.jav_suffix}</Badge> : null}
                        {isDry ? <Badge variant="warn">干跑</Badge> : null}
                      </div>

                      <strong className="kk-truncate" title={title}>{title}</strong>

                      <div className="kk-bar">
                        <span className="kk-mono kk-truncate kk-bar-meta" title={item.target_dir || item.message || ''}>
                          {pathTail(item.target_dir, item.message)}
                        </span>
                        <span className="kk-bar-meta tabular-nums">{formatShortTime(item.ts)}</span>
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
          {renderPagination(false)}
        </>
      ) : isWideSplit ? (
        <div className="split-workbench" data-testid="history-split-workbench">
          <div className="split-list">
            <div className="split-scroll">
              <div className="kk-list" data-testid="history-list">
                {items.map(renderListRow)}
              </div>
            </div>
            {renderPagination(true)}
          </div>

          <aside className="split-detail" data-testid="history-inspector" aria-label="入库条目详情">
            {activeSelected ? (
              <>
                <header className="split-detail-head">
                  <div className="kk-bar-group" style={{ minWidth: 0, flex: '1 1 auto', flexWrap: 'nowrap' }}>
                    <span className="kk-bar-meta tabular-nums" style={{ flexShrink: 0 }}>#{activeSelected.id}</span>
                    <strong className="kk-truncate" title={activeSelected.jav_title || activeSelected.original_name}>
                      {activeSelected.jav_title || activeSelected.original_name}
                    </strong>
                  </div>
                  <div className="kk-bar-group" style={{ flexShrink: 0, flexWrap: 'nowrap' }}>
                    <Badge variant={activeSelected.media_type === 'jav' ? 'coral-solid' : 'brand-solid'}>
                      {activeSelected.media_type === 'jav' ? '日区' : '国产'}
                    </Badge>
                    <Badge variant={actionBadgeVariant(activeSelected.action)}>
                      {actionLabel(activeSelected.action)}
                    </Badge>
                  </div>
                </header>
                <div className="split-detail-body">
                  <HistoryDetailContent item={activeSelected} onItemUpdated={handleItemUpdated} inInspector />
                </div>
              </>
            ) : (
              <div className="split-detail-body">
                <EmptyState compact icon={<HistoryIcon size={18} />} title="选择左侧记录查看详情" />
              </div>
            )}
          </aside>
        </div>
      ) : (
        <>
          <div className="split-scroll">
            <div className="kk-list" data-testid="history-list">
              {items.map(renderListRow)}
            </div>
          </div>
          {renderPagination(false)}
        </>
      )}

      <HistoryDetailDrawer
        item={drawerItem}
        onClose={() => setDrawerItem(null)}
        onItemUpdated={handleItemUpdated}
      />
    </div>
  );
}
