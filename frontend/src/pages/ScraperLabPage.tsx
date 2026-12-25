import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Copy, Globe, Link2, Loader2, Search, Settings2, Sparkles } from 'lucide-react';
import { OpticVeil } from '../components/OpticVeil';
import { useToast } from '../components/Toast';
import {
  ArtCover,
  Cluster,
  InlineRow,
  Panel,
  Segmented,
  Stack,
} from '../components/ui';
import { ApiError, api, resolveScrapeImageUrl } from '../lib/api';
import { safeExternalHref } from '../lib/url';
import type {
  FieldTrace,
  Movie,
  NavPage,
  ProviderTrace,
  ScraperMovieResponse,
  ScraperProviderItem,
  SearchCandidate,
} from '../types/api';
import '../styles/stitch-media-sandbox.css';

const QUICK_CODES = ['SSIS-816', 'IPZZ-526', 'JUR-107', '200GANA-2890'] as const;

const candKey = (c: Pick<SearchCandidate, 'provider' | 'id'>) =>
  `${c.provider}::${c.id}`;

interface SearchFailure {
  disabled: boolean;
  message: string;
}

function toFailure(err: unknown): SearchFailure {
  const message = err instanceof Error ? err.message : String(err);
  const disabled =
    message.includes('未启用') ||
    (err instanceof ApiError && err.status === 400 && /刮削引擎|scraper/i.test(message));
  return { disabled, message };
}

/** 优先走 /api/scraper/image（或 TPDB）代理，加载失败回退渐变占位，并应用隐私遮罩保护 */
function CoverImage({
  provider,
  id,
  imageUrl,
  kind,
  code,
  variant,
  className,
  alt,
}: {
  provider?: string;
  id?: string;
  imageUrl?: string;
  kind: 'primary' | 'thumb' | 'backdrop' | 'poster' | 'cover' | 'fanart';
  code: string;
  variant: 'poster' | 'thumb';
  className?: string;
  alt: string;
}) {
  const url = resolveScrapeImageUrl({
    provider,
    movieId: id,
    imageUrl,
    kind,
  });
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
    <OpticVeil
      mini={variant === 'thumb'}
      className={['prism-scraper-cover', className].filter(Boolean).join(' ')}
    >
      <img
        src={url}
        alt={alt}
        loading="lazy"
        className="art-img"
        onError={() => setFailedUrl(url)}
      />
    </OpticVeil>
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
    <Stack gap="2" className="u-justify-items-center u-center-text u-p-4">
      <span className="t-item">{title}</span>
      {children ? <span className="t-meta">{children}</span> : null}
      {action}
    </Stack>
  );
}

function FieldTracesBlock({ traces }: { traces: FieldTrace[] }) {
  if (traces.length === 0) return null;
  return (
    <details className="setup-fold">
      <summary>字段来源溯源（{traces.length} 个字段）</summary>
      <div className="stack-sm u-mt-2" data-testid="lab-field-traces">
        {traces.map((tr) => (
          <div key={tr.field} className="kv u-gap-1">
            <InlineRow justify="between" gap="2" wrap>
              <InlineRow gap="2">
                <span className="mono t-item">{tr.field}</span>
                <span className="badge b-accent">{tr.provider || '—'}</span>
                {tr.locked ? <span className="badge b-warn">已锁定</span> : null}
              </InlineRow>
              {tr.reason ? <span className="t-meta">{tr.reason}</span> : null}
            </InlineRow>
            {tr.original_value ? (
              <span className="t-meta u-break-word">原值：{tr.original_value}</span>
            ) : null}
            {tr.translated_value ? (
              <span className="t-meta u-break-word">译文：{tr.translated_value}</span>
            ) : null}
            {tr.candidates && tr.candidates.length > 1 ? (
              <span className="t-meta mono u-break-word">
                候选源：{tr.candidates.map((c) => `${c.provider}(${c.value.slice(0, 28)})`).join(' · ')}
              </span>
            ) : null}
          </div>
        ))}
      </div>
    </details>
  );
}

export interface ScraperSearchLabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  embedded?: boolean;
}

