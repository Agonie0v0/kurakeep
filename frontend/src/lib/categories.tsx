import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { api } from './api';
import type {
  CategoryColor,
  CategoryConfig,
  OrganizeMode,
  PipelineType,
  ScraperType,
} from '../types/api';

export interface CategoryColorMeta {
  id: CategoryColor;
  label: string;
  dot: string;
  bg: string;
  border: string;
  text: string;
}

export const CATEGORY_COLOR_OPTIONS: readonly CategoryColorMeta[] = [
  {
    id: 'sky',
    label: '晴蓝',
    dot: 'var(--accent)',
    bg: 'var(--accent-soft)',
    border: 'color-mix(in oklch, var(--accent) 32%, transparent)',
    text: 'var(--accent)',
  },
  {
    id: 'rose',
    label: '玫红',
    dot: 'var(--jav)',
    bg: 'var(--jav-soft)',
    border: 'color-mix(in oklch, var(--jav) 30%, transparent)',
    text: 'var(--jav)',
  },
  {
    id: 'amber',
    label: '琥珀',
    dot: 'var(--warn)',
    bg: 'var(--warn-soft)',
    border: 'color-mix(in oklch, var(--warn) 32%, transparent)',
    text: 'var(--warn)',
  },
  {
    id: 'violet',
    label: '紫罗兰',
    dot: 'var(--violet)',
    bg: 'var(--violet-soft)',
    border: 'color-mix(in oklch, var(--violet) 30%, transparent)',
    text: 'var(--violet)',
  },
  {
    id: 'emerald',
    label: '翠绿',
    dot: 'var(--ok)',
    bg: 'var(--ok-soft)',
    border: 'color-mix(in oklch, var(--ok) 30%, transparent)',
    text: 'var(--ok)',
  },
  {
    id: 'teal',
    label: '青碧',
    dot: 'var(--cn)',
    bg: 'var(--cn-soft)',
    border: 'color-mix(in oklch, var(--cn) 30%, transparent)',
    text: 'var(--cn)',
  },
  {
    id: 'indigo',
    label: '靛蓝',
    dot: 'color-mix(in oklch, var(--accent) 48%, var(--violet))',
    bg: 'color-mix(in oklch, var(--accent-soft) 50%, var(--violet-soft))',
    border: 'color-mix(in oklch, var(--violet) 32%, var(--accent-line))',
    text: 'color-mix(in oklch, var(--accent) 48%, var(--violet))',
  },
  {
    id: 'slate',
    label: '岩灰',
    dot: 'var(--muted)',
    bg: 'var(--surface-3)',
    border: 'var(--line)',
    text: 'var(--ink-2)',
  },
];

const COLOR_MAP = new Map<string, CategoryColorMeta>(
  CATEGORY_COLOR_OPTIONS.map((item) => [item.id, item]),
);

export function getCategoryColorMeta(color?: string): CategoryColorMeta {
  return COLOR_MAP.get(color || '') ?? COLOR_MAP.get('slate')!;
}

export const DEFAULT_CATEGORIES: CategoryConfig[] = [
  {
    id: 'jav',
    name: '日区',
    enabled: true,
    pipeline: 'scrape',
    scraper: 'builtin',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    color: 'sky',
    organize_mode: 'move',
    match_rules: {
      builtin: 'jav_number',
      keywords: [],
      regex: '',
    },
  },
  {
    id: 'cn',
    name: '国产',
    enabled: true,
    pipeline: 'clean',
    scraper: '',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    color: 'rose',
    organize_mode: 'move',
    match_rules: {
      builtin: 'chinese',
      keywords: [],
      regex: '',
    },
  },
];

