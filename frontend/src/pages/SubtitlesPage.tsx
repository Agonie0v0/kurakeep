import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Database,
  Download,
  Eye,
  FileText,
  FolderInput,
  Globe,
  Info,
  KeyRound,
  Languages,
  Loader2,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  Settings2,
  Sparkles,
  Subtitles,
  Wand2,
  X,
} from 'lucide-react';
import { InlineTaskProgress, useBgTask } from '../components/InlineTaskProgress';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Chip,
  Cluster,
  ConfirmDialog,
  EmptyState,
  FilterBar,
  InlineRow,
  Modal,
  PageHeader,
  Panel,
  ProgressBar,
  SearchInput,
  SectionTabs,
  Skeleton,
  Stack,
  TableWrap,
  type BadgeVariant,
} from '../components/ui';
import { ApiError, api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { formatBytes } from '../lib/format';
import type {
  AppConfigPatch,
  BgTaskSnapshot,
  CategoryConfig,
  MediaItem,
  MediaRoot,
  NavPage,
  OverwritePolicy,
  PublicAppConfig,
  RegisterDirtyGuard,
  SubtitleBackfillAllRequest,
  SubtitleBatchMatchItemResult,
  SubtitleConfig,
  SubtitleConfigPatch,
  SubtitleMatchedMedia,
  SubtitleOnlinePreview,
  SubtitleProviderInfo,
  SubtitleProvidersResponse,
  SubtitleSearchResult,
  SubtitleTabId,
  SubtitleTranslateMode,
} from '../types/api';
import {
  DEFAULT_SUBTITLE_CONFIG,
  MediaSubtitleSection,
} from './settings/MediaSection';
import './settings/setup.css';
import '../styles/subtitles.css';

export interface SubtitlesPageProps {
  activeTab: SubtitleTabId;
  onTabChange: (tab: SubtitleTabId) => void;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll?: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

function normalizeSubtitleConfig(raw?: Partial<SubtitleConfig>): SubtitleConfig {
  return {
    ...DEFAULT_SUBTITLE_CONFIG,
    ...(raw ?? {}),
    online_providers: raw?.online_providers ?? DEFAULT_SUBTITLE_CONFIG.online_providers,
    preferred_langs: raw?.preferred_langs ?? DEFAULT_SUBTITLE_CONFIG.preferred_langs,
    github_repos: raw?.github_repos ?? [],
    local_dirs: raw?.local_dirs ?? [],
    custom_sources: raw?.custom_sources ?? [],
    auto_translate: Boolean(raw?.auto_translate),
    translate_mode: raw?.translate_mode || 'zh-Hans',
    skip_hardcoded_sub: Boolean(raw?.skip_hardcoded_sub),
  };
}

function buildSubtitlePatchSnapshot(
  sub: SubtitleConfig,
  githubTokenInput = '',
): SubtitleConfigPatch {
  const normalized = normalizeSubtitleConfig(sub);
  const patch: SubtitleConfigPatch = {
    enabled: normalized.enabled,
    match_local: normalized.match_local,
    online_enabled: normalized.online_enabled,
    online_providers: normalized.online_providers,
    github_repos: normalized.github_repos,
    github_raw_base_url: (normalized.github_raw_base_url ?? '').trim(),
    local_dirs: normalized.local_dirs,
    subtitlecat_base_url: (normalized.subtitlecat_base_url ?? '').trim(),
    xunlei_base_url: (normalized.xunlei_base_url ?? '').trim(),
    custom_sources: (normalized.custom_sources ?? []).map((src) => ({
      ...src,
      id: src.id.trim(),
      name: src.name.trim(),
      url_template: src.url_template.trim(),
      list_path: (src.list_path ?? '').trim(),
      field_id: (src.field_id ?? '').trim(),
      field_title: (src.field_title ?? '').trim(),
      field_lang: (src.field_lang ?? '').trim(),
      field_filename: (src.field_filename ?? '').trim(),
      field_url: (src.field_url ?? '').trim(),
      field_downloads: (src.field_downloads ?? '').trim(),
    })),
    preferred_langs: normalized.preferred_langs,
    auto_backfill: normalized.auto_backfill,
    auto_translate: Boolean(normalized.auto_translate),
    translate_mode: normalized.translate_mode || 'zh-Hans',
    skip_hardcoded_sub: Boolean(normalized.skip_hardcoded_sub),
  };
  if (githubTokenInput.trim()) {
    patch.github_token = githubTokenInput.trim();
  }
  return patch;
}

const LANG_OPTIONS: ReadonlyArray<{ code: string; label: string }> = [
  { code: 'zh-Hans', label: '简中 zh-Hans' },
  { code: 'zh-Hant', label: '繁中 zh-Hant' },
  { code: 'zh', label: '中文 zh' },
  { code: 'ja', label: '日语 ja' },
  { code: 'en', label: '英语 en' },
];

const DEFAULT_LANGS = ['zh-Hans', 'zh-Hant', 'zh', 'ja'];
const QUICK_EXAMPLES = ['SSIS-001', 'ABP-123', 'IPZZ-526', 'FC2-PPV-1234567'] as const;
const BATCH_CHUNK_SIZE = 20;

const TRANSLATE_MODE_OPTIONS: ReadonlyArray<{
  value: Exclude<SubtitleTranslateMode, ''>;
  label: string;
  shortLabel: string;
}> = [
  { value: 'zh-Hans', label: '简体中文', shortLabel: '简中' },
  { value: 'zh-Hant', label: '繁体中文', shortLabel: '繁中' },
  { value: 'bilingual', label: '双语对照', shortLabel: '双语' },
];

function resultKey(r: Pick<SubtitleSearchResult, 'Provider' | 'ID' | 'Filename'>): string {
  return `${r.Provider}::${r.ID || r.Filename}`;
}

function isChineseLang(lang?: string): boolean {
  const clean = (lang || '').trim().toLowerCase();
  return (
    clean === 'zh' ||
    clean.startsWith('zh-') ||
    clean.startsWith('zh_') ||
    clean === 'chs' ||
    clean === 'cht' ||
    clean === 'cn' ||
    clean === 'zho' ||
    clean === 'chi'
  );
}

function formatLangDisplay(lang?: string): { label: string; variant: BadgeVariant } {
  const raw = (lang || '').trim();
  const low = raw.toLowerCase();
  if (!raw) return { label: '未知', variant: 'neutral' };
  if (low === 'zh-hans' || low === 'zh_cn' || low === 'zh-cn' || low === 'chs' || low === 'sc') {
    return { label: '简体中文', variant: 'ok' };
  }
  if (low === 'zh-hant' || low === 'zh_tw' || low === 'zh-tw' || low === 'cht' || low === 'tc') {
    return { label: '繁体中文', variant: 'ok' };
  }
  if (low === 'zh' || low === 'zho' || low === 'chi' || low === 'cn') {
    return { label: '中文', variant: 'ok' };
  }
  if (low === 'ja' || low === 'jp' || low === 'jpn') {
    return { label: '日语', variant: 'brand' };
  }
  if (low === 'en' || low === 'eng') {
    return { label: '英语', variant: 'neutral' };
  }
  if (low === 'ko' || low === 'kor') {
    return { label: '韩语', variant: 'neutral' };
  }
  return { label: raw, variant: 'neutral' };
}

function providerCategoryMeta(category?: string): { label: string; variant: BadgeVariant } {
  switch ((category || '').trim().toLowerCase()) {
    case 'jp_primary':
      return { label: '日区主力', variant: 'coral' };
    case 'archive':
      return { label: '仓库与离线', variant: 'ok' };
    case 'custom':
      return { label: '自定义源', variant: 'warn' };
    default:
      return { label: '扩展源', variant: 'neutral' };
  }
}

function fallbackProviderLabel(id: string): string {
  switch ((id || '').trim().toLowerCase()) {
    case 'subtitlecat':
      return 'SubtitleCat';
    case 'xunlei':
      return '迅雷云字幕';
    case 'github':
      return 'GitHub 字幕仓';
    case 'local_dir':
      return '本地字幕库';
    default:
      return id;
  }
}

function inferSubtitleFormat(result: SubtitleSearchResult): string {
  const explicit = (result.Format || '').trim().replace(/^\./, '').toUpperCase();
  if (explicit) return explicit;
  const name = (result.Filename || '').trim();
  const dotIdx = name.lastIndexOf('.');
  if (dotIdx > 0 && dotIdx < name.length - 1) {
    const ext = name.slice(dotIdx + 1).toUpperCase();
    if (ext.length <= 5 && /^[A-Z0-9]+$/.test(ext)) return ext;
  }
  return '';
}

function translateModeLabel(mode?: SubtitleTranslateMode | string): string {
  switch (mode) {
    case 'zh-Hans':
      return '简体中文';
    case 'zh-Hant':
      return '繁体中文';
    case 'bilingual':
      return '双语对照';
    default:
      return '不翻译';
  }
}

function detectDefaultJpCategory(categories: readonly CategoryConfig[]): string {
  const byBuiltin = categories.find(
    (c) => (c.match_rules?.builtin || '').toLowerCase() === 'jav_number',
  );
  if (byBuiltin) return byBuiltin.id;
  const byId = categories.find((c) => {
    const id = c.id.toLowerCase();
    return id === 'jp' || id === 'jav';
  });
  if (byId) return byId.id;
  return 'jav';
}

function isTimingLine(line: string): boolean {
  return (
    /^\d{2}:\d{2}:\d{2}[,.]\d{3}\s*-->\s*\d{2}:\d{2}:\d{2}[,.]\d{3}/.test(line.trim()) ||
    /^Dialogue:\s/i.test(line.trim())
  );
}

function readMetaNumber(meta: Record<string, unknown> | undefined, key: string): number {
  const val = meta?.[key];
  return typeof val === 'number' && Number.isFinite(val) && val > 0 ? val : 0;
}

function readMetaString(meta: Record<string, unknown> | undefined, key: string): string {
  const val = meta?.[key];
  return typeof val === 'string' ? val.trim() : '';
}

interface TranslateMenuState {
  result: SubtitleSearchResult;
  top: number;
  left: number;
}

export function SubtitlesPage({
  activeTab,
  onTabChange,
  onNavigate,
  onRefreshAll,
  registerDirtyGuard,
}: SubtitlesPageProps) {
  const toast = useToast();
  const { categories, getMeta: getCategoryMeta } = useCategories();

  // ---- 全库缺失字幕后台补全任务（跨 Tab / 刷新自动恢复） ----
  const loadMissingItemsRef = useRef<() => Promise<void>>(() => Promise.resolve());
  const backfillAllTask = useBgTask('subtitle_backfill', {
    onFinished: (snap) => {
      const translated = readMetaNumber(snap.meta, 'translated');
      const notFound = readMetaNumber(snap.meta, 'not_found');
      const strmSynced = readMetaNumber(snap.meta, 'strm_synced');
      const metaParts = [
        translated > 0 ? `机翻 ${translated} 部` : '',
        notFound > 0 ? `未找到 ${notFound} 部` : '',
        strmSynced > 0 ? `同步 STRM ${strmSynced} 部` : '',
      ].filter(Boolean);
      const errDetail = snap.errors?.slice(0, 2).join('；') || '';
      const detail = [...metaParts, errDetail].filter(Boolean).join(' · ') || undefined;

      if (snap.status === 'failed') {
        toast.error('全库字幕补全失败', snap.message || detail);
      } else if (snap.status === 'cancelled') {
        toast.warning(
          snap.message || `全库字幕补全已停止：成功 ${snap.succeeded} / ${snap.total}`,
          detail,
        );
      } else if (snap.failed > 0 && snap.succeeded === 0) {
        toast.error(snap.message || `全库字幕补全失败（${snap.failed} 部）`, detail);
      } else if (snap.failed > 0) {
        toast.warning(
          snap.message ||
            `全库字幕补全完成：成功 ${snap.succeeded} / ${snap.total}，失败 ${snap.failed}`,
          detail,
        );
      } else {
        toast.success(
          snap.message || `全库字幕补全完成：成功 ${snap.succeeded} / ${snap.total}`,
          detail,
        );
      }

      setSelectedMissingIds(new Set());
      void loadMissingItemsRef.current();
    },
  });

  // ---- 数据源与翻译器状态 ----
  const [providersInfo, setProvidersInfo] = useState<SubtitleProvidersResponse | null>(null);
  const [providersLoading, setProvidersLoading] = useState(true);
  const [providersError, setProvidersError] = useState('');
  const batchDefaultsInitializedRef = useRef(false);

  const loadProviders = useCallback(async () => {
    setProvidersLoading(true);
    setProvidersError('');
    try {
      const res = await api.getSubtitleProviders();
      setProvidersInfo(res);
      if (!batchDefaultsInitializedRef.current) {
        batchDefaultsInitializedRef.current = true;
        setBatchAutoTranslate(Boolean(res.auto_translate && res.translator_enabled));
        if (
          res.translate_mode === 'zh-Hans' ||
          res.translate_mode === 'zh-Hant' ||
          res.translate_mode === 'bilingual'
        ) {
          setBatchTranslateMode(res.translate_mode);
        }
      }
    } catch (err) {
      setProvidersError(err instanceof Error ? err.message : '读取字幕数据源状态失败');
    } finally {
      setProvidersLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  // ---- Tab 4: 字幕设置生命周期 ----
  const [configShell, setConfigShell] = useState<PublicAppConfig | null>(null);
  const [baselineSubtitleConfig, setBaselineSubtitleConfig] =
    useState<SubtitleConfig | null>(null);
  const [subtitleDraft, setSubtitleDraft] = useState<SubtitleConfig | null>(null);
  const [githubTokenInput, setGithubTokenInput] = useState('');
  const [loadingSubtitleConfig, setLoadingSubtitleConfig] = useState(true);
  const [savingSubtitleConfig, setSavingSubtitleConfig] = useState(false);
  const [confirmRefreshConfigOpen, setConfirmRefreshConfigOpen] = useState(false);

  const applySubtitleConfigSnapshot = useCallback((rawCfg: PublicAppConfig) => {
    const normalizedSub = normalizeSubtitleConfig(rawCfg.subtitle);
    setConfigShell({ ...rawCfg, subtitle: normalizedSub });
    setBaselineSubtitleConfig(normalizedSub);
    setSubtitleDraft(normalizedSub);
    setGithubTokenInput('');
  }, []);

  const loadSubtitleConfig = useCallback(async () => {
    setLoadingSubtitleConfig(true);
    try {
      applySubtitleConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取字幕设置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingSubtitleConfig(false);
    }
  }, [applySubtitleConfigSnapshot, toast]);

  useEffect(() => {
    void loadSubtitleConfig();
  }, [loadSubtitleConfig]);

  const handleDiscardSubtitleConfig = () => {
    if (!baselineSubtitleConfig) return;
    setSubtitleDraft(baselineSubtitleConfig);
    setGithubTokenInput('');
  };

  const handleSaveSubtitleConfig = async () => {
    if (!subtitleDraft || !baselineSubtitleConfig || savingSubtitleConfig) return;
    const subtitlePatch = changedFields(
      buildSubtitlePatchSnapshot(baselineSubtitleConfig, ''),
      buildSubtitlePatchSnapshot(subtitleDraft, githubTokenInput),
    );
    if (Object.keys(subtitlePatch).length === 0) {
      handleDiscardSubtitleConfig();
      return;
    }
    const patch: AppConfigPatch = { subtitle: subtitlePatch };
    setSavingSubtitleConfig(true);
    try {
      applySubtitleConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('subtitles-center');
      await Promise.allSettled([
        loadProviders(),
        ...(onRefreshAll ? [onRefreshAll()] : []),
      ]);
      toast.success('字幕设置已保存');
    } catch (err) {
      toast.error(
        '保存字幕设置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSavingSubtitleConfig(false);
    }
  };

  const isSubtitleDirty = Boolean(
    subtitleDraft &&
      baselineSubtitleConfig &&
      JSON.stringify(buildSubtitlePatchSnapshot(subtitleDraft, githubTokenInput)) !==
        JSON.stringify(buildSubtitlePatchSnapshot(baselineSubtitleConfig, '')),
  );
  const isSubtitleDirtyRef = useRef(isSubtitleDirty);
  isSubtitleDirtyRef.current = isSubtitleDirty;
  const savingSubtitleRef = useRef(savingSubtitleConfig);
  savingSubtitleRef.current = savingSubtitleConfig;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('subtitles', () => isSubtitleDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (
        source === 'subtitles-center' ||
        isSubtitleDirtyRef.current ||
        savingSubtitleRef.current
      ) {
        return;
      }
      void loadSubtitleConfig();
      void loadProviders();
    });
  }, [loadProviders, loadSubtitleConfig]);

  const subtitleSectionConfig = useMemo<PublicAppConfig | null>(
    () =>
      configShell && subtitleDraft
        ? { ...configShell, subtitle: subtitleDraft }
        : null,
    [configShell, subtitleDraft],
  );

  const providerMap = useMemo(() => {
    const map = new Map<string, SubtitleProviderInfo>();
    for (const p of providersInfo?.providers ?? []) {
      map.set(p.id.toLowerCase(), p);
    }
    return map;
  }, [providersInfo]);

  const enabledProvidersCount = useMemo(
    () => (providersInfo?.providers ?? []).filter((p) => p.enabled).length,
    [providersInfo],
  );
  const readyProvidersCount = useMemo(
    () =>
      (providersInfo?.providers ?? []).filter(
        (p) => p.enabled && (!p.requires_key || p.configured),
      ).length,
    [providersInfo],
  );

  // ---- Tab 1: 全网搜字幕 状态 ----
  const [searchNumber, setSearchNumber] = useState('');
  const [searchTitle, setSearchTitle] = useState('');
  const [selectedLangs, setSelectedLangs] = useState<string[]>(DEFAULT_LANGS);
  const [selectedProviders, setSelectedProviders] = useState<string[]>([]);
  const [searching, setSearching] = useState(false);
  const [hasSearched, setHasSearched] = useState(false);
  const [searchError, setSearchError] = useState('');
  const [results, setResults] = useState<SubtitleSearchResult[]>([]);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [queriedProviders, setQueriedProviders] = useState<string[]>([]);
  const [numberVariants, setNumberVariants] = useState<string[]>([]);
  const [matchedMedia, setMatchedMedia] = useState<SubtitleMatchedMedia[]>([]);
  const [pinnedMedia, setPinnedMedia] = useState<SubtitleMatchedMedia | null>(null);
  const [selectedMediaId, setSelectedMediaId] = useState<number | null>(null);

  // 应用到媒体库选项
  const [applyPart, setApplyPart] = useState<number>(0);
  const [applyOverwrite, setApplyOverwrite] = useState<OverwritePolicy>('overwrite');
  const [applySyncStrm, setApplySyncStrm] = useState<boolean>(true);
  const [busyActionKey, setBusyActionKey] = useState<string>('');

  // 翻译浮层菜单
  const [translateMenu, setTranslateMenu] = useState<TranslateMenuState | null>(null);
  const translateMenuRef = useRef<HTMLDivElement | null>(null);

  // 在线预览模态框
  const [previewTarget, setPreviewTarget] = useState<SubtitleSearchResult | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState('');
  const [previewData, setPreviewData] = useState<SubtitleOnlinePreview | null>(null);
  const [previewTranslateMode, setPreviewTranslateMode] =
    useState<SubtitleTranslateMode>('');
  const previewSeqRef = useRef(0);

  // 合并后的可选绑定媒体列表（优先保留从「日区缺字幕」带入的影片）
  const availableMatchedMedia = useMemo(() => {
    const out: SubtitleMatchedMedia[] = [];
    const seen = new Set<number>();
    if (pinnedMedia) {
      out.push(pinnedMedia);
      seen.add(pinnedMedia.id);
    }
    for (const m of matchedMedia) {
      if (!seen.has(m.id)) {
        out.push(m);
        seen.add(m.id);
      }
    }
    return out;
  }, [matchedMedia, pinnedMedia]);

  const selectedMedia = useMemo(
    () => availableMatchedMedia.find((m) => m.id === selectedMediaId) ?? null,
    [availableMatchedMedia, selectedMediaId],
  );

  // 翻译浮层关闭监听
  useEffect(() => {
    if (!translateMenu) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        translateMenuRef.current &&
        e.target instanceof Node &&
        translateMenuRef.current.contains(e.target)
      ) {
        return;
      }
      setTranslateMenu(null);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setTranslateMenu(null);
    };
    const onScroll = () => setTranslateMenu(null);
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    window.addEventListener('scroll', onScroll, true);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('scroll', onScroll, true);
    };
  }, [translateMenu]);

  const executeSearch = useCallback(
    async (opts?: {
      number?: string;
      title?: string;
      langs?: string[];
      providers?: string[];
      keepPinned?: SubtitleMatchedMedia | null;
    }) => {
      const num = (opts?.number ?? searchNumber).trim();
      const ttl = (opts?.title ?? searchTitle).trim();
      const langs = opts?.langs ?? selectedLangs;
      const provs = opts?.providers ?? selectedProviders;
      if (!num && !ttl) {
        toast.warning('请输入番号或标题关键词');
        return;
      }

      setSearching(true);
      setSearchError('');
      setWarnings([]);
      setTranslateMenu(null);

      try {
        const res = await api.searchSubtitles({
          ...(num ? { number: num } : {}),
          ...(ttl ? { title: ttl } : {}),
          ...(langs.length > 0 ? { langs } : {}),
          ...(provs.length > 0 ? { providers: provs } : {}),
        });
        const nextItems = Array.isArray(res.items) ? res.items : [];
        const nextMatched = Array.isArray(res.matched_media) ? res.matched_media : [];
        setResults(nextItems);
        setWarnings(Array.isArray(res.warnings) ? res.warnings : []);
        setQueriedProviders(
          Array.isArray(res.queried_providers) ? res.queried_providers : [],
        );
        setNumberVariants(Array.isArray(res.number_variants) ? res.number_variants : []);
        setMatchedMedia(nextMatched);
        setHasSearched(true);

        const activePin = opts && 'keepPinned' in opts ? opts.keepPinned ?? null : pinnedMedia;
        if (activePin) {
          setSelectedMediaId(activePin.id);
        } else if (nextMatched.length > 0) {
          setSelectedMediaId(nextMatched[0]!.id);
        } else {
          setSelectedMediaId(null);
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : '搜索在线字幕失败';
        setSearchError(msg);
        setResults([]);
        setHasSearched(true);
        toast.error('搜索字幕失败', msg);
      } finally {
        setSearching(false);
      }
    },
    [pinnedMedia, searchNumber, searchTitle, selectedLangs, selectedProviders, toast],
  );

  const handleSearchSubmit = (e: FormEvent) => {
    e.preventDefault();
    void executeSearch();
  };

  const toggleLang = (code: string) => {
    setSelectedLangs((prev) =>
      prev.includes(code) ? prev.filter((l) => l !== code) : [...prev, code],
    );
  };

  const toggleProviderFilter = (id: string) => {
    setSelectedProviders((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id],
    );
  };

  const openOnlinePreview = useCallback(
    async (cand: SubtitleSearchResult) => {
      const seq = ++previewSeqRef.current;
      setPreviewTarget(cand);
      setPreviewData(null);
      setPreviewError('');
      setPreviewLoading(true);
      setPreviewTranslateMode('');
      try {
        const data = await api.previewOnlineSubtitle({ result: cand, max_lines: 80 });
        if (seq === previewSeqRef.current) {
          setPreviewData(data);
        }
      } catch (err) {
        if (seq === previewSeqRef.current) {
          const msg = err instanceof Error ? err.message : '无法加载在线字幕预览';
          setPreviewError(msg);
          toast.error('加载字幕预览失败', msg);
        }
      } finally {
        if (seq === previewSeqRef.current) {
          setPreviewLoading(false);
        }
      }
    },
    [toast],
  );

  const handleDownloadLocal = useCallback(
    async (cand: SubtitleSearchResult, translateMode: SubtitleTranslateMode = '') => {
      const actionKey = `dl:${resultKey(cand)}:${translateMode}`;
      setBusyActionKey(actionKey);
      setTranslateMenu(null);
      try {
        const { filename } = await api.downloadSubtitleFile({
          result: cand,
          ...(translateMode ? { translate_mode: translateMode } : {}),
        });
        toast.success(
          translateMode
            ? `已翻译（${translateModeLabel(translateMode)}）并开始下载`
            : '字幕下载已开始',
          filename,
        );
      } catch (err) {
        toast.error('下载字幕失败', err instanceof Error ? err.message : undefined);
      } finally {
        setBusyActionKey('');
      }
    },
    [toast],
  );

  const handleApplyToMedia = useCallback(
    async (
      cand: SubtitleSearchResult,
      media: SubtitleMatchedMedia | null,
      translateMode: SubtitleTranslateMode = '',
    ) => {
      if (!media) {
        toast.warning('请先关联一部媒体库作品');
        return;
      }
      const actionKey = `apply:${resultKey(cand)}:${translateMode}`;
      setBusyActionKey(actionKey);
      setTranslateMenu(null);
      try {
        const saved = await api.downloadMediaSubtitle(media.id, {
          result: cand,
          ...(applyPart > 0 ? { part: applyPart } : {}),
          overwrite_policy: applyOverwrite,
          sync_strm: applySyncStrm,
          ...(translateMode ? { translate_mode: translateMode } : {}),
        });
        // 同步更新本地已匹配媒体项的字幕状态
        setMatchedMedia((prev) =>
          prev.map((m) => (m.id === media.id ? { ...m, has_subtitle: true } : m)),
        );
        setPinnedMedia((prev) =>
          prev && prev.id === media.id ? { ...prev, has_subtitle: true } : prev,
        );
        const notes = [
          saved.file_name,
          saved.translated ? '已完成翻译' : '',
          saved.strm_synced ? 'STRM 已同步' : '',
        ]
          .filter(Boolean)
          .join(' · ');
        toast.success(
          `已应用字幕到 ${media.number || media.title}`,
          notes || undefined,
        );
      } catch (err) {
        toast.error('应用字幕到媒体库失败', err instanceof Error ? err.message : undefined);
      } finally {
        setBusyActionKey('');
      }
    },
    [applyOverwrite, applyPart, applySyncStrm, toast],
  );

  const openTranslateMenu = (
    event: ReactMouseEvent<HTMLButtonElement>,
    cand: SubtitleSearchResult,
  ) => {
    event.stopPropagation();
    if (translateMenu && resultKey(translateMenu.result) === resultKey(cand)) {
      setTranslateMenu(null);
      return;
    }
    const rect = event.currentTarget.getBoundingClientRect();
    const menuWidth = 248;
    const estHeight = providersInfo?.translator_enabled ? 268 : 136;
    const left = Math.max(
      12,
      Math.min(rect.right - menuWidth, window.innerWidth - menuWidth - 12),
    );
    const spaceBelow = window.innerHeight - rect.bottom;
    const top =
      spaceBelow >= estHeight + 12
        ? rect.bottom + 6
        : Math.max(12, rect.top - estHeight - 6);
    setTranslateMenu({ result: cand, top, left });
  };

  // ---- Tab 2: 日区缺字幕 状态 ----
  const defaultJpCategory = useMemo(
    () => detectDefaultJpCategory(categories),
    [categories],
  );
  const [missingCategory, setMissingCategory] = useState<string>(() =>
    detectDefaultJpCategory(categories),
  );
  const [missingCategoryTouched, setMissingCategoryTouched] = useState(false);
  const [missingQueryInput, setMissingQueryInput] = useState('');
  const [missingQuery, setMissingQuery] = useState('');
  const [missingPage, setMissingPage] = useState(1);
  const [missingPageSize, setMissingPageSize] = useState(20);
  const [missingItems, setMissingItems] = useState<MediaItem[]>([]);
  const [missingTotal, setMissingTotal] = useState(0);
  const [missingLoading, setMissingLoading] = useState(false);
  const [missingError, setMissingError] = useState('');

  // 当 categories 晚一步从后端加载完成且用户尚未手动切过分类时，同步日区 ID
  useEffect(() => {
    if (!missingCategoryTouched && defaultJpCategory) {
      setMissingCategory(defaultJpCategory);
    }
  }, [defaultJpCategory, missingCategoryTouched]);

  // 批量匹配状态
  const [selectedMissingIds, setSelectedMissingIds] = useState<Set<number>>(new Set());
  const [batchAutoTranslate, setBatchAutoTranslate] = useState(false);
  const [batchTranslateMode, setBatchTranslateMode] =
    useState<Exclude<SubtitleTranslateMode, ''>>('zh-Hans');
  const [batchRunning, setBatchRunning] = useState(false);
  const [batchProgress, setBatchProgress] = useState<{ done: number; total: number }>({
    done: 0,
    total: 0,
  });
  const [batchResults, setBatchResults] = useState<
    Record<number, SubtitleBatchMatchItemResult>
  >({});
  const [batchSummary, setBatchSummary] = useState<{
    total: number;
    succeeded: number;
    translated: number;
    notFound: number;
    skipped: number;
    failed: number;
  } | null>(null);

  const loadMissingItems = useCallback(
    async (signal?: AbortSignal) => {
      setMissingLoading(true);
      setMissingError('');
      try {
        const res = await api.listMediaItems(
          {
            page: missingPage,
            page_size: missingPageSize,
            category_id: missingCategory || undefined,
            q: missingQuery.trim() || undefined,
            has_subtitle: false,
          },
          signal,
        );
        if (signal?.aborted) return;
        setMissingItems(Array.isArray(res.items) ? res.items : []);
        setMissingTotal(typeof res.total === 'number' ? res.total : 0);
      } catch (err) {
        if (signal?.aborted) return;
        setMissingError(err instanceof Error ? err.message : '读取缺字幕作品列表失败');
      } finally {
        if (!signal?.aborted) {
          setMissingLoading(false);
        }
      }
    },
    [missingCategory, missingPage, missingPageSize, missingQuery],
  );

  // 初始预加载一次缺字幕总数（便于 Tab badge 显示），且切换筛选/页码时刷新
  loadMissingItemsRef.current = () => loadMissingItems();

  useEffect(() => {
    const controller = new AbortController();
    void loadMissingItems(controller.signal);
    return () => controller.abort();
  }, [loadMissingItems]);

  // ---- 一键补全全部缺失字幕弹窗状态 ----
  const [backfillModalOpen, setBackfillModalOpen] = useState(false);
  const [mediaRoots, setMediaRoots] = useState<MediaRoot[]>([]);
  const [bfRootsLoading, setBfRootsLoading] = useState(false);
  const [bfCountsLoading, setBfCountsLoading] = useState(false);
  const [bfAllMissingCount, setBfAllMissingCount] = useState<number | null>(null);
  const [bfCatMissingCount, setBfCatMissingCount] = useState<number | null>(null);
  const [bfScope, setBfScope] = useState<'all' | 'category'>('all');
  const [bfRootId, setBfRootId] = useState<number>(0);
  const [bfProviders, setBfProviders] = useState<string[]>([]);
  const bfProvidersTouchedRef = useRef(false);
  const [bfAutoTranslate, setBfAutoTranslate] = useState(false);
  const [bfTranslateMode, setBfTranslateMode] =
    useState<Exclude<SubtitleTranslateMode, ''>>('zh-Hans');
  const [bfSyncStrm, setBfSyncStrm] = useState(true);
  const [bfSubmitting, setBfSubmitting] = useState(false);

  const openBackfillModal = useCallback(() => {
    setBfScope('all');
    setBfRootId(0);
    bfProvidersTouchedRef.current = false;
    setBfProviders(
      (providersInfo?.providers ?? []).filter((p) => p.enabled).map((p) => p.id),
    );
    const canTranslate = Boolean(providersInfo?.translator_enabled);
    setBfAutoTranslate(canTranslate && Boolean(providersInfo?.auto_translate));
    const defMode = providersInfo?.translate_mode;
    setBfTranslateMode(
      defMode === 'zh-Hans' || defMode === 'zh-Hant' || defMode === 'bilingual'
        ? defMode
        : 'zh-Hans',
    );
    setBfSyncStrm(true);
    setBackfillModalOpen(true);
    if (!providersInfo && !providersLoading) {
      void loadProviders();
    }
  }, [loadProviders, providersInfo, providersLoading]);

  // 如果打开弹窗时 providersInfo 尚未就绪，加载完成后自动补齐默认源勾选
  useEffect(() => {
    if (!backfillModalOpen || !providersInfo || bfProvidersTouchedRef.current) return;
    setBfProviders(providersInfo.providers.filter((p) => p.enabled).map((p) => p.id));
    if (!providersInfo.translator_enabled) {
      setBfAutoTranslate(false);
    }
  }, [backfillModalOpen, providersInfo]);

  // 刷新页面恢复带 root_id 的后台任务时，静默加载目录名以便展示
  const activeTaskMetaRootId = readMetaNumber(backfillAllTask.task?.meta, 'root_id');
  useEffect(() => {
    if (activeTaskMetaRootId <= 0 || mediaRoots.length > 0) return;
    let cancelled = false;
    void api
      .listMediaRoots()
      .then((res) => {
        if (!cancelled) setMediaRoots(Array.isArray(res.items) ? res.items : []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [activeTaskMetaRootId, mediaRoots.length]);

  // 打开弹窗时拉取索引目录列表
  useEffect(() => {
    if (!backfillModalOpen) return;
    let cancelled = false;
    setBfRootsLoading(true);
    void api
      .listMediaRoots()
      .then((res) => {
        if (!cancelled) {
          setMediaRoots(Array.isArray(res.items) ? res.items : []);
        }
      })
      .catch(() => {})
      .finally(() => {
        if (!cancelled) setBfRootsLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [backfillModalOpen]);

  // 打开弹窗或切换索引目录时，并行统计精准缺字幕数（口径与后端 ListAllMissingSubtitleItems 一致）
  useEffect(() => {
    if (!backfillModalOpen) return;
    const controller = new AbortController();
    setBfCountsLoading(true);
    const rootFilter = bfRootId > 0 ? bfRootId : undefined;
    const allPromise = api.listMediaItems(
      {
        has_subtitle: false,
        root_id: rootFilter,
        page: 1,
        page_size: 1,
      },
      controller.signal,
    );
    const catPromise = missingCategory
      ? api.listMediaItems(
          {
            has_subtitle: false,
            category_id: missingCategory,
            root_id: rootFilter,
            page: 1,
            page_size: 1,
          },
          controller.signal,
        )
      : Promise.resolve(null);

    void Promise.all([allPromise, catPromise])
      .then(([allRes, catRes]) => {
        if (controller.signal.aborted) return;
        setBfAllMissingCount(typeof allRes.total === 'number' ? allRes.total : 0);
        setBfCatMissingCount(
          catRes && typeof catRes.total === 'number' ? catRes.total : null,
        );
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        setBfAllMissingCount(null);
        setBfCatMissingCount(null);
      })
      .finally(() => {
        if (!controller.signal.aborted) setBfCountsLoading(false);
      });

    return () => controller.abort();
  }, [backfillModalOpen, bfRootId, missingCategory]);

  const toggleBfProvider = (id: string) => {
    bfProvidersTouchedRef.current = true;
    setBfProviders((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id],
    );
  };

  const handleStartBackfillAll = async () => {
    if (bfSubmitting || backfillAllTask.running) return;
    const allRegisteredProviders = providersInfo?.providers ?? [];
    if (allRegisteredProviders.length > 0 && bfProviders.length === 0) {
      toast.warning('请至少勾选一个参与补全的字幕源');
      return;
    }

    const canTranslate = Boolean(providersInfo?.translator_enabled);
    const useAutoTranslate = canTranslate && bfAutoTranslate;
    const payload: SubtitleBackfillAllRequest = {
      category_id: bfScope === 'category' && missingCategory ? missingCategory : '',
      ...(bfRootId > 0 ? { root_id: bfRootId } : {}),
      ...(bfProviders.length > 0 ? { providers: bfProviders } : {}),
      auto_translate: useAutoTranslate,
      translate_mode: useAutoTranslate ? bfTranslateMode : '',
      overwrite_policy: 'fill_missing',
      sync_strm: bfSyncStrm,
    };

    setBfSubmitting(true);
    try {
      const snap = await api.startSubtitleBackfillAll(payload);
      setBackfillModalOpen(false);
      if (snap.total === 0 && !snap.running) {
        toast.info(snap.message || '当前范围没有缺失字幕的作品');
        return;
      }
      backfillAllTask.adopt(snap);
      toast.success('已启动全库缺失字幕补全任务');
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setBackfillModalOpen(false);
        const data = err.data;
        if (data && typeof data === 'object' && 'kind' in data && 'status' in data) {
          backfillAllTask.adopt(data as BgTaskSnapshot);
        }
        void backfillAllTask.refresh();
        toast.info('全库字幕补全任务正在运行中');
        return;
      }
      toast.error(
        '启动全库字幕补全失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setBfSubmitting(false);
    }
  };

  const backfillTaskMeta = useMemo(() => {
    const task = backfillAllTask.task;
    if (!task || task.status === 'idle') return null;
    const meta = task.meta;
    const translated = readMetaNumber(meta, 'translated');
    const notFound = readMetaNumber(meta, 'not_found');
    const strmSynced = readMetaNumber(meta, 'strm_synced');
    const metaCategoryId = readMetaString(meta, 'category_id');
    const metaRootId = readMetaNumber(meta, 'root_id');
    const rootName =
      metaRootId > 0
        ? mediaRoots.find((r) => r.id === metaRootId)?.name || `索引目录 #${metaRootId}`
        : '';
    return {
      translated,
      notFound,
      strmSynced,
      scopeLabel: metaCategoryId ? getCategoryMeta(metaCategoryId).name : '全媒体库',
      rootName,
      hasStats:
        translated > 0 ||
        notFound > 0 ||
        strmSynced > 0 ||
        task.succeeded > 0 ||
        Boolean(metaCategoryId) ||
        metaRootId > 0,
    };
  }, [backfillAllTask.task, getCategoryMeta, mediaRoots]);

  const missingCategoryName = missingCategory
    ? getCategoryMeta(missingCategory).name
    : '';
  const selectedBackfillCount =
    bfScope === 'category' && missingCategory ? bfCatMissingCount : bfAllMissingCount;

  const missingTotalPages = Math.max(1, Math.ceil(missingTotal / missingPageSize));

  const allCurrentPageSelected =
    missingItems.length > 0 && missingItems.every((it) => selectedMissingIds.has(it.id));

  const toggleSelectAllCurrentPage = () => {
    setSelectedMissingIds((prev) => {
      const next = new Set(prev);
      if (allCurrentPageSelected) {
        for (const it of missingItems) next.delete(it.id);
      } else {
        for (const it of missingItems) next.add(it.id);
      }
      return next;
    });
  };

  const toggleSelectMissingItem = (id: number) => {
    setSelectedMissingIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const handleBatchMatch = async () => {
    const ids = Array.from(selectedMissingIds);
    if (ids.length === 0 || batchRunning) return;

    setBatchRunning(true);
    setBatchProgress({ done: 0, total: ids.length });
    setBatchSummary(null);

    const chunks: number[][] = [];
    for (let i = 0; i < ids.length; i += BATCH_CHUNK_SIZE) {
      chunks.push(ids.slice(i, i + BATCH_CHUNK_SIZE));
    }

    let totalDone = 0;
    let totalSucceeded = 0;
    let totalTranslated = 0;
    let totalNotFound = 0;
    let totalSkipped = 0;
    let totalFailed = 0;

    try {
      for (const chunk of chunks) {
        try {
          const res = await api.batchMatchSubtitles({
            item_ids: chunk,
            auto_translate: batchAutoTranslate,
            translate_mode: batchAutoTranslate ? batchTranslateMode : '',
            overwrite_policy: 'fill_missing',
          });
          const chunkResults = Array.isArray(res.results) ? res.results : [];
          setBatchResults((prev) => {
            const next = { ...prev };
            for (const r of chunkResults) {
              next[r.item_id] = r;
            }
            return next;
          });
          for (const r of chunkResults) {
            if (r.status === 'ok') {
              totalSucceeded += 1;
              if (r.translated) totalTranslated += 1;
            } else if (r.status === 'not_found') {
              totalNotFound += 1;
            } else if (r.status === 'skipped') {
              totalSkipped += 1;
            } else {
              totalFailed += 1;
            }
          }
          totalDone += chunk.length;
          setBatchProgress({ done: totalDone, total: ids.length });
        } catch (err) {
          const errMsg = err instanceof Error ? err.message : '批次请求失败';
          setBatchResults((prev) => {
            const next = { ...prev };
            for (const itemId of chunk) {
              const found = missingItems.find((m) => m.id === itemId);
              next[itemId] = {
                item_id: itemId,
                number: found?.number || '',
                title: found?.title || '',
                status: 'failed',
                error: errMsg,
              };
            }
            return next;
          });
          totalFailed += chunk.length;
          totalDone += chunk.length;
          setBatchProgress({ done: totalDone, total: ids.length });
        }
      }

      setBatchSummary({
        total: ids.length,
        succeeded: totalSucceeded,
        translated: totalTranslated,
        notFound: totalNotFound,
        skipped: totalSkipped,
        failed: totalFailed,
      });

      if (totalSucceeded > 0) {
        toast.success(
          `批量匹配完成：成功 ${totalSucceeded} / ${ids.length} 部`,
          totalTranslated > 0 ? `其中 ${totalTranslated} 部经翻译器自动转中字` : undefined,
        );
      } else if (totalFailed > 0) {
        toast.error(`批量匹配完成，失败 ${totalFailed} 部`);
      } else {
        toast.info('本批作品暂未检索到可用字幕');
      }
    } finally {
      setBatchRunning(false);
    }
  };

  const handleSearchSingleFromMissing = (item: MediaItem) => {
    const num = (item.number || item.original_number || '').trim();
    const ttl = (item.original_title || item.title || '').trim();
    const matched: SubtitleMatchedMedia = {
      id: item.id,
      number: num,
      title: item.title || item.original_title || '',
      category_id: item.category_id,
      has_subtitle: item.has_subtitle,
      target_dir: item.target_dir,
      year: item.year || undefined,
    };
    setSearchNumber(num);
    setSearchTitle(ttl);
    setPinnedMedia(matched);
    setSelectedMediaId(matched.id);
    onTabChange('search');
    void executeSearch({
      number: num,
      title: ttl,
      keepPinned: matched,
    });
  };

  const handleTestSingleProvider = (providerId: string) => {
    setSelectedProviders([providerId]);
    onTabChange('search');
  };

  // ---- 页头状态元信息 ----
  const headerMeta = providersInfo
    ? `${readyProvidersCount}/${providersInfo.providers.length} 数据源就绪 · ${
        providersInfo.translator_enabled
          ? `翻译器 ${providersInfo.translator_provider || '已启用'}`
          : '翻译器未启用'
      }`
    : undefined;

  return (
    <div
      className={`sub-page prism-view-glide${isSubtitleDirty ? ' is-dirty' : ''}`}
      data-testid="subtitles-page"
    >
      <PageHeader
        title="字幕中心"
        meta={headerMeta}
        actions={
          <InlineRow gap="2" wrap>
            {providersInfo ? (
              <>
                <Badge variant={providersInfo.online_enabled ? 'ok' : 'warn'}>
                  {providersInfo.online_enabled ? '在线检索已开启' : '在线检索未开启'}
                </Badge>
                <Badge variant={providersInfo.translator_enabled ? 'brand' : 'neutral'}>
                  {providersInfo.translator_enabled
                    ? `机翻就绪 · ${providersInfo.translator_provider || 'AI'}`
                    : '机翻未启用'}
                </Badge>
              </>
            ) : null}
            {activeTab === 'settings' ? (
              <Button
                size="sm"
                variant="ghost"
                loading={loadingSubtitleConfig}
                disabled={savingSubtitleConfig}
                onClick={() => {
                  if (isSubtitleDirty) setConfirmRefreshConfigOpen(true);
                  else void loadSubtitleConfig();
                }}
              >
                <RefreshCw size={14} aria-hidden="true" />
                刷新配置
              </Button>
            ) : (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => onTabChange('settings')}
              >
                <Settings2 size={14} aria-hidden="true" />
                字幕设置
              </Button>
            )}
            <Button
              size="sm"
              variant="primary"
              loading={backfillAllTask.running}
              disabled={backfillAllTask.running}
              onClick={openBackfillModal}
              data-testid="subtitles-backfill-all-btn"
            >
              {!backfillAllTask.running ? <Sparkles size={14} aria-hidden="true" /> : null}
              {backfillAllTask.running ? '全库补全中…' : '一键补全全部缺失'}
            </Button>
          </InlineRow>
        }
      />

      {/* 全库缺失字幕补全后台任务进度横幅 */}
      {backfillAllTask.task && backfillAllTask.task.status !== 'idle' ? (
        <div className="sub-bg-task-banner" data-testid="subtitles-backfill-progress">
          <InlineTaskProgress
            task={backfillAllTask.task}
            cancelling={backfillAllTask.cancelling}
            onCancel={() => void backfillAllTask.cancel()}
            onDismiss={() => void backfillAllTask.dismiss()}
            unitLabel="部"
            extraActions={
              !backfillAllTask.running ? (
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => void loadMissingItems()}
                >
                  <RefreshCw size={13} aria-hidden="true" />
                  刷新缺字幕列表
                </Button>
              ) : undefined
            }
          />
          {backfillTaskMeta && backfillTaskMeta.hasStats ? (
            <div className="sub-bg-task-meta" data-testid="subtitles-backfill-meta">
              <span className="t-meta">补全范围：</span>
              <Badge variant="neutral">{backfillTaskMeta.scopeLabel}</Badge>
              {backfillTaskMeta.rootName ? (
                <Badge variant="neutral">{backfillTaskMeta.rootName}</Badge>
              ) : null}
              {backfillAllTask.task.succeeded > 0 ? (
                <Badge variant="ok">已补全 {backfillAllTask.task.succeeded} 部</Badge>
              ) : null}
              {backfillTaskMeta.translated > 0 ? (
                <Badge variant="brand">机翻 {backfillTaskMeta.translated} 部</Badge>
              ) : null}
              {backfillTaskMeta.notFound > 0 ? (
                <Badge variant="warn">未找到 {backfillTaskMeta.notFound} 部</Badge>
              ) : null}
              {backfillTaskMeta.strmSynced > 0 ? (
                <Badge variant="ok">同步 STRM {backfillTaskMeta.strmSynced} 部</Badge>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      <SectionTabs<SubtitleTabId>
        id="subtitles"
        label="字幕中心子页签"
        active={activeTab}
        onChange={onTabChange}
        tabs={[
          { id: 'search', label: '全网搜字幕' },
          {
            id: 'missing',
            label: '日区缺字幕',
            badge: missingTotal > 0 ? missingTotal : undefined,
            warn: missingTotal > 0,
          },
          {
            id: 'sources',
            label: '数据源状态',
            badge: enabledProvidersCount > 0 ? enabledProvidersCount : undefined,
            dot: Boolean(providersInfo && !providersInfo.online_enabled),
            dotTone: 'warn',
          },
          {
            id: 'settings',
            label: '字幕设置',
            dot: isSubtitleDirty,
            dotTone: 'warn',
          },
        ]}
      />

      {/* ==================== Tab 1: 全网搜字幕 ==================== */}
      {activeTab === 'search' ? (
        <Stack gap="4" data-testid="subtitles-panel-search">
          {providersInfo && !providersInfo.online_enabled ? (
            <Callout
              tone="warn"
              icon={<AlertTriangle size={16} />}
              title="在线字幕搜索当前未启用"
              actions={
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onTabChange('settings')}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  前往开启在线字幕
                </Button>
              }
            >
              请先在「字幕设置」页签中启用在线字幕搜索，并按需配置数据源与凭据。
            </Callout>
          ) : null}

          <Panel
            title="多源字幕检索"
            className="crystal-lens"
            icon={<Subtitles size={16} className="u-accent" aria-hidden="true" />}
            actions={
              <Cluster gap="1">
                {QUICK_EXAMPLES.map((code) => (
                  <button
                    key={code}
                    type="button"
                    className="chip mono"
                    disabled={searching}
                    onClick={() => {
                      setSearchNumber(code);
                      setSearchTitle('');
                      setPinnedMedia(null);
                      void executeSearch({
                        number: code,
                        title: '',
                        keepPinned: null,
                      });
                    }}
                  >
                    {code}
                  </button>
                ))}
              </Cluster>
            }
          >
            <form onSubmit={handleSearchSubmit} className="sub-search-form">
              <div className="sub-search-inputs">
                <div className="sub-field">
                  <label className="sub-field-label" htmlFor="sub-center-number">
                    番号（主搜索词）
                  </label>
                  <SearchInput
                    id="sub-center-number"
                    className="u-w-full"
                    inputClassName="mono u-w-full"
                    value={searchNumber}
                    onChange={(val) => {
                      setSearchNumber(val);
                      if (!val.trim() && pinnedMedia) setPinnedMedia(null);
                    }}
                    placeholder="SSIS-001 / ABP-123 / FC2-PPV-1234567"
                    aria-label="输入番号"
                  />
                </div>

                <div className="sub-field">
                  <label className="sub-field-label" htmlFor="sub-center-title">
                    标题关键词（可选）
                  </label>
                  <SearchInput
                    id="sub-center-title"
                    className="u-w-full"
                    inputClassName="u-w-full"
                    value={searchTitle}
                    onChange={setSearchTitle}
                    placeholder="片名或演员名，辅助模糊匹配"
                    aria-label="输入标题关键词"
                  />
                </div>

                <Button
                  type="submit"
                  variant="primary"
                  loading={searching}
                  className="sub-search-submit"
                  data-testid="subtitles-search-btn"
                >
                  {!searching ? <Search size={14} aria-hidden="true" /> : null}
                  全网搜字幕
                </Button>
              </div>

              <div className="sub-filter-strip">
                <div className="sub-filter-row">
                  <span className="sub-filter-label">目标语言</span>
                  <div className="sub-chip-list">
                    {LANG_OPTIONS.map((lang) => {
                      const active = selectedLangs.includes(lang.code);
                      return (
                        <Chip
                          key={lang.code}
                          active={active}
                          onClick={() => toggleLang(lang.code)}
                        >
                          {lang.label}
                        </Chip>
                      );
                    })}
                    {selectedLangs.length > 0 ? (
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => setSelectedLangs([])}
                      >
                        不限语言
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => setSelectedLangs(DEFAULT_LANGS)}
                      >
                        恢复默认（中+日）
                      </button>
                    )}
                  </div>
                </div>

                <div className="sub-filter-row">
                  <span className="sub-filter-label">字幕数据源</span>
                  <div className="sub-chip-list">
                    <Chip
                      active={selectedProviders.length === 0}
                      onClick={() => setSelectedProviders([])}
                    >
                      全部启用源
                    </Chip>
                    {(providersInfo?.providers ?? []).map((p) => {
                      const active = selectedProviders.includes(p.id);
                      const ready = p.enabled && (!p.requires_key || p.configured);
                      const dotClass = ready
                        ? 'is-ready'
                        : p.enabled
                          ? 'is-warn'
                          : 'is-off';
                      const statusTip = ready
                        ? `${p.name}（已就绪）`
                        : p.enabled
                          ? `${p.name}（需要配置凭据）`
                          : `${p.name}（未启用）`;
                      return (
                        <Chip
                          key={p.id}
                          active={active}
                          className={!p.enabled ? 'is-dimmed' : undefined}
                          title={statusTip}
                          onClick={() => toggleProviderFilter(p.id)}
                        >
                          <span className={`sub-provider-dot ${dotClass}`} aria-hidden="true" />
                          {p.name}
                        </Chip>
                      );
                    })}
                  </div>
                </div>
              </div>
            </form>
          </Panel>

          {/* 智能媒体库匹配横幅 */}
          {availableMatchedMedia.length > 0 ? (
            <section
              className="panel crystal-lens sub-matched-banner"
              aria-label="智能匹配到的媒体库作品"
              data-testid="subtitles-matched-media"
            >
              <header className="sub-matched-head">
                <InlineRow gap="2" wrap>
                  <Sparkles size={15} className="u-accent" aria-hidden="true" />
                  <strong className="t-section">
                    已匹配媒体库作品（{availableMatchedMedia.length}）
                  </strong>
                  <span className="t-meta">
                    选中目标作品后，可在下方结果中一键「应用到库」或「翻译并应用」
                  </span>
                </InlineRow>
                {selectedMedia ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setSelectedMediaId(null);
                      setPinnedMedia(null);
                    }}
                  >
                    <X size={13} aria-hidden="true" />
                    取消关联
                  </Button>
                ) : null}
              </header>

              <div className="sub-matched-body">
                <div className="sub-matched-cards">
                  {availableMatchedMedia.map((media) => {
                    const isSelected = selectedMedia?.id === media.id;
                    const cat = getCategoryMeta(media.category_id);
                    return (
                      <button
                        key={media.id}
                        type="button"
                        className={`sub-media-card${isSelected ? ' is-selected' : ''}`}
                        aria-pressed={isSelected}
                        onClick={() => setSelectedMediaId(media.id)}
                      >
                        <InlineRow justify="between" gap="2">
                          <InlineRow gap="1" wrap>
                            {media.number ? (
                              <span className="badge b-accent mono">{media.number}</span>
                            ) : null}
                            <span className="badge">
                              <span
                                className="library-category-dot"
                                style={{ background: cat.colorMeta.dot }}
                                aria-hidden="true"
                              />
                              {cat.name}
                            </span>
                            {media.year ? (
                              <span className="badge mono">{media.year}</span>
                            ) : null}
                          </InlineRow>
                          <Badge variant={media.has_subtitle ? 'ok' : 'warn'}>
                            {media.has_subtitle ? '已有字幕' : '缺字幕'}
                          </Badge>
                        </InlineRow>
                        <div className="sub-media-card-title" title={media.title}>
                          {media.title || media.number || `#${media.id}`}
                        </div>
                        <div className="sub-media-card-path mono" title={media.target_dir}>
                          {media.target_dir || '—'}
                        </div>
                      </button>
                    );
                  })}
                </div>

                {selectedMedia ? (
                  <div className="sub-apply-options">
                    <span className="t-meta">
                      当前应用目标：
                      <strong className="u-ink mono">
                        {' '}
                        {selectedMedia.number || `#${selectedMedia.id}`}
                      </strong>
                      {selectedMedia.title ? ` · ${selectedMedia.title}` : ''}
                    </span>

                    <div className="sub-apply-controls">
                      <select
                        className="input is-sm"
                        aria-label="分段选择"
                        value={applyPart}
                        onChange={(e) => setApplyPart(Number(e.target.value))}
                      >
                        <option value={0}>分段：默认 / 整片</option>
                        <option value={1}>CD1（第 1 段）</option>
                        <option value={2}>CD2（第 2 段）</option>
                        <option value={3}>CD3（第 3 段）</option>
                        <option value={4}>CD4（第 4 段）</option>
                      </select>

                      <select
                        className="input is-sm"
                        aria-label="覆盖策略"
                        value={applyOverwrite}
                        onChange={(e) =>
                          setApplyOverwrite(e.target.value as OverwritePolicy)
                        }
                      >
                        <option value="overwrite">覆盖已有字幕</option>
                        <option value="fill_missing">仅补齐缺失</option>
                      </select>

                      <label className="kk-check-label">
                        <input
                          type="checkbox"
                          checked={applySyncStrm}
                          onChange={(e) => setApplySyncStrm(e.target.checked)}
                        />
                        同步更新 STRM
                      </label>
                    </div>
                  </div>
                ) : null}
              </div>
            </section>
          ) : null}

          {warnings.length > 0 ? (
            <Callout tone="warn" icon={<AlertTriangle size={16} />} title="检索提示与告警">
              <ul className="u-m-0" style={{ paddingLeft: '1.125rem' }}>
                {warnings.map((w, idx) => (
                  <li key={idx}>{w}</li>
                ))}
              </ul>
            </Callout>
          ) : null}

          {/* 搜索结果主面板 */}
          <Panel
            title="检索结果"
            className="crystal-lens"
            badge={
              hasSearched ? (
                <Badge variant={results.length > 0 ? 'brand' : 'neutral'}>
                  {results.length} 条
                </Badge>
              ) : undefined
            }
            flush
          >
            {hasSearched && (queriedProviders.length > 0 || numberVariants.length > 0) ? (
              <div className="sub-query-meta">
                {numberVariants.length > 0 ? (
                  <span className="sub-query-meta-group">
                    <span>尝试变体：</span>
                    {numberVariants.map((v) => (
                      <span key={v} className="badge mono">
                        {v}
                      </span>
                    ))}
                  </span>
                ) : null}
                {queriedProviders.length > 0 ? (
                  <span className="sub-query-meta-group">
                    <span>参与数据源：</span>
                    {queriedProviders.map((pid) => {
                      const info = providerMap.get(pid.toLowerCase());
                      return (
                        <span key={pid} className="badge">
                          {info?.name || fallbackProviderLabel(pid)}
                        </span>
                      );
                    })}
                  </span>
                ) : null}
              </div>
            ) : null}

            {searching ? (
              <div className="u-p-5 u-grid u-gap-3">
                <Skeleton size="row" />
                <Skeleton size="row" />
                <Skeleton size="row" />
                <Skeleton size="row" />
              </div>
            ) : searchError ? (
              <div className="u-p-4">
                <Callout
                  tone="danger"
                  title="检索失败"
                  actions={
                    <Button size="sm" onClick={() => void executeSearch()}>
                      重试
                    </Button>
                  }
                >
                  {searchError}
                </Callout>
              </div>
            ) : !hasSearched ? (
              <div className="u-p-5">
                <EmptyState
                  icon={<Subtitles size={22} />}
                  title="输入番号或片名开始全网搜字幕"
                  description="同时聚合 SubtitleCat、迅雷云字幕、GitHub 字幕仓与本地字幕库；找不到现成中字时，也可搜出日文字幕一键机翻为简中、繁中或双语。"
                />
              </div>
            ) : results.length === 0 ? (
              <div className="u-p-5">
                <EmptyState
                  icon={<Search size={22} />}
                  title="未找到匹配的字幕"
                  description="建议放宽目标语言（勾选日语 ja 后利用翻译器转中字）、取消数据源限定，或尝试仅输入核心番号再搜一次。"
                  actions={
                    <InlineRow gap="2">
                      {selectedProviders.length > 0 ? (
                        <Button
                          size="sm"
                          onClick={() => {
                            setSelectedProviders([]);
                            void executeSearch({ providers: [] });
                          }}
                        >
                          放宽至全部源重试
                        </Button>
                      ) : null}
                      {!selectedLangs.includes('ja') ? (
                        <Button
                          size="sm"
                          variant="primary"
                          onClick={() => {
                            const nextLangs = Array.from(new Set([...selectedLangs, 'ja']));
                            setSelectedLangs(nextLangs);
                            void executeSearch({ langs: nextLangs });
                          }}
                        >
                          加入日语源再搜
                        </Button>
                      ) : null}
                    </InlineRow>
                  }
                />
              </div>
            ) : (
              <TableWrap>
                <table className="tbl sub-result-table" data-testid="subtitles-results-table">
                  <thead>
                    <tr>
                      <th>来源</th>
                      <th>文件名 / 标题</th>
                      <th>语言</th>
                      <th>格式</th>
                      <th>匹配度 / 下载</th>
                      <th className="u-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {results.map((r) => {
                      const key = resultKey(r);
                      const pInfo = providerMap.get(r.Provider.toLowerCase());
                      const catMeta = providerCategoryMeta(pInfo?.category);
                      const langMeta = formatLangDisplay(r.Lang);
                      const fmt = inferSubtitleFormat(r);
                      const isZh = isChineseLang(r.Lang);
                      const scoreVal = typeof r.Score === 'number' ? r.Score : 0;
                      const scoreClass =
                        scoreVal >= 80 ? 'is-high' : scoreVal >= 50 ? 'is-mid' : 'is-low';
                      const isDownloading = busyActionKey === `dl:${key}:`;
                      const isApplying = busyActionKey === `apply:${key}:`;
                      const isTranslating =
                        busyActionKey.startsWith(`dl:${key}:zh`) ||
                        busyActionKey.startsWith(`dl:${key}:bilingual`) ||
                        busyActionKey.startsWith(`apply:${key}:zh`) ||
                        busyActionKey.startsWith(`apply:${key}:bilingual`);
                      const anyBusy = busyActionKey !== '';

                      return (
                        <tr key={key}>
                          <td>
                            <InlineRow gap="1" wrap>
                              <Badge variant={catMeta.variant}>
                                {pInfo?.name || fallbackProviderLabel(r.Provider)}
                              </Badge>
                            </InlineRow>
                          </td>
                          <td className="sub-result-name-cell">
                            <div className="sub-result-filename mono">
                              {r.Filename || r.Title || '未命名字幕'}
                            </div>
                            {r.Title && r.Title !== r.Filename ? (
                              <div className="sub-result-subtitle">{r.Title}</div>
                            ) : null}
                          </td>
                          <td>
                            <InlineRow gap="1" wrap>
                              <Badge variant={langMeta.variant}>{langMeta.label}</Badge>
                              {r.IsTranslated ? (
                                <span
                                  title={
                                    r.SourceLang
                                      ? `站点机翻（源语言：${r.SourceLang}）`
                                      : '站点自动机翻字幕'
                                  }
                                >
                                  <Badge variant="warn" className="u-nowrap">
                                    站点机翻
                                  </Badge>
                                </span>
                              ) : null}
                            </InlineRow>
                          </td>
                          <td>
                            {fmt ? <span className="badge mono">{fmt}</span> : <span className="t-meta">—</span>}
                          </td>
                          <td>
                            <InlineRow gap="2">
                              <span className={`sub-score-pill ${scoreClass}`}>
                                {scoreVal > 0 ? `${Math.round(scoreVal)} 分` : '—'}
                              </span>
                              {r.Downloads > 0 ? (
                                <span className="t-meta tnum">
                                  {r.Downloads.toLocaleString('en-US')} 次
                                </span>
                              ) : null}
                            </InlineRow>
                          </td>
                          <td className="sub-actions-cell u-right">
                            <div className="sub-actions-wrap">
                              <Button
                                size="sm"
                                variant="ghost"
                                title="在线预览前 80 行字幕"
                                disabled={anyBusy}
                                onClick={() => void openOnlinePreview(r)}
                              >
                                <Eye size={13} aria-hidden="true" />
                                预览
                              </Button>

                              <Button
                                size="sm"
                                variant="secondary"
                                loading={isDownloading}
                                disabled={anyBusy && !isDownloading}
                                title="下载字幕文件到本地"
                                onClick={() => void handleDownloadLocal(r)}
                              >
                                {!isDownloading ? <Download size={13} aria-hidden="true" /> : null}
                                下载
                              </Button>

                              <Button
                                size="sm"
                                variant="primary"
                                loading={isApplying}
                                disabled={!selectedMedia || (anyBusy && !isApplying)}
                                title={
                                  selectedMedia
                                    ? `应用到媒体库：${selectedMedia.number || selectedMedia.title}`
                                    : '未关联媒体库作品（请先输入库内番号或从「日区缺字幕」发起搜索）'
                                }
                                onClick={() => void handleApplyToMedia(r, selectedMedia)}
                              >
                                {!isApplying ? (
                                  <FolderInput size={13} aria-hidden="true" />
                                ) : null}
                                应用到库
                              </Button>

                              <Button
                                size="sm"
                                variant="secondary"
                                loading={isTranslating}
                                disabled={anyBusy && !isTranslating}
                                className={`sub-translate-btn${!isZh ? ' is-highlight' : ''}`}
                                aria-haspopup="menu"
                                aria-expanded={
                                  translateMenu
                                    ? resultKey(translateMenu.result) === key
                                    : false
                                }
                                title="使用翻译器转为简体/繁体/双语中字"
                                onClick={(e) => openTranslateMenu(e, r)}
                              >
                                {!isTranslating ? (
                                  <Languages size={13} aria-hidden="true" />
                                ) : null}
                                翻译
                                <ChevronDown size={12} aria-hidden="true" />
                              </Button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </Panel>
        </Stack>
      ) : null}

      {/* ==================== Tab 2: 日区缺字幕 ==================== */}
      {activeTab === 'missing' ? (
        <Stack gap="4" data-testid="subtitles-panel-missing">
          <Panel flush className="crystal-lens">
            <FilterBar
              border="bottom"
              ariaLabel="缺字幕作品筛选"
              filters={
                <>
                  <select
                    className="input is-sm"
                    aria-label="按分类筛选"
                    value={missingCategory}
                    onChange={(e) => {
                      setMissingCategoryTouched(true);
                      setMissingCategory(e.target.value);
                      setMissingPage(1);
                      setSelectedMissingIds(new Set());
                    }}
                  >
                    <option value="">全部分类</option>
                    {categories.map((cat) => (
                      <option key={cat.id} value={cat.id}>
                        {cat.name}
                      </option>
                    ))}
                  </select>

                  <SearchInput
                    size="sm"
                    value={missingQueryInput}
                    onChange={setMissingQueryInput}
                    onClear={() => {
                      setMissingQueryInput('');
                      setMissingQuery('');
                      setMissingPage(1);
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        setMissingQuery(missingQueryInput);
                        setMissingPage(1);
                      }
                    }}
                    placeholder="筛选番号 / 片名 / 演员…"
                    aria-label="筛选缺字幕作品"
                  />

                  <Button
                    size="sm"
                    onClick={() => {
                      setMissingQuery(missingQueryInput);
                      setMissingPage(1);
                    }}
                  >
                    筛选
                  </Button>
                </>
              }
              actions={
                <>
                  <select
                    className="input is-sm"
                    aria-label="每页显示条数"
                    value={missingPageSize}
                    onChange={(e) => {
                      setMissingPageSize(Number(e.target.value));
                      setMissingPage(1);
                    }}
                  >
                    <option value={20}>20 条 / 页</option>
                    <option value={50}>50 条 / 页</option>
                    <option value={100}>100 条 / 页</option>
                  </select>

                  <Button
                    size="sm"
                    loading={missingLoading}
                    disabled={batchRunning}
                    onClick={() => void loadMissingItems()}
                  >
                    <RefreshCw size={13} aria-hidden="true" />
                    刷新
                  </Button>

                  <Button
                    size="sm"
                    variant="primary"
                    loading={backfillAllTask.running}
                    disabled={backfillAllTask.running}
                    onClick={openBackfillModal}
                    data-testid="subtitles-missing-backfill-all-btn"
                  >
                    {!backfillAllTask.running ? (
                      <Sparkles size={13} aria-hidden="true" />
                    ) : null}
                    {backfillAllTask.running ? '全库补全中…' : '一键补全全部缺失'}
                  </Button>
                </>
              }
            />

            {/* 批量自动匹配栏 */}
            <div
              className={`sub-batch-bar${selectedMissingIds.size > 0 ? ' has-selection' : ''}`}
              data-testid="subtitles-batch-bar"
            >
              <InlineRow gap="2" wrap>
                <label className="kk-check-label">
                  <input
                    type="checkbox"
                    checked={allCurrentPageSelected}
                    disabled={missingItems.length === 0 || batchRunning}
                    onChange={toggleSelectAllCurrentPage}
                  />
                  全选当前页
                </label>
                <Badge variant={selectedMissingIds.size > 0 ? 'brand' : 'neutral'}>
                  已选 {selectedMissingIds.size} 部
                </Badge>
                {selectedMissingIds.size > 0 ? (
                  <button
                    type="button"
                    className="text-button"
                    disabled={batchRunning}
                    onClick={() => setSelectedMissingIds(new Set())}
                  >
                    清空选择
                  </button>
                ) : null}
              </InlineRow>

              <InlineRow gap="3" wrap>
                <label
                  className="kk-check-label"
                  title={
                    providersInfo?.translator_enabled
                      ? '找不到现成中文字幕时，自动检索日/英字幕并调用翻译器生成中字'
                      : '当前翻译器未启用，勾选后后端仅在翻译器可用时执行机翻'
                  }
                >
                  <input
                    type="checkbox"
                    checked={batchAutoTranslate}
                    disabled={batchRunning}
                    onChange={(e) => setBatchAutoTranslate(e.target.checked)}
                  />
                  无现成中字时自动机翻
                </label>

                {batchAutoTranslate ? (
                  <select
                    className="input is-sm"
                    aria-label="批量机翻模式"
                    value={batchTranslateMode}
                    disabled={batchRunning}
                    onChange={(e) =>
                      setBatchTranslateMode(
                        e.target.value as Exclude<SubtitleTranslateMode, ''>,
                      )
                    }
                  >
                    {TRANSLATE_MODE_OPTIONS.map((opt) => (
                      <option key={opt.value} value={opt.value}>
                        翻译模式：{opt.label}
                      </option>
                    ))}
                  </select>
                ) : null}

                {batchAutoTranslate && providersInfo && !providersInfo.translator_enabled ? (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => onNavigate('scraper', 'translate')}
                  >
                    翻译器未启用，去配置 →
                  </button>
                ) : null}

                <Button
                  size="sm"
                  variant="secondary"
                  loading={batchRunning}
                  disabled={selectedMissingIds.size === 0 || batchRunning}
                  onClick={() => void handleBatchMatch()}
                  data-testid="subtitles-batch-match-btn"
                >
                  {!batchRunning ? <Wand2 size={14} aria-hidden="true" /> : null}
                  {selectedMissingIds.size > 0
                    ? `批量匹配选中 (${selectedMissingIds.size})`
                    : '批量匹配选中'}
                </Button>
              </InlineRow>
            </div>

            {/* 批量执行进度条 */}
            {batchRunning ? (
              <div className="sub-batch-progress" role="status">
                <InlineRow justify="between" gap="2">
                  <InlineRow gap="2">
                    <Loader2 size={14} className="kk-spin u-accent" aria-hidden="true" />
                    <span className="t-item">
                      正在分片匹配中文字幕（单批最多 {BATCH_CHUNK_SIZE} 部）…
                    </span>
                  </InlineRow>
                  <span className="t-meta mono tnum">
                    {batchProgress.done} / {batchProgress.total}
                  </span>
                </InlineRow>
                <ProgressBar
                  value={
                    batchProgress.total > 0
                      ? (batchProgress.done / batchProgress.total) * 100
                      : 0
                  }
                  minVisible
                  ariaLabel="批量字幕匹配进度"
                />
              </div>
            ) : null}

            {/* 批量完成结果汇总 */}
            {!batchRunning && batchSummary ? (
              <div className="u-p-4 u-border-b">
                <Callout
                  tone={
                    batchSummary.failed > 0 && batchSummary.succeeded === 0
                      ? 'danger'
                      : batchSummary.succeeded > 0
                        ? 'ok'
                        : 'warn'
                  }
                  title={`批量匹配完成（共 ${batchSummary.total} 部）`}
                  actions={
                    <InlineRow gap="2">
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => {
                          setBatchSummary(null);
                          setBatchResults({});
                          setSelectedMissingIds(new Set());
                          void loadMissingItems();
                        }}
                      >
                        <RefreshCw size={13} aria-hidden="true" />
                        刷新缺字幕列表
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setBatchSummary(null)}
                      >
                        收起
                      </Button>
                    </InlineRow>
                  }
                >
                  <InlineRow gap="2" wrap>
                    <Badge variant="ok">成功 {batchSummary.succeeded}</Badge>
                    {batchSummary.translated > 0 ? (
                      <Badge variant="brand">机翻生成 {batchSummary.translated}</Badge>
                    ) : null}
                    {batchSummary.notFound > 0 ? (
                      <Badge variant="warn">未找到 {batchSummary.notFound}</Badge>
                    ) : null}
                    {batchSummary.skipped > 0 ? (
                      <Badge variant="neutral">跳过 {batchSummary.skipped}</Badge>
                    ) : null}
                    {batchSummary.failed > 0 ? (
                      <Badge variant="danger">失败 {batchSummary.failed}</Badge>
                    ) : null}
                  </InlineRow>
                </Callout>
              </div>
            ) : null}

            {/* 缺字幕作品表格 */}
            {missingLoading && missingItems.length === 0 ? (
              <div className="u-p-5 u-grid u-gap-3">
                <Skeleton size="row" />
                <Skeleton size="row" />
                <Skeleton size="row" />
                <Skeleton size="row" />
              </div>
            ) : missingError ? (
              <div className="u-p-4">
                <Callout
                  tone="danger"
                  title="读取缺字幕作品失败"
                  actions={
                    <Button size="sm" onClick={() => void loadMissingItems()}>
                      重试
                    </Button>
                  }
                >
                  {missingError}
                </Callout>
              </div>
            ) : missingItems.length === 0 ? (
              <div className="u-p-5">
                <EmptyState
                  icon={<CheckCircle2 size={22} />}
                  title="当前筛选条件下没有缺少字幕的作品"
                  description="太棒了！所有符合条件的作品均已拥有字幕，可切换其他分类或清空筛选词查看。"
                  actions={
                    missingCategory || missingQuery ? (
                      <Button
                        size="sm"
                        onClick={() => {
                          setMissingCategoryTouched(true);
                          setMissingCategory('');
                          setMissingQueryInput('');
                          setMissingQuery('');
                          setMissingPage(1);
                        }}
                      >
                        查看全部分类
                      </Button>
                    ) : undefined
                  }
                />
              </div>
            ) : (
              <TableWrap dimmed={missingLoading}>
                <table className="tbl" data-testid="subtitles-missing-table">
                  <thead>
                    <tr>
                      <th className="u-col-check">
                        <input
                          type="checkbox"
                          aria-label="全选当前页作品"
                          checked={allCurrentPageSelected}
                          disabled={batchRunning}
                          onChange={toggleSelectAllCurrentPage}
                        />
                      </th>
                      <th>番号</th>
                      <th>标题 / 演员</th>
                      <th>分类</th>
                      <th>年份 / 目录</th>
                      <th>匹配结果</th>
                      <th className="u-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {missingItems.map((item) => {
                      const checked = selectedMissingIds.has(item.id);
                      const cat = getCategoryMeta(item.category_id);
                      const batchRes = batchResults[item.id];
                      const actorsText = Array.isArray(item.actors)
                        ? item.actors.filter(Boolean).slice(0, 4).join('、')
                        : '';

                      return (
                        <tr key={item.id}>
                          <td>
                            <input
                              type="checkbox"
                              aria-label={`选择 ${item.number || item.title}`}
                              checked={checked}
                              disabled={batchRunning}
                              onChange={() => toggleSelectMissingItem(item.id)}
                            />
                          </td>
                          <td>
                            <span className="badge b-accent mono">
                              {item.number || item.original_number || `#${item.id}`}
                            </span>
                          </td>
                          <td className="u-max-w-cell-md">
                            <div className="sub-missing-title">
                              {item.translated_title || item.title || item.original_title || '—'}
                            </div>
                            {actorsText ? (
                              <div className="sub-missing-actors">{actorsText}</div>
                            ) : null}
                          </td>
                          <td>
                            <span className="badge">
                              <span
                                className="library-category-dot"
                                style={{ background: cat.colorMeta.dot }}
                                aria-hidden="true"
                              />
                              {cat.name}
                            </span>
                          </td>
                          <td className="u-max-w-cell-sm">
                            <div className="t-meta mono">
                              {item.year ? `${item.year} · ` : ''}
                              <span className="u-break-all" title={item.target_dir}>
                                {item.target_dir || '—'}
                              </span>
                            </div>
                          </td>
                          <td>
                            {batchRes ? (
                              <Stack gap="1">
                                <InlineRow gap="1" wrap>
                                  {batchRes.status === 'ok' ? (
                                    <Badge variant="ok">已匹配</Badge>
                                  ) : batchRes.status === 'not_found' ? (
                                    <Badge variant="warn">未找到</Badge>
                                  ) : batchRes.status === 'skipped' ? (
                                    <Badge variant="neutral">已跳过</Badge>
                                  ) : (
                                    <Badge variant="danger">失败</Badge>
                                  )}
                                  {batchRes.provider ? (
                                    <span className="badge mono">
                                      {providerMap.get(batchRes.provider.toLowerCase())?.name ||
                                        fallbackProviderLabel(batchRes.provider)}
                                    </span>
                                  ) : null}
                                  {batchRes.translated ? (
                                    <Badge variant="brand">已翻译</Badge>
                                  ) : null}
                                  {batchRes.strm_synced ? (
                                    <Badge variant="ok">STRM 同步</Badge>
                                  ) : null}
                                </InlineRow>
                                {batchRes.file_name ? (
                                  <span className="t-meta mono u-break-all">
                                    {batchRes.file_name}
                                  </span>
                                ) : batchRes.error ? (
                                  <span className="t-meta u-danger u-break-word">
                                    {batchRes.error}
                                  </span>
                                ) : null}
                              </Stack>
                            ) : (
                              <Badge variant="warn">缺字幕</Badge>
                            )}
                          </td>
                          <td className="u-right u-nowrap">
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={batchRunning}
                              onClick={() => handleSearchSingleFromMissing(item)}
                            >
                              <Search size={13} aria-hidden="true" />
                              单部搜字幕
                            </Button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}

            {/* 分页条 */}
            {missingTotal > 0 ? (
              <div className="sub-pagination">
                <span className="t-meta tnum">
                  共 {missingTotal.toLocaleString('en-US')} 部缺字幕作品 · 第 {missingPage} /{' '}
                  {missingTotalPages} 页
                </span>
                <InlineRow gap="2">
                  <Button
                    size="sm"
                    disabled={missingPage <= 1 || missingLoading || batchRunning}
                    onClick={() => setMissingPage((p) => Math.max(1, p - 1))}
                  >
                    <ChevronLeft size={14} aria-hidden="true" />
                    上一页
                  </Button>
                  <Button
                    size="sm"
                    disabled={
                      missingPage >= missingTotalPages || missingLoading || batchRunning
                    }
                    onClick={() =>
                      setMissingPage((p) => Math.min(missingTotalPages, p + 1))
                    }
                  >
                    下一页
                    <ChevronRight size={14} aria-hidden="true" />
                  </Button>
                </InlineRow>
              </div>
            ) : null}
          </Panel>
        </Stack>
      ) : null}

      {/* ==================== Tab 3: 数据源状态 ==================== */}
      {activeTab === 'sources' ? (
        <Stack gap="4" data-testid="subtitles-panel-sources">
          <Panel
            title="字幕引擎与翻译器状态"
            className="crystal-lens"
            icon={<Database size={16} className="u-accent" aria-hidden="true" />}
            actions={
              <InlineRow gap="2" wrap>
                <Button
                  size="sm"
                  variant="ghost"
                  loading={providersLoading}
                  onClick={() => void loadProviders()}
                >
                  <RefreshCw size={13} aria-hidden="true" />
                  刷新状态
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => onNavigate('scraper', 'translate')}
                >
                  <Languages size={13} aria-hidden="true" />
                  前往配置翻译器
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onTabChange('settings')}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  前往配置字幕源与密钥
                </Button>
              </InlineRow>
            }
          >
            {providersLoading && !providersInfo ? (
              <div className="sub-sources-kpi">
                <Skeleton size="card" />
                <Skeleton size="card" />
                <Skeleton size="card" />
                <Skeleton size="card" />
              </div>
            ) : providersError ? (
              <Callout
                tone="danger"
                title="读取数据源状态失败"
                actions={
                  <Button size="sm" onClick={() => void loadProviders()}>
                    重试
                  </Button>
                }
              >
                {providersError}
              </Callout>
            ) : providersInfo ? (
              <Stack gap="3">
                <div className="sub-sources-kpi">
                  <div className="sub-sources-kpi-cell">
                    <span className="t-label">在线字幕搜索</span>
                    <div className="sub-sources-kpi-val">
                      <Badge variant={providersInfo.online_enabled ? 'ok' : 'warn'}>
                        {providersInfo.online_enabled ? '已启用' : '未启用'}
                      </Badge>
                    </div>
                    <span className="t-meta">控制全网多源字幕聚合检索</span>
                  </div>

                  <div className="sub-sources-kpi-cell">
                    <span className="t-label">可用数据源</span>
                    <div className="sub-sources-kpi-val">
                      <span>
                        {readyProvidersCount} / {providersInfo.providers.length}
                      </span>
                      <Badge variant={readyProvidersCount > 0 ? 'ok' : 'warn'}>
                        已启用 {enabledProvidersCount}
                      </Badge>
                    </div>
                    <span className="t-meta">启用且凭据就绪的在线/本地源</span>
                  </div>

                  <div className="sub-sources-kpi-cell">
                    <span className="t-label">字幕翻译器</span>
                    <div className="sub-sources-kpi-val">
                      <Badge variant={providersInfo.translator_enabled ? 'brand' : 'neutral'}>
                        {providersInfo.translator_enabled ? '已启用' : '未启用'}
                      </Badge>
                      {providersInfo.translator_provider ? (
                        <span className="t-meta mono">
                          {providersInfo.translator_provider}
                        </span>
                      ) : null}
                    </div>
                    <span className="t-meta">用于将日/英字幕译为简中、繁中或双语</span>
                  </div>

                  <div className="sub-sources-kpi-cell">
                    <span className="t-label">自动机翻兜底</span>
                    <div className="sub-sources-kpi-val">
                      <Badge variant={providersInfo.auto_translate ? 'ok' : 'neutral'}>
                        {providersInfo.auto_translate ? '已开启' : '未开启'}
                      </Badge>
                      {providersInfo.auto_translate ? (
                        <span className="t-meta">
                          {translateModeLabel(providersInfo.translate_mode)}
                        </span>
                      ) : null}
                    </div>
                    <span className="t-meta">自动补齐时找不到中字自动机翻</span>
                  </div>
                </div>

                {Array.isArray(providersInfo.preferred_langs) &&
                providersInfo.preferred_langs.length > 0 ? (
                  <InlineRow gap="2" wrap>
                    <span className="t-label">默认优先语言：</span>
                    {providersInfo.preferred_langs.map((lang) => (
                      <span key={lang} className="badge mono">
                        {lang}
                      </span>
                    ))}
                  </InlineRow>
                ) : null}
              </Stack>
            ) : null}
          </Panel>

          <Panel
            title="全部内置与自定义字幕数据源"
            className="crystal-lens"
            badge={
              providersInfo ? (
                <Badge variant="neutral">{providersInfo.providers.length} 个源</Badge>
              ) : undefined
            }
          >
            {providersLoading && !providersInfo ? (
              <div className="sub-provider-grid">
                <Skeleton size="lg" />
                <Skeleton size="lg" />
                <Skeleton size="lg" />
              </div>
            ) : !providersInfo || providersInfo.providers.length === 0 ? (
              <EmptyState
                icon={<Globe size={22} />}
                title="暂无已注册字幕数据源"
                description="请检查后端配置或前往「字幕设置」添加内置/自定义字幕源。"
                actions={
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => onTabChange('settings')}
                  >
                    前往配置字幕源
                  </Button>
                }
              />
            ) : (
              <div className="sub-provider-grid" data-testid="subtitles-provider-grid">
                {providersInfo.providers.map((p) => {
                  const cat = providerCategoryMeta(p.category);
                  const ready = p.enabled && (!p.requires_key || p.configured);
                  return (
                    <article
                      key={p.id}
                      className={`sub-provider-card crystal-lens${
                        ready ? ' is-ready' : !p.enabled ? ' is-disabled' : ''
                      }`}
                    >
                      <div className="sub-provider-card-head">
                        <div className="sub-provider-card-title">
                          <span className="sub-provider-card-name">{p.name}</span>
                          <span className="t-meta mono">{p.id}</span>
                        </div>
                        <Badge variant={cat.variant}>{cat.label}</Badge>
                      </div>

                      <Cluster gap="1">
                        <Badge variant={p.enabled ? 'ok' : 'neutral'}>
                          {p.enabled ? '已启用' : '未启用'}
                        </Badge>
                        {p.requires_key ? (
                          <Badge variant={p.configured ? 'brand' : 'warn'}>
                            <KeyRound size={11} aria-hidden="true" />
                            {p.configured ? '凭据已配置' : '需要密钥/Token'}
                          </Badge>
                        ) : (
                          <Badge variant="neutral">免密钥直连</Badge>
                        )}
                      </Cluster>

                      <p className="sub-provider-card-desc">
                        {p.description || '支持多语言字幕检索与下载。'}
                      </p>

                      <div className="sub-provider-card-foot">
                        {ready ? (
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => handleTestSingleProvider(p.id)}
                          >
                            <Search size={13} aria-hidden="true" />
                            仅搜此源
                          </Button>
                        ) : (
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => onTabChange('settings')}
                          >
                            <Settings2 size={13} aria-hidden="true" />
                            去启用 / 配置密钥
                          </Button>
                        )}
                      </div>
                    </article>
                  );
                })}
              </div>
            )}
          </Panel>
        </Stack>
      ) : null}

      {/* ==================== Tab 4: 字幕设置 ==================== */}
      {activeTab === 'settings' ? (
        <Stack gap="4" data-testid="subtitles-panel-settings">
          {subtitleSectionConfig ? (
            <Panel className="crystal-lens">
              <MediaSubtitleSection
                config={subtitleSectionConfig}
                githubTokenInput={githubTokenInput}
                onChange={(next) =>
                  setSubtitleDraft(normalizeSubtitleConfig(next.subtitle))
                }
                onGithubTokenChange={setGithubTokenInput}
                onNavigate={onNavigate}
                hideCenterLink
              />
            </Panel>
          ) : loadingSubtitleConfig ? (
            <Panel>
              <Skeleton size="title" width="sm" />
              <Skeleton size="tall" />
            </Panel>
          ) : (
            <Panel>
              <div className="opt-row">
                <span className="t-meta">字幕设置尚未加载</span>
                <Button size="sm" onClick={() => void loadSubtitleConfig()}>
                  重新加载
                </Button>
              </div>
            </Panel>
          )}
        </Stack>
      ) : null}

      {/* ==================== 翻译下拉菜单浮层（Portal） ==================== */}
      {translateMenu
        ? createPortal(
            <div
              ref={translateMenuRef}
              role="menu"
              aria-label="翻译为中文字幕选项"
              className="sub-translate-menu"
              style={{ top: translateMenu.top, left: translateMenu.left }}
              data-testid="subtitles-translate-menu"
            >
              {providersInfo?.translator_enabled ? (
                <>
                  <div className="sub-menu-section-label">翻译并下载到本地</div>
                  {TRANSLATE_MODE_OPTIONS.map((opt) => (
                    <button
                      key={`dl-${opt.value}`}
                      type="button"
                      role="menuitem"
                      className="sub-menu-item"
                      onClick={() =>
                        void handleDownloadLocal(translateMenu.result, opt.value)
                      }
                    >
                      <span className="sub-menu-item-left">
                        <Download size={13} aria-hidden="true" />
                        译为{opt.shortLabel}并下载
                      </span>
                      <span className="t-meta mono">{opt.value}</span>
                    </button>
                  ))}

                  {selectedMedia ? (
                    <>
                      <div className="sub-menu-sep" role="separator" />
                      <div className="sub-menu-section-label">
                        翻译并应用到 {selectedMedia.number || `#${selectedMedia.id}`}
                      </div>
                      {TRANSLATE_MODE_OPTIONS.map((opt) => (
                        <button
                          key={`apply-${opt.value}`}
                          type="button"
                          role="menuitem"
                          className="sub-menu-item"
                          onClick={() =>
                            void handleApplyToMedia(
                              translateMenu.result,
                              selectedMedia,
                              opt.value,
                            )
                          }
                        >
                          <span className="sub-menu-item-left">
                            <FolderInput size={13} aria-hidden="true" />
                            译为{opt.shortLabel}并应用到库
                          </span>
                          <span className="t-meta mono">{opt.value}</span>
                        </button>
                      ))}
                    </>
                  ) : null}
                </>
              ) : (
                <div className="sub-menu-empty">
                  <span>
                    当前未启用翻译器。配置 OpenAI / DeepL / DeepLX / Google
                    后，可将日/英字幕一键译为简中、繁中或双语。
                  </span>
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => {
                      setTranslateMenu(null);
                      onNavigate('scraper', 'translate');
                    }}
                  >
                    <Languages size={13} aria-hidden="true" />
                    前往刮削中心 → 翻译与映射
                  </Button>
                </div>
              )}
            </div>,
            document.body,
          )
        : null}

      {/* ==================== 一键补全全部缺失字幕确认弹窗 ==================== */}
      <Modal
        open={backfillModalOpen}
        title="一键补全全部缺失字幕"
        className="sub-backfill-modal"
        close={() => {
          if (!bfSubmitting) setBackfillModalOpen(false);
        }}
        heading={
          <InlineRow gap="2" className="u-min-w-0">
            <Sparkles size={17} className="u-accent" aria-hidden="true" />
            <h2 className="trunc">一键补全全部缺失字幕</h2>
          </InlineRow>
        }
        footer={
          <div className="sub-preview-footer">
            <span className="t-meta tnum">
              {bfCountsLoading
                ? '正在统计缺失字幕数量…'
                : selectedBackfillCount !== null
                  ? `当前范围预计处理 ${selectedBackfillCount.toLocaleString('en-US')} 部缺字幕作品`
                  : '将在后台自动统计并逐部补全'}
            </span>
            <InlineRow gap="2" wrap>
              <Button
                variant="secondary"
                disabled={bfSubmitting}
                onClick={() => setBackfillModalOpen(false)}
              >
                取消
              </Button>
              <Button
                variant="primary"
                loading={bfSubmitting}
                disabled={bfSubmitting || backfillAllTask.running}
                onClick={() => void handleStartBackfillAll()}
                data-testid="subtitles-bf-submit-btn"
              >
                {!bfSubmitting ? <Sparkles size={14} aria-hidden="true" /> : null}
                立即开始后台补全
              </Button>
            </InlineRow>
          </div>
        }
      >
        <Stack gap="4" data-testid="subtitles-backfill-modal-body">
          {/* 1. 补全范围 */}
          <div className="sub-bf-section">
            <div className="sub-bf-section-head">
              <span className="sub-bf-section-title">1. 补全范围</span>
              <span className="t-meta">按与媒体库一致的缺字幕口径实时统计</span>
            </div>
            <div className="sub-bf-scope-grid" role="radiogroup" aria-label="补全范围">
              <button
                type="button"
                role="radio"
                aria-checked={bfScope === 'all'}
                className={`sub-bf-scope-card${bfScope === 'all' ? ' is-selected' : ''}`}
                disabled={bfSubmitting}
                onClick={() => setBfScope('all')}
                data-testid="subtitles-bf-scope-all"
              >
                <div className="sub-bf-scope-top">
                  <span className="sub-bf-scope-name">全媒体库所有缺字幕</span>
                  <Badge variant={bfScope === 'all' ? 'brand' : 'neutral'}>
                    {bfCountsLoading
                      ? '统计中…'
                      : bfAllMissingCount !== null
                        ? `共 ${bfAllMissingCount.toLocaleString('en-US')} 部`
                        : '—'}
                  </Badge>
                </div>
                <span className="t-meta">覆盖所有分类下缺失字幕的影片</span>
              </button>

              <button
                type="button"
                role="radio"
                aria-checked={bfScope === 'category'}
                className={`sub-bf-scope-card${bfScope === 'category' ? ' is-selected' : ''}`}
                disabled={bfSubmitting || !missingCategory}
                onClick={() => {
                  if (missingCategory) setBfScope('category');
                }}
                data-testid="subtitles-bf-scope-category"
              >
                <div className="sub-bf-scope-top">
                  <span className="sub-bf-scope-name">
                    {missingCategory
                      ? `仅${missingCategoryName}缺字幕`
                      : '仅当前分类缺字幕'}
                  </span>
                  <Badge
                    variant={
                      !missingCategory
                        ? 'neutral'
                        : bfScope === 'category'
                          ? 'brand'
                          : 'neutral'
                    }
                  >
                    {!missingCategory
                      ? '当前已在全部'
                      : bfCountsLoading
                        ? '统计中…'
                        : bfCatMissingCount !== null
                          ? `共 ${bfCatMissingCount.toLocaleString('en-US')} 部`
                          : '—'}
                  </Badge>
                </div>
                <span className="t-meta">
                  {missingCategory
                    ? `仅处理「${missingCategoryName}」分类中的缺失作品`
                    : '当前列表未限定分类，已默认选中全媒体库'}
                </span>
              </button>
            </div>
          </div>

          {/* 2. 索引目录（可选） */}
          <div className="sub-bf-section">
            <label className="sub-bf-section-title" htmlFor="sub-bf-root-select">
              2. 索引目录（可选）
            </label>
            <select
              id="sub-bf-root-select"
              className="input u-w-full"
              value={bfRootId}
              disabled={bfSubmitting || bfRootsLoading}
              onChange={(e) => setBfRootId(Number(e.target.value) || 0)}
              data-testid="subtitles-bf-root-select"
            >
              <option value={0}>
                全部索引目录{mediaRoots.length > 0 ? ` (${mediaRoots.length})` : ''}
              </option>
              {mediaRoots.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name} [{r.backend}]
                  {r.root_path ? ` · ${r.root_path}` : ''}
                </option>
              ))}
            </select>
          </div>

          {/* 3. 参与字幕源 */}
          <div className="sub-bf-section">
            <div className="sub-bf-section-head">
              <span className="sub-bf-section-title">3. 参与字幕源</span>
              {providersInfo && providersInfo.providers.length > 0 ? (
                <button
                  type="button"
                  className="text-button"
                  disabled={bfSubmitting}
                  onClick={() => {
                    bfProvidersTouchedRef.current = true;
                    setBfProviders(
                      providersInfo.providers.filter((p) => p.enabled).map((p) => p.id),
                    );
                  }}
                >
                  恢复全部已启用源
                </button>
              ) : null}
            </div>
            <div className="sub-chip-list" data-testid="subtitles-bf-providers">
              {(providersInfo?.providers ?? []).length === 0 ? (
                <span className="t-meta">将使用系统当前启用的全部字幕源</span>
              ) : (
                (providersInfo?.providers ?? []).map((p) => {
                  const active = bfProviders.includes(p.id);
                  const ready = p.enabled && (!p.requires_key || p.configured);
                  const dotClass = ready
                    ? 'is-ready'
                    : p.enabled
                      ? 'is-warn'
                      : 'is-off';
                  return (
                    <Chip
                      key={p.id}
                      active={active}
                      className={!p.enabled ? 'is-dimmed' : undefined}
                      disabled={bfSubmitting}
                      title={
                        ready
                          ? `${p.name}（已就绪）`
                          : p.enabled
                            ? `${p.name}（需要配置凭据）`
                            : `${p.name}（未启用）`
                      }
                      onClick={() => toggleBfProvider(p.id)}
                    >
                      <span className={`sub-provider-dot ${dotClass}`} aria-hidden="true" />
                      {p.name}
                    </Chip>
                  );
                })
              )}
            </div>
            {providersInfo && !providersInfo.online_enabled ? (
              <div className="sub-bf-inline-hint">
                <AlertTriangle size={13} className="u-warn" aria-hidden="true" />
                <span>在线字幕搜索尚未开启，可能仅会命中本地字幕库。</span>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => {
                    setBackfillModalOpen(false);
                    onTabChange('settings');
                  }}
                >
                  前往开启 →
                </button>
              </div>
            ) : null}
          </div>

          {/* 4. 翻译兜底与交付 */}
          <div className="sub-bf-section">
            <span className="sub-bf-section-title">4. 翻译兜底与交付</span>
            <div className="sub-bf-options-box">
              <div className="sub-bf-option-item">
                <label className="kk-check-label">
                  <input
                    type="checkbox"
                    checked={Boolean(providersInfo?.translator_enabled && bfAutoTranslate)}
                    disabled={bfSubmitting || !providersInfo?.translator_enabled}
                    onChange={(e) => setBfAutoTranslate(e.target.checked)}
                    data-testid="subtitles-bf-auto-translate"
                  />
                  <span>找不到现成中字时，自动机翻日/英字幕</span>
                </label>

                {providersInfo && !providersInfo.translator_enabled ? (
                  <div className="sub-bf-inline-hint">
                    <span>需先在刮削中心启用翻译器</span>
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => {
                        setBackfillModalOpen(false);
                        onNavigate('scraper', 'translate');
                      }}
                    >
                      前往刮削中心启用 →
                    </button>
                  </div>
                ) : null}

                {providersInfo?.translator_enabled && bfAutoTranslate ? (
                  <div className="sub-bf-translate-modes">
                    <span className="t-meta">输出模式：</span>
                    <div className="sub-chip-list">
                      {TRANSLATE_MODE_OPTIONS.map((opt) => (
                        <Chip
                          key={opt.value}
                          active={bfTranslateMode === opt.value}
                          disabled={bfSubmitting}
                          onClick={() => setBfTranslateMode(opt.value)}
                        >
                          {opt.label}
                        </Chip>
                      ))}
                    </div>
                  </div>
                ) : null}
              </div>

              <label className="kk-check-label">
                <input
                  type="checkbox"
                  checked={bfSyncStrm}
                  disabled={bfSubmitting}
                  onChange={(e) => setBfSyncStrm(e.target.checked)}
                  data-testid="subtitles-bf-sync-strm"
                />
                <span>补全后同步写入本地 STRM 目录</span>
              </label>
            </div>
          </div>

          {/* 底部温和说明 */}
          <div className="sub-bf-note" role="note">
            <Info size={14} className="u-accent" aria-hidden="true" />
            <span>
              后台按顺序逐部补全（每部间隔 400ms 防上游限流），关闭页面不会中断，可随时取消。
            </span>
          </div>
        </Stack>
      </Modal>

      {/* ==================== 在线字幕预览模态框 ==================== */}
      <Modal
        open={previewTarget !== null}
        title={`字幕预览 · ${previewTarget?.Filename || previewTarget?.Title || ''}`}
        className="sub-preview-modal"
        close={() => setPreviewTarget(null)}
        heading={
          <InlineRow gap="2" className="u-min-w-0">
            <FileText size={17} className="u-accent" aria-hidden="true" />
            <h2 className="trunc">
              {previewTarget?.Filename || previewTarget?.Title || '在线字幕预览'}
            </h2>
          </InlineRow>
        }
        footer={
          <div className="sub-preview-footer">
            <InlineRow gap="2" wrap>
              {providersInfo?.translator_enabled ? (
                <select
                  className="input is-sm"
                  aria-label="下载或应用时翻译模式"
                  value={previewTranslateMode}
                  onChange={(e) =>
                    setPreviewTranslateMode(e.target.value as SubtitleTranslateMode)
                  }
                >
                  <option value="">原样保存（不翻译）</option>
                  <option value="zh-Hans">译为简体中文</option>
                  <option value="zh-Hant">译为繁体中文</option>
                  <option value="bilingual">译为双语对照</option>
                </select>
              ) : null}
            </InlineRow>

            <InlineRow gap="2" wrap>
              <Button variant="secondary" onClick={() => setPreviewTarget(null)}>
                关闭
              </Button>
              {previewTarget ? (
                <Button
                  variant="secondary"
                  loading={busyActionKey.startsWith(`dl:${resultKey(previewTarget)}:`)}
                  disabled={busyActionKey !== ''}
                  onClick={() =>
                    void handleDownloadLocal(previewTarget, previewTranslateMode)
                  }
                >
                  <Download size={14} aria-hidden="true" />
                  {previewTranslateMode
                    ? `译为${translateModeLabel(previewTranslateMode)}下载`
                    : '下载到本地'}
                </Button>
              ) : null}
              {previewTarget && selectedMedia ? (
                <Button
                  variant="primary"
                  loading={busyActionKey.startsWith(`apply:${resultKey(previewTarget)}:`)}
                  disabled={busyActionKey !== ''}
                  onClick={() =>
                    void handleApplyToMedia(
                      previewTarget,
                      selectedMedia,
                      previewTranslateMode,
                    )
                  }
                >
                  <FolderInput size={14} aria-hidden="true" />
                  应用到 {selectedMedia.number || `#${selectedMedia.id}`}
                </Button>
              ) : null}
            </InlineRow>
          </div>
        }
      >
        {previewLoading ? (
          <Stack gap="2">
            <Skeleton size="row" />
            <Skeleton size="tall" />
          </Stack>
        ) : previewError ? (
          <Callout
            tone="danger"
            title="无法预览该字幕"
            actions={
              previewTarget ? (
                <Button size="sm" onClick={() => void openOnlinePreview(previewTarget)}>
                  重试
                </Button>
              ) : undefined
            }
          >
            {previewError}
          </Callout>
        ) : previewData ? (
          <Stack gap="3">
            <div className="sub-preview-meta">
              {previewTarget ? (
                <Badge variant="brand">
                  {providerMap.get(previewTarget.Provider.toLowerCase())?.name ||
                    fallbackProviderLabel(previewTarget.Provider)}
                </Badge>
              ) : null}
              {previewTarget ? (
                <Badge variant={formatLangDisplay(previewTarget.Lang).variant}>
                  {formatLangDisplay(previewTarget.Lang).label}
                </Badge>
              ) : null}
              <span className="badge mono">编码 {previewData.encoding || 'UTF-8'}</span>
              <span className="badge mono">
                格式 {(previewData.format || 'SRT').toUpperCase()}
              </span>
              <span className="badge tnum">{previewData.cues} 条时间轴</span>
              <span className="badge tnum">
                共 {previewData.total_lines} 行
                {previewData.truncated ? `（预览前 ${previewData.lines.length} 行）` : ''}
              </span>
              {previewData.size > 0 ? (
                <span className="badge tnum">{formatBytes(previewData.size)}</span>
              ) : null}
            </div>

            <div className="sub-preview-code" data-testid="subtitles-preview-lines">
              {(previewData.lines ?? []).length === 0 ? (
                <div className="u-p-4 t-meta u-center-text">字幕内容为空</div>
              ) : (
                previewData.lines.map((line, index) => (
                  <div
                    key={index}
                    className={`sub-preview-line${isTimingLine(line) ? ' is-timing' : ''}`}
                  >
                    <span className="sub-preview-lineno">{index + 1}</span>
                    <span className="sub-preview-text">{line || ' '}</span>
                  </div>
                ))
              )}
            </div>
          </Stack>
        ) : null}
      </Modal>

      {isSubtitleDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="字幕设置未保存更改">
          <span className="kk-dirty-bar-text">字幕设置有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            {activeTab !== 'settings' ? (
              <Button
                size="sm"
                variant="ghost"
                disabled={savingSubtitleConfig}
                onClick={() => onTabChange('settings')}
              >
                查看设置
              </Button>
            ) : null}
            <Button
              size="sm"
              variant="secondary"
              disabled={savingSubtitleConfig}
              onClick={handleDiscardSubtitleConfig}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingSubtitleConfig}
              data-testid="subtitles-settings-save"
              onClick={() => void handleSaveSubtitleConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存字幕设置
            </Button>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={confirmRefreshConfigOpen}
        title="放弃未保存的更改并刷新？"
        tone="warning"
        confirmLabel="放弃并刷新"
        description="刷新配置将从服务端重新读取并覆盖当前未保存的字幕设置草稿。"
        onCancel={() => setConfirmRefreshConfigOpen(false)}
        onConfirm={() => {
          setConfirmRefreshConfigOpen(false);
          void loadSubtitleConfig();
        }}
      />
    </div>
  );
}

export default SubtitlesPage;
