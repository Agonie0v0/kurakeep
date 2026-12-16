import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Copy, FolderOpen, FolderSearch, Plus, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, InlineRow, SearchInput } from '../../components/ui';
import { api, type ArticleDirectory } from '../../lib/api';
import type { ArticleConfig, ArticleRule, BackendType, CategoryConfig } from '../../types/api';
import type { PickDirHandler } from './CategorySection';
import { Block, Field, SelectInput, TextInput } from './fields';

interface ArticleSectionProps {
  article: ArticleConfig;
  backend: BackendType;
  categories: CategoryConfig[];
  onChange: (article: ArticleConfig) => void;
  onPickDir: PickDirHandler;
}

const exampleRoot = '/115open/Article';
const folderPattern = '/{section}/{category}';

function articleRoot(inbox: string) {
  return inbox.trim().replaceAll('\\', '/').replace(/\/+/g, '/').replace(/\/$/, '');
}

export function articleConfigError(article?: ArticleConfig): string {
  if (!article) return '';
  const root = articleRoot(article.inbox);
  if (article.inbox.trim() && (!root || root === '0' || root === '/0' || /[{}]/.test(root))) {
    return '请选择板块上方的专用目录，填写固定路径或 CID。';
  }
  const invalid = (article.rules ?? []).findIndex(
    (rule) => (!rule.section.trim() && !rule.category.trim()) || !rule.target,
  );
  return invalid < 0 ? '' : `第 ${invalid + 1} 条映射需要填写板块或分类，并选择目标。`;
}

export function ArticleSection({ article, backend, categories, onChange, onPickDir }: ArticleSectionProps) {
  const toast = useToast();
  const templateRef = useRef<HTMLElement>(null);
  const inbox = article?.inbox ?? '';
  const rules = article?.rules ?? [];
  const root = articleRoot(inbox);
  const direct115 = backend === '115';
  const error = articleConfigError(article);
  const templateRoot = direct115 || !root || /[{}]/.test(root) ? exampleRoot : root;
  const targets = categories.filter((cat) => cat.enabled && cat.id !== 'review');
  const setInbox = (value: string) => onChange({ inbox: value, rules });
  const setRules = (next: ArticleRule[]) => onChange({ inbox, rules: next });
  const updateRule = (index: number, patch: Partial<ArticleRule>) => {
    setRules(rules.map((rule, i) => (index === i ? { ...rule, ...patch } : rule)));
  };

  async function copyTemplate() {
    try {
      await navigator.clipboard.writeText(templateRoot + folderPattern);
    } catch {
      // On HTTP NAS dashboards, leave the path selected for manual copying.
      if (templateRef.current) window.getSelection()?.selectAllChildren(templateRef.current);
      toast.warning('请手动复制保存目录', '按 Ctrl+C 或长按选中的路径复制。');
      return;
    }
    toast.success('已复制 Article 保存目录');
  }

  return (
    <details className="setup-fold article-settings">
      <summary>
        Article 联动{' '}
        <span className={error ? 't-label u-warn' : 't-label'}>
          {error ? '请检查设置' : inbox.trim() ? '已选择目录' : '未启用'}
        </span>
      </summary>
      <div className="stack-sm">
        <Field
          label="Article 专用收件箱"
          htmlFor="cfg-article-inbox"
          hint="选择板块和分类的上级目录，与其他收件箱、存放目录分开。清空后关闭联动并保留映射。"
        >
          <InlineRow className="u-min-w-0">
            <TextInput
              id="cfg-article-inbox"
              mono
              value={inbox}
              placeholder={direct115 ? '115 目录 CID 或 /Article' : exampleRoot}
              onChange={(event) => setInbox(event.target.value)}
            />
            <Button
              size="sm"
              aria-label="选择 Article 专用收件箱"
              onClick={() => onPickDir('article.inbox', 'Article 专用收件箱', {
                initialRef: inbox,
                onSelected: setInbox,
              })}
            >
              <FolderOpen size={14} aria-hidden="true" />
              选择目录
            </Button>
          </InlineRow>
        </Field>

        <Field
          label="Article 0.2.41 · 下载器设置 → CloudDrive → 保存目录"
          hint={
            <>
              {direct115 && '此处为示例。请将前缀换成 Article 所用 CloudDrive2 中该目录的实际挂载路径，保留两个变量。'}
              在 Article「规则管理」选择对应的保存路径。先预览，再到「整理计划」关闭「自动整理仅预览」并开启「定时整理」。
            </>
          }
        >
          <div className="article-template">
            <code className="mono" ref={templateRef}>{templateRoot}<span className="u-accent">{folderPattern}</span></code>
            <Button size="sm" onClick={() => void copyTemplate()}>
              <Copy size={14} aria-hidden="true" />
              复制模板
            </Button>
          </div>
        </Field>

        <Block
          title="分类映射"
          hint="默认按板块和分类精确识别。自定义映射至少填一项，两项都匹配的映射优先。目录与番号等明确标识冲突时转入待确认。"
          actions={
            <Button size="sm" onClick={() => setRules([...rules, { section: '', category: '', target: 'review' }])}>
              <Plus size={14} aria-hidden="true" />
              添加映射
            </Button>
          }
        >
          <ArticleDirectories
            key={backend + ':' + root}
            article={article}
            categories={categories}
            onChange={onChange}
          />
          {rules.map((rule, index) => {
            const id = 'article-rule-' + index;
            const missing = rule.target !== 'review' && !targets.some((cat) => cat.id === rule.target);
            return (
              <div className="article-rule" role="group" aria-label={`第 ${index + 1} 条映射`} key={id}>
                <Field label="板块" htmlFor={id + '-section'}>
                  <TextInput
                    id={id + '-section'}
                    placeholder="任意板块"
                    value={rule.section}
                    onChange={(event) => updateRule(index, { section: event.target.value })}
                  />
                </Field>
                <Field label="分类" htmlFor={id + '-category'}>
                  <TextInput
                    id={id + '-category'}
                    placeholder="任意分类"
                    value={rule.category}
                    onChange={(event) => updateRule(index, { category: event.target.value })}
                  />
                </Field>
                <Field label="整理到" htmlFor={id + '-target'}>
                  <InlineRow className="u-min-w-0">
                    <SelectInput
                      id={id + '-target'}
                      value={rule.target}
                      onChange={(event) => updateRule(index, { target: event.target.value })}
                    >
                      {missing && <option disabled value={rule.target}>{rule.target} 不可用，转待确认</option>}
                      <option value="review">待确认</option>
                      {targets.map((cat) => (
                        <option key={cat.id} value={cat.id}>
                          {cat.name}{!cat.library_dir.trim() && '（未选存放目录）'}
                        </option>
                      ))}
                    </SelectInput>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`删除第 ${index + 1} 条映射`}
                      onClick={() => setRules(rules.filter((_, i) => i !== index))}
                    >
                      <Trash2 size={14} aria-hidden="true" />
                    </Button>
                  </InlineRow>
                </Field>
              </div>
            );
          })}
        </Block>
        {error && <span className="t-meta u-danger" role="alert">{error}</span>}
        <ArticleTrial article={article} categories={categories} />
      </div>
    </details>
  );
}

