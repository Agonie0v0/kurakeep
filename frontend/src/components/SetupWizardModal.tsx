import { useCallback, useEffect, useMemo, useRef, useState, type JSX } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCircle2,
  FolderOpen,
  Globe,
  HardDrive,
  Play,
  QrCode,
  Rocket,
  ShieldAlert,
  Sparkles,
  TestTube2,
  Tv,
} from 'lucide-react';
import { api } from '../lib/api';
import {
  CATEGORY_PRESETS,
  cloneCategory,
  getCategoryColorMeta,
  pipelineLabel,
} from '../lib/categories';
import { notifyConfigUpdated } from '../lib/configSync';
import type {
  AppConfigPatch,
  BackendType,
  CategoryConfig,
  EmbyTestResponse,
  NavPage,
  PublicAppConfig,
  PublicEmbyConfig,
  PublicStrmConfig,
  StorageTestResponse,
} from '../types/api';
import {
  applyCategoriesSync,
  hasDriveAccess,
  hasOrganizingFolders,
  resolveFallbackCategories,
} from '../pages/settings/StorageSection';
import {
  DEFAULT_STRM_CONFIG,
  normalizeStrmConfig,
} from '../pages/settings/StrmSection';
import { DEFAULT_EMBY_CONFIG } from '../pages/settings/EmbySection';
import { P115QRLoginModal } from '../pages/settings/P115QRLoginModal';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Field,
  ResultNote,
  SecretStatusExtra,
  SwitchRow,
  TextArea,
  TextInput,
} from '../pages/settings/fields';
import { DirPickerDialog } from './DirPickerDialog';
import { LocalDirPickerDialog } from './LocalDirPickerDialog';
import { useToast } from './Toast';
import {
  Badge,
  Button,
  Callout,
  InlineRow,
  Modal,
  Segmented,
  Skeleton,
  Stack,
} from './ui';
import '../styles/setup-wizard.css';

export interface SetupWizardModalProps {
  open: boolean;
  defaultPassword?: boolean;
  defaultCredentials?: boolean;
  onClose: () => void;
  onDismiss: () => Promise<void> | void;
  onCompleted: () => Promise<void> | void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type WizardStep = 1 | 2 | 3 | 4;
type FolderSetupMode = 'unified' | 'per_category';
type LaunchMode = 'live_auto' | 'dry_run';

interface DirPickerRequest {
  title: string;
  initialRef: string;
  onSelect: (ref: string) => void;
}

interface LocalDirPickerRequest {
  title: string;
  initialPath: string;
  onSelect: (path: string) => void;
}

const WIZARD_STEPS: readonly { step: WizardStep; title: string }[] = [
  { step: 1, title: '1. 连接存储' },
  { step: 2, title: '2. 整理目录' },
  { step: 3, title: '3. 增强联动' },
  { step: 4, title: '4. 确认启动' },
];

const BACKEND_OPTIONS = [
  { value: 'cd2', label: 'CloudDrive2' },
  { value: '115', label: '115 网盘' },
  { value: 'local', label: '本地存储' },
] as const satisfies readonly { value: BackendType; label: string }[];

const FOLDER_MODE_OPTIONS = [
  { value: 'unified', label: '统一收件箱（推荐）' },
  { value: 'per_category', label: '按分类分别设收件箱' },
] as const satisfies readonly { value: FolderSetupMode; label: string }[];

const BUILTIN_CAPABILITIES: readonly string[] = [
  '多源刮削（8 个免区源已就绪）',
  '封面、剧照与 NFO 生成（日区 + 国产）',
  '在线中文字幕自动匹配与补齐（跳过硬字幕）',
  '防重复入库拦截 + 跨轮风控退避',
  '离线完成自动整理 + 智能洗版检测（仅入待审）',
  '每日 03:00 自动备份数据库（保留 7 份）',
];

function hydrateConfig(raw: PublicAppConfig): PublicAppConfig {
  const categories = resolveFallbackCategories(raw).map((cat) => cloneCategory(cat));
  const synced = applyCategoriesSync(raw, categories);
  return {
    ...synced,
    strm: normalizeStrmConfig(raw.strm ?? DEFAULT_STRM_CONFIG),
    emby: {
      ...DEFAULT_EMBY_CONFIG,
      ...(raw.emby ?? {}),
      path_mappings: Array.isArray(raw.emby?.path_mappings)
        ? raw.emby.path_mappings
        : [],
    },
  };
}

function detectInitialStep(cfg: PublicAppConfig): WizardStep {
  if (!hasDriveAccess(cfg)) return 1;
  if (!hasOrganizingFolders(cfg)) return 2;
  return 1;
}

function detectFolderMode(cfg: PublicAppConfig): FolderSetupMode {
  if (cfg.mixed_inbox.trim()) return 'unified';
  const cats = resolveFallbackCategories(cfg);
  const hasPerCategoryInbox = cats.some((c) => c.enabled && Boolean(c.inbox_dir.trim()));
  return hasPerCategoryInbox ? 'per_category' : 'unified';
}

function getEffectiveStrm(cfg: PublicAppConfig): PublicStrmConfig {
  return normalizeStrmConfig(cfg.strm ?? DEFAULT_STRM_CONFIG);
}

function getEffectiveEmby(cfg: PublicAppConfig): PublicEmbyConfig {
  return {
    ...DEFAULT_EMBY_CONFIG,
    ...(cfg.emby ?? {}),
    path_mappings: Array.isArray(cfg.emby?.path_mappings)
      ? cfg.emby.path_mappings
      : [],
  };
}

export function SetupWizardModal({
  open,
  defaultPassword = false,
  defaultCredentials = false,
  onClose,
  onDismiss,
  onCompleted,
  onNavigate,
}: SetupWizardModalProps): JSX.Element | null {
  const toast = useToast();

  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [step, setStep] = useState<WizardStep>(1);
  const [draft, setDraft] = useState<PublicAppConfig | null>(null);
  const [baseline, setBaseline] = useState<PublicAppConfig | null>(null);

  // 步骤 1 状态
  const [cd2TokenInput, setCd2TokenInput] = useState('');
  const [cookies115Input, setCookies115Input] = useState('');
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] = useState<StorageTestResponse | null>(null);
  const [qrModalOpen, setQrModalOpen] = useState(false);

  // 步骤 2 状态
  const [folderMode, setFolderMode] = useState<FolderSetupMode>('unified');
  const [dirPicker, setDirPicker] = useState<DirPickerRequest | null>(null);
  const [localDirPicker, setLocalDirPicker] =
    useState<LocalDirPickerRequest | null>(null);

  // 步骤 3 状态
  const [embyApiKeyInput, setEmbyApiKeyInput] = useState('');
  const [testingEmby, setTestingEmby] = useState(false);
  const [embyResult, setEmbyResult] = useState<EmbyTestResponse | null>(null);

  // 步骤 4 状态
  const [launchMode, setLaunchMode] = useState<LaunchMode>('live_auto');

  // 通用交互状态
  const [stepError, setStepError] = useState('');
  const [saving, setSaving] = useState(false);
  const [dismissing, setDismissing] = useState(false);

  const loadSeqRef = useRef(0);
  const storageTestSeqRef = useRef(0);
  const embyTestSeqRef = useRef(0);

