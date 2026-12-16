import { useState } from 'react';
import {
  ArrowDown,
  ArrowUp,
  FolderOpen,
  Pencil,
  Plus,
  Trash2,
} from 'lucide-react';
import { Button, InlineRow, Modal } from '../../components/ui';
import {
  CATEGORY_COLOR_OPTIONS,
  CATEGORY_PRESETS,
  cloneCategory,
  getCategoryColorMeta,
  useCategories,
} from '../../lib/categories';
import type {
  CategoryColor,
  CategoryConfig,
  PipelineType,
  ScraperType,
} from '../../types/api';
import { Block, Field, SelectInput, Switch, TextInput } from './fields';

export type PickDirHandler = (
  fieldPath: string,
  label: string,
  options?: {
    initialRef?: string;
    onSelected?: (ref: string) => void;
  },
) => void;

export interface CategorySectionProps {
  categories: CategoryConfig[];
  onChange: (next: CategoryConfig[]) => void;
  onPickDir: PickDirHandler;
  showTitle?: boolean;
}

type BoolOverride = 'default' | 'true' | 'false';

interface CategoryFormState {
  mode: 'add' | 'edit';
  editIndex: number;
  id: string;
  idTouched: boolean;
  name: string;
  enabled: boolean;
  color: CategoryColor;
  pipeline: PipelineType;
  scraper: ScraperType;
  inbox_dir: string;
  library_dir: string;
  dir_template: string;
  file_template: string;
  builtin: string;
  keywordsText: string;
  regex: string;
  coverMode: BoolOverride;
  nfoMode: BoolOverride;
}

function toBoolOverride(val: boolean | undefined): BoolOverride {
  if (val === true) return 'true';
  if (val === false) return 'false';
  return 'default';
}

function fromBoolOverride(mode: BoolOverride): boolean | undefined {
  if (mode === 'true') return true;
  if (mode === 'false') return false;
  return undefined;
}

function sanitizeSlug(raw: string): string {
  return raw.toLowerCase().replace(/[^a-z0-9_-]/g, '');
}

function formFromCategory(
  cat: CategoryConfig,
  mode: 'add' | 'edit',
  editIndex: number,
): CategoryFormState {
  return {
    mode,
    editIndex,
    id: cat.id,
    idTouched: mode === 'edit' || Boolean(cat.id),
    name: cat.name,
    enabled: cat.enabled,
    color: cat.color || 'sky',
    pipeline: cat.pipeline || 'clean',
    scraper: cat.scraper || '',
    inbox_dir: cat.inbox_dir || '',
    library_dir: cat.library_dir || '',
    dir_template: cat.dir_template || '',
    file_template: cat.file_template || '',
    builtin: cat.match_rules?.builtin || '',
    keywordsText: (cat.match_rules?.keywords ?? []).join(', '),
    regex: cat.match_rules?.regex || '',
    coverMode: toBoolOverride(cat.cover_enabled),
    nfoMode: toBoolOverride(cat.nfo_enabled),
  };
}

function blankCustomForm(): CategoryFormState {
  return {
    mode: 'add',
    editIndex: -1,
    id: '',
    idTouched: false,
    name: '',
    enabled: true,
    color: 'indigo',
    pipeline: 'clean',
    scraper: '',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    builtin: '',
    keywordsText: '',
    regex: '',
    coverMode: 'default',
    nfoMode: 'default',
  };
}