export const CATEGORY_PRESETS: CategoryConfig[] = [
  {
    id: 'western',
    name: '欧美',
    enabled: true,
    pipeline: 'scrape',
    scraper: 'tpdb',
    inbox_dir: '',
    library_dir: '',
    dir_template: '{studio}/{date} {title}',
    file_template: '{studio} - {date} - {title}',
    color: 'amber',
    organize_mode: 'move',
    match_rules: {
      builtin: 'western',
      keywords: [],
      regex: '',
    },
  },
  {
    id: 'kr',
    name: '韩国',
    enabled: true,
    pipeline: 'clean',
    scraper: '',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    color: 'violet',
    organize_mode: 'move',
    match_rules: {
      builtin: 'korean',
      keywords: ['BJ', 'Afreeca', 'PandaTV', '韩国'],
      regex: '',
    },
  },
  {
    id: 'anime',
    name: '动漫',
    enabled: true,
    pipeline: 'clean',
    scraper: '',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    color: 'emerald',
    organize_mode: 'move',
    match_rules: {
      builtin: 'anime',
      keywords: ['里番', '动漫', 'Hentai', 'OVA'],
      regex: '',
    },
  },
  {
    id: 'jav_amateur',
    name: '日区素人',
    enabled: true,
    pipeline: 'clean',
    scraper: '',
    inbox_dir: '',
    library_dir: '',
    dir_template: '',
    file_template: '',
    color: 'teal',
    cover_enabled: true,
    nfo_enabled: true,
    translate_title: true,
    organize_mode: 'move',
    match_rules: {
      builtin: '',
      keywords: [],
      regex: '',
    },
  },
];

export function cloneCategory(cat: CategoryConfig): CategoryConfig {
  return {
    ...cat,
    ...(Array.isArray(cat.scraper_providers)
      ? { scraper_providers: [...cat.scraper_providers] }
      : {}),
    match_rules: {
      builtin: cat.match_rules?.builtin ?? '',
      keywords: Array.isArray(cat.match_rules?.keywords)
        ? [...cat.match_rules.keywords]
        : [],
      regex: cat.match_rules?.regex ?? '',
    },
  };
}

export function cloneCategories(cats: readonly CategoryConfig[]): CategoryConfig[] {
  return cats.map(cloneCategory);
}

export function normalizeCategoriesList(
  raw?: readonly CategoryConfig[] | null,
): CategoryConfig[] {
  if (!Array.isArray(raw) || raw.length === 0) {
    return cloneCategories(DEFAULT_CATEGORIES);
  }
  return raw.map((cat) => cloneCategory(cat));
}

export interface CategoryMeta {
  id: string;
  name: string;
  enabled: boolean;
  pipeline: PipelineType;
  scraper: ScraperType;
  color: CategoryColor;
  colorMeta: CategoryColorMeta;
  config?: CategoryConfig;
}

const KNOWN_BY_ID = new Map<string, CategoryConfig>(
  [...DEFAULT_CATEGORIES, ...CATEGORY_PRESETS].map((c) => [c.id, c]),
);

export function getCategoryMeta(
  cats: readonly CategoryConfig[],
  id: string,
): CategoryMeta {
  const cleanId = (id || '').trim().toLowerCase();
  const matched =
    cats.find((c) => c.id.toLowerCase() === cleanId) ?? KNOWN_BY_ID.get(cleanId);
  if (matched) {
    const color = matched.color || 'slate';
    return {
      id: matched.id,
      name: matched.name || matched.id,
      enabled: matched.enabled,
      pipeline: matched.pipeline,
      scraper: matched.scraper,
      color,
      colorMeta: getCategoryColorMeta(color),
      config: cats.find((c) => c.id.toLowerCase() === cleanId),
    };
  }
  return {
    id: cleanId,
    name: cleanId || '待分类',
    enabled: false,
    pipeline: 'clean',
    scraper: '',
    color: 'slate',
    colorMeta: getCategoryColorMeta('slate'),
  };
}

export function formatRouteLabel(
  cats: readonly CategoryConfig[],
  route: string,
): string {
  const clean = (route || '').trim().toLowerCase();
  if (!clean) return '默认路由';
  if (clean === 'mixed') return '混合收件箱';
  const found = cats.find((c) => c.id.toLowerCase() === clean) ?? KNOWN_BY_ID.get(clean);
  if (found) return `${found.name}收件箱`;
  return route;
}

export function getCategoryPipeline(
  cats: readonly CategoryConfig[],
  id: string,
): PipelineType {
  return getCategoryMeta(cats, id).pipeline;
}

export function isScrapeCategory(
  cats: readonly CategoryConfig[],
  id: string,
): boolean {
  return getCategoryPipeline(cats, id) === 'scrape';
}

export function pipelineLabel(pipeline: PipelineType | string): string {
  switch (pipeline) {
    case 'scrape':
      return '匹配影片资料';
    case 'clean':
      return '清洗抽帧';
    case 'archive':
      return '轻整理';
    default:
      return pipeline || '轻整理';
  }
}