  const loadConfig = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setLoadError('');
    setStepError('');
    try {
      const cfg = await api.getConfig();
      if (seq !== loadSeqRef.current) return;
      const hydrated = hydrateConfig(cfg);
      setDraft(hydrated);
      setBaseline(hydrated);
      setCd2TokenInput('');
      setCookies115Input('');
      setEmbyApiKeyInput('');
      setStorageResult(null);
      setEmbyResult(null);
      setFolderMode(detectFolderMode(hydrated));
      const alreadySetup = hasDriveAccess(hydrated) && hasOrganizingFolders(hydrated);
      setLaunchMode(alreadySetup && hydrated.engine?.dry_run ? 'dry_run' : 'live_auto');
      setStep(detectInitialStep(hydrated));
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      setLoadError(err instanceof Error ? err.message : '加载当前配置失败');
    } finally {
      if (seq === loadSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!open) {
      loadSeqRef.current += 1;
      setQrModalOpen(false);
      setDirPicker(null);
      setLocalDirPicker(null);
      return;
    }
    void loadConfig();
  }, [open, loadConfig]);

  const clearStorageResult = useCallback(() => {
    storageTestSeqRef.current += 1;
    setTestingStorage(false);
    setStorageResult(null);
  }, []);

  const clearEmbyResult = useCallback(() => {
    embyTestSeqRef.current += 1;
    setTestingEmby(false);
    setEmbyResult(null);
  }, []);

  const categories = useMemo(
    () => (draft ? resolveFallbackCategories(draft) : []),
    [draft],
  );

  const enabledCategories = useMemo(
    () => categories.filter((c) => c.enabled),
    [categories],
  );

  const presetIds = useMemo(
    () => new Set(CATEGORY_PRESETS.map((p) => p.id)),
    [],
  );

  const coreCategories = useMemo(
    () => categories.filter((c) => !presetIds.has(c.id)),
    [categories, presetIds],
  );

  const hasStorageReady = useMemo(() => {
    if (!draft) return false;
    if (draft.backend === '115') {
      const stagedClear = cookies115Input.trim() === CLEAR_SECRET_SENTINEL;
      const hasNew = Boolean(cookies115Input.trim()) && !stagedClear;
      return hasNew || (draft.cookies_115_set && !stagedClear);
    }
    if (draft.backend === 'local') {
      return Boolean((draft.local_root ?? '').trim());
    }
    const stagedClear = cd2TokenInput.trim() === CLEAR_SECRET_SENTINEL;
    const hasNew = Boolean(cd2TokenInput.trim()) && !stagedClear;
    return Boolean(draft.cd2_address.trim()) && (hasNew || (draft.cd2_token_set && !stagedClear));
  }, [draft, cd2TokenInput, cookies115Input]);

  const hasFoldersReady = useMemo(
    () => (draft ? hasOrganizingFolders(draft) : false),
    [draft],
  );

  const updateDraft = useCallback((updater: (prev: PublicAppConfig) => PublicAppConfig) => {
    setStepError('');
    setDraft((prev) => (prev ? updater(prev) : prev));
  }, []);

  const updateCategories = useCallback(
    (updater: (prev: CategoryConfig[]) => CategoryConfig[]) => {
      updateDraft((prev) => {
        const current = resolveFallbackCategories(prev).map((c) => cloneCategory(c));
        const next = updater(current);
        return applyCategoriesSync(prev, next);
      });
    },
    [updateDraft],
  );

  const updateStrm = useCallback(
    (patch: Partial<PublicStrmConfig>) => {
      updateDraft((prev) => ({
        ...prev,
        strm: { ...getEffectiveStrm(prev), ...patch },
      }));
    },
    [updateDraft],
  );

  const updateEmby = useCallback(
    (patch: Partial<PublicEmbyConfig>) => {
      clearEmbyResult();
      updateDraft((prev) => ({
        ...prev,
        emby: { ...getEffectiveEmby(prev), ...patch },
      }));
    },
    [clearEmbyResult, updateDraft],
  );

  /* ==================== 步骤 1：测试与保存 ==================== */
  const handleTestStorage = async () => {
    if (!draft) return;
    const seq = ++storageTestSeqRef.current;
    setTestingStorage(true);
    setStorageResult(null);
    setStepError('');
    try {
      const override: Partial<{
        backend: BackendType;
        cd2_address: string;
        cd2_token: string;
        cookies_115: string;
        local_root: string;
      }> = {
        backend: draft.backend,
        cd2_address: draft.cd2_address.trim(),
        local_root: (draft.local_root ?? '').trim(),
      };
      if (cd2TokenInput.trim() && cd2TokenInput.trim() !== CLEAR_SECRET_SENTINEL) {
        override.cd2_token = cd2TokenInput.trim();
      }
      if (cookies115Input.trim() && cookies115Input.trim() !== CLEAR_SECRET_SENTINEL) {
        override.cookies_115 = cookies115Input.trim();
      }
      const res = await api.testStorage(override);
      if (seq === storageTestSeqRef.current) {
        setStorageResult(res);
      }
    } catch (err) {
      if (seq !== storageTestSeqRef.current) return;
      const msg = err instanceof Error ? err.message : '连接测试失败';
      setStorageResult({
        ok: false,
        backend: draft.backend,
        message: msg,
      });
    } finally {
      if (seq === storageTestSeqRef.current) {
        setTestingStorage(false);
      }
    }
  };

  const handleP115QRConfirmed = async (switchedBackend: boolean) => {
    setCookies115Input('');
    setStepError('');
    try {
      const fresh = hydrateConfig(await api.getConfig());
      setDraft((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : fresh,
      );
      setBaseline((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : fresh,
      );
      notifyConfigUpdated('setup-wizard');
      setStorageResult({
        ok: true,
        backend: '115',
        message: '115 扫码登录已保存，连接就绪，可直接点击「保存并下一步」。',
      });
    } catch (err) {
      toast.error('刷新配置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQrModalOpen(false);
    }
  };

  const handleSaveStep1 = async () => {
    if (!draft || saving) return;
    setStepError('');

    if (draft.backend === 'cd2') {
      const addr = draft.cd2_address.trim();
      const stagedClear = cd2TokenInput.trim() === CLEAR_SECRET_SENTINEL;
      const hasToken =
        (Boolean(cd2TokenInput.trim()) && !stagedClear) ||
        (draft.cd2_token_set && !stagedClear);
      if (!addr) {
        setStepError('请填写 CloudDrive2 服务器地址（例如 127.0.0.1:19798）。');
        return;
      }
      if (!hasToken) {
        setStepError('请填写 CloudDrive2 访问令牌（Token）。');
        return;
      }
    } else if (draft.backend === '115') {
      const stagedClear = cookies115Input.trim() === CLEAR_SECRET_SENTINEL;
      const hasCookies =
        (Boolean(cookies115Input.trim()) && !stagedClear) ||
        (draft.cookies_115_set && !stagedClear);
      if (!hasCookies) {
        setStepError('请填写 115 Cookie 或点击「扫码登录获取 Cookie」。');
        return;
      }
    } else if (draft.backend === 'local') {
      if (!(draft.local_root ?? '').trim()) {
        setStepError('请填写本地存储根目录（例如 /media 或 D:\\Media）。');
        return;
      }
    }

    const storageChanged =
      !baseline ||
      draft.backend !== baseline.backend ||
      draft.cd2_address.trim() !== baseline.cd2_address.trim() ||
      (draft.local_root ?? '').trim() !== (baseline.local_root ?? '').trim() ||
      Boolean(cd2TokenInput.trim()) ||
      Boolean(cookies115Input.trim());

    if (!storageChanged) {
      setStep(2);
      return;
    }

    setSaving(true);
    try {
      const patch: AppConfigPatch = {
        backend: draft.backend,
        cd2_address: draft.cd2_address.trim(),
        local_root: (draft.local_root ?? '').trim(),
      };
      if (cd2TokenInput.trim()) {
        patch.cd2_token = cd2TokenInput.trim();
      }
      if (cookies115Input.trim()) {
        patch.cookies_115 = cookies115Input.trim();
      }
      const saved = hydrateConfig(await api.updateConfig(patch));
      setDraft(saved);
      setBaseline(saved);
      setCd2TokenInput('');
      setCookies115Input('');
      notifyConfigUpdated('setup-wizard');
      setStep(2);
    } catch (err) {
      setStepError(err instanceof Error ? err.message : '保存存储配置失败');
    } finally {
      setSaving(false);
    }
  };

  /* ==================== 步骤 2：分类切换与保存 ==================== */
  const handleToggleCoreCategory = (catId: string) => {
    const target = categories.find((c) => c.id === catId);
    if (!target) return;
    if (target.enabled && enabledCategories.length <= 1) {
      toast.warning('至少保留一个已启用分类');
      return;
    }
    updateCategories((prev) =>
      prev.map((c) => (c.id === catId ? { ...c, enabled: !c.enabled } : c)),
    );
  };

  const handleTogglePresetCategory = (preset: CategoryConfig) => {
    const existing = categories.find((c) => c.id === preset.id);
    if (existing) {
      if (existing.enabled && enabledCategories.length <= 1) {
        toast.warning('至少保留一个已启用分类');
        return;
      }
      updateCategories((prev) =>
        prev.map((c) =>
          c.id === preset.id ? { ...c, enabled: !c.enabled } : c,
        ),
      );
      return;
    }
    updateCategories((prev) => [
      ...prev,
      { ...cloneCategory(preset), enabled: true },
    ]);
  };

  const handleUpdateCategoryField = (
    catId: string,
    field: 'inbox_dir' | 'library_dir',
    value: string,
  ) => {
    updateCategories((prev) =>
      prev.map((c) => (c.id === catId ? { ...c, [field]: value } : c)),
    );
  };

  const handleSaveStep2 = async () => {
    if (!draft || saving) return;
    setStepError('');

    const cleanedCategories = categories.map((cat) => ({
      ...cat,
      inbox_dir: cat.inbox_dir.trim(),
      library_dir: cat.library_dir.trim(),
    }));
    const synced = applyCategoriesSync(
      {
        ...draft,
        mixed_inbox: draft.mixed_inbox.trim(),
      },
      cleanedCategories,
    );

    if (!hasOrganizingFolders(synced)) {
      setStepError(
        folderMode === 'unified'
          ? '请设置统一收件箱，并至少为 1 个已启用分类选择目标媒体库目录；若暂不配置，可点击下方「先跳过目录设置」。'
          : '请至少为 1 个已启用分类同时设置收件箱和媒体库目录；若暂不配置，可点击下方「先跳过目录设置」。',
      );
      return;
    }

    setSaving(true);
    try {
      const saved = hydrateConfig(
        await api.updateConfig({
          mixed_inbox: synced.mixed_inbox,
          categories: cleanedCategories,
          jav_inbox: synced.jav_inbox,
          jav_library: synced.jav_library,
          cn_inbox: synced.cn_inbox,
          cn_library: synced.cn_library,
        }),
      );
      setDraft(saved);
      setBaseline(saved);
      notifyConfigUpdated('setup-wizard');
      setStep(3);
    } catch (err) {
      setStepError(err instanceof Error ? err.message : '保存目录配置失败');
    } finally {
      setSaving(false);
    }
  };

  /* ==================== 步骤 3：STRM、代理翻译与 Emby ==================== */
  const handleToggleStrm = (enabled: boolean) => {
    if (!draft) return;
    const current = getEffectiveStrm(draft);
    const patch: Partial<PublicStrmConfig> = { enabled };
    if (enabled && !current.playback_base_url.trim() && typeof window !== 'undefined') {
      patch.playback_base_url = window.location.origin;
    }
    updateStrm(patch);
  };

  const handleToggleTranslator = (enabled: boolean) => {
    if (!draft) return;
    const tr = draft.translator;
    const currentProvider = (tr?.provider ?? '').trim();
    const shouldUseGoogle =
      !currentProvider || (currentProvider === 'openai' && !tr?.api_key_set);

    updateDraft((prev) => ({
      ...prev,
      translator: {
        ...prev.translator,
        enabled,
        ...(enabled && shouldUseGoogle
          ? {
              provider: 'google',
              translate_title: true,
              translate_summary: true,
            }
          : enabled && !prev.translator.translate_title && !prev.translator.translate_summary
            ? {
                translate_title: true,
                translate_summary: true,
              }
            : {}),
      },
    }));
  };

  const handleTestEmby = async () => {
    if (!draft) return;
    const emby = getEffectiveEmby(draft);
    const seq = ++embyTestSeqRef.current;
    setTestingEmby(true);
    setEmbyResult(null);
    setStepError('');
    try {
      const override: Partial<{
        enabled: boolean;
        base_url: string;
        api_key: string;
      }> = {
        enabled: true,
        base_url: emby.base_url.trim(),
      };
      if (embyApiKeyInput.trim() && embyApiKeyInput.trim() !== CLEAR_SECRET_SENTINEL) {
        override.api_key = embyApiKeyInput.trim();
      }
      const res = await api.testEmby(override);
      if (seq === embyTestSeqRef.current) {
        setEmbyResult(res);
      }
    } catch (err) {
      if (seq !== embyTestSeqRef.current) return;
      setEmbyResult({
        ok: false,
        message: err instanceof Error ? err.message : '测试 Emby 连接失败',
      });
    } finally {
      if (seq === embyTestSeqRef.current) {
        setTestingEmby(false);
      }
    }
  };

  const handleSaveStep3 = async () => {
    if (!draft || saving) return;
    setStepError('');

    const strm = getEffectiveStrm(draft);
    const emby = getEffectiveEmby(draft);
    const strmOutputRoot = strm.output_root.trim();
    const embyBaseUrl = emby.base_url.trim();
    const embyKeyClear = embyApiKeyInput.trim() === CLEAR_SECRET_SENTINEL;
    const embyKeyReady =
      (Boolean(embyApiKeyInput.trim()) && !embyKeyClear) ||
      (emby.api_key_set && !embyKeyClear);

    if (strm.enabled && !strmOutputRoot) {
      setStepError('开启原生 STRM 时，请填写本地 STRM 输出目录（例如 /strm）。');
      return;
    }

    if (emby.enabled) {
      if (!embyBaseUrl) {
        setStepError('开启 Emby 媒体库联动时，请填写 Emby 服务器地址。');
        return;
      }
      if (!embyKeyReady) {
        setStepError('开启 Emby 媒体库联动时，请填写 Emby API Key。');
        return;
      }
    }

    const baseStrm = baseline ? getEffectiveStrm(baseline) : null;
    const baseEmby = baseline ? getEffectiveEmby(baseline) : null;
    const strmChanged =
      !baseStrm ||
      strm.enabled !== baseStrm.enabled ||
      strmOutputRoot !== baseStrm.output_root.trim() ||
      strm.playback_base_url.trim() !== baseStrm.playback_base_url.trim();
    const proxyChanged =
      !baseline ||
      (draft.scraper?.proxy_url ?? '').trim() !==
        (baseline.scraper?.proxy_url ?? '').trim();
    const translatorChanged =
      !baseline ||
      Boolean(draft.translator?.enabled) !== Boolean(baseline.translator?.enabled) ||
      (draft.translator?.provider || 'google') !== (baseline.translator?.provider || 'google') ||
      Boolean(draft.translator?.translate_title) !== Boolean(baseline.translator?.translate_title) ||
      Boolean(draft.translator?.translate_summary) !== Boolean(baseline.translator?.translate_summary);
    const embyChanged =
      !baseEmby ||
      emby.enabled !== baseEmby.enabled ||
      embyBaseUrl !== baseEmby.base_url.trim() ||
      Boolean(embyApiKeyInput.trim());
    const needSyncCoverRoot =
      strm.enabled &&
      Boolean(strmOutputRoot) &&
      !(draft.cover?.local_strm_root ?? '').trim();

    if (!strmChanged && !proxyChanged && !translatorChanged && !embyChanged && !needSyncCoverRoot) {
      setStep(4);
      return;
    }

    setSaving(true);
    try {
      const patch: AppConfigPatch = {};
      if (strmChanged) {
        patch.strm = {
          enabled: strm.enabled,
          output_root: strmOutputRoot,
          playback_base_url: strm.playback_base_url.trim(),
          content_mode: strm.content_mode || 'kurakeep_302',
        };
      }
      if (proxyChanged) {
        patch.scraper = {
          proxy_url: (draft.scraper?.proxy_url ?? '').trim(),
        };
      }
      if (translatorChanged) {
        patch.translator = {
          enabled: Boolean(draft.translator?.enabled),
          provider: draft.translator?.provider || 'google',
          translate_title: Boolean(draft.translator?.translate_title),
          translate_summary: Boolean(draft.translator?.translate_summary),
        };
      }
      if (embyChanged) {
        patch.emby = {
          enabled: emby.enabled,
          base_url: embyBaseUrl,
          ...(embyApiKeyInput.trim() ? { api_key: embyApiKeyInput.trim() } : {}),
        };
      }
      if (needSyncCoverRoot) {
        patch.cover = {
          local_strm_root: strmOutputRoot,
        };
      }

      const saved = hydrateConfig(await api.updateConfig(patch));
      setDraft(saved);
      setBaseline(saved);
      setEmbyApiKeyInput('');
      notifyConfigUpdated('setup-wizard');
      setStep(4);
    } catch (err) {
      setStepError(err instanceof Error ? err.message : '保存增强配置失败');
    } finally {
      setSaving(false);
    }
  };

  /* ==================== 步骤 4：完成启动 ==================== */
  const handleComplete = async () => {
    if (!draft || saving) return;
    setStepError('');
    setSaving(true);
    try {
      const isLiveAuto = launchMode === 'live_auto';
      await api.updateConfig({
        engine: {
          dry_run: !isLiveAuto,
          scheduler_enabled: isLiveAuto,
        },
      });
      notifyConfigUpdated('setup-wizard');
      await onCompleted();
      toast.success(
        '首次配置已完成',
        isLiveAuto
          ? '已开启正式模式与每 30 分钟定时自动整理。'
          : '已切换为预览模式，可在工作台先试跑确认整理规则。',
      );
    } catch (err) {
      setStepError(err instanceof Error ? err.message : '保存启动方式失败');
    } finally {
      setSaving(false);
    }
  };

  const handleDismiss = async () => {
    if (dismissing || saving) return;
    setDismissing(true);
    try {
      await onDismiss();
    } finally {
      setDismissing(false);
    }
  };

  const handlePrimaryAction = () => {
    if (step === 1) {
      void handleSaveStep1();
    } else if (step === 2) {
      void handleSaveStep2();
    } else if (step === 3) {
      void handleSaveStep3();
    } else {
      void handleComplete();
    }
  };

  if (!open) return null;

  const strm = draft ? getEffectiveStrm(draft) : DEFAULT_STRM_CONFIG;
  const emby = draft ? getEffectiveEmby(draft) : DEFAULT_EMBY_CONFIG;
  const showSecurityWarn = Boolean(defaultPassword || defaultCredentials);

  const isStepDone = (target: WizardStep): boolean => {
    if (target === 1) return hasStorageReady && step !== 1;
    if (target === 2) return hasFoldersReady && step !== 2;
    if (target === 3) return step > 3;
    return false;
  };

  const primaryButtonLabel =
    step === 4 ? '完成配置并进入工作台' : '保存并下一步';

  return (
    <>
      <Modal
        open={open}
        title="快速配置向导"
        className="setup-wizard-modal"
        onClose={saving || dismissing ? undefined : onClose}
        heading={
          <div className="sw-heading-copy">
            <span className="sw-heading-icon" aria-hidden="true">
              <Sparkles size={16} />
            </span>
            <div className="sw-heading-titles">
              <h2>KuraKeep 快速配置向导</h2>
              <span className="sw-heading-sub">
                4 步完成存储接入、目录路由与联动设置，随时可回退修改
              </span>
            </div>
          </div>
        }
        footer={
          <>
            <div className="sw-footer-left">
              <Button
                size="sm"
                variant="ghost"
                disabled={saving}
                loading={dismissing}
                onClick={() => void handleDismiss()}
                data-testid="setup-wizard-dismiss-btn"
              >
                稍后再说
              </Button>
            </div>
            <div className="sw-footer-right">
              {step > 1 ? (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={loading || saving || dismissing}
                  onClick={() => {
                    setStepError('');
                    setStep((prev) => (prev > 1 ? ((prev - 1) as WizardStep) : 1));
                  }}
                  data-testid="setup-wizard-prev-btn"
                >
                  <ArrowLeft size={14} aria-hidden="true" />
                  上一步
                </Button>
              ) : null}

              {step === 2 ? (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={loading || saving || dismissing}
                  onClick={() => {
                    setStepError('');
                    setStep(3);
                  }}
                  data-testid="setup-wizard-skip-step2-btn"
                >
                  先跳过目录设置
                </Button>
              ) : null}

              {step === 3 ? (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={loading || saving || dismissing}
                  onClick={() => {
                    setStepError('');
                    setStep(4);
                  }}
                  data-testid="setup-wizard-skip-step3-btn"
                >
                  跳过此步
                </Button>
              ) : null}

              <Button
                size="sm"
                variant="primary"
                disabled={loading || !draft || dismissing}
                loading={saving}
                onClick={handlePrimaryAction}
                data-testid="setup-wizard-next-btn"
              >
                {step === 4 ? <Rocket size={14} aria-hidden="true" /> : null}
                {primaryButtonLabel}
                {step < 4 ? <ArrowRight size={14} aria-hidden="true" /> : null}
              </Button>
            </div>
          </>
        }
      >
        <nav className="sw-stepper" aria-label="配置步骤">
          {WIZARD_STEPS.map((item) => {
            const active = step === item.step;
            const done = isStepDone(item.step);
            return (
              <button
                key={item.step}
                type="button"
                className={[
                  'sw-step-btn',
                  active ? 'is-active' : '',
                  done ? 'is-done' : '',
                ]
                  .filter(Boolean)
                  .join(' ')}
                aria-current={active ? 'step' : undefined}
                disabled={loading || saving || !draft}
                onClick={() => {
                  setStepError('');
                  setStep(item.step);
                }}
                data-testid={`setup-wizard-step-${item.step}`}
              >
                <span className="sw-step-index" aria-hidden="true">
                  {done ? <Check size={12} /> : item.step}
                </span>
                <span className="sw-step-text">
                  <span className="sw-step-label">{item.title}</span>
                </span>
              </button>
            );
          })}
        </nav>

        <div className="sw-body" data-testid="setup-wizard-body">
          {loading ? (
            <Stack gap="3" data-testid="setup-wizard-loading">
              <Skeleton size="heading" width="55" />
              <Skeleton size="row" />
              <Skeleton size="panel" />
              <Skeleton size="row" width="80" />
            </Stack>
          ) : loadError || !draft ? (
            <Callout
              tone="danger"
              title="无法加载配置"
              actions={
                <Button size="xs" variant="secondary" onClick={() => void loadConfig()}>
                  重试
                </Button>
              }
            >
              <span className="t-meta">{loadError || '请稍后重试。'}</span>
            </Callout>
          ) : (
            <>
              {stepError ? (
                <Callout tone="danger" role="alert" title="请检查配置">
                  <span className="t-meta">{stepError}</span>
                </Callout>
              ) : null}

              {/* ==================== 步骤 1：连接存储 ==================== */}
              {step === 1 ? (
                <Stack gap="4" data-testid="setup-wizard-pane-1">
                  <div className="sw-step-intro">
                    <h3 className="sw-step-title">连接你的媒体存储</h3>
                    <p className="sw-step-desc">
                      选择视频文件所在的存储后端并完成凭据配置。保存后下一步即可直接浏览目录树。
                    </p>
                  </div>

                  <div className="sw-card">
                    <Block
                      title={
                        <InlineRow gap="2">
                          <HardDrive size={15} aria-hidden="true" />
                          <span>存储后端</span>
                        </InlineRow>
                      }
                      actions={
                        <Button
                          size="sm"
                          loading={testingStorage}
                          onClick={() => void handleTestStorage()}
                          data-testid="setup-wizard-test-storage-btn"
                        >
                          <TestTube2 size={14} aria-hidden="true" />
                          测试连接
                        </Button>
                      }
                    >
                      <div className="field-grid">
                        <div className="field-span-2">
                          <Segmented<BackendType>
                            ariaLabel="选择存储后端"
                            className="prism-seg-glass"
                            value={draft.backend}
                            options={BACKEND_OPTIONS}
                            onChange={(backend) => {
                              clearStorageResult();
                              updateDraft((prev) => ({ ...prev, backend }));
                            }}
                          />
                        </div>

                        {draft.backend === 'cd2' ? (
                          <>
                            <Field label="服务器地址" htmlFor="sw-cd2-addr">
                              <TextInput
                                id="sw-cd2-addr"
                                type="text"
                                mono
                                value={draft.cd2_address}
                                onChange={(e) => {
                                  clearStorageResult();
                                  updateDraft((prev) => ({
                                    ...prev,
                                    cd2_address: e.target.value,
                                  }));
                                }}
                                placeholder="127.0.0.1:19798"
                              />
                            </Field>

                            <Field
                              label="访问令牌（Token）"
                              htmlFor="sw-cd2-token"
                              extra={
                                <SecretStatusExtra
                                  isSet={draft.cd2_token_set}
                                  masked={draft.cd2_token_masked}
                                  inputValue={cd2TokenInput}
                                  showUnset
                                  onStageClear={() => {
                                    clearStorageResult();
                                    setCd2TokenInput(CLEAR_SECRET_SENTINEL);
                                  }}
                                  onUndoClear={() => {
                                    clearStorageResult();
                                    setCd2TokenInput('');
                                  }}
                                />
                              }
                            >
                              <TextInput
                                id="sw-cd2-token"
                                type="password"
                                mono
                                value={
                                  cd2TokenInput === CLEAR_SECRET_SENTINEL
                                    ? ''
                                    : cd2TokenInput
                                }
                                onChange={(e) => {
                                  setStepError('');
                                  clearStorageResult();
                                  setCd2TokenInput(e.target.value);
                                }}
                                placeholder={
                                  cd2TokenInput === CLEAR_SECRET_SENTINEL
                                    ? '保存后清空令牌，输入新值可替换'
                                    : draft.cd2_token_set
                                      ? '留空保持不变'
                                      : '粘贴 CloudDrive2 令牌'
                                }
                              />
                            </Field>
                          </>
                        ) : draft.backend === '115' ? (
                          <div className="field-span-2">
                            <Field
                              label="115 登录信息（Cookie）"
                              htmlFor="sw-115-cookies"
                              extra={
                                <SecretStatusExtra
                                  isSet={draft.cookies_115_set}
                                  masked={draft.cookies_115_masked}
                                  inputValue={cookies115Input}
                                  showUnset
                                  onStageClear={() => {
                                    clearStorageResult();
                                    setCookies115Input(CLEAR_SECRET_SENTINEL);
                                  }}
                                  onUndoClear={() => {
                                    clearStorageResult();
                                    setCookies115Input('');
                                  }}
                                />
                              }
                            >
                              <Stack gap="2" className="u-w-full">
                                <TextArea
                                  id="sw-115-cookies"
                                  rows={3}
                                  mono
                                  className="u-w-full"
                                  value={
                                    cookies115Input === CLEAR_SECRET_SENTINEL
                                      ? ''
                                      : cookies115Input
                                  }
                                  onChange={(e) => {
                                    setStepError('');
                                    clearStorageResult();
                                    setCookies115Input(e.target.value);
                                  }}
                                  placeholder={
                                    cookies115Input === CLEAR_SECRET_SENTINEL
                                      ? '保存后清空 Cookie，输入新值可替换'
                                      : draft.cookies_115_set
                                        ? '留空保持不变'
                                        : 'UID=...; CID=...; SEID=...; KID=...'
                                  }
                                />
                                <InlineRow gap="2" wrap>
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    data-testid="setup-wizard-115-qr-btn"
                                    onClick={() => {
                                      if (cookies115Input === CLEAR_SECRET_SENTINEL) {
                                        setCookies115Input('');
                                      }
                                      setQrModalOpen(true);
                                    }}
                                  >
                                    <QrCode size={14} aria-hidden="true" />
                                    扫码登录获取 Cookie
                                  </Button>
                                  <span className="t-meta">
                                    推荐使用 TV 端扫码，不顶掉手机与网页登录状态
                                  </span>
                                </InlineRow>
                              </Stack>
                            </Field>
                          </div>
                        ) : (
                          <div className="field-span-2">
                            <Field
                              label="本地存储根目录（local_root）"
                              htmlFor="sw-local-root"
                              hint="直接读写本机或容器挂载目录，支持硬链接与软链接整理模式。"
                            >
                              <InlineRow gap="2" className="u-w-full">
                                <TextInput
                                  id="sw-local-root"
                                  type="text"
                                  mono
                                  className="u-flex-1"
                                  value={draft.local_root ?? ''}
                                  onChange={(e) => {
                                    clearStorageResult();
                                    updateDraft((prev) => ({
                                      ...prev,
                                      local_root: e.target.value,
                                    }));
                                  }}
                                  placeholder="/media 或 D:\Media"
                                />
                                <Button
                                  size="sm"
                                  data-testid="sw-pick-local-root-btn"
                                  onClick={() =>
                                    setLocalDirPicker({
                                      title: '选择本地存储根目录',
                                      initialPath: draft.local_root ?? '',
                                      onSelect: (p) => {
                                        clearStorageResult();
                                        updateDraft((prev) => ({
                                          ...prev,
                                          local_root: p,
                                        }));
                                      },
                                    })
                                  }
                                >
                                  <FolderOpen size={14} aria-hidden="true" />
                                  选择目录
                                </Button>
                              </InlineRow>
                            </Field>
                          </div>
                        )}
                      </div>

                      {storageResult ? (
                        <ResultNote
                          tone={storageResult.ok ? 'ok' : 'danger'}
                          title={`${storageResult.ok ? '连接成功' : '连接失败'} · ${storageResult.message}`}
                        >
                          {storageResult.ok &&
                          storageResult.entries &&
                          storageResult.entries.length > 0 ? (
                            <span className="mono t-meta">
                              根目录：
                              {storageResult.entries
                                .slice(0, 6)
                                .map((e) => e.name)
                                .join(' / ')}
                              {storageResult.entries.length > 6
                                ? ` 等共 ${storageResult.entries.length} 项`
                                : ''}
                            </span>
                          ) : null}
                        </ResultNote>
                      ) : null}
                    </Block>
                  </div>
                </Stack>
              ) : null}

              {/* ==================== 步骤 2：整理目录 ==================== */}
              {step === 2 ? (
                <Stack gap="4" data-testid="setup-wizard-pane-2">
                  <div className="sw-step-intro">
                    <h3 className="sw-step-title">设置收件箱与媒体库目录</h3>
                    <p className="sw-step-desc">
                      指定待整理影片的收件箱和整理后的媒体库目录，支持一键浏览云盘或本地文件夹。
                    </p>
                  </div>

                  <InlineRow justify="between" gap="2" wrap>
                    <Segmented<FolderSetupMode>
                      ariaLabel="目录配置模式"
                      className="prism-seg-glass"
                      value={folderMode}
                      options={FOLDER_MODE_OPTIONS}
                      onChange={setFolderMode}
                    />
                    <Badge variant="neutral">
                      当前后端：
                      {draft.backend === 'cd2'
                        ? 'CloudDrive2'
                        : draft.backend === '115'
                          ? '115 网盘'
                          : '本地存储'}
                    </Badge>
                  </InlineRow>

                  {folderMode === 'unified' ? (
                    <div className="sw-card is-enabled">
                      <Field
                        label="全局统一收件箱（mixed_inbox）"
                        htmlFor="sw-mixed-inbox"
                        hint="只需将下载好的影片放入这一个目录，系统自动按规则识别并分流到下方对应媒体库。"
                      >
                        <div className="sw-dir-input-row">
                          <TextInput
                            id="sw-mixed-inbox"
                            type="text"
                            mono
                            value={draft.mixed_inbox}
                            onChange={(e) =>
                              updateDraft((prev) => ({
                                ...prev,
                                mixed_inbox: e.target.value,
                              }))
                            }
                            placeholder={
                              draft.backend === '115'
                                ? '输入目录 ID 或 /收件箱'
                                : '/downloads/mixed'
                            }
                          />
                          <Button
                            size="sm"
                            onClick={() =>
                              setDirPicker({
                                title: '选择统一收件箱',
                                initialRef: draft.mixed_inbox,
                                onSelect: (ref) =>
                                  updateDraft((prev) => ({
                                    ...prev,
                                    mixed_inbox: ref,
                                  })),
                              })
                            }
                          >
                            <FolderOpen size={14} aria-hidden="true" />
                            选择目录
                          </Button>
                        </div>
                      </Field>
                    </div>
                  ) : null}

                  <Block
                    title="启用分类快捷开关"
                    hint="日区、国产默认开启（至少保留一个启用分类），可按需一键启用欧美 / 韩国 / 动漫扩展分类。"
                  >
                    <div className="sw-cat-chips">
                      {coreCategories.map((cat) => {
                        const colorMeta = getCategoryColorMeta(cat.color);
                        return (
                          <button
                            key={cat.id}
                            type="button"
                            className={`sw-cat-chip${cat.enabled ? ' is-on' : ''}`}
                            aria-pressed={cat.enabled}
                            onClick={() => handleToggleCoreCategory(cat.id)}
                          >
                            <span
                              className="sw-cat-dot"
                              style={{ backgroundColor: colorMeta.dot }}
                              aria-hidden="true"
                            />
                            <span>{cat.name}</span>
                            {cat.enabled ? <Check size={12} aria-hidden="true" /> : null}
                          </button>
                        );
                      })}

                      {CATEGORY_PRESETS.map((preset) => {
                        const existing = categories.find((c) => c.id === preset.id);
                        const active = Boolean(existing?.enabled);
                        const colorMeta = getCategoryColorMeta(
                          existing?.color ?? preset.color,
                        );
                        return (
                          <button
                            key={preset.id}
                            type="button"
                            className={`sw-cat-chip${active ? ' is-on' : ''}`}
                            aria-pressed={active}
                            onClick={() => handleTogglePresetCategory(preset)}
                            data-testid={`setup-wizard-preset-${preset.id}`}
                          >
                            <span
                              className="sw-cat-dot"
                              style={{ backgroundColor: colorMeta.dot }}
                              aria-hidden="true"
                            />
                            <span>{preset.name}</span>
                            {active ? <Check size={12} aria-hidden="true" /> : null}
                          </button>
                        );
                      })}
                    </div>
                  </Block>

                  <Block
                    title={
                      folderMode === 'unified'
                        ? '各分类目标媒体库目录'
                        : '各分类收件箱与媒体库目录'
                    }
                  >
                    <div className="sw-dir-list">
                      {enabledCategories.map((cat) => {
                        const colorMeta = getCategoryColorMeta(cat.color);
                        return (
                          <div key={cat.id} className="sw-dir-item">
                            <div className="sw-dir-item-head">
                              <span className="sw-dir-item-name">
                                <span
                                  className="sw-cat-dot"
                                  style={{ backgroundColor: colorMeta.dot }}
                                  aria-hidden="true"
                                />
                                <span>{cat.name}</span>
                              </span>
                              <Badge variant="neutral">
                                {pipelineLabel(cat.pipeline)}
                              </Badge>
                            </div>

                            {folderMode === 'per_category' ? (
                              <Field
                                label={`${cat.name}收件箱（inbox_dir）`}
                                htmlFor={`sw-cat-inbox-${cat.id}`}
                              >
                                <div className="sw-dir-input-row">
                                  <TextInput
                                    id={`sw-cat-inbox-${cat.id}`}
                                    type="text"
                                    mono
                                    value={cat.inbox_dir}
                                    onChange={(e) =>
                                      handleUpdateCategoryField(
                                        cat.id,
                                        'inbox_dir',
                                        e.target.value,
                                      )
                                    }
                                    placeholder={`/downloads/${cat.id}`}
                                  />
                                  <Button
                                    size="sm"
                                    onClick={() =>
                                      setDirPicker({
                                        title: `选择「${cat.name}」收件箱`,
                                        initialRef: cat.inbox_dir,
                                        onSelect: (ref) =>
                                          handleUpdateCategoryField(
                                            cat.id,
                                            'inbox_dir',
                                            ref,
                                          ),
                                      })
                                    }
                                  >
                                    <FolderOpen size={14} aria-hidden="true" />
                                    选择目录
                                  </Button>
                                </div>
                              </Field>
                            ) : null}

                            <Field
                              label={`${cat.name}目标媒体库（library_dir）`}
                              htmlFor={`sw-cat-lib-${cat.id}`}
                            >
                              <div className="sw-dir-input-row">
                                <TextInput
                                  id={`sw-cat-lib-${cat.id}`}
                                  type="text"
                                  mono
                                  value={cat.library_dir}
                                  onChange={(e) =>
                                    handleUpdateCategoryField(
                                      cat.id,
                                      'library_dir',
                                      e.target.value,
                                    )
                                  }
                                  placeholder={`/library/${cat.id}`}
                                />
                                <Button
                                  size="sm"
                                  onClick={() =>
                                    setDirPicker({
                                      title: `选择「${cat.name}」目标媒体库`,
                                      initialRef: cat.library_dir,
                                      onSelect: (ref) =>
                                        handleUpdateCategoryField(
                                          cat.id,
                                          'library_dir',
                                          ref,
                                        ),
                                    })
                                  }
                                >
                                  <FolderOpen size={14} aria-hidden="true" />
                                  选择目录
                                </Button>
                              </div>
                            </Field>
                          </div>
                        );
                      })}
                    </div>
                  </Block>
                </Stack>
              ) : null}

              {/* ==================== 步骤 3：增强联动（全部可选） ==================== */}
              {step === 3 ? (
                <Stack gap="3" data-testid="setup-wizard-pane-3">
                  <div className="sw-step-intro">
                    <h3 className="sw-step-title">STRM、代理翻译与 Emby 联动</h3>
                    <p className="sw-step-desc">
                      以下三项均为可选增强能力，可按需开启或直接点击右下角「跳过此步」，后续随时可在系统设置中微调。
                    </p>
                  </div>

                  {/* 卡片 1：原生 STRM 与 302 播放 */}
                  <section
                    className={`sw-feature-card${strm.enabled ? ' is-enabled' : ''}`}
                  >
                    <div className="sw-feature-head">
                      <SwitchRow
                        title={
                          <InlineRow gap="2">
                            <Play size={14} aria-hidden="true" />
                            <span>原生 STRM 与 302 播放</span>
                          </InlineRow>
                        }
                        desc="入库/洗版实时生成 .strm，配合 Emby 秒开播放"
                        checked={strm.enabled}
                        onChange={handleToggleStrm}
                        ariaLabel="启用原生 STRM 与 302 播放"
                      />
                    </div>

                    {strm.enabled ? (
                      <div className="sw-feature-body">
                        <div className="field-grid">
                          <Field
                            label="本地 STRM 输出目录"
                            htmlFor="sw-strm-output-root"
                            hint="需与 Docker 挂载目录一致，同时作为封面/NFO 本地落盘目录。"
                          >
                            <InlineRow gap="2" className="u-w-full">
                              <TextInput
                                id="sw-strm-output-root"
                                type="text"
                                mono
                                className="u-flex-1"
                                value={strm.output_root}
                                onChange={(e) =>
                                  updateStrm({ output_root: e.target.value })
                                }
                                placeholder="/strm"
                              />
                              <Button
                                size="sm"
                                data-testid="sw-pick-strm-output-root-btn"
                                onClick={() =>
                                  setLocalDirPicker({
                                    title: '选择本地 STRM 输出目录',
                                    initialPath:
                                      strm.output_root ||
                                      draft.cover?.local_strm_root ||
                                      '',
                                    onSelect: (p) => updateStrm({ output_root: p }),
                                  })
                                }
                              >
                                <FolderOpen size={14} aria-hidden="true" />
                                选择目录
                              </Button>
                            </InlineRow>
                          </Field>

                          <Field
                            label="302 播放基址"
                            htmlFor="sw-strm-playback-url"
                            hint="Emby / 播放器访问 KuraKeep 的地址。"
                          >
                            <TextInput
                              id="sw-strm-playback-url"
                              type="text"
                              mono
                              value={strm.playback_base_url}
                              onChange={(e) =>
                                updateStrm({ playback_base_url: e.target.value })
                              }
                              placeholder="http://192.168.1.10:8080"
                            />
                          </Field>
                        </div>

                        <span className="t-meta">
                          {strm.sign_secret_set
                            ? `保存时将保持现有安全签名密钥（${strm.sign_secret_masked || '已配置'}）。`
                            : '保存时将自动生成安全签名密钥（sign_secret）。'}
                        </span>
                      </div>
                    ) : null}
                  </section>

                  {/* 卡片 2：网络代理与中文翻译 */}
                  <section
                    className={`sw-feature-card${
                      Boolean(draft.scraper?.proxy_url?.trim()) ||
                      Boolean(draft.translator?.enabled)
                        ? ' is-enabled'
                        : ''
                    }`}
                  >
                    <div className="sw-feature-static-head">
                      <span className="sw-feature-static-title">
                        <Globe size={14} aria-hidden="true" />
                        网络代理与中文翻译
                      </span>
                      {draft.translator?.enabled ? (
                        <Badge variant="brand">
                          翻译源：{draft.translator.provider || 'google'}
                        </Badge>
                      ) : null}
                    </div>
                    <div className="sw-feature-static-body">
                      <Field
                        label="HTTP / SOCKS5 代理地址（可选）"
                        htmlFor="sw-proxy-url"
                        hint="国内网络刮削外站或启用 Google 翻译时建议填写。"
                      >
                        <TextInput
                          id="sw-proxy-url"
                          type="text"
                          mono
                          value={draft.scraper?.proxy_url ?? ''}
                          onChange={(e) =>
                            updateDraft((prev) => ({
                              ...prev,
                              scraper: {
                                ...prev.scraper,
                                proxy_url: e.target.value,
                              },
                            }))
                          }
                          placeholder="http://192.168.1.2:7890"
                        />
                      </Field>

                      <SwitchRow
                        title="标题与简介中文翻译"
                        desc={
                          draft.translator?.enabled
                            ? `已开启（当前引擎：${draft.translator.provider || 'google'}），入库刮削时自动翻译标题与简介。`
                            : '开启后自动启用免 Key 的 Google 翻译（若已配置其他翻译器则保留原设置）。'
                        }
                        checked={Boolean(draft.translator?.enabled)}
                        onChange={handleToggleTranslator}
                        ariaLabel="开启标题与简介中文翻译"
                      />
                    </div>
                  </section>

                  {/* 卡片 3：Emby 媒体库联动 */}
                  <section
                    className={`sw-feature-card${emby.enabled ? ' is-enabled' : ''}`}
                  >
                    <div className="sw-feature-head">
                      <SwitchRow
                        title={
                          <InlineRow gap="2">
                            <Tv size={14} aria-hidden="true" />
                            <span>Emby 媒体库联动</span>
                          </InlineRow>
                        }
                        desc="入库后自动通知 Emby 刷新媒体库并校验影片可见性"
                        checked={emby.enabled}
                        onChange={(enabled) => updateEmby({ enabled })}
                        ariaLabel="启用 Emby 媒体库联动"
                      />
                    </div>

                    {emby.enabled ? (
                      <div className="sw-feature-body">
                        <div className="field-grid">
                          <Field label="Emby 服务器地址" htmlFor="sw-emby-url">
                            <TextInput
                              id="sw-emby-url"
                              type="text"
                              mono
                              value={emby.base_url}
                              onChange={(e) =>
                                updateEmby({ base_url: e.target.value })
                              }
                              placeholder="http://192.168.1.2:8096"
                            />
                          </Field>

                          <Field
                            label="API Key"
                            htmlFor="sw-emby-key"
                            extra={
                              <SecretStatusExtra
                                isSet={emby.api_key_set}
                                masked={emby.api_key_masked}
                                inputValue={embyApiKeyInput}
                                onStageClear={() => {
                                  clearEmbyResult();
                                  setEmbyApiKeyInput(CLEAR_SECRET_SENTINEL);
                                }}
                                onUndoClear={() => {
                                  clearEmbyResult();
                                  setEmbyApiKeyInput('');
                                }}
                              />
                            }
                          >
                            <TextInput
                              id="sw-emby-key"
                              type="password"
                              mono
                              value={
                                embyApiKeyInput === CLEAR_SECRET_SENTINEL
                                  ? ''
                                  : embyApiKeyInput
                              }
                              onChange={(e) => {
                                setStepError('');
                                clearEmbyResult();
                                setEmbyApiKeyInput(e.target.value);
                              }}
                              placeholder={
                                embyApiKeyInput === CLEAR_SECRET_SENTINEL
                                  ? '保存后清空，输入新值可替换'
                                  : emby.api_key_set
                                    ? '留空保持不变'
                                    : '输入 Emby API Key'
                              }
                            />
                          </Field>
                        </div>

                        <InlineRow justify="between" gap="2" wrap>
                          <span className="t-meta">
                            可在 Emby 后台「高级 → API 密钥」创建专用密钥。
                          </span>
                          <Button
                            size="sm"
                            loading={testingEmby}
                            onClick={() => void handleTestEmby()}
                            data-testid="setup-wizard-test-emby-btn"
                          >
                            <Tv size={14} aria-hidden="true" />
                            测试连接
                          </Button>
                        </InlineRow>

                        {embyResult ? (
                          <ResultNote
                            tone={embyResult.ok ? 'ok' : 'danger'}
                            title={
                              embyResult.ok
                                ? `Emby 连通正常${embyResult.server_name ? ` · ${embyResult.server_name}` : ''}${embyResult.version ? ` (${embyResult.version})` : ''}`
                                : 'Emby 连接失败'
                            }
                          >
                            {embyResult.message ? (
                              <span className="t-meta mono">{embyResult.message}</span>
                            ) : null}
                          </ResultNote>
                        ) : null}
                      </div>
                    ) : null}
                  </section>
                </Stack>
              ) : null}

              {/* ==================== 步骤 4：默认能力总览与启动方式 ==================== */}
              {step === 4 ? (
                <Stack gap="4" data-testid="setup-wizard-pane-4">
                  <div className="sw-step-intro">
                    <h3 className="sw-step-title">核对默认能力并选择启动方式</h3>
                    <p className="sw-step-desc">
                      以下核心能力已默认开箱即用，选择整理运行模式即可进入工作台。
                    </p>
                  </div>

                  <Block title="开箱即用能力清单">
                    <div className="sw-cap-grid">
                      {BUILTIN_CAPABILITIES.map((cap) => (
                        <div key={cap} className="sw-cap-item">
                          <CheckCircle2
                            size={15}
                            className="sw-cap-icon"
                            aria-hidden="true"
                          />
                          <span>{cap}</span>
                        </div>
                      ))}
                    </div>
                  </Block>

                  <Block title="选择整理启动方式">
                    <div
                      className="sw-launch-grid"
                      role="radiogroup"
                      aria-label="整理启动方式"
                    >
                      <button
                        type="button"
                        role="radio"
                        aria-checked={launchMode === 'live_auto'}
                        className={`sw-launch-card${
                          launchMode === 'live_auto' ? ' is-selected' : ''
                        }`}
                        onClick={() => setLaunchMode('live_auto')}
                        data-testid="setup-wizard-mode-live-auto"
                      >
                        <div className="sw-launch-head">
                          <span className="sw-launch-title">
                            <span>正式模式 + 定时自动整理</span>
                            <Badge variant="brand">推荐</Badge>
                          </span>
                          <span className="sw-launch-radio" aria-hidden="true">
                            {launchMode === 'live_auto' ? <Check size={11} /> : null}
                          </span>
                        </div>
                        <p className="sw-launch-desc">
                          每 30 分钟自动检查收件箱并整理入库，适合配置已确认、希望全自动运行的场景。
                        </p>
                      </button>

                      <button
                        type="button"
                        role="radio"
                        aria-checked={launchMode === 'dry_run'}
                        className={`sw-launch-card${
                          launchMode === 'dry_run' ? ' is-selected' : ''
                        }`}
                        onClick={() => setLaunchMode('dry_run')}
                        data-testid="setup-wizard-mode-dry-run"
                      >
                        <div className="sw-launch-head">
                          <span className="sw-launch-title">
                            <span>先用预览模式试跑（不移动文件）</span>
                          </span>
                          <span className="sw-launch-radio" aria-hidden="true">
                            {launchMode === 'dry_run' ? <Check size={11} /> : null}
                          </span>
                        </div>
                        <p className="sw-launch-desc">
                          暂不开启定时检查，先在工作台手工点击「预览整理」确认命名与分流规则无误后再切正式模式。
                        </p>
                      </button>
                    </div>
                  </Block>

                  {showSecurityWarn ? (
                    <Callout
                      tone="warn"
                      icon={<ShieldAlert size={16} />}
                      title="当前仍在使用默认管理员凭据"
                      data-testid="setup-wizard-default-password-warn"
                      actions={
                        onNavigate ? (
                          <Button
                            size="xs"
                            variant="secondary"
                            onClick={() => {
                              onClose();
                              onNavigate('settings', 'security');
                            }}
                          >
                            <AlertTriangle size={13} aria-hidden="true" />
                            前往修改密码
                          </Button>
                        ) : undefined
                      }
                    >
                      <span className="t-meta">
                        为了保障云盘与媒体库安全，建议完成配置后尽快前往「系统设置 → 账号与密码」修改默认密码。
                      </span>
                    </Callout>
                  ) : null}
                </Stack>
              ) : null}
            </>
          )}
        </div>
      </Modal>

      <P115QRLoginModal
        open={qrModalOpen}
        currentBackend={baseline?.backend ?? draft?.backend ?? '115'}
        onClose={() => setQrModalOpen(false)}
        onConfirmed={(switchedBackend) => handleP115QRConfirmed(switchedBackend)}
      />

      <DirPickerDialog
        open={Boolean(dirPicker)}
        title={dirPicker?.title ?? '选择目录'}
        backend={draft?.backend ?? 'cd2'}
        initialRef={dirPicker?.initialRef ?? ''}
        onClose={() => setDirPicker(null)}
        onSelect={(ref) => {
          dirPicker?.onSelect(ref);
          setDirPicker(null);
        }}
      />

      <LocalDirPickerDialog
        open={Boolean(localDirPicker)}
        title={localDirPicker?.title ?? '选择本地目录'}
        initialPath={localDirPicker?.initialPath ?? ''}
        onClose={() => setLocalDirPicker(null)}
        onSelect={(p) => {
          localDirPicker?.onSelect(p);
          setLocalDirPicker(null);
        }}
      />
    </>
  );
}

export default SetupWizardModal;
