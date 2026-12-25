import { useEffect, useRef, useState, type RefObject } from 'react';
import { ArrowUpRight, Clock3, FolderOutput, RotateCcw, Save, ScanEye } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { Badge, Button, Callout, FloatingSaveBar, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import { getCategoryColorMeta, useCategories } from '../lib/categories';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import type { NavPage, PublicAppConfig, RegisterDirtyGuard } from '../types/api';
import { ArticleSection, articleConfigError } from './settings/ArticleSection';
import type { PickDirHandler } from './settings/CategorySection';
import { hasDriveAccess, resolveFallbackCategories } from './settings/StorageSection';
import '../styles/settings-anchor.css';
import '../styles/organize-progress.css';
import './settings/setup.css';
import '../styles/article.css';

function SegmentedDirPath({ path }: { path: string }) {
  const trimmed = path.replace(/[\\/]+$/, '');
  const slashIdx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (slashIdx < 0) return <span className="mono">{path}</span>;
  return (
    <span className="prism-path-seg" title={path}>
      <span className="prism-path-parent">{trimmed.slice(0, slashIdx + 1)}</span>
      <span className="prism-path-leaf">{trimmed.slice(slashIdx + 1)}</span>
    </span>
  );
}

interface ArticlePageProps {
  embedded?: boolean;
  onNavigate: (page: NavPage, tab?: string) => void;
  onRefreshAll: () => Promise<void>;
  onPreview: () => Promise<void>;
  running: boolean;
  dirtyRef?: RefObject<boolean>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

function editable(config: PublicAppConfig) {
  return {
    article: config.article ?? { inbox: '', rules: [] },
  };
}

const sections = [
  ['article-folders', '收件箱'],
  ['article-mapping', '分类映射'],
  ['article-trial', '试分'],
  ['article-library', '存放目录'],
] as const;

export default function ArticlePage({
  embedded = false,
  onNavigate,
  onRefreshAll,
  onPreview,
  running,
  dirtyRef,
  registerDirtyGuard,
}: ArticlePageProps) {
  const toast = useToast();
  const { setCategories } = useCategories();
  const [config, setConfig] = useState<PublicAppConfig>();
  const [draft, setDraft] = useState<ReturnType<typeof editable>>();
  const [loadError, setLoadError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [saving, setSaving] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [picker, setPicker] = useState<{ label: string; initial: string; select: (ref: string) => void }>();

  useEffect(() => {
    let active = true;
    setLoadError('');
    api.getConfig().then(next => {
      if (!active) return;
      setConfig(next);
      setDraft(editable(next));
    }).catch(err => {
      if (active) setLoadError(err instanceof Error ? err.message : '读取联动设置失败');
    });
    return () => { active = false; };
  }, [attempt]);

  const patch = config && draft ? changedFields(editable(config), draft) : {};
  const dirty = Object.keys(patch).length > 0;
  const localDirtyRef = useRef(dirty);
  localDirtyRef.current = dirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (dirtyRef) dirtyRef.current = dirty;
    return () => {
      if (dirtyRef) dirtyRef.current = false;
    };
  }, [dirty, dirtyRef]);

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('organize:article', () => localDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'article' || localDirtyRef.current || savingRef.current) return;
      setAttempt((n) => n + 1);
    });
  }, []);

  if (loadError) return (
    <Callout tone="danger" role="alert" actions={<Button onClick={() => setAttempt(n => n + 1)}>重新读取</Button>}>
      {loadError}
    </Callout>
  );
  if (!config || !draft) return <div role="status" aria-label="读取联动设置"><Skeleton size="heading" /><Skeleton size="row" /></div>;

  const { article } = draft;
  const categories = resolveFallbackCategories(config);
  const error = articleConfigError(article);
  const drive = hasDriveAccess(config);
  const libraries = categories.filter(cat => cat.enabled && cat.library_dir.trim());
  const canPreview = drive && Boolean(article.inbox.trim()) && libraries.length > 0 && !dirty && !running;
  const { scheduler_enabled, dry_run } = config.engine;
  const plan = !scheduler_enabled ? '定时整理已关闭' : dry_run ? '定时整理仅预览' : '定时整理已开启';
  const pick: PickDirHandler = (_, label, options) => {
    if (!drive) {
      toast.warning('请先连接存储', '在系统设置中保存存储连接配置后即可选择目录。');
      return;
    }
    if (options?.onSelected) setPicker({ label, initial: options.initialRef ?? '', select: options.onSelected });
  };

  async function save() {
    if (!dirty || saving || error) return;
    setSaving(true);
    try {
      const next = await api.updateConfig(patch);
      setConfig(next);
      setDraft(editable(next));
      setCategories(resolveFallbackCategories(next));
      notifyConfigUpdated('article');
      toast.success('Article 联动已保存');
      void onRefreshAll();
    } catch (err) {
      toast.error('联动设置保存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className={`article-page${embedded ? ' is-embedded' : ''}`} data-testid="article-page">
      {!embedded ? (
        <header className="article-head">
          <h1>Article 联动</h1>
          <div className="article-actions">
            {dirty ? (
              <Button size="sm" variant="ghost" disabled={saving} onClick={() => setDraft(editable(config))}>
                <RotateCcw />撤销
              </Button>
            ) : (
              <Button size="sm" disabled={!canPreview} loading={previewing}
                title={canPreview ? '预览所有已启用的收件箱' : running ? '整理任务正在运行' : '连接云盘并保存收件箱和存放目录后即可预览'}
                onClick={async () => {
                  setPreviewing(true);
                  try { await onPreview(); } finally { setPreviewing(false); }
                }}><ScanEye />预览整理</Button>
            )}
            <Button data-testid="article-save" variant="primary" disabled={!dirty || Boolean(error)} loading={saving} onClick={() => void save()}>
              {!saving && <Save />}保存联动
            </Button>
          </div>
        </header>
      ) : (
        <div className="article-embedded-bar">
          <span className="t-meta">配置 Article 专用收件箱与板块分类映射，修改后在底部栏保存</span>
          <Button
            size="sm"
            variant="secondary"
            disabled={!canPreview}
            loading={previewing}
            title={
              canPreview
                ? '预览所有已启用的收件箱'
                : running
                  ? '整理任务正在运行'
                  : dirty
                    ? '请先保存联动配置后再预览'
                    : '连接云盘并保存收件箱和存放目录后即可预览'
            }
            onClick={async () => {
              setPreviewing(true);
              try {
                await onPreview();
              } finally {
                setPreviewing(false);
              }
            }}
          >
            <ScanEye size={14} aria-hidden="true" />
            预览整理
          </Button>
        </div>
      )}
      <nav className="article-jumps" aria-label="联动设置分区">
        {sections.map(([id, name]) => (
          <button key={id} onClick={() => {
            const section = document.getElementById(id);
            section?.scrollIntoView({ block: 'start' });
            section?.focus({ preventScroll: true });
          }}>{name}</button>
        ))}
      </nav>
      <fieldset className="article-fields" disabled={saving}>
        <ArticleSection
          article={article} categories={categories} backend={config.backend} onPickDir={pick}
          onChange={next => setDraft({ ...draft, article: next })}
          hasDrive={drive} onConnect={() => onNavigate('settings', 'storage')}
        />
        <section className="article-panel article-library" id="article-library" tabIndex={-1} aria-label="分类存放目录">
          <div className="article-heading">
            <h2><FolderOutput />分类存放目录汇总</h2>
            <div className="u-flex u-items-center u-gap-2 u-wrap">
              <span className="t-meta">{libraries.length} 个分类已指定目录 · 与分类路由共用</span>
              <Button size="sm" onClick={() => onNavigate('organize', 'routes')}>
                前往目录与分类设置
              </Button>
            </div>
          </div>
          <div className="cat-list" data-testid="article-categories-summary">
            {categories.map((cat) => {
              const colorMeta = getCategoryColorMeta(cat.color);
              return (
                <div
                  key={cat.id}
                  className="cat-row"
                  data-disabled={!cat.enabled ? 'true' : undefined}
                >
                  <div className="cat-row-main">
                    <span
                      className="cat-color-dot"
                      style={{ backgroundColor: colorMeta.dot }}
                      aria-hidden="true"
                    />
                    <div className="cat-row-copy">
                      <div className="cat-row-title">
                        <span className="cat-row-name">{cat.name}</span>
                        <Badge variant={cat.enabled ? 'ok' : 'neutral'}>
                          {cat.enabled ? '已启用' : '已停用'}
                        </Badge>
                      </div>
                      <span className="t-meta u-break-word">
                        存放目录：
                        {cat.library_dir ? (
                          <SegmentedDirPath path={cat.library_dir} />
                        ) : (
                          <span className="mono">未选存放目录</span>
                        )}
                      </span>
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        </section>
      </fieldset>
      <div className="article-plan">
        <span><Clock3 />{plan}</span>
        <button onClick={() => onNavigate('organize', 'run')}>自动整理策略<ArrowUpRight /></button>
        <button onClick={() => onNavigate('review')}>待确认<ArrowUpRight /></button>
      </div>
      <FloatingSaveBar
        open={dirty}
        label={error ? `联动配置存在错误：${error}` : 'Article 联动有未保存更改'}
        ariaLabel="Article 联动未保存更改"
      >
        <Button
          size="sm"
          variant="secondary"
          disabled={saving}
          onClick={() => setDraft(editable(config))}
        >
          <RotateCcw size={14} aria-hidden="true" />
          撤销更改
        </Button>
        <Button
          size="sm"
          variant="primary"
          disabled={Boolean(error)}
          loading={saving}
          onClick={() => void save()}
        >
          <Save size={14} aria-hidden="true" />
          保存联动
        </Button>
      </FloatingSaveBar>
      <DirPickerDialog open={Boolean(picker)} title={picker ? '选择' + picker.label : '选择目录'}
        initialRef={picker?.initial ?? ''} backend={config.backend} onClose={() => setPicker(undefined)}
        onSelect={ref => { picker?.select(ref); setPicker(undefined); }} />
    </div>
  );
}