export function scraperLabel(scraper: ScraperType | string): string {
  switch (scraper) {
    case 'builtin':
      return '内置多源刮削';
    case 'tpdb':
      return 'ThePornDB';
    case 'stashdb':
      return 'StashDB';
    default:
      return '无';
  }
}

export function organizeModeLabel(mode?: OrganizeMode | string): string {
  switch (mode) {
    case 'copy':
      return '复制';
    case 'hardlink':
      return '硬链接';
    case 'symlink':
      return '软链接';
    case 'inplace':
      return '原地整理';
    case 'reorganize':
      return '按模板重整';
    case 'move':
    default:
      return '移动';
  }
}

export interface CategoryContextValue {
  categories: CategoryConfig[];
  enabledCategories: CategoryConfig[];
  presets: CategoryConfig[];
  loaded: boolean;
  setCategories: (next: readonly CategoryConfig[]) => void;
  refreshCategories: () => Promise<void>;
  getMeta: (id: string) => CategoryMeta;
}

const DEFAULT_CTX: CategoryContextValue = {
  categories: DEFAULT_CATEGORIES,
  enabledCategories: DEFAULT_CATEGORIES,
  presets: CATEGORY_PRESETS,
  loaded: false,
  setCategories: () => {},
  refreshCategories: async () => {},
  getMeta: (id: string) => getCategoryMeta(DEFAULT_CATEGORIES, id),
};

const CategoryContext = createContext<CategoryContextValue>(DEFAULT_CTX);

export interface CategoryProviderProps {
  externalCategories?: readonly CategoryConfig[] | null;
  onCategoriesChange?: (next: CategoryConfig[]) => void;
  children: ReactNode;
}

export function CategoryProvider({
  externalCategories,
  onCategoriesChange,
  children,
}: CategoryProviderProps) {
  const [internalCategories, setInternalCategories] = useState<CategoryConfig[]>(
    () => normalizeCategoriesList(externalCategories),
  );
  const [presets, setPresets] = useState<CategoryConfig[]>(() =>
    cloneCategories(CATEGORY_PRESETS),
  );
  const [loaded, setLoaded] = useState<boolean>(Boolean(externalCategories?.length));

  useEffect(() => {
    let cancelled = false;
    void api
      .getCategoryPresets()
      .then((res) => {
        if (cancelled) return;
        if (Array.isArray(res?.items) && res.items.length > 0) {
          setPresets(res.items.map((item) => cloneCategory(item)));
        }
      })
      .catch(() => {
        // fallback to local CATEGORY_PRESETS on error
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (externalCategories && externalCategories.length > 0) {
      setInternalCategories(normalizeCategoriesList(externalCategories));
      setLoaded(true);
    }
  }, [externalCategories]);

  const setCategories = useCallback(
    (next: readonly CategoryConfig[]) => {
      const normalized = normalizeCategoriesList(next);
      setInternalCategories(normalized);
      setLoaded(true);
      onCategoriesChange?.(normalized);
    },
    [onCategoriesChange],
  );

  const refreshCategories = useCallback(async () => {
    try {
      const cfg = await api.getConfig();
      setCategories(cfg.categories ?? DEFAULT_CATEGORIES);
    } catch {
      // keep existing fallback categories on transient network error
    }
  }, [setCategories]);

  useEffect(() => {
    if (externalCategories === undefined) {
      void refreshCategories();
    }
  }, [externalCategories, refreshCategories]);

  const categories = internalCategories;
  const enabledCategories = useMemo(
    () => categories.filter((c) => c.enabled),
    [categories],
  );

  const getMeta = useCallback(
    (id: string) => getCategoryMeta([...categories, ...presets], id),
    [categories, presets],
  );

  const value = useMemo<CategoryContextValue>(
    () => ({
      categories,
      enabledCategories,
      presets,
      loaded,
      setCategories,
      refreshCategories,
      getMeta,
    }),
    [categories, enabledCategories, getMeta, loaded, presets, refreshCategories, setCategories],
  );

  return (
    <CategoryContext.Provider value={value}>{children}</CategoryContext.Provider>
  );
}

export function useCategories(): CategoryContextValue {
  return useContext(CategoryContext);
}
