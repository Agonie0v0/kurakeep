import { useEffect, useState, type RefObject } from 'react';
import { ArrowUpRight, Clock3, FolderOutput, RotateCcw, Save, ScanEye } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { Button, Callout, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { changedFields } from '../lib/changedFields';
import type { NavPage, PublicAppConfig } from '../types/api';
import { ArticleSection, articleConfigError } from './settings/ArticleSection';
import { CategorySection, type PickDirHandler } from './settings/CategorySection';
import { hasDriveAccess, resolveFallbackCategories } from './settings/StorageSection';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import '../styles/article.css';

interface ArticlePageProps {
  embedded?: boolean;
  onNavigate: (page: NavPage, tab?: string) => void;
  onRefreshAll: () => Promise<void>;
  onPreview: () => Promise<void>;
  running: boolean;
  dirtyRef?: RefObject<boolean>;
}

function editable(config: PublicAppConfig) {
  return {
    article: config.article ?? { inbox: '', rules: [] },
    categories: resolveFallbackCategories(config),
  };
}

const sections = [
  ['article-folders', '收件箱'],
  ['article-mapping', '分类映射'],
  ['article-trial', '试分'],
  ['article-library', '存放目录'],
] as const;

export default function ArticlePage({ embedded = false, onNavigate, onRefreshAll, onPreview, running, dirtyRef }: ArticlePageProps) {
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
  useEffect(() => {
    if (!dirty) return;
    if (dirtyRef) dirtyRef.current = true;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener('beforeunload', warn);
    return () => {
      window.removeEventListener('beforeunload', warn);
      if (dirtyRef) dirtyRef.current = false;
    };
  }, [dirty, dirtyRef]);

  if (loadError) return (
    <Callout tone="danger" role="alert" actions={<Button onClick={() => setAttempt(n => n + 1)}>重新读取</Button>}>
      {loadError}
    </Callout>
  );
  if (!config || !draft) return <div role="status" aria-label="读取联动设置"><Skeleton size="heading" /><Skeleton size="row" /></div>;

  const { article, categories } = draft;
  const error = articleConfigError(article);
  const drive = hasDriveAccess(config);
  const libraries = categories.filter(cat => cat.enabled && cat.library_dir.trim());
  const canPreview = drive && Boolean(article.inbox.trim()) && libraries.length > 0 && !dirty && !running;
  const { scheduler_enabled, dry_run } = config.engine;
  const plan = !scheduler_enabled ? '定时整理已关闭' : dry_run ? '定时整理仅预览' : '定时整理已开启';
  const pick: PickDirHandler = (_, label, options) => {
    if (!drive) {
      toast.warning('请先连接云盘', '在系统设置中保存 115 或 CloudDrive2 连接后即可选择目录。');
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
      <header className={`article-head${embedded ? ' is-embedded' : ''}`}>
        {!embedded ? <h1>Article 联动</h1> : <span className="t-meta">论坛 Article 分类联动规则与收件箱映射</span>}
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
            <h2><FolderOutput />存放目录</h2>
            <span className="t-meta">{libraries.length} 个分类已指定目录 · 与自动整理共用</span>
          </div>
          <CategorySection categories={categories} onChange={next => setDraft({ ...draft, categories: next })}
            onPickDir={pick} showTitle={false} />
        </section>
      </fieldset>
      <div className="article-plan">
        <span><Clock3 />{plan}</span>
        <button onClick={() => onNavigate('organize', 'schedule')}>整理计划<ArrowUpRight /></button>
        <button onClick={() => onNavigate('review')}>待确认<ArrowUpRight /></button>
      </div>
      <DirPickerDialog open={Boolean(picker)} title={picker ? '选择' + picker.label : '选择目录'}
        initialRef={picker?.initial ?? ''} backend={config.backend} onClose={() => setPicker(undefined)}
        onSelect={ref => { picker?.select(ref); setPicker(undefined); }} />
    </div>
  );
}
