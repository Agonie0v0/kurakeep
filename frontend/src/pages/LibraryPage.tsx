import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight, Clapperboard, Download, Search, X } from 'lucide-react';
import { HistoryDetailDrawer, MediaCover } from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import { Button, Chip, EmptyState, PageHeader, Segmented, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import { actionLabel, formatBytes, formatShortTime, isTruthyFlag, safeParseJsonArray } from '../lib/format';
import type { HistoryItem, LibraryCountItem, NavPage } from '../types/api';

export interface LibraryPageProps {
  initialActor?: string;
  initialQuery?: string;
  /** 存在时自动拉取该条入库记录并打开详情抽屉 */
  focusHistoryId?: number;
  /** 可选：用于空态里的「前往待整理」按钮 */
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type ViewMode = 'poster' | 'backdrop' | 'table';
type MediaFilter = '' | 'jav' | 'cn';
type SuffixFilter = '' | 'C' | 'U';
type QualityFilter = '' | '4K' | '1080p' | '720p' | 'SD';

const QUALITY_OPTIONS = [
  ['', '全部画质'],
  ['4K', '4K'],
  ['1080p', '1080p'],
  ['720p', '720p'],
  ['SD', 'SD'],
] as const;

function embyStatusBadge(status?: string) {
  if (!status) return null;
  if (status === 'synced') return <span className="badge b-ok">Emby 已同步</span>;
  if (status === 'missing') return <span className="badge b-danger">Emby 未匹配</span>;
  if (status === 'pending') return <span className="badge b-warn">Emby 待同步</span>;
  return <span className="badge">{status}</span>;
}

function linkStatusBadge(status?: string) {
  if (status === 'missing') return <span className="badge b-danger">死链</span>;
  if (status === 'ok') return <span className="badge b-ok">链接正常</span>;
  return null;
}

const PAGE_SIZE = 24;
const VIEW_OPTIONS = [
  { value: 'poster', label: '海报墙' },
  { value: 'backdrop', label: '剧照' },
  { value: 'table', label: '表格' },
] as const;
const MEDIA_OPTIONS = [
  { value: '', label: '全部' },
  { value: 'jav', label: '日区' },
  { value: 'cn', label: '国产' },
] as const;
const SUFFIX_OPTIONS = [
  { value: '', label: '全部后缀' },
  { value: 'C', label: '中字' },
  { value: 'U', label: '无码' },
] as const;
const ACTION_OPTIONS = [
  ['ingested', '仅入库成功'], ['', '全部动作（含干跑）'], ['review', '待确认'],
  ['skipped', '已跳过'], ['dismissed', '已忽略'], ['error', '异常'],
] as const;

function typeBadge(mediaType: string) {
  return mediaType === 'jav'
    ? <span className="badge b-jav">日区</span>
    : <span className="badge b-cn">国产</span>;
}

function SkeletonGrid({ view }: { view: Exclude<ViewMode, 'table'> }) {
  const poster = view === 'poster';
  return (
    <div className={poster ? 'poster-grid' : 'backdrop-grid'} data-testid="library-loading">
      {Array.from({ length: poster ? 8 : 6 }, (_, i) => (
        <div key={i} className="card">
          <Skeleton style={{ width: '100%', aspectRatio: poster ? '2 / 3' : '16 / 9', borderRadius: 0 }} />
          <div className="card-body">
            <Skeleton style={{ width: '88%', height: '0.875rem' }} />
            <Skeleton style={{ width: '56%', height: '0.75rem', marginTop: '0.25rem' }} />
          </div>
        </div>
      ))}
    </div>
  );
}

export function LibraryPage({ initialActor = '', initialQuery = '', focusHistoryId, onNavigate }: LibraryPageProps) {
  const toast = useToast();
  const [view, setView] = useState<ViewMode>('poster');
  const [mediaType, setMediaType] = useState<MediaFilter>('');
  const [suffix, setSuffix] = useState<SuffixFilter>('');
  const [quality, setQuality] = useState<QualityFilter>('');
  const [linkStatus, setLinkStatus] = useState<string>('');
  const [embyStatus, setEmbyStatus] = useState<string>('');
  const [suspectOnly, setSuspectOnly] = useState(false);
  const [action, setAction] = useState<string>('ingested');
  const [actor, setActor] = useState(initialActor);
  const [queryInput, setQueryInput] = useState(initialQuery);
  const [appliedQuery, setAppliedQuery] = useState(initialQuery);
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [actors, setActors] = useState<LibraryCountItem[]>([]);
  const [qualityCounts, setQualityCounts] = useState<Record<string, number>>({});
  const [ingestedTotal, setIngestedTotal] = useState<number | null>(null);
  const [drawerItem, setDrawerItem] = useState<HistoryItem | null>(null);
  const [coverBusts, setCoverBusts] = useState<Record<number, number>>({});
  const reqSeq = useRef(0);

  // 概览点击演员 Top / 全局搜索跳转时，props 变化同步筛选并回到第 1 页
  useEffect(() => {
    setActor(initialActor);
    setQueryInput(initialQuery);
    setAppliedQuery(initialQuery);
    setPage(1);
  }, [initialActor, initialQuery]);

  // 搜索防抖
  useEffect(() => {
    const trimmed = queryInput.trim();
    if (trimmed === appliedQuery) return;
    const timer = window.setTimeout(() => { setPage(1); setAppliedQuery(trimmed); }, 280);
    return () => window.clearTimeout(timer);
  }, [queryInput, appliedQuery]);

  const loadSummary = useCallback(async () => {
    try {
      const res = await api.getLibrarySummary();
      setActors(Array.isArray(res.actors) ? res.actors : []);
      setQualityCounts(res.quality_counts ?? {});
      setIngestedTotal(res.totals?.total_ingested ?? null);
    } catch {
      // 演员胶囊与总数只是辅助信息，失败不阻塞列表
    }
  }, []);

  const loadItems = useCallback(async () => {
    const seq = ++reqSeq.current;
    setLoading(true);
    try {
      const res = await api.queryHistory({
        page,
        page_size: PAGE_SIZE,
        media_type: mediaType,
        action,
        q: appliedQuery,
        only_live: action === 'ingested',
        actor,
        suffix,
        quality: quality || undefined,
        link_status: linkStatus || undefined,
        emby_status: embyStatus || undefined,
        suspect_only: suspectOnly || undefined,
      });
      if (seq !== reqSeq.current) return;
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      if (seq !== reqSeq.current) return;
      toast.error('查询影视媒体库失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (seq === reqSeq.current) setLoading(false);
    }
  }, [page, mediaType, action, appliedQuery, actor, suffix, quality, linkStatus, embyStatus, suspectOnly, toast]);

  useEffect(() => { void loadSummary(); }, [loadSummary]);
  useEffect(() => { void loadItems(); }, [loadItems]);

  // 深链：按 id 找到那条记录并打开抽屉（后端无单条接口，按页扫描历史）
  useEffect(() => {
    if (!focusHistoryId) return;
    let cancelled = false;
    void (async () => {
      try {
        for (let p = 1; p <= 10; p += 1) {
          const res = await api.queryHistory({ page: p, page_size: 500 });
          if (cancelled) return;
          const hit = (res.items ?? []).find((it) => it.id === focusHistoryId);
          if (hit) { setDrawerItem(hit); return; }
          if (p * 500 >= (res.total ?? 0)) break;
        }
        if (!cancelled) toast.info('未找到该条记录', `#${focusHistoryId} 可能已被清理`);
      } catch (err) {
        if (!cancelled) toast.error('加载记录详情失败', err instanceof Error ? err.message : undefined);
      }
    })();
    return () => { cancelled = true; };
  }, [focusHistoryId, toast]);

  const handleItemUpdated = useCallback((updated: HistoryItem) => {
    setCoverBusts((prev) => ({ ...prev, [updated.id]: Date.now() }));
    setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
    setDrawerItem((prev) => (prev?.id === updated.id ? updated : prev));
  }, []);

  const closeDrawer = useCallback(() => setDrawerItem(null), []);

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const hasFilters = Boolean(
    mediaType ||
      suffix ||
      quality ||
      linkStatus ||
      embyStatus ||
      suspectOnly ||
      actor ||
      appliedQuery ||
      action !== 'ingested',
  );
  const resetFilters = () => {
    setMediaType('');
    setSuffix('');
    setQuality('');
    setLinkStatus('');
    setEmbyStatus('');
    setSuspectOnly(false);
    setActor('');
    setAction('ingested');
    setQueryInput('');
    setAppliedQuery('');
    setPage(1);
  };

  const actorChips = useMemo(() => {
    if (actor && !actors.some((a) => a.name === actor)) return [{ name: actor, count: 0 }, ...actors];
    return actors;
  }, [actors, actor]);

  const exportHref = (format: 'csv' | 'json') => {
    const sp = new URLSearchParams();
    if (mediaType) sp.set('media_type', mediaType);
    if (action) sp.set('action', action);
    if (appliedQuery) sp.set('q', appliedQuery);
    if (actor) sp.set('actor', actor);
    if (suffix) sp.set('suffix', suffix);
    if (quality) sp.set('quality', quality);
    if (linkStatus) sp.set('link_status', linkStatus);
    if (embyStatus) sp.set('emby_status', embyStatus);
    if (suspectOnly) sp.set('suspect_only', 'true');
    if (action === 'ingested') sp.set('only_live', 'true');
    const extra = sp.toString();
    return `${api.exportHistoryUrl(format)}${extra ? `&${extra}` : ''}`;
  };

  const metaText = ingestedTotal !== null && action === 'ingested' && hasFilters && total !== ingestedTotal
    ? `${total} / ${ingestedTotal} 部`
    : `${total} 部`;

  const chips = (item: HistoryItem) => {
    const extra = item.action !== 'ingested' ? actionLabel(item.action) : isTruthyFlag(item.dry_run) ? '干跑' : '';
    return { extra, actors: safeParseJsonArray<string>(item.jav_actors) };
  };

  const renderPoster = (item: HistoryItem) => {
    const { extra, actors: names } = chips(item);
    const title = item.jav_title || item.original_name;
    const sizeText = item.file_size ? formatBytes(item.file_size) : '';
    return (
      <button key={item.id} type="button" className="card" onClick={() => setDrawerItem(item)} title={title}>
        <MediaCover item={item} variant="poster" bust={coverBusts[item.id]} codeSize="1.0625rem">
          <div className="art-top">
            <span className="chip-on-art">{item.jav_provider || (item.media_type === 'jav' ? '日区' : '国产')}</span>
            {item.quality_tier || item.jav_suffix || extra ? (
              <span className="chip-on-art">{item.quality_tier || extra || item.jav_suffix}</span>
            ) : null}
          </div>
        </MediaCover>
        <div className="card-body">
          <div className="card-title">{title}</div>
          <div className="t-meta trunc">
            {[names.join('、'), sizeText, formatShortTime(item.ts).slice(0, 5)].filter(Boolean).join(' · ')}
          </div>
          {item.link_status === 'missing' || item.suspect_reason || item.emby_status ? (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.25rem', marginTop: '0.25rem' }}>
              {item.emby_status ? embyStatusBadge(item.emby_status) : null}
              {item.link_status === 'missing' ? <span className="badge b-danger">死链</span> : null}
              {item.suspect_reason ? <span className="badge b-warn">疑似假片</span> : null}
            </div>
          ) : null}
        </div>
      </button>
    );
  };

  const renderBackdrop = (item: HistoryItem) => {
    const { extra, actors: names } = chips(item);
    const title = item.jav_title || item.original_name;
    const sizeText = item.file_size ? formatBytes(item.file_size) : '';
    return (
      <button key={item.id} type="button" className="card" onClick={() => setDrawerItem(item)} title={title}>
        <MediaCover item={item} variant="backdrop" bust={coverBusts[item.id]} codeSize="1.25rem">
          <div className="art-top">
            <span className="chip-on-art">
              {item.media_type === 'jav' ? '日区' : '国产'}{item.jav_provider ? ` · ${item.jav_provider}` : ''}
            </span>
            {item.quality_tier || item.jav_suffix || extra ? (
              <span className="chip-on-art">{item.quality_tier || extra || item.jav_suffix}</span>
            ) : null}
          </div>
        </MediaCover>
        <div className="card-body">
          <div className="card-title">{title}</div>
          <div className="t-meta trunc">
            {[names.join('、'), sizeText, formatShortTime(item.ts)].filter(Boolean).join(' · ')}
          </div>
          {item.link_status === 'missing' || item.suspect_reason || item.emby_status ? (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.25rem', marginTop: '0.25rem' }}>
              {item.emby_status ? embyStatusBadge(item.emby_status) : null}
              {item.link_status === 'missing' ? <span className="badge b-danger">死链</span> : null}
              {item.suspect_reason ? <span className="badge b-warn">疑似假片</span> : null}
            </div>
          ) : null}
        </div>
      </button>
    );
  };

  const renderTable = () => (
    <div style={{ overflowX: 'auto' }} data-testid="library-table">
      <table className="tbl">
        <thead>
          <tr>
            <th>番号 / 标题</th><th>类型</th><th>画质 / 体积</th><th>状态与同步</th>
            <th>主演</th><th>目标目录</th><th>时间</th>
          </tr>
        </thead>
        <tbody>
          {items.map((item) => {
            const names = safeParseJsonArray<string>(item.jav_actors);
            const { extra } = chips(item);
            return (
              <tr
                key={item.id}
                style={{ cursor: 'pointer' }}
                tabIndex={0}
                onClick={() => setDrawerItem(item)}
                onKeyDown={(e) => { if (e.key === 'Enter') setDrawerItem(item); }}
              >
                <td>
                  <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center', minWidth: 0 }}>
                    {item.jav_number ? <span className="badge mono">{item.jav_number}{item.jav_suffix}</span> : null}
                    <span className="t-item trunc" style={{ maxWidth: '22rem' }}>{item.jav_title || item.original_name}</span>
                    {extra ? <span className="badge b-warn">{extra}</span> : null}
                  </div>
                </td>
                <td>{typeBadge(String(item.media_type))}</td>
                <td className="mono tnum" style={{ whiteSpace: 'nowrap' }}>
                  <div style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem' }}>
                    {item.quality_tier ? <span className="badge b-accent">{item.quality_tier}</span> : null}
                    <span className="t-meta">{item.file_size ? formatBytes(item.file_size) : '—'}</span>
                  </div>
                </td>
                <td>
                  <div style={{ display: 'flex', gap: '0.375rem', flexWrap: 'wrap' }}>
                    {embyStatusBadge(item.emby_status)}
                    {linkStatusBadge(item.link_status)}
                    {item.suspect_reason ? (
                      <span className="badge b-warn" title={item.suspect_reason}>疑似假片</span>
                    ) : null}
                    {!item.emby_status && !item.link_status && !item.suspect_reason ? (
                      <span className="t-meta">—</span>
                    ) : null}
                  </div>
                </td>
                <td className="t-meta">{names.join('、') || '—'}</td>
                <td className="mono t-meta trunc" style={{ maxWidth: '18rem' }} title={item.target_dir}>{item.target_dir || item.message || '—'}</td>
                <td className="mono t-meta tnum" style={{ whiteSpace: 'nowrap' }}>{formatShortTime(item.ts)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );

  let body;
  if (loading && items.length === 0) {
    body = view === 'table'
      ? (
        <div className="panel-body" data-testid="library-loading">
          {[0, 1, 2, 3, 4].map((i) => <Skeleton key={i} style={{ width: '100%', height: '2.25rem' }} />)}
        </div>
      )
      : <SkeletonGrid view={view} />;
  } else if (items.length === 0) {
    body = hasFilters ? (
      <EmptyState
        icon={<Clapperboard size={20} />}
        title="没有符合筛选条件的影片"
        description="换个关键词，或放宽类型、后缀、演员等筛选再试试。"
        actions={<Button size="sm" onClick={resetFilters}>重置筛选</Button>}
      />
    ) : (
      <EmptyState
        icon={<Clapperboard size={20} />}
        title="媒体库还是空的"
        description="这里只展示已成功整理入库的影片。先到「待整理」预览并确认入库，或在概览里触发一次整理，入库后会自动出现在这里。"
        actions={onNavigate ? (
          <>
            <Button size="sm" variant="primary" onClick={() => onNavigate('inbox', 'browse')}>前往待整理</Button>
            <Button size="sm" onClick={() => onNavigate('overview')}>回到概览</Button>
          </>
        ) : undefined}
      />
    );
  } else if (view === 'poster') {
    body = <div className="poster-grid" data-testid="library-poster-grid">{items.map(renderPoster)}</div>;
  } else if (view === 'backdrop') {
    body = <div className="backdrop-grid" data-testid="library-backdrop-grid">{items.map(renderBackdrop)}</div>;
  } else {
    body = renderTable();
  }

  return (
    <>
      <PageHeader
        title="影视媒体库"
        meta={metaText}
        actions={(
          <>
            <div style={{ position: 'relative', display: 'inline-flex', alignItems: 'center' }}>
              <Search size={14} aria-hidden="true" style={{ position: 'absolute', left: '0.625rem', color: 'var(--muted)', pointerEvents: 'none' }} />
              <input
                className="input"
                style={{ width: '15rem', paddingLeft: '2rem', paddingRight: queryInput ? '2rem' : undefined }}
                placeholder="搜索番号、片名、演员"
                aria-label="搜索影视媒体库"
                value={queryInput}
                onChange={(e) => setQueryInput(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') { setPage(1); setAppliedQuery(queryInput.trim()); } }}
              />
              {queryInput ? (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost btn-icon"
                  aria-label="清空搜索"
                  style={{ position: 'absolute', right: '0.125rem' }}
                  onClick={() => { setQueryInput(''); setAppliedQuery(''); setPage(1); }}
                >
                  <X size={13} aria-hidden="true" />
                </button>
              ) : null}
            </div>
            <a className="btn" href={exportHref('csv')} download="kurakeep-library.csv"><Download size={14} aria-hidden="true" />导出 CSV</a>
            <a className="btn" href={exportHref('json')} download="kurakeep-library.json"><Download size={14} aria-hidden="true" />导出 JSON</a>
          </>
        )}
      />

      <section className="panel">
        <div className="toolbar">
          <div className="filters">
            <Segmented<ViewMode> ariaLabel="视图模式" value={view} options={VIEW_OPTIONS} onChange={setView} />
            <Segmented<MediaFilter> ariaLabel="媒体类型" value={mediaType} options={MEDIA_OPTIONS} onChange={(v) => { setMediaType(v); setPage(1); }} />
            <Segmented<SuffixFilter> ariaLabel="后缀" value={suffix} options={SUFFIX_OPTIONS} onChange={(v) => { setSuffix(v); setPage(1); }} />
            <select
              className="input"
              aria-label="按画质筛选"
              value={quality}
              onChange={(e) => { setQuality(e.target.value as QualityFilter); setPage(1); }}
            >
              {QUALITY_OPTIONS.map(([val, label]) => {
                const cnt = val ? qualityCounts[val] : undefined;
                return (
                  <option key={val || 'all'} value={val}>
                    {cnt ? `${label} (${cnt})` : label}
                  </option>
                );
              })}
            </select>
            <Chip
              active={suspectOnly}
              onClick={() => { setSuspectOnly((v) => !v); setPage(1); }}
            >
              疑似假片
            </Chip>
            <Chip
              active={linkStatus === 'missing'}
              onClick={() => { setLinkStatus((v) => (v === 'missing' ? '' : 'missing')); setPage(1); }}
            >
              仅死链
            </Chip>
            <Chip
              active={embyStatus === 'missing' || embyStatus === 'pending'}
              onClick={() => { setEmbyStatus((v) => (v ? '' : 'pending')); setPage(1); }}
            >
              Emby 待同步
            </Chip>
          </div>
          <select
            className="input"
            aria-label="动作类型"
            value={action}
            onChange={(e) => { setAction(e.target.value); setPage(1); }}
          >
            {ACTION_OPTIONS.map(([val, label]) => <option key={val || 'all'} value={val}>{label}</option>)}
          </select>
        </div>

        {actorChips.length > 0 ? (
          <div className="actors">
            <span className="t-label" style={{ marginRight: '0.25rem' }}>演员</span>
            <Chip active={actor === ''} onClick={() => { setActor(''); setPage(1); }}>全部</Chip>
            {actorChips.map((a) => (
              <Chip
                key={a.name}
                active={actor === a.name}
                onClick={() => { setActor(actor === a.name ? '' : a.name); setPage(1); }}
              >
                {a.name}{a.count > 0 ? ` ${a.count}` : ''}
              </Chip>
            ))}
          </div>
        ) : null}

        <div style={{ borderTop: '1px solid var(--line-soft)' }}>{body}</div>

        {total > 0 ? (
          <div className="toolbar" style={{ borderTop: '1px solid var(--line-soft)' }} data-testid="library-pagination">
            <span className="t-meta tnum">共 {total} 条 · 第 {page} / {totalPages} 页</span>
            <div className="row-act">
              <Button size="sm" disabled={page <= 1 || loading} onClick={() => setPage((p) => Math.max(1, p - 1))}>
                <ChevronLeft size={14} aria-hidden="true" />上一页
              </Button>
              <Button size="sm" disabled={page >= totalPages || loading} onClick={() => setPage((p) => Math.min(totalPages, p + 1))}>
                下一页<ChevronRight size={14} aria-hidden="true" />
              </Button>
            </div>
          </div>
        ) : null}
      </section>

      <HistoryDetailDrawer item={drawerItem} onClose={closeDrawer} onItemUpdated={handleItemUpdated} />
    </>
  );
}