function articleKey({ section, category }: ArticleRule) {
  return JSON.stringify([section, category].map((text) => text.normalize('NFKC').replace(/\s+/g, '').toLowerCase()));
}

function ArticleDirectories({ article, categories, onChange }: Pick<ArticleSectionProps, 'article' | 'categories' | 'onChange'>) {
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const pending = useRef<AbortController | null>(null);
  const [snapshot, setSnapshot] = useState<{
    items: ArticleDirectory[];
    rules: ArticleRule[];
    categories: CategoryConfig[];
  } | null>(null);

  useEffect(() => () => {
    pending.current?.abort();
    pending.current = null;
  }, []);

  async function readDirectories() {
    if (pending.current) return;
    const request = new AbortController();
    pending.current = request;
    setBusy(true);
    setError('');
    try {
      const { items } = await api.listArticleDirectories({ article, categories }, request.signal);
      if (!request.signal.aborted) {
        setSnapshot({ items: items ?? [], rules: article.rules ?? [], categories });
        setQuery('');
      }
    } catch (err) {
      if (!request.signal.aborted) setError(err instanceof Error ? err.message : '读取失败，请重试。');
    } finally {
      if (pending.current === request) {
        pending.current = null;
        setBusy(false);
      }
    }
  }

  const rules = article?.rules ?? [];
  const exact = new Map(rules.filter((rule) => rule.section && rule.category)
    .map((rule) => [articleKey(rule), rule]));
  const stale = snapshot && (JSON.stringify(rules) !== JSON.stringify(snapshot.rules) ||
    JSON.stringify(categories) !== JSON.stringify(snapshot.categories));
  const filter = query.trim().toLowerCase();
  const rows = snapshot?.items.map((item) => {
    // Backend matching also folds traditional characters. Resolve the saved index
    // against its original draft, then find the corresponding rule by name.
    const original = item.matched_rule_index == null ? null : snapshot.rules[item.matched_rule_index];
    const existing = (original && exact.get(articleKey(original))) ?? exact.get(articleKey(item));
    const changed = stale && existing && existing.target !== original?.target;
    const target = changed ? existing.target : item.target;
    const cat = categories.find((cat) => cat.id === target);
    const reason = changed ? '当前映射' : item.reason;
    const fallback = reason === '按文件识别' ? reason : '待确认';
    const label = target && target !== 'review' ? cat?.name || target : fallback;
    return { item, existing, cat, label, reason };
  }).filter(({ item, label }) => [item.section, item.category, label].some((text) => text.toLowerCase().includes(filter)));

  return (
    <div className="stack-sm">
      <InlineRow wrap>
        <Button
          size="sm"
          loading={busy}
          disabled={!article?.inbox.trim() || Boolean(articleConfigError(article))}
          onClick={() => void readDirectories()}
        >
          <FolderSearch size={14} aria-hidden="true" />
          {busy ? '正在读取…' : '读取实际分类'}
        </Button>
        {busy && (
          <Button size="sm" variant="ghost" onClick={() => pending.current?.abort()}>取消读取</Button>
        )}
        {!!snapshot?.items.length && (
          <SearchInput
            size="sm"
            value={query}
            onChange={setQuery}
            className="u-flex-wrap-item"
            inputClassName="u-w-full"
            placeholder="搜索板块、分类或目标"
            aria-label="搜索板块、分类或目标"
          />
        )}
        {snapshot && !busy && (
          <Button size="sm" variant="ghost" onClick={() => setSnapshot(null)}>收起</Button>
        )}
      </InlineRow>
      {error && <span role="alert" className="t-meta u-danger u-break-word">{error}</span>}
      {snapshot && rows && (
        <>
          <span className="t-meta" role="status">
            {snapshot.items.length === 0 ? '暂未发现板块和分类目录。' :
              rows.length === 0 ? '没有匹配的目录。' :
                rows.length + ' 项。目录匹配后还需核对文件名和刮削结果。'}
            {stale && '规则已变更，重新读取可更新匹配结果。'}
          </span>
          {rows.length > 0 && (
            <ul className="article-directories" aria-label="实际分类">
              {rows.map(({ item, existing, cat, label, reason }) => (
                <li key={JSON.stringify([item.section, item.category])}>
                  <div className="u-break-word">
                    <span className="t-meta">{item.section} / </span>
                    <span className="t-item">{item.category}</span>
                  </div>
                  <div className="row-main u-break-word">
                    <strong className={label === '待确认' ? 'u-warn' : 'u-ink'}>{label}</strong>
                    {reason && reason !== label && <span className="t-meta">{reason}</span>}
                  </div>
                  <Button
                    size="sm"
                    disabled={!!existing}
                    aria-label={(existing ? '已映射 ' : '填入映射 ') + item.section + ' / ' + item.category}
                    onClick={() => onChange({
                      ...article,
                      rules: [...rules, { section: item.section, category: item.category, target: cat?.enabled ? cat.id : 'review' }],
                    })}
                  >
                    {existing ? '已映射' : '填入映射'}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}

function ArticleTrial({ article, categories }: Pick<ArticleSectionProps, 'article' | 'categories'>) {
  const toast = useToast();
  const [sample, setSample] = useState({ section: '', category: '', name: '' });
  const [result, setResult] = useState<Awaited<ReturnType<typeof api.classifyArticle>> | null>(null);
  const [busy, setBusy] = useState(false);
  const pending = useRef<AbortController | null>(null);

  useEffect(() => {
    setResult(null);
    setBusy(false);
    return () => pending.current?.abort();
  }, [sample, article, categories]);

  async function classify(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !sample.name.trim()) return;
    const request = new AbortController();
    pending.current = request;
    setBusy(true);
    try {
      const next = await api.classifyArticle({
        ...sample,
        article: article ?? { inbox: '', rules: [] },
        categories,
      }, request.signal);
      if (!request.signal.aborted) setResult(next);
    } catch (err) {
      if (!request.signal.aborted) toast.error('试分失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (!request.signal.aborted) setBusy(false);
    }
  }

  const target = categories.find((cat) => cat.id === result?.target)?.name || result?.target;
  return (
    <details className="setup-fold">
      <summary>试分一条 <span className="t-label">本地试分，包含未保存的映射</span></summary>
      <form className="stack-sm" onSubmit={classify}>
        <div className="article-rule">
          <Field label="板块" htmlFor="article-trial-section">
            <TextInput
              id="article-trial-section"
              placeholder="如 国产原创区"
              value={sample.section}
              onChange={(e) => setSample({ ...sample, section: e.target.value })}
            />
          </Field>
          <Field label="分类" htmlFor="article-trial-category">
            <TextInput
              id="article-trial-category"
              placeholder="如 国产品牌"
              value={sample.category}
              onChange={(e) => setSample({ ...sample, category: e.target.value })}
            />
          </Field>
          <Field label="文件名" htmlFor="article-trial-name">
            <InlineRow className="u-min-w-0">
              <TextInput
                id="article-trial-name"
                required
                placeholder="示例.mp4"
                value={sample.name}
                onChange={(e) => setSample({ ...sample, name: e.target.value })}
              />
              <Button type="submit" size="sm" loading={busy} disabled={!sample.name.trim()}>试分</Button>
            </InlineRow>
          </Field>
        </div>
        {result && (
          <InlineRow wrap role="status" className="t-meta u-break-word">
            <strong className={target ? 'u-ok' : 'u-warn'}>{target || '待确认'}</strong>
            {result.number && <span className="mono">{result.number}</span>}
            <span>{result.reason}</span>
          </InlineRow>
        )}
      </form>
    </details>
  );
}
