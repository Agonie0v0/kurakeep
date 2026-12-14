import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Loader2, Search, Settings2 } from 'lucide-react';
import { useToast } from '../components/Toast';
import { ArtCover, Cluster, InlineRow, PageHeader, Panel, SectionTabs, Stack } from '../components/ui';
import { ApiError, api, buildMetaTubeImageUrl } from '../lib/api';
import { usePrivacyMode } from '../lib/theme';
import type {
  LabTabId,
  MetaTubeMovieResponse,
  MovieSearchResult,
  NavPage,
  WordsConfig,
} from '../types/api';
import { AliasesTab } from './rules/AliasesTab';
import { ReplayTab } from './rules/ReplayTab';
import { NamingRulesTab } from './sandbox/NamingRulesTab';
import { SandboxTestTab } from './sandbox/SandboxTestTab';
import '../styles/stitch-media-sandbox.css';

export type ScraperLabSubRoute = LabTabId;
export type ScraperLabTab = LabTabId | 'rules';

export interface ScraperLabPageProps {
  activeTab?: LabTabId;
  subRoute?: ScraperLabSubRoute;
  initialTab?: ScraperLabTab;
  draftWords?: WordsConfig | null;
  onWordsDraftChange?: (words: WordsConfig | null) => void;
  onTabChange?: (tab: LabTabId) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

function normalizeLabTab(tab?: ScraperLabTab): LabTabId {
  if (tab === 'rules') return 'words';
  return tab ?? 'sandbox';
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
  const [privacyMode] = usePrivacyMode();
  const rawUrl = buildMetaTubeImageUrl(provider, id, kind);
  const url = privacyMode ? null : rawUrl;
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
      className={[className, 'art-img'].filter(Boolean).join(' ')}
      onError={() => setFailedUrl(url)}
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
    <Stack gap="2" className="u-justify-items-center u-center-text u-p-4">
      <span className="t-item">{title}</span>
      {children ? <span className="t-meta">{children}</span> : null}
      {action}
    </Stack>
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
    <div className="stitch-lab-split" data-testid="lab-search">
      <Panel
        title="MetaTube 多源直搜"
        className="stitch-lab-panel"
        badge={
          searched && !failure ? (
            <span className="badge b-ok">{providerCount} 源命中</span>
          ) : undefined
        }
      >
        <form onSubmit={onSubmit} className="u-flex u-gap-2">
          <input
            className="input mono u-flex-1"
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

        <Cluster gap="2">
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
        </Cluster>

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
          <Stack gap="2" data-testid="lab-candidates">
            {items.map((x) => {
              const on = selected ? candKey(selected) === candKey(x) : false;
              return (
                <button
                  key={candKey(x)}
                  type="button"
                  className={`kv u-left${on ? ' is-picked' : ''}`}
                  aria-pressed={on}
                  onClick={() => void loadDetail(x)}
                >
                  <InlineRow gap="3" className="u-min-w-0">
                    <CoverImage
                      provider={x.provider}
                      id={x.id}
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

      <Panel
        title="元数据与 Emby 命名预览"
        className="stitch-lab-panel"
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
            className="lab-detail-grid"
          >
            <div className="lab-poster-frame">
              <CoverImage
                provider={movie.provider}
                id={movie.id}
                kind="primary"
                code={movie.number}
                variant="poster"
                alt={movie.title}
              />
            </div>
            <Stack gap="3">
              <h3 className="engine-title u-m-0">
                {movie.title}
              </h3>
              <Cluster gap="2">
                {(movie.actors ?? []).map((a) => (
                  <span key={a} className="badge">{a}</span>
                ))}
                {movie.maker ? <span className="badge">{movie.maker}</span> : null}
                {movie.release_date ? (
                  <span className="badge mono">{movie.release_date}</span>
                ) : null}
                {movie.runtime ? (
                  <span className="badge mono">{movie.runtime} 分钟</span>
                ) : null}
                {movie.score ? <span className="badge mono">{movie.score} 分</span> : null}
              </Cluster>
              {movie.summary ? (
                <p className="u-m-0 u-ink-2">{movie.summary}</p>
              ) : null}
              {(movie.genres ?? []).length > 0 ? (
                <Cluster gap="2">
                  {(movie.genres ?? []).map((g) => (
                    <span key={g} className="chip">{g}</span>
                  ))}
                </Cluster>
              ) : null}
              <div className="kv">
                <span className="t-label">目标路径（按当前命名模板生成）</span>
                <span className="kv-v mono" data-testid="lab-preview-path">
                  {previewPath || '—'}
                </span>
              </div>
            </Stack>
          </div>
        )}
      </Panel>
    </div>
  );
}

export function ScraperLabPage({
  activeTab,
  subRoute,
  initialTab = 'sandbox',
  draftWords: externalDraftWords,
  onWordsDraftChange,
  onTabChange,
  onNavigate,
}: ScraperLabPageProps) {
  const [localTab, setLocalTab] = useState<LabTabId>(() =>
    normalizeLabTab(activeTab ?? subRoute ?? initialTab),
  );
  const [localDraftWords, setLocalDraftWords] = useState<WordsConfig | null>(null);
  const draftWords =
    externalDraftWords !== undefined ? externalDraftWords : localDraftWords;
  const handleWordsDraftChange = onWordsDraftChange ?? setLocalDraftWords;
  const currentTab: LabTabId = normalizeLabTab(activeTab ?? subRoute ?? localTab);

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
      <PageHeader title="测试沙盒" />
      <SectionTabs<LabTabId>
        id="lab"
        label="测试沙盒标签"
        active={currentTab}
        onChange={handleChangeTab}
        tabs={[
          { id: 'sandbox', label: '文件名沙盒' },
          { id: 'search', label: 'MetaTube 直搜' },
          { id: 'replay', label: '规则回放' },
        ]}
      />
      {currentTab === 'sandbox' ? <SandboxTestTab /> : null}
      {currentTab === 'search' ? <SearchTab onNavigate={onNavigate} /> : null}
      {currentTab === 'replay' ? (
        <ReplayTab draftWords={draftWords} onNavigate={onNavigate} />
      ) : null}
      {currentTab === 'words' ? (
        <div className="stack" data-testid="rules-words-page">
          <NamingRulesTab
            draftWords={draftWords}
            onWordsDraftChange={handleWordsDraftChange}
            onNavigate={onNavigate}
          />
        </div>
      ) : null}
      {currentTab === 'aliases' ? <AliasesTab /> : null}
    </div>
  );
}

export default ScraperLabPage;
