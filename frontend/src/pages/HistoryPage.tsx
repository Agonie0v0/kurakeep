import { useCallback, useEffect, useState } from 'react';
import {
  ArrowRight,
  ChevronLeft,
  ChevronRight,
  Download,
  History as HistoryIcon,
  RefreshCw,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { HistoryDetailDrawer } from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import { Badge, Button, EmptyState, Skeleton } from '../components/ui';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatShortTime,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem, NavPage } from '../types/api';

export interface HistoryPageProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

const PAGE_SIZE = 25;

function actionBadgeVariant(action: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  if (action === 'ingested') return 'ok';
  if (action === 'error') return 'danger';
  if (action === 'review') return 'warn';
  return 'neutral';
}

export function HistoryPage({ onNavigate }: HistoryPageProps) {
  const toast = useToast();
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [mediaType, setMediaType] = useState<'' | 'jav' | 'cn'>('');
  const [action, setAction] = useState('');
  const [onlyLive, setOnlyLive] = useState(false);
  const [queryInput, setQueryInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [loading, setLoading] = useState(true);
  const [selected, setSelected] = useState<HistoryItem | null>(null);

  const loadHistory = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.queryHistory({
        page,
        page_size: PAGE_SIZE,
        media_type: mediaType,
        action,
        q: appliedQuery,
        only_live: onlyLive,
      });
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      toast.error('查询入库历史失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [page, mediaType, action, appliedQuery, onlyLive, toast]);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory]);

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const hasActiveFilters = Boolean(mediaType || action || onlyLive || appliedQuery);

  const applySearch = () => {
    setPage(1);
    setAppliedQuery(queryInput.trim());
  };

  const resetFilters = () => {
    setMediaType('');
    setAction('');
    setOnlyLive(false);
    setQueryInput('');
    setAppliedQuery('');
    setPage(1);
  };

  return (
    <div className="view">
      <header className="kk-page-head">
        <div>
          <h1 className="kk-page-title">入库历史审计</h1>
          <p className="kk-page-sub">
            按媒体分类、动作、干跑/正式状态检索全量历史记录，点击条目查看文件详情与管理国产封面
          </p>
        </div>

        <div className="kk-page-actions">
          <a
            href={api.exportHistoryUrl('csv')}
            download="kurakeep-history.csv"
            className="secondary kk-btn-sm"
          >
            <Download size={14} aria-hidden="true" />
            导出 CSV
          </a>
          <a
            href={api.exportHistoryUrl('json')}
            download="kurakeep-history.json"
            className="secondary kk-btn-sm"
          >
            <Download size={14} aria-hidden="true" />
            导出 JSON
          </a>
        </div>
      </header>

      {/* 工具栏 */}
      <div className="kk-toolbar">
        <div className="kk-toolbar-group">
          <div className="kk-pill-group" role="group" aria-label="媒体分类筛选">
            {(
              [
                ['', '全部'],
                ['jav', '日区'],
                ['cn', '国产'],
              ] as const
            ).map(([val, label]) => (
              <button
                key={val || 'all'}
                type="button"
                className={`kk-pill${mediaType === val ? ' active' : ''}`}
                aria-pressed={mediaType === val}
                onClick={() => {
                  setMediaType(val);
                  setPage(1);
                }}
              >
                {label}
              </button>
            ))}
          </div>

          <select
            value={action}
            onChange={(e) => {
              setAction(e.target.value);
              setPage(1);
            }}
            aria-label="动作类型过滤"
            className="kk-select"
          >
            <option value="">全部动作</option>
            <option value="ingested">已入库</option>
            <option value="review">待确认</option>
            <option value="skipped">已跳过</option>
            <option value="dismissed">已忽略</option>
            <option value="error">异常</option>
          </select>

          <label className="kk-check-label">
            <input
              type="checkbox"
              checked={onlyLive}
              onChange={(e) => {
                setOnlyLive(e.target.checked);
                setPage(1);
              }}
            />
            <span>仅正式入库</span>
          </label>
        </div>

        <div className="kk-toolbar-group">
          <div className="kk-search" style={{ flex: '1 1 240px' }}>
            <Search aria-hidden="true" />
            <input
              type="text"
              value={queryInput}
              onChange={(e) => setQueryInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') applySearch();
              }}
              placeholder="搜原名、番号或目标路径..."
              aria-label="搜索入库历史"
            />
            {queryInput ? (
              <button
                type="button"
                className="icon-button"
                style={{ width: 22, height: 22 }}
                aria-label="清空搜索"
                onClick={() => {
                  setQueryInput('');
                  if (appliedQuery) {
                    setAppliedQuery('');
                    setPage(1);
                  }
                }}
              >
                <X size={13} aria-hidden="true" />
              </button>
            ) : null}
          </div>

          <Button size="sm" variant="secondary" onClick={applySearch}>
            搜索
          </Button>

          <Button
            size="sm"
            variant="ghost"
            onClick={() => void loadHistory()}
            disabled={loading}
            aria-label="刷新列表"
            title="刷新列表"
          >
            <RefreshCw
              size={14}
              className={loading ? 'kk-spin' : undefined}
              aria-hidden="true"
            />
            刷新
          </Button>
        </div>
      </div>

      {/* 历史列表 */}
      {loading && items.length === 0 ? (
        <div className="history-list">
          {[0, 1, 2, 3, 4].map((idx) => (
            <div key={idx} className="history-row">
              <Skeleton style={{ width: 96, height: 64 }} />
              <div style={{ display: 'grid', gap: 8 }}>
                <Skeleton style={{ width: '48%', height: 18 }} />
                <Skeleton style={{ width: '72%', height: 14 }} />
              </div>
              <Skeleton style={{ width: 90, height: 22 }} />
            </div>
          ))}
        </div>
      ) : items.length === 0 ? (
        <EmptyState
          icon={<HistoryIcon size={20} />}
          title="暂无符合条件的入库记录"
          description="尝试放宽筛选条件，或在「待整理工作台」完成一次干跑或正式整理后再回来查阅。"
          actions={
            <>
              {hasActiveFilters ? (
                <Button size="sm" variant="secondary" onClick={resetFilters}>
                  重置全部筛选
                </Button>
              ) : null}
              {onNavigate ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onNavigate('inbox')}
                >
                  前往待整理
                </Button>
              ) : null}
            </>
          }
        />
      ) : (
        <>
          <div className="history-list">
            {items.map((item) => {
              const isJav = item.media_type === 'jav';
              const isDry = isTruthyFlag(item.dry_run);
              const keptCount = safeParseJsonArray(item.kept_files).length;
              const delCount = safeParseJsonArray(item.deleted_files).length;

              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setSelected(item)}
                  className="history-row"
                  style={{ width: '100%', textAlign: 'left' }}
                >
                  {isJav && item.jav_provider && item.jav_id ? (
                    <CoverThumb
                      provider={item.jav_provider}
                      movieId={item.jav_id}
                      kind="thumb"
                    />
                  ) : !isJav && item.cover_file ? (
                    <CoverThumb
                      src={buildCnCoverUrl(item.id, item.cover_file)}
                      alt={item.jav_title || item.original_name}
                    />
                  ) : (
                    <CoverThumb alt={item.jav_title || item.original_name} />
                  )}

                  <div className="history-row-main">
                    <div className="kk-toolbar-group" style={{ gap: 6 }}>
                      <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                        {isJav ? '日区' : '国产'}
                      </Badge>
                      {item.jav_number ? (
                        <Badge variant="coral">{item.jav_number}</Badge>
                      ) : null}
                      {item.jav_suffix ? (
                        <Badge variant="neutral">{item.jav_suffix}</Badge>
                      ) : null}
                      <Badge variant={actionBadgeVariant(item.action)}>
                        {actionLabel(item.action)}
                      </Badge>
                      {isDry ? <Badge variant="warn">干跑</Badge> : null}
                      <span
                        className="kk-truncate"
                        style={{
                          fontSize: 13.5,
                          fontWeight: 600,
                          color: 'var(--ink)',
                          maxWidth: 460,
                        }}
                      >
                        {item.jav_title || item.original_name}
                      </span>
                    </div>

                    <div className="history-row-meta">
                      <span className="kk-mono kk-truncate" style={{ maxWidth: 260 }}>
                        {item.original_name}
                      </span>
                      <ArrowRight size={12} aria-hidden="true" />
                      <span
                        className="kk-mono kk-truncate"
                        style={{ color: 'var(--accent)', maxWidth: 380 }}
                      >
                        {item.target_dir || item.message || '—'}
                      </span>
                    </div>
                  </div>

                  <div className="history-row-actions">
                    <span className="tabular-nums muted" style={{ fontSize: 11.5 }}>
                      保留 {keptCount}
                    </span>
                    {delCount > 0 ? (
                      <Badge variant="danger">
                        <Trash2 size={11} aria-hidden="true" />
                        清理 {delCount}
                      </Badge>
                    ) : null}
                    <span className="tabular-nums muted" style={{ fontSize: 12 }}>
                      {formatShortTime(item.ts)}
                    </span>
                    <ChevronRight size={15} className="muted" aria-hidden="true" />
                  </div>
                </button>
              );
            })}
          </div>

          <div className="history-pagination">
            <span className="tabular-nums muted" style={{ fontSize: 12 }}>
              共 {total} 条记录 · 第 {page} / {totalPages} 页
            </span>
            <div className="kk-toolbar-group" style={{ gap: 6 }}>
              <Button
                size="xs"
                variant="secondary"
                disabled={page <= 1}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                <ChevronLeft size={14} aria-hidden="true" />
                上一页
              </Button>
              <Button
                size="xs"
                variant="secondary"
                disabled={page >= totalPages}
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
              >
                下一页
                <ChevronRight size={14} aria-hidden="true" />
              </Button>
            </div>
          </div>
        </>
      )}

      <HistoryDetailDrawer
        item={selected}
        onClose={() => setSelected(null)}
        onItemUpdated={(updated) => {
          setSelected(updated);
          setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
        }}
      />
    </div>
  );
}