export function ScraperSearchLab({
  onNavigate,
  embedded = false,
}: ScraperSearchLabProps) {
  const toast = useToast();
  const [searchMode, setSearchMode] = useState<'query' | 'url'>('query');
  const [query, setQuery] = useState('');
  const [providerFilter, setProviderFilter] = useState('');
  const [noCache, setNoCache] = useState(false);
  const [availableProviders, setAvailableProviders] = useState<ScraperProviderItem[]>([]);

  const [searching, setSearching] = useState(false);
  const [searched, setSearched] = useState(false);
  const [items, setItems] = useState<SearchCandidate[]>([]);
  const [searchTraces, setSearchTraces] = useState<ProviderTrace[]>([]);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [failure, setFailure] = useState<SearchFailure | null>(null);
  const [selected, setSelected] = useState<SearchCandidate | null>(null);
  const [detail, setDetail] = useState<ScraperMovieResponse | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');
  const detailSeq = useRef(0);

  useEffect(() => {
    let active = true;
    void api.listScraperProviders().then((res) => {
      if (active && Array.isArray(res.providers)) {
        setAvailableProviders(res.providers.filter((p) => p.enabled));
      }
    }).catch(() => {});
    return () => { active = false; };
  }, []);

  const loadDetail = async (cand: SearchCandidate) => {
    const seq = ++detailSeq.current;
    setSelected(cand);
    setDetail(null);
    setDetailError('');
    setDetailLoading(true);
    try {
      const res = await api.getScraperMovie(cand.provider, cand.id, noCache);
      if (seq === detailSeq.current) {
        setDetail(res);
        setWarnings(res.movie.warnings ?? []);
      }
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

  const runSearch = async (raw: string, explicitMode?: 'query' | 'url') => {
    const q = raw.trim();
    if (!q) {
      toast.warning(searchMode === 'url' ? '请输入详情页 URL' : '请输入编号、片名或 URL');
      return;
    }
    const effectiveMode = explicitMode ?? (/^https?:\/\//i.test(q) ? 'url' : searchMode);
    if (effectiveMode !== searchMode) setSearchMode(effectiveMode);

    setSearching(true);
    setFailure(null);
    detailSeq.current += 1;
    setSelected(null);
    setDetail(null);
    setDetailError('');
    setDetailLoading(false);
    setSearchTraces([]);
    setWarnings([]);

    try {
      if (effectiveMode === 'url') {
        const res = await api.scrapeScraperUrl({
          url: q,
          ...(providerFilter ? { providers: [providerFilter] } : {}),
          no_cache: noCache,
        });
        const mv = res.movie;
        const synthCand: SearchCandidate = {
          id: mv.id || mv.number || q,
          number: mv.number,
          title: mv.title,
          provider: mv.provider,
          homepage: mv.homepage,
          thumb_url: mv.thumb_url,
          cover_url: mv.cover_url,
          poster_url: mv.poster_url,
          score: mv.score,
          actors: mv.actors,
          release_date: mv.release_date,
        };
        setItems(res.result?.candidates?.length ? res.result.candidates : [synthCand]);
        setSelected(synthCand);
        setDetail({
          movie: mv,
          preview_dir: res.preview_dir,
          preview_file: res.preview_file,
          nfo_preview: res.nfo_preview,
        });
        setSearchTraces(Array.isArray(res.traces) ? res.traces : []);
        setWarnings(Array.isArray(res.warnings) ? res.warnings : []);
        setSearched(true);
      } else {
        const res = await api.searchScraper({
          query: q,
          ...(providerFilter ? { provider: providerFilter, force: true } : {}),
          no_cache: noCache,
        });
        const list = Array.isArray(res.items) ? res.items : [];
        setItems(list);
        setSearchTraces(Array.isArray(res.traces) ? res.traces : []);
        setSearched(true);
        if (list[0]) void loadDetail(list[0]);
      }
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

  const movie: Movie | undefined = detail?.movie;
  const previewPath =
    detail && (detail.preview_dir || detail.preview_file)
      ? [detail.preview_dir, detail.preview_file].filter(Boolean).join('/')
      : '';
  const displayTitle = movie?.translated_title || movie?.title || '';
  const originalTitle = movie?.original_title || '';
  const displaySummary = movie?.translated_summary || movie?.summary || '';
  const originalSummary = movie?.original_summary || '';
  const allWarnings = Array.from(new Set([...(warnings ?? []), ...(movie?.warnings ?? [])]));

  const homepageHref = safeExternalHref(movie?.homepage);
  const isInitialSpotlight = !searched && !searching && !failure && items.length === 0;

  if (isInitialSpotlight) {
    return (
      <div
        className="lab-spotlight-wrap"
        role={embedded ? 'tabpanel' : undefined}
        id={embedded ? 'scraper-panel-search' : undefined}
        aria-labelledby={embedded ? 'scraper-tab-search' : undefined}
        data-testid="lab-search"
      >
        <section className="panel crystal-lens lab-spotlight" aria-label="番号 / URL 多源调试">
          <div className="lab-spotlight-head">
            <span className="lab-spotlight-badge" aria-hidden="true">
              <Sparkles size={16} />
            </span>
            <h2 className="lab-spotlight-title">番号 / URL 多源调试</h2>
            <p className="lab-spotlight-sub">
              输入番号、片名或直贴影片详情页 URL，实时核验多源命中轨迹、字段溯源与 NFO 输出。
            </p>
          </div>

          <div className="lab-spotlight-mode">
            <Segmented
              ariaLabel="搜索方式"
              className="prism-seg-glass"
              value={searchMode}
              options={[
                { value: 'query', label: '番号 / 片名' },
                { value: 'url', label: '详情页 URL' },
              ]}
              onChange={(m) => setSearchMode(m)}
            />
          </div>

          <form onSubmit={onSubmit} className="lab-spotlight-form">
            <input
              className="input mono lab-spotlight-input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                searchMode === 'url'
                  ? '粘贴影片详情页 URL（如 https://www.javbus.com/SSIS-816）'
                  : '输入番号、片名或直接粘贴详情页 URL'
              }
              aria-label={searchMode === 'url' ? '详情页 URL' : '番号或片名'}
              autoFocus
            />
            <button type="submit" className="btn btn-primary lab-spotlight-submit" disabled={searching}>
              {searchMode === 'url' ? (
                <Link2 size={15} aria-hidden="true" />
              ) : (
                <Search size={15} aria-hidden="true" />
              )}
              {searchMode === 'url' ? 'URL 刮削' : '开始调试'}
            </button>
          </form>

          <div className="lab-spotlight-chips" aria-label="快捷示例番号">
            <span className="t-meta">快捷试搜：</span>
            {QUICK_CODES.map((code) => (
              <button
                key={code}
                type="button"
                className="chip mono"
                disabled={searching}
                onClick={() => {
                  setSearchMode('query');
                  setQuery(code);
                  void runSearch(code, 'query');
                }}
              >
                {code}
              </button>
            ))}
          </div>

          <div className="lab-spotlight-options">
            <select
              className="input lab-provider-select"
              aria-label="指定数据源"
              value={providerFilter}
              onChange={(e) => setProviderFilter(e.target.value)}
            >
              <option value="">全部启用数据源</option>
              {availableProviders.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            <label className="lab-nocache-toggle t-meta">
              <input
                type="checkbox"
                checked={noCache}
                onChange={(e) => setNoCache(e.target.checked)}
              />
              忽略缓存
            </label>
          </div>
        </section>
      </div>
    );
  }

  return (
    <div
      className="stitch-lab-split prism-view-glide"
      role={embedded ? 'tabpanel' : undefined}
      id={embedded ? 'scraper-panel-search' : undefined}
      aria-labelledby={embedded ? 'scraper-tab-search' : undefined}
      data-testid="lab-search"
    >
      <Panel title="番号 / URL 多源直搜" className="stitch-lab-panel crystal-lens">
        <Stack gap="2">
          <div className="lab-control-row">
            <Segmented
              ariaLabel="搜索方式"
              value={searchMode}
              options={[
                { value: 'query', label: '番号 / 片名' },
                { value: 'url', label: '详情页 URL' },
              ]}
              onChange={(m) => setSearchMode(m)}
            />
            <div className="lab-control-filters">
              <select
                className="input lab-provider-select"
                aria-label="指定数据源"
                value={providerFilter}
                onChange={(e) => setProviderFilter(e.target.value)}
              >
                <option value="">全部启用数据源</option>
                {availableProviders.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
              <label className="lab-nocache-toggle t-meta">
                <input
                  type="checkbox"
                  checked={noCache}
                  onChange={(e) => setNoCache(e.target.checked)}
                />
                忽略缓存
              </label>
            </div>
          </div>

          <form onSubmit={onSubmit} className="u-flex u-gap-2 u-min-w-0">
            <input
              className="input mono u-flex-1"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                searchMode === 'url'
                  ? '粘贴影片详情页 URL（如 https://www.javbus.com/SSIS-816）'
                  : '输入番号、片名或直接粘贴详情页 URL'
              }
              aria-label={searchMode === 'url' ? '详情页 URL' : '番号或片名'}
            />
            <button type="submit" className="btn btn-primary" disabled={searching}>
              {searching ? (
                <Loader2 size={14} className="kk-spin" aria-hidden="true" />
              ) : searchMode === 'url' ? (
                <Link2 size={14} aria-hidden="true" />
              ) : (
                <Search size={14} aria-hidden="true" />
              )}
              {searchMode === 'url' ? 'URL 刮削' : '搜索'}
            </button>
          </form>

          <Cluster gap="2">
            {QUICK_CODES.map((code) => (
              <button
                key={code}
                type="button"
                className="chip mono"
                disabled={searching}
                onClick={() => {
                  setSearchMode('query');
                  setQuery(code);
                  void runSearch(code, 'query');
                }}
              >
                {code}
              </button>
            ))}
          </Cluster>
        </Stack>

        {searchTraces.length > 0 ? (
          <details className="setup-fold">
            <summary>数据源探测轨迹（{searchTraces.length} 源）</summary>
            <Stack gap="1" className="u-mt-2">
              {searchTraces.map((tr) => (
                <InlineRow key={`${tr.provider}-${tr.query}`} justify="between" gap="2">
                  <InlineRow gap="2">
                    <span className="mono t-item">{tr.provider}</span>
                    <span className={`badge ${tr.ok ? 'b-ok' : 'b-danger'}`}>
                      {tr.ok ? `${tr.candidate_count} 条` : '失败'}
                    </span>
                  </InlineRow>
                  <span className="t-meta mono">
                    {tr.latency_ms}ms{tr.error ? ` · ${tr.error}` : ''}
                  </span>
                </InlineRow>
              ))}
            </Stack>
          </details>
        ) : null}

        {searching ? (
          <Hint title="正在多源检索…" />
        ) : failure ? (
          <Hint
            title={failure.disabled ? '内置刮削引擎尚未启用' : '刮削失败'}
            action={
              failure.disabled ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => {
                    if (onNavigate) onNavigate('scraper', 'sources');
                    else window.location.hash = '#/scraper?tab=sources';
                  }}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  前往数据源配置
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
        ) : !searched ? null : items.length === 0 ? (
          <Hint title="没有找到影片">换个关键词、指定其他数据源或勾选“忽略缓存”再试。</Hint>
        ) : (
          <Stack gap="2" data-testid="lab-candidates">
            {items.map((x) => {
              const on = selected ? candKey(selected) === candKey(x) : false;
              return (
                <button
                  key={candKey(x)}
                  type="button"
                  className={`kv u-left poster-card prism-cand-row${on ? ' is-picked' : ''}`}
                  aria-pressed={on}
                  onClick={() => void loadDetail(x)}
                >
                  <InlineRow gap="3" className="u-min-w-0">
                    <CoverImage
                      provider={x.provider}
                      id={x.id}
                      imageUrl={x.thumb_url || x.cover_url || x.poster_url}
                      kind="thumb"
                      code={x.number || x.provider}
                      variant="thumb"
                      className="thumb"
                      alt={x.title}
                    />
                    <Stack gap="1" className="u-flex-1">
                      <InlineRow gap="2">
                        <span className="badge b-accent">{x.provider}</span>
                        {x.number ? <span className="mono t-meta">{x.number}</span> : null}
                        {x.score ? <span className="mono t-meta">{x.score} 分</span> : null}
                        {x.confidence ? (
                          <span className="mono t-meta">匹配 {Math.round(x.confidence * 100)}%</span>
                        ) : null}
                      </InlineRow>
                      <span className="t-item trunc">{x.title}</span>
                      <span className="t-meta trunc">
                        {[(x.actors ?? []).join('、'), x.release_date]
                          .filter(Boolean)
                          .join(' · ') || '—'}
                      </span>
                    </Stack>
                  </InlineRow>
                </button>
              );
            })}
          </Stack>
        )}
      </Panel>

      <Panel title="影片详情与溯源" className="stitch-lab-panel crystal-lens">
        {!selected && !movie ? (
          <Hint title="选择候选或输入详情页 URL 查看刮削结果" />
        ) : detailLoading ? (
          <Hint title="正在读取…" />
        ) : detailError || !movie ? (
          <Hint
            title="读取详情失败"
            action={
              selected ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void loadDetail(selected)}
                >
                  重试
                </button>
              ) : undefined
            }
          >
            {detailError}
          </Hint>
        ) : (
          <Stack gap="3" data-testid="lab-detail">
            <div className="lab-detail-grid">
              <div className="lab-poster-frame poster-card">
                <CoverImage
                  provider={movie.provider}
                  id={movie.id}
                  imageUrl={movie.hd_poster_url || movie.poster_url || movie.thumb_url || movie.cover_url}
                  kind="poster"
                  code={movie.number}
                  variant="poster"
                  alt={movie.title}
                />
              </div>
              <Stack gap="3">
                <div>
                  <h3 className="engine-title u-m-0">{displayTitle}</h3>
                  {originalTitle && originalTitle !== displayTitle ? (
                    <p className="t-meta u-m-0 u-mt-1">
                      原标题：{originalTitle}
                    </p>
                  ) : null}
                </div>
                <Cluster gap="2">
                  <span className="badge b-accent">{movie.provider}</span>
                  {movie.number ? <span className="badge mono">{movie.number}</span> : null}
                  {(movie.actors ?? []).map((a) => (
                    <span key={a} className="badge">{a}</span>
                  ))}
                  {movie.maker ? <span className="badge">{movie.maker}</span> : null}
                  {movie.director ? <span className="badge">导演: {movie.director}</span> : null}
                  {movie.release_date ? (
                    <span className="badge mono">{movie.release_date}</span>
                  ) : null}
                  {movie.runtime ? (
                    <span className="badge mono">{movie.runtime} 分钟</span>
                  ) : null}
                  {movie.score ? <span className="badge mono">{movie.score} 分</span> : null}
                </Cluster>
                {displaySummary ? (
                  <Stack gap="1">
                    <p className="u-m-0 u-ink-2">{displaySummary}</p>
                    {originalSummary && originalSummary !== displaySummary ? (
                      <details className="setup-fold">
                        <summary>查看原始简介</summary>
                        <p className="t-meta u-m-0 u-mt-1">{originalSummary}</p>
                      </details>
                    ) : null}
                  </Stack>
                ) : null}
                {(movie.genres ?? []).length > 0 ? (
                  <Cluster gap="2">
                    {(movie.genres ?? []).map((g) => (
                      <span key={g} className="chip">{g}</span>
                    ))}
                  </Cluster>
                ) : null}
                <div className="kv">
                  <span className="t-label">存放路径预览</span>
                  <span className="kv-v mono" data-testid="lab-preview-path">
                    {previewPath || '—'}
                  </span>
                </div>
                {homepageHref ? (
                  <div className="kv">
                    <span className="t-label">来源主页</span>
                    <a
                      href={homepageHref}
                      target="_blank"
                      rel="noreferrer"
                      className="text-button mono u-break-word"
                    >
                      <Globe size={12} aria-hidden="true" /> {homepageHref}
                    </a>
                  </div>
                ) : null}
              </Stack>
            </div>

            {allWarnings.length > 0 ? (
              <div className="kv">
                <span className="t-label u-warn">刮削告警</span>
                <span className="t-meta u-warn">{allWarnings.join('；')}</span>
              </div>
            ) : null}

            <FieldTracesBlock traces={movie.field_traces ?? []} />

            {detail?.nfo_preview ? (
              <details className="setup-fold">
                <summary>movie.nfo 预览</summary>
                <Stack gap="2" className="u-mt-2">
                  <InlineRow justify="end">
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => {
                        void navigator.clipboard
                          .writeText(detail.nfo_preview)
                          .then(() => toast.success('已复制 NFO 内容'))
                          .catch(() => toast.warning('复制失败'));
                      }}
                    >
                      <Copy size={13} aria-hidden="true" />
                      复制 XML
                    </button>
                  </InlineRow>
                  <pre className="prism-code-term lab-nfo-preview">
                    {detail.nfo_preview}
                  </pre>
                </Stack>
              </details>
            ) : null}
          </Stack>
        )}
      </Panel>
    </div>
  );
}
