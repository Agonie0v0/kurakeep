import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Loader2, Search, Settings2 } from 'lucide-react';
import { useToast } from '../components/Toast';
import { ArtCover, PageHeader, Panel, SectionTabs } from '../components/ui';
import { ApiError, api, buildMetaTubeImageUrl } from '../lib/api';
import type {
  LabTabId,
  MetaTubeMovieResponse,
  MovieSearchResult,
  NavPage,
} from '../types/api';
import { RulesPage } from './RulesPage';
import { SandboxTestTab } from './sandbox/SandboxTestTab';

export type ScraperLabSubRoute = LabTabId;
export type ScraperLabTab = LabTabId | 'rules';

export interface ScraperLabPageProps {
  activeTab?: LabTabId;
  subRoute?: ScraperLabSubRoute;
  initialTab?: ScraperLabTab;
  onTabChange?: (tab: LabTabId) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

function normalizeLabTab(tab?: ScraperLabTab): LabTabId {
  if (tab === 'rules') return 'words';
  return tab ?? 'search';
}

const QUICK_CODES = ['SSIS-816', 'IPZZ-526', 'JUR-107', '200GANA-2890'] as const;

const candKey = (c: Pick<MovieSearchResult, 'provider' | 'id'>) =>
  `${c.provider}::${c.id}`;

interface SearchFailure {
  /** MetaTube 未启用：引导去设置 */
  disabled: boolean;
  message: string;
}

function toFailure(err: unknown): SearchFailure {
  const message = err instanceof Error ? err.message : String(err);
  const disabled =
    message.includes('未启用') ||
    (err instanceof ApiError && err.status === 400 && /metatube/i.test(message));
  return { disabled, message };
}

/** 优先走 /api/metatube/image 代理，加载失败回退渐变占位 */
function CoverImage({
  provider,
  id,
  kind,
  code,
  variant,
  className,
  alt,
}: {
  provider?: string;
  id?: string;
  kind: 'primary' | 'thumb' | 'backdrop';
  code: string;
  variant: 'poster' | 'thumb';
  className?: string;
  alt: string;
}) {
  const url = buildMetaTubeImageUrl(provider, id, kind);
  const [failedUrl, setFailedUrl] = useState<string | null>(null);
  if (!url || failedUrl === url) {
    return (
      <ArtCover
        code={code}
        seed={`${provider ?? ''}${code}`}
        variant={variant}
        className={className}
      />
    );
  }
  return (
    <img
      src={url}
      alt={alt}
      loading="lazy"
      className={className}
      onError={() => setFailedUrl(url)}
      style={{ objectFit: 'cover', width: variant === 'poster' ? '100%' : undefined, height: variant === 'poster' ? '100%' : undefined, background: 'var(--surface-3)' }}
    />
  );
}

function Hint({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div
      style={{
        display: 'grid',
        gap: '0.5rem',
        justifyItems: 'center',
        textAlign: 'center',
        padding: '1.5rem 1rem',
      }}
    >
      <span className="t-item">{title}</span>
      {children ? <span className="t-meta">{children}</span> : null}
      {action}
    </div>
  );
}

function SearchTab({ onNavigate }: { onNavigate?: (page: NavPage, subTab?: string) => void }) {
  const toast = useToast();
  const [query, setQuery] = useState('SSIS-816');
  const [searching, setSearching] = useState(false);
  const [searched, setSearched] = useState(false);
  const [items, setItems] = useState<MovieSearchResult[]>([]);
  const [failure, setFailure] = useState<SearchFailure | null>(null);
  const [selected, setSelected] = useState<MovieSearchResult | null>(null);
  const [detail, setDetail] = useState<MetaTubeMovieResponse | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');
  const detailSeq = useRef(0);

  const loadDetail = async (cand: MovieSearchResult) => {
    const seq = ++detailSeq.current;
    setSelected(cand);
    setDetail(null);
    setDetailError('');
    setDetailLoading(true);
    try {
      const res = await api.getMetaTubeMovie(cand.provider, cand.id);
      if (seq === detailSeq.current) setDetail(res);
    } catch (err) {
      if (seq === detailSeq.current) {
        const f = toFailure(err);
        setDetailError(f.message);
        toast.error('获取影片详情失败', f.message);
      }
    } finally {
      if (seq === detailSeq.current) setDetailLoading(false);
    }
  };

  const runSearch = async (raw: string) => {
    const q = raw.trim();
    if (!q) {
      toast.warning('请输入番号或标题关键词');
      return;
    }
    setSearching(true);
    setFailure(null);
    detailSeq.current += 1;
    setSelected(null);
    setDetail(null);
    setDetailError('');
    setDetailLoading(false);
    try {
      const res = await api.searchMetaTube({ query: q });
      const list = Array.isArray(res.items) ? res.items : [];
      setItems(list);
      setSearched(true);
      if (list[0]) void loadDetail(list[0]);
    } catch (err) {
      setItems([]);
      setSearched(true);
      setFailure(toFailure(err));
    } finally {
      setSearching(false);
    }
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    void runSearch(query);
  };

  const providerCount = new Set(items.map((i) => i.provider)).size;
  const movie = detail?.movie;
  const previewPath =
    detail && (detail.preview_dir || detail.preview_file)
      ? [detail.preview_dir, detail.preview_file].filter(Boolean).join('/')
      : '';

  return (
    <div className="split-lab" data-testid="lab-search">
      <Panel
        title="MetaTube 多源直搜"
        badge={
          searched && !failure ? (
            <span className="badge b-ok">{providerCount} 源命中</span>
          ) : undefined
        }
      >
        <form onSubmit={onSubmit} style={{ display: 'flex', gap: '0.5rem' }}>
          <input
            className="input mono"
            style={{ flex: 1 }}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="番号或标题关键词"
            aria-label="番号或标题关键词"
          />
          <button type="submit" className="btn btn-primary" disabled={searching}>
            {searching ? (
              <Loader2 size={14} className="kk-spin" aria-hidden="true" />
            ) : (
              <Search size={14} aria-hidden="true" />
            )}
            搜索
          </button>
        </form>

        <div style={{ display: 'flex', gap: '0.375rem', flexWrap: 'wrap' }}>
          {QUICK_CODES.map((code) => (
            <button
              key={code}
              type="button"
              className="chip mono"
              onClick={() => {
                setQuery(code);
                void runSearch(code);
              }}
            >
              {code}
            </button>
          ))}
        </div>

        {searching ? (
          <Hint title="正在并发检索多个源…">首次检索可能需要几秒</Hint>
        ) : failure ? (
          <Hint
            title={failure.disabled ? 'MetaTube 尚未启用' : '检索失败'}
            action={
              failure.disabled ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => {
                    if (onNavigate) onNavigate('settings', 'storage');
                    else window.location.hash = '#/settings?tab=storage';
                  }}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  去设置启用 MetaTube
                </button>
              ) : (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void runSearch(query)}
                >
                  重试
                </button>
              )
            }
          >
            {failure.message}
          </Hint>
        ) : !searched ? (
          <Hint title="输入番号开始直搜">
            直接调用 MetaTube 查看各刮削源返回的候选与元数据，不会改动任何文件。
          </Hint>
        ) : items.length === 0 ? (
          <Hint title="没有找到候选">换一个番号写法（如去掉后缀 -C）或关键词再试。</Hint>
        ) : (
          <div style={{ display: 'grid', gap: '0.5rem' }} data-testid="lab-candidates">
            {items.map((x) => {
              const on = selected ? candKey(selected) === candKey(x) : false;
              return (
                <button
                  key={candKey(x)}
                  type="button"
                  className="kv"
                  aria-pressed={on}
                  onClick={() => void loadDetail(x)}
                  style={{
                    textAlign: 'left',
                    gridTemplateColumns: 'auto 1fr',
                    alignItems: 'center',
                    gap: '0.75rem',
                    outline: on ? '1.5px solid var(--accent-line)' : undefined,
                    background: on ? 'var(--accent-soft)' : undefined,
                  }}
                >
                  <CoverImage
                    provider={x.provider}
                    id={x.id}
                    kind="thumb"
                    code={x.number || x.provider}
                    variant="thumb"
                    className="thumb"
                    alt={x.title}
                  />
                  <div style={{ minWidth: 0, display: 'grid', gap: '0.125rem' }}>
                    <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center' }}>
                      <span className="badge b-accent">{x.provider}</span>
                      {x.number ? <span className="mono t-meta">{x.number}</span> : null}
                      {x.score ? <span className="mono t-meta">{x.score} 分</span> : null}
                    </div>
                    <span className="t-item trunc">{x.title}</span>
                    <span className="t-meta trunc">
                      {[(x.actors ?? []).join('、'), x.release_date]
                        .filter(Boolean)
                        .join(' · ') || '—'}
                    </span>
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </Panel>

      <Panel
        title="元数据与 Emby 命名预览"
        badge={
          selected ? (
            <span className="badge b-accent">
              {selected.provider} · {selected.id}
            </span>
          ) : undefined
        }
      >
        {!selected ? (
          <Hint title="尚未选择候选">在左侧搜索并点击一条结果，这里会显示完整元数据与目标路径。</Hint>
        ) : detailLoading ? (
          <Hint title="正在读取完整元数据…" />
        ) : detailError || !movie ? (
          <Hint
            title="读取详情失败"
            action={
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void loadDetail(selected)}
              >
                重试
              </button>
            }
          >
            {detailError}
          </Hint>
        ) : (
          <div
            data-testid="lab-detail"
            style={{
              display: 'grid',
              gridTemplateColumns: 'minmax(9rem, 14rem) minmax(0, 1fr)',
              gap: '1rem',
              alignItems: 'start',
            }}
          >
            <div
              style={{
                aspectRatio: '2 / 3',
                borderRadius: '0.625rem',
                overflow: 'hidden',
                display: 'grid',
              }}
            >
              <CoverImage
                provider={movie.provider}
                id={movie.id}
                kind="primary"
                code={movie.number}
                variant="poster"
                alt={movie.title}
              />
            </div>
            <div style={{ display: 'grid', gap: '0.75rem', minWidth: 0 }}>
              <h3 className="t-section" style={{ fontSize: '1.125rem' }}>
                {movie.title}
              </h3>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
                {(movie.actors ?? []).map((a) => (
                  <span key={a} className="badge b-jav">{a}</span>
                ))}
                {movie.maker ? <span className="badge">{movie.maker}</span> : null}
                {movie.release_date ? (
                  <span className="badge mono">{movie.release_date}</span>
                ) : null}
                {movie.runtime ? (
                  <span className="badge mono">{movie.runtime} 分钟</span>
                ) : null}
                {movie.score ? <span className="badge mono">{movie.score} 分</span> : null}
              </div>
              {movie.summary ? (
                <p style={{ margin: 0, color: 'var(--ink-2)' }}>{movie.summary}</p>
              ) : null}
              {(movie.genres ?? []).length > 0 ? (
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
                  {(movie.genres ?? []).map((g) => (
                    <span key={g} className="chip">{g}</span>
                  ))}
                </div>
              ) : null}
              <div className="kv">
                <span className="t-label">目标路径（按当前命名模板生成）</span>
                <span className="kv-v mono" data-testid="lab-preview-path">
                  {previewPath || '—'}
                </span>
              </div>
            </div>
          </div>
        )}
      </Panel>
    </div>
  );
}

export function ScraperLabPage({
  activeTab,
  subRoute,
  initialTab = 'search',
  onTabChange,
  onNavigate,
}: ScraperLabPageProps) {
  const [localTab, setLocalTab] = useState<LabTabId>(() =>
    normalizeLabTab(activeTab ?? subRoute ?? initialTab),
  );
  const currentTab: LabTabId = activeTab ?? subRoute ?? localTab;

  useEffect(() => {
    setLocalTab(normalizeLabTab(activeTab ?? subRoute ?? initialTab));
  }, [activeTab, subRoute, initialTab]);

  const handleChangeTab = (next: LabTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('lab', next);
  };

  return (
    <div className="stack" data-testid="sandbox-page">
      <PageHeader
        title="刮削实验室"
        meta="MetaTube 直搜、文件名分流沙盒、命名模板与规则回放"
      />
      <SectionTabs<LabTabId>
        id="lab"
        label="刮削实验室标签"
        active={currentTab}
        onChange={handleChangeTab}
        tabs={[
          { id: 'search', label: 'MetaTube 搜索' },
          { id: 'sandbox', label: '文件名沙盒' },
          { id: 'words', label: '模板与词表' },
          { id: 'replay', label: '规则回放' },
          { id: 'aliases', label: '别名映射' },
        ]}
      />
      {currentTab === 'search' ? <SearchTab onNavigate={onNavigate} /> : null}
      {currentTab === 'sandbox' ? <SandboxTestTab /> : null}
      {currentTab === 'words' || currentTab === 'replay' || currentTab === 'aliases' ? (
        <RulesPage
          subRoute={currentTab}
          embedded
          onNavigate={onNavigate}
        />
      ) : null}
    </div>
  );
}

export default ScraperLabPage;