export function CategorySection({
  categories,
  onChange,
  onPickDir,
  showTitle = true,
}: CategorySectionProps) {
  const { presets } = useCategories();
  const availablePresets = presets.length > 0 ? presets : CATEGORY_PRESETS;
  const [form, setForm] = useState<CategoryFormState | null>(null);
  const [formError, setFormError] = useState('');

  const existingIds = new Set(categories.map((c) => c.id.toLowerCase()));

  const handleToggle = (index: number, enabled: boolean) => {
    const next = categories.map((item, i) =>
      i === index ? { ...item, enabled } : item,
    );
    onChange(next);
  };

  const handleMove = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= categories.length) return;
    const next = categories.map((item) => cloneCategory(item));
    const current = next[index]!;
    next[index] = next[target]!;
    next[target] = current;
    onChange(next);
  };

  const handleDelete = (index: number) => {
    if (categories.length <= 1) return;
    onChange(categories.filter((_, i) => i !== index));
  };

  const openPresetModal = (preset: CategoryConfig) => {
    setFormError('');
    setForm(formFromCategory(cloneCategory(preset), 'add', -1));
  };

  const openCustomModal = () => {
    setFormError('');
    setForm(blankCustomForm());
  };

  const openEditModal = (index: number) => {
    const target = categories[index];
    if (!target) return;
    setFormError('');
    setForm(formFromCategory(cloneCategory(target), 'edit', index));
  };

  const handleSubmitForm = () => {
    if (!form) return;
    const name = form.name.trim();
    const id = form.id.trim().toLowerCase();
    const libraryDir = form.library_dir.trim();

    if (!name) {
      setFormError('请输入分类名称');
      return;
    }
    if (!/^[a-z0-9][a-z0-9_-]*$/.test(id)) {
      setFormError('分类代号 仅支持小写字母、数字、- 和 _，且需以字母或数字开头');
      return;
    }
    const duplicate = categories.some(
      (cat, idx) => idx !== form.editIndex && cat.id.toLowerCase() === id,
    );
    if (duplicate) {
      setFormError(`分类代号「${id}」已存在，请更换`);
      return;
    }
    if (!libraryDir) {
      setFormError('请选择存放目录');
      return;
    }
    if (form.pipeline === 'scrape' && !form.scraper) {
      setFormError('请选择资料源');
      return;
    }

    const keywords = form.keywordsText
      .split(/[,，\n]/)
      .map((s) => s.trim())
      .filter(Boolean);

    const coverEnabled = fromBoolOverride(form.coverMode);
    const nfoEnabled = fromBoolOverride(form.nfoMode);

    const savedCat: CategoryConfig = {
      id,
      name,
      enabled: form.enabled,
      pipeline: form.pipeline,
      scraper: form.pipeline === 'scrape' ? form.scraper : '',
      inbox_dir: form.inbox_dir.trim(),
      library_dir: libraryDir,
      dir_template: form.dir_template.trim(),
      file_template: form.file_template.trim(),
      color: form.color,
      ...(coverEnabled !== undefined ? { cover_enabled: coverEnabled } : {}),
      ...(nfoEnabled !== undefined ? { nfo_enabled: nfoEnabled } : {}),
      match_rules: {
        builtin: form.builtin,
        keywords,
        regex: form.regex.trim(),
      },
    };

    if (form.mode === 'edit' && form.editIndex >= 0) {
      onChange(
        categories.map((cat, idx) => (idx === form.editIndex ? savedCat : cat)),
      );
    } else {
      onChange([...categories, savedCat]);
    }
    setForm(null);
    setFormError('');
  };

  return (
    <Block title={showTitle ? '存放目录' : undefined}>
      <div className="cat-list" data-testid="category-list">
        {categories.map((cat, index) => {
          const colorMeta = getCategoryColorMeta(cat.color);
          const setLibrary = (value: string) => {
            onChange(categories.map((item, i) =>
              i === index ? { ...item, library_dir: value } : item,
            ));
          };

          return (
            <div
              key={cat.id}
              className="cat-row folder-rule"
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
                    {!cat.enabled ? (
                      <span className="cat-row-muted">已停用</span>
                    ) : null}
                  </div>
                  {cat.inbox_dir && <span className="t-meta u-break-word">收件箱 {cat.inbox_dir}</span>}
                </div>
              </div>

              <div className="folder-choice">
                <TextInput
                  value={cat.library_dir}
                  mono
                  aria-label={`${cat.name}存放目录`}
                  placeholder="选择存放目录"
                  onChange={event => setLibrary(event.target.value)}
                />
                <Button
                  size="sm"
                  aria-label={`选择${cat.name}存放目录`}
                  onClick={() => onPickDir(`categories.${cat.id}.library_dir`, `${cat.name}存放目录`, {
                    initialRef: cat.library_dir,
                    onSelected: setLibrary,
                  })}
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  选择目录
                </Button>
              </div>
              <div className="cat-row-actions">
                <Switch
                  checked={cat.enabled}
                  onChange={(nextEnabled) => handleToggle(index, nextEnabled)}
                  ariaLabel={`启用分类 ${cat.name}`}
                />
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={index === 0}
                  aria-label={`上移 ${cat.name}`}
                  title="上移"
                  onClick={() => handleMove(index, -1)}
                >
                  <ArrowUp size={14} aria-hidden="true" />
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={index === categories.length - 1}
                  aria-label={`下移 ${cat.name}`}
                  title="下移"
                  onClick={() => handleMove(index, 1)}
                >
                  <ArrowDown size={14} aria-hidden="true" />
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  aria-label={`编辑 ${cat.name}`}
                  title="编辑"
                  onClick={() => openEditModal(index)}
                >
                  <Pencil size={14} aria-hidden="true" />
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={categories.length <= 1}
                  aria-label={`删除 ${cat.name}`}
                  title={categories.length <= 1 ? '至少保留一个分类' : '删除'}
                  onClick={() => handleDelete(index)}
                >
                  <Trash2 size={14} aria-hidden="true" />
                </Button>
              </div>
            </div>
          );
        })}
      </div>

      <details className="setup-fold">
        <summary>添加分类</summary>
        <div className="cat-preset-bar">
          {availablePresets.map((preset) => {
            if (existingIds.has(preset.id.toLowerCase())) return null;
            return (
              <Button
                key={preset.id}
                size="sm"
                title={`添加${preset.name}预设`}
                onClick={() => openPresetModal(preset)}
              >
                <Plus size={14} aria-hidden="true" />
                {preset.name}
              </Button>
            );
          })}
          <Button size="sm" variant="secondary" onClick={openCustomModal}>
            <Plus size={14} aria-hidden="true" />
            自定义
          </Button>
        </div>
      </details>

      <Modal
        open={form !== null}
        title={
          form?.mode === 'edit'
            ? `编辑分类 · ${form.name || form.id}`
            : '添加媒体分类'
        }
        className="cat-editor-dialog"
        onClose={() => {
          setForm(null);
          setFormError('');
        }}
        footer={
          <>
            <Button
              variant="secondary"
              onClick={() => {
                setForm(null);
                setFormError('');
              }}
            >
              取消
            </Button>
            <Button variant="primary" onClick={handleSubmitForm}>
              {form?.mode === 'edit' ? '应用更改' : '确认添加'}
            </Button>
          </>
        }
      >
        {form ? (
          <div className="cat-editor-body">
            <div className="cat-editor-grid">
              <Field label="分类名称" htmlFor="cat-ed-name">
                <TextInput
                  id="cat-ed-name"
                  type="text"
                  value={form.name}
                  placeholder="例如：欧美"
                  onChange={(e) => {
                    const name = e.target.value;
                    setForm((prev) => {
                      if (!prev) return prev;
                      const autoId =
                        prev.mode === 'add' && !prev.idTouched
                          ? sanitizeSlug(name)
                          : prev.id;
                      return { ...prev, name, id: autoId };
                    });
                  }}
                />
              </Field>

              <Field
                label="分类代号"
                htmlFor="cat-ed-id"
                hint={form.mode === 'edit' ? '保存后无法修改' : '小写字母/数字/-/_'}
              >
                <TextInput
                  id="cat-ed-id"
                  type="text"
                  mono
                  disabled={form.mode === 'edit'}
                  value={form.id}
                  placeholder="例如：western"
                  onChange={(e) =>
                    setForm((prev) =>
                      prev
                        ? {
                            ...prev,
                            id: sanitizeSlug(e.target.value),
                            idTouched: true,
                          }
                        : prev,
                    )
                  }
                />
              </Field>

              <div className="field-span-2">
                <Field label="专属收件箱（可选）" htmlFor="cat-ed-inbox">
                  <InlineRow gap="2">
                    <TextInput
                      id="cat-ed-inbox"
                      type="text"
                      mono
                      value={form.inbox_dir}
                      placeholder="留空使用共用收件箱"
                      onChange={(e) =>
                        setForm((prev) =>
                          prev ? { ...prev, inbox_dir: e.target.value } : prev,
                        )
                      }
                    />
                    <Button
                      size="sm"
                      onClick={() =>
                        onPickDir(
                          `categories.${form.id || 'new'}.inbox_dir`,
                          `${form.name || '分类'}收件箱`,
                          {
                            initialRef: form.inbox_dir,
                            onSelected: (ref) =>
                              setForm((prev) =>
                                prev ? { ...prev, inbox_dir: ref } : prev,
                              ),
                          },
                        )
                      }
                    >
                      <FolderOpen size={14} aria-hidden="true" />
                      浏览
                    </Button>
                  </InlineRow>
                </Field>
              </div>

              <div className="field-span-2">
                <Field label="存放目录（必填）" htmlFor="cat-ed-library">
                  <InlineRow gap="2">
                    <TextInput
                      id="cat-ed-library"
                      type="text"
                      mono
                      value={form.library_dir}
                      placeholder={`/media/${form.id || 'category'}`}
                      onChange={(e) =>
                        setForm((prev) =>
                          prev ? { ...prev, library_dir: e.target.value } : prev,
                        )
                      }
                    />
                    <Button
                      size="sm"
                      onClick={() =>
                        onPickDir(
                          `categories.${form.id || 'new'}.library_dir`,
                          `${form.name || '分类'}媒体库`,
                          {
                            initialRef: form.library_dir,
                            onSelected: (ref) =>
                              setForm((prev) =>
                                prev ? { ...prev, library_dir: ref } : prev,
                              ),
                          },
                        )
                      }
                    >
                      <FolderOpen size={14} aria-hidden="true" />
                      浏览
                    </Button>
                  </InlineRow>
                </Field>
              </div>
              <Field label="整理方式" htmlFor="cat-ed-pipeline">
                <SelectInput
                  id="cat-ed-pipeline"
                  value={form.pipeline}
                  onChange={(e) => {
                    const nextPipeline = e.target.value as PipelineType;
                    setForm((prev) =>
                      prev
                        ? {
                            ...prev,
                            pipeline: nextPipeline,
                            scraper:
                              nextPipeline === 'scrape'
                                ? prev.scraper || 'metatube'
                                : '',
                          }
                        : prev,
                    );
                  }}
                >
                  <option value="scrape">获取影片资料</option>
                  <option value="clean">整理文件名并提取封面</option>
                  <option value="archive">只归档</option>
                </SelectInput>
              </Field>

              <Field label="资料源" htmlFor="cat-ed-scraper">
                <SelectInput
                  id="cat-ed-scraper"
                  disabled={form.pipeline !== 'scrape'}
                  value={form.pipeline === 'scrape' ? form.scraper : ''}
                  onChange={(e) =>
                    setForm((prev) =>
                      prev
                        ? { ...prev, scraper: e.target.value as ScraperType }
                        : prev,
                    )
                  }
                >
                  {form.pipeline !== 'scrape' ? (
                    <option value="">无需获取资料</option>
                  ) : (
                    <>
                      <option value="metatube">MetaTube</option>
                      <option value="tpdb">ThePornDB (TPDB)</option>
                    </>
                  )}
                </SelectInput>
              </Field>
            </div>
            <details className="setup-fold">
              <summary>命名、识别与封面</summary>
              <div className="cat-editor-grid">
                <div className="field-span-2">
                  <Field label="分类色标">
                    <div className="cat-color-picker" role="group" aria-label="分类色标">
                      {CATEGORY_COLOR_OPTIONS.map((opt) => (
                        <button
                          key={opt.id}
                          type="button"
                          className="cat-color-chip"
                          aria-pressed={form.color === opt.id}
                          onClick={() =>
                            setForm((prev) => (prev ? { ...prev, color: opt.id } : prev))
                          }
                        >
                          <span
                            className="cat-color-dot"
                            style={{ backgroundColor: opt.dot }}
                            aria-hidden="true"
                          />
                          <span>{opt.label}</span>
                        </button>
                      ))}
                    </div>
                  </Field>
                </div>

                <Field label="目录命名模板" htmlFor="cat-ed-dir-tpl">
                  <TextInput
                    id="cat-ed-dir-tpl"
                    type="text"
                    mono
                    value={form.dir_template}
                    placeholder="留空使用默认模板"
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, dir_template: e.target.value } : prev,
                      )
                    }
                  />
                </Field>

                <Field label="文件命名模板" htmlFor="cat-ed-file-tpl">
                  <TextInput
                    id="cat-ed-file-tpl"
                    type="text"
                    mono
                    value={form.file_template}
                    placeholder="留空使用默认模板"
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, file_template: e.target.value } : prev,
                      )
                    }
                  />
                </Field>

                <Field label="内置识别规则" htmlFor="cat-ed-builtin">
                  <SelectInput
                    id="cat-ed-builtin"
                    value={form.builtin}
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, builtin: e.target.value } : prev,
                      )
                    }
                  >
                    <option value="">仅使用自定义规则或 AI</option>
                    <option value="jav_number">日区番号</option>
                    <option value="chinese">国产影片</option>
                    <option value="western">欧美站点与日期</option>
                    <option value="korean">韩国主播或韩语</option>
                    <option value="anime">动漫</option>
                  </SelectInput>
                </Field>

                <Field label="正则表达式（可选）" htmlFor="cat-ed-regex">
                  <TextInput
                    id="cat-ed-regex"
                    type="text"
                    mono
                    value={form.regex}
                    placeholder="(?i)\b(brazzers|blacked)\b"
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, regex: e.target.value } : prev,
                      )
                    }
                  />
                </Field>

                <div className="field-span-2">
                  <Field label="识别关键词（逗号分隔）" htmlFor="cat-ed-keywords">
                    <TextInput
                      id="cat-ed-keywords"
                      type="text"
                      value={form.keywordsText}
                      placeholder="例如：BJ, Afreeca, PandaTV, 韩国"
                      onChange={(e) =>
                        setForm((prev) =>
                          prev ? { ...prev, keywordsText: e.target.value } : prev,
                        )
                      }
                    />
                  </Field>
                </div>

                <Field label="封面" htmlFor="cat-ed-cover">
                  <SelectInput
                    id="cat-ed-cover"
                    value={form.coverMode}
                    onChange={(e) =>
                      setForm((prev) =>
                        prev
                          ? { ...prev, coverMode: e.target.value as BoolOverride }
                          : prev,
                      )
                    }
                  >
                    <option value="default">使用默认设置</option>
                    <option value="true">生成封面</option>
                    <option value="false">禁用封面</option>
                  </SelectInput>
                </Field>

                <Field label="影片信息文件（NFO）" htmlFor="cat-ed-nfo">
                  <SelectInput
                    id="cat-ed-nfo"
                    value={form.nfoMode}
                    onChange={(e) =>
                      setForm((prev) =>
                        prev
                          ? { ...prev, nfoMode: e.target.value as BoolOverride }
                          : prev,
                      )
                    }
                  >
                    <option value="default">使用默认设置</option>
                    <option value="true">生成 NFO</option>
                    <option value="false">禁用 NFO</option>
                  </SelectInput>
                </Field>
              </div>
            </details>

            {formError ? (
              <p className="cat-editor-error" role="alert">
                {formError}
              </p>
            ) : null}
          </div>
        ) : null}
      </Modal>
    </Block>
  );
}
