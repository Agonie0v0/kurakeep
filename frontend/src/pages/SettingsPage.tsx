import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react';
import {
  Bell,
  HardDrive,
  Palette,
  RotateCcw,
  Save,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Tv,
  type LucideIcon,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import {
  Button,
  Callout,
  InlineRow,
  PageHeader,
  Panel,
  SectionTabs,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import { cloneCategories, useCategories } from '../lib/categories';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import type {
  AppConfigPatch,
  DeadlinkConfig,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
  ScraperTabId,
  SettingsSubSectionId,
  SettingsTabId,
  StrmSyncProgress,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { AppearanceSection } from './settings/AppearanceSection';
import {
  DEFAULT_EMBY_CONFIG,
  EmbyMappingsSection,
  EmbyServerSection,
  EmbyWebhookSection,
} from './settings/EmbySection';
import {
  EngineCoreSection,
  EngineDeadlinkSection,
  EnginePolicySection,
} from './settings/EngineSection';
import { Block } from './settings/fields';
import {
  DEFAULT_NOTIFY_CONFIG,
  NotifyBarkSection,
  NotifyControlSection,
  NotifyTelegramSection,
  NotifyWebhookSection,
} from './settings/NotifySection';
import { DEFAULT_OPENAPI_CONFIG, OpenApiSection } from './settings/OpenApiSection';
import { SecuritySection } from './settings/SecuritySection';
import {
  OrganizingFolders,
  StorageSection,
  applyCategoriesSync,
  hasDriveAccess,
  hasOrganizingFolders,
  resolveFallbackCategories,
  type PickDirHandler,
} from './settings/StorageSection';

const ArticlePage = lazy(() => import('./ArticlePage'));
const ScraperCenterPage = lazy(() => import('./ScraperCenterPage'));
const StrmPage = lazy(() => import('./StrmPage'));
const SubtitlesPage = lazy(() => import('./SubtitlesPage'));

export type SettingsSubRoute = SettingsTabId;

/** 兼容旧版 SettingsTab 导出 */
export type SettingsTab =
  | 'storage'
  | 'organize'
  | 'scraper'
  | 'streaming'
  | 'media'
  | 'engine'
  | 'notify'
  | 'emby'
  | 'security'
  | 'appearance'
  | 'update'
  | 'system';

type CanonicalSettingsTab =
  | 'storage'
  | 'organize'
  | 'scraper'
  | 'streaming'
  | 'notify'
  | 'security'
  | 'appearance';

interface ResolvedSettingsTarget {
  tab: CanonicalSettingsTab;
  sub?: SettingsSubSectionId;
}

function resolveSettingsTarget(
  rawTab?: SettingsTabId | SettingsTab,
  rawSub?: SettingsSubSectionId,
): ResolvedSettingsTarget {
  switch (rawTab) {
    case 'organize':
      return { tab: 'organize', sub: rawSub };
    case 'scraper':
      return { tab: 'scraper', sub: rawSub };
    case 'engine':
      return { tab: 'scraper', sub: rawSub ?? 'sources' };
    case 'media':
      return { tab: 'scraper', sub: rawSub ?? 'media' };
    case 'streaming':
      return { tab: 'streaming', sub: rawSub };
    case 'emby':
      return { tab: 'streaming', sub: rawSub ?? 'emby' };
    case 'notify':
      return { tab: 'notify', sub: rawSub };
    case 'security':
      return { tab: 'security', sub: rawSub };
    case 'system':
      return { tab: 'security', sub: rawSub ?? 'account' };
    case 'appearance':
      return { tab: 'appearance', sub: rawSub };
    case 'update':
      return { tab: 'appearance', sub: 'update' };
    case 'storage':
    default:
      return { tab: 'storage', sub: rawSub };
  }
}

interface SettingsRailItem {
  id: CanonicalSettingsTab;
  label: string;
  icon: LucideIcon;
  dot?: boolean;
  dotTone?: 'warn' | 'danger';
}

export interface SettingsPageProps {
  activeTab?: SettingsTabId;
  activeSubSection?: SettingsSubSectionId;
  subRoute?: SettingsSubRoute;
  initialTab?: SettingsTab;
  anchorScrollNonce?: number;
  onTabChange?: (tab: SettingsTabId, sub?: SettingsSubSectionId) => void;
  counts?: {
    hasUpdate?: boolean;
    hasCredentialAlert?: boolean;
  };
  appearance: AppearanceController;
  status?: SystemStatus | null;
  liveStrmProgress?: StrmSyncProgress | null;
  onCancelRun?: () => Promise<void>;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checkingUpdate: boolean;
  onCheckUpdate: (force: boolean) => Promise<void>;
  onRefreshAll: () => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onOpenSetupWizard?: () => void;
  registerDirtyGuard?: RegisterDirtyGuard;
  username?: string;
  defaultPassword?: boolean;
  defaultCredentials?: boolean;
}

interface SecretInputs {
  cd2Token: string;
  cookies115: string;
  telegramBotToken: string;
  barkKey: string;
  webhookSecret: string;
  embyApiKey: string;
  openapiWebhookSecret: string;
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  telegramBotToken: '',
  barkKey: '',
  webhookSecret: '',
  embyApiKey: '',
  openapiWebhookSecret: '',
};

const DEFAULT_DEADLINK_CONFIG: DeadlinkConfig = {
  enabled: false,
  interval_days: 7,
  batch_limit: 50,
};

function normalizeSettingsConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  const normalizedCategories = cloneCategories(resolveFallbackCategories(rawCfg));
  return applyCategoriesSync(
    {
      ...rawCfg,
      local_root: rawCfg.local_root ?? '',
      engine: {
        ...rawCfg.engine,
        diagnostics_cache_min: rawCfg.engine?.diagnostics_cache_min ?? 30,
      },
      deadlink: {
        ...DEFAULT_DEADLINK_CONFIG,
        ...(rawCfg.deadlink ?? {}),
        enabled: Boolean(rawCfg.deadlink?.enabled),
      },
      notify: {
        ...DEFAULT_NOTIFY_CONFIG,
        ...(rawCfg.notify ?? {}),
      },
      emby: {
        ...DEFAULT_EMBY_CONFIG,
        ...(rawCfg.emby ?? {}),
        path_mappings: Array.isArray(rawCfg.emby?.path_mappings)
          ? rawCfg.emby.path_mappings.map((m) => ({ ...m }))
          : [],
      },
      openapi: {
        ...DEFAULT_OPENAPI_CONFIG,
        ...(rawCfg.openapi ?? {}),
      },
    },
    normalizedCategories,
  );
}

/** 仅提取存储与分类路由字段，不回传其他模块字段 */
function editableStorageAndRoutesPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const cats = resolveFallbackCategories(config);
  const synced = applyCategoriesSync(config, cats);
  const patch: AppConfigPatch = {
    backend: synced.backend,
    cd2_address: synced.cd2_address,
    local_root: synced.local_root ?? '',
    mixed_inbox: synced.mixed_inbox.trim(),
    jav_inbox: synced.jav_inbox,
    cn_inbox: synced.cn_inbox,
    jav_library: synced.jav_library,
    cn_library: synced.cn_library,
    categories: cats,
  };
  if (secrets.cd2Token.trim()) patch.cd2_token = secrets.cd2Token.trim();
  if (secrets.cookies115.trim()) patch.cookies_115 = secrets.cookies115.trim();
  return patch;
}

/** 仅提取整理引擎定时与死链巡检字段 */
function editableOrganizePatch(config: PublicAppConfig): AppConfigPatch {
  return {
    engine: {
      ...config.engine,
      diagnostics_cache_min: config.engine?.diagnostics_cache_min ?? 30,
    },
    deadlink: {
      enabled: Boolean(config.deadlink?.enabled),
      interval_days: config.deadlink?.interval_days ?? 7,
      batch_limit: config.deadlink?.batch_limit ?? 50,
    },
  };
}

/** 仅提取 Emby 联动字段 */
function editableEmbyPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const embyCfg = {
    ...DEFAULT_EMBY_CONFIG,
    ...(config.emby ?? {}),
    path_mappings: Array.isArray(config.emby?.path_mappings)
      ? config.emby.path_mappings
          .map((m) => ({
            cloud_prefix: m.cloud_prefix.trim(),
            emby_prefix: m.emby_prefix.trim(),
          }))
          .filter((m) => m.cloud_prefix || m.emby_prefix)
      : [],
  };

  const patch: AppConfigPatch = {
    emby: {
      enabled: embyCfg.enabled,
      base_url: embyCfg.base_url,
      path_mappings: embyCfg.path_mappings,
      refresh_delay_sec: embyCfg.refresh_delay_sec,
      verify_delay_min: embyCfg.verify_delay_min,
      webhook_delete_enabled: Boolean(embyCfg.webhook_delete_enabled ?? false),
      webhook_delete_max_ops:
        typeof embyCfg.webhook_delete_max_ops === 'number' &&
        Number.isFinite(embyCfg.webhook_delete_max_ops) &&
        embyCfg.webhook_delete_max_ops >= 1
          ? Math.min(100, Math.round(embyCfg.webhook_delete_max_ops))
          : 10,
    },
  };

  if (secrets.embyApiKey.trim() && patch.emby) {
    patch.emby.api_key = secrets.embyApiKey.trim();
  }
  return patch;
}

/** 仅提取消息通知字段（绝不包含 Emby） */
function editableNotifyPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const notifyCfg = {
    ...DEFAULT_NOTIFY_CONFIG,
    ...(config.notify ?? {}),
  };

  const patch: AppConfigPatch = {
    notify: {
      enabled: notifyCfg.enabled,
      notify_on_success: notifyCfg.notify_on_success,
      notify_on_error: notifyCfg.notify_on_error,
      skip_empty_run: notifyCfg.skip_empty_run,
      skip_dry_run: notifyCfg.skip_dry_run,
      proxy_url: notifyCfg.proxy_url,
      telegram_enabled: notifyCfg.telegram_enabled,
      telegram_chat_id: notifyCfg.telegram_chat_id,
      telegram_base_url: notifyCfg.telegram_base_url,
      telegram_polling_enabled: notifyCfg.telegram_polling_enabled,
      telegram_allowed_chat_ids: notifyCfg.telegram_allowed_chat_ids,
      bark_enabled: notifyCfg.bark_enabled,
      bark_url: notifyCfg.bark_url,
      webhook_enabled: notifyCfg.webhook_enabled,
      webhook_url: notifyCfg.webhook_url,
    },
  };

  if (secrets.telegramBotToken.trim() && patch.notify) {
    patch.notify.telegram_bot_token = secrets.telegramBotToken.trim();
  }
  if (secrets.barkKey.trim() && patch.notify) {
    patch.notify.bark_key = secrets.barkKey.trim();
  }
  if (secrets.webhookSecret.trim() && patch.notify) {
    patch.notify.webhook_secret = secrets.webhookSecret.trim();
  }
  return patch;
}

/** 仅提取 OpenAPI 字段 */
function editableOpenApiPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const openapiCfg = {
    ...DEFAULT_OPENAPI_CONFIG,
    ...(config.openapi ?? {}),
  };

  const patch: AppConfigPatch = {
    openapi: {
      enabled: openapiCfg.enabled,
      default_rate_limit_rpm: openapiCfg.default_rate_limit_rpm,
      allow_organize_submit: openapiCfg.allow_organize_submit,
      webhook_url: openapiCfg.webhook_url,
    },
  };

  if (secrets.openapiWebhookSecret.trim() && patch.openapi) {
    patch.openapi.webhook_secret = secrets.openapiWebhookSecret.trim();
  }
  return patch;
}

function editableSettings(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  return {
    ...editableStorageAndRoutesPatch(config, secrets),
    ...editableOrganizePatch(config),
    ...editableEmbyPatch(config, secrets),
    ...editableNotifyPatch(config, secrets),
    ...editableOpenApiPatch(config, secrets),
  };
}

function serializeStorageSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableStorageAndRoutesPatch(cfg, secrets),
    cd2Token: secrets.cd2Token,
    cookies115: secrets.cookies115,
  });
}

function serializeOrganizeSnapshot(cfg: PublicAppConfig): string {
  return JSON.stringify(editableOrganizePatch(cfg));
}

function serializeEmbySnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableEmbyPatch(cfg, secrets),
    embyApiKey: secrets.embyApiKey,
  });
}

function serializeNotifySnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableNotifyPatch(cfg, secrets),
    telegramBotToken: secrets.telegramBotToken,
    barkKey: secrets.barkKey,
    webhookSecret: secrets.webhookSecret,
  });
}

function serializeOpenApiSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableOpenApiPatch(cfg, secrets),
    openapiWebhookSecret: secrets.openapiWebhookSecret,
  });
}

function changedSettings(before: AppConfigPatch, after: AppConfigPatch): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of ['engine', 'deadlink', 'notify', 'emby', 'openapi'] as const) {
    const updated = patch[section];
    if (updated) {
      const nestedDiff = changedFields(before[section], updated);
      if (Object.keys(nestedDiff).length > 0) {
        patch[section] = nestedDiff;
      } else {
        delete patch[section];
      }
    }
  }
  return patch;
}

export function SettingsPage({
  activeTab,
  activeSubSection,
  subRoute,
  initialTab,
  anchorScrollNonce = 0,
  onTabChange,
  counts,
  appearance,
  status,
  liveStrmProgress,
  onCancelRun,
  versionInfo,
  updateCheck,
  liveUpdateState,
  checkingUpdate,
  onCheckUpdate,
  onRefreshAll,
  onNavigate,
  onOpenSetupWizard,
  registerDirtyGuard,
  username,
  defaultPassword = false,
  defaultCredentials = false,
}: SettingsPageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();

  const resolved = resolveSettingsTarget(
    activeTab ?? subRoute ?? initialTab,
    activeSubSection,
  );
  const routeTab: CanonicalSettingsTab = resolved.tab;
  const effectiveSub: SettingsSubSectionId | undefined = resolved.sub;

  const organizeSub: 'schedule' | 'article' =
    effectiveSub === 'article' ? 'article' : 'schedule';
  const scraperSub: ScraperTabId =
    effectiveSub === 'translate' || effectiveSub === 'media'
      ? effectiveSub
      : 'sources';
  const streamingSub: 'emby' | 'strm' | 'subtitles' =
    effectiveSub === 'strm' || effectiveSub === 'subtitles'
      ? effectiveSub
      : 'emby';

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);
  const [secrets, setSecrets] = useState<SecretInputs>(EMPTY_SECRETS);
  const [pickerTarget, setPickerTarget] = useState<{
    initialRef: string;
    label: string;
    onSelect: (ref: string) => void;
  } | null>(null);

  const safeNavigate = useCallback(
    (page: NavPage, subTab?: string) => {
      onNavigate?.(page, subTab);
    },
    [onNavigate],
  );

  const applyConfigSnapshot = useCallback(
    (rawCfg: PublicAppConfig) => {
      const nextDraft = normalizeSettingsConfig(rawCfg);
      const nextBase = normalizeSettingsConfig(rawCfg);
      setConfig(nextDraft);
      setBaselineConfig(nextBase);
      setSecrets(EMPTY_SECRETS);
      syncGlobalCategories(cloneCategories(resolveFallbackCategories(nextBase)));
    },
    [syncGlobalCategories],
  );

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取设置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingConfig(false);
    }
  }, [applyConfigSnapshot, toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  useEffect(() => {
    const anchorId =
      routeTab === 'appearance' && effectiveSub === 'update'
        ? 'settings-update-block'
        : routeTab === 'storage' && effectiveSub === 'routes'
          ? 'settings-routes-block'
          : routeTab === 'security' && effectiveSub === 'openapi'
            ? 'settings-openapi-block'
            : null;

    if (anchorId) {
      const raf = window.requestAnimationFrame(() => {
        const el = document.getElementById(anchorId);
        el?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
      return () => window.cancelAnimationFrame(raf);
    }

    if (anchorScrollNonce > 0) {
      window.scrollTo({ top: 0 });
    }
    return undefined;
  }, [routeTab, effectiveSub, anchorScrollNonce]);

  const handleTabChange = useCallback(
    (next: CanonicalSettingsTab, sub?: SettingsSubSectionId) => {
      if (onTabChange) {
        onTabChange(next, sub);
      } else if (onNavigate) {
        onNavigate('settings', sub ? `${next}&sub=${sub}` : next);
      }
    },
    [onTabChange, onNavigate],
  );

  const handleDiscard = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSaveConfig = async () => {
    if (!config || !baselineConfig || saving) return;
    const patch = changedSettings(
      editableSettings(baselineConfig),
      editableSettings(config, secrets),
    );
    if (Object.keys(patch).length === 0) {
      handleDiscard();
      return;
    }
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('settings');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleP115QRSuccess = async (switchedBackend: boolean) => {
    setSecrets((s) => ({ ...s, cookies115: '' }));
    try {
      const fresh = await api.getConfig();
      setConfig((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : normalizeSettingsConfig(fresh),
      );
      setBaselineConfig((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : normalizeSettingsConfig(fresh),
      );
      notifyConfigUpdated('settings');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
    } catch (err) {
      toast.error(
        '刷新配置失败',
        err instanceof Error ? err.message : undefined,
      );
    }
  };

  const handlePickDir: PickDirHandler = useCallback(
    (fieldPath, label, options) => {
      if (!config) return;
      if (!hasDriveAccess(config)) {
        toast.warning('请先保存并连接存储后端');
        return;
      }
      const initialRef =
        options?.initialRef ??
        (fieldPath === 'mixed_inbox' ? config.mixed_inbox : '');
      const onSelect =
        options?.onSelected ??
        ((ref: string) => {
          if (fieldPath === 'mixed_inbox') {
            setConfig((prev) => (prev ? { ...prev, mixed_inbox: ref } : prev));
          }
        });
      setPickerTarget({ initialRef, label, onSelect });
    },
    [config, toast],
  );

  const handlePreviewRun = useCallback(async () => {
    try {
      await api.triggerRun(true);
      toast.success('已触发预览整理', '可前往「自动整理」查看预览结果');
      await onRefreshAll();
    } catch (err) {
      toast.error(
        '启动预览失败',
        err instanceof Error ? err.message : undefined,
      );
    }
  }, [onRefreshAll, toast]);

  const storageDirty = Boolean(
    config &&
      baselineConfig &&
      serializeStorageSnapshot(config, secrets) !==
        serializeStorageSnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const organizeDirty = Boolean(
    config &&
      baselineConfig &&
      serializeOrganizeSnapshot(config) !==
        serializeOrganizeSnapshot(baselineConfig),
  );
  const embyFieldsDirty = Boolean(
    config &&
      baselineConfig &&
      serializeEmbySnapshot(config, secrets) !==
        serializeEmbySnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const notifyDirty = Boolean(
    config &&
      baselineConfig &&
      serializeNotifySnapshot(config, secrets) !==
        serializeNotifySnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const openapiFieldsDirty = Boolean(
    config &&
      baselineConfig &&
      serializeOpenApiSnapshot(config, EMPTY_SECRETS) !==
        serializeOpenApiSnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const webhookSecretDirty = Boolean(secrets.openapiWebhookSecret.trim());
  const embyDirty =
    embyFieldsDirty || (webhookSecretDirty && routeTab === 'streaming');
  const openapiDirty =
    openapiFieldsDirty || (webhookSecretDirty && routeTab !== 'streaming');

  const isDirty =
    storageDirty ||
    organizeDirty ||
    embyFieldsDirty ||
    notifyDirty ||
    openapiFieldsDirty ||
    webhookSecretDirty;

  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('settings', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'settings' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
    });
  }, [loadConfig]);

  const hasCredentialAlert = Boolean(
    counts?.hasCredentialAlert || defaultCredentials || defaultPassword,
  );
  const hasUpdate = Boolean(counts?.hasUpdate || updateCheck?.update_available);

  const railItems: readonly SettingsRailItem[] = [
    {
      id: 'storage',
      label: '存储与目录',
      icon: HardDrive,
      dot: storageDirty,
      dotTone: 'warn',
    },
    {
      id: 'organize',
      label: '整理与自动化',
      icon: SlidersHorizontal,
      dot: organizeDirty,
      dotTone: 'warn',
    },
    {
      id: 'scraper',
      label: '刮削与元数据',
      icon: Sparkles,
    },
    {
      id: 'streaming',
      label: 'Emby、STRM 与字幕',
      icon: Tv,
      dot: embyDirty,
      dotTone: 'warn',
    },
    {
      id: 'notify',
      label: '消息通知',
      icon: Bell,
      dot: notifyDirty,
      dotTone: 'warn',
    },
    {
      id: 'security',
      label: '对外 API 与安全',
      icon: ShieldCheck,
      dot: openapiDirty || hasCredentialAlert,
      dotTone: hasCredentialAlert && !openapiDirty ? 'danger' : 'warn',
    },
    {
      id: 'appearance',
      label: '外观、隐私与版本',
      icon: Palette,
      dot: hasUpdate,
      dotTone: 'warn',
    },
  ];

  const isEmbeddedView =
    (routeTab === 'organize' && organizeSub === 'article') ||
    routeTab === 'scraper' ||
    (routeTab === 'streaming' &&
      (streamingSub === 'strm' || streamingSub === 'subtitles'));

  const dirtySources: Array<{ tab: CanonicalSettingsTab; sub?: SettingsSubSectionId; label: string }> = [
    ...(storageDirty ? [{ tab: 'storage' as const, label: '存储与目录' }] : []),
    ...(organizeDirty
      ? [{ tab: 'organize' as const, sub: 'schedule' as const, label: '整理与自动化' }]
      : []),
    ...(embyDirty
      ? [{ tab: 'streaming' as const, sub: 'emby' as const, label: 'Emby 联动' }]
      : []),
    ...(notifyDirty ? [{ tab: 'notify' as const, label: '消息通知' }] : []),
    ...(openapiDirty
      ? [{ tab: 'security' as const, sub: 'openapi' as const, label: '对外 API' }]
      : []),
  ];

  const currentViewHasOwnDirty =
    (routeTab === 'storage' && storageDirty) ||
    (routeTab === 'organize' && organizeSub === 'schedule' && organizeDirty) ||
    (routeTab === 'streaming' && streamingSub === 'emby' && embyDirty) ||
    (routeTab === 'notify' && notifyDirty) ||
    (routeTab === 'security' && openapiDirty);

  const jumpTarget = !currentViewHasOwnDirty ? dirtySources[0] ?? null : null;
  const dirtyText =
    !currentViewHasOwnDirty || dirtySources.length > 1
      ? `${dirtySources.map((s) => s.label).join(' / ')}有未保存更改`
      : '有未保存更改';

  const renderSectionPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="settings-grid-2">
          <Panel className="crystal-lens">
            <Skeleton size="title" width="sm" />
            <Skeleton size="panel" />
          </Panel>
          <Panel className="crystal-lens">
            <Skeleton size="title" width="sm" />
            <Skeleton size="tall" />
          </Panel>
        </div>
      );
    }
    return (
      <Panel className="crystal-lens">
        <div className="opt-row">
          <span className="t-meta">配置尚未加载</span>
          <Button size="sm" onClick={() => void loadConfig()}>
            重新加载
          </Button>
        </div>
      </Panel>
    );
  };

  const renderEmbeddedFallback = () => (
    <Panel className="crystal-lens">
      <Skeleton size="title" width="sm" />
      <Skeleton size="panel" />
    </Panel>
  );

  return (
    <div
      className={`settings-anchor-page prism-view-glide${
        isDirty && !isEmbeddedView ? ' is-dirty' : ''
      }`}
      data-testid="settings-page"
    >
      <PageHeader
        title="系统设置"
        meta="存储连接、整理策略、刮削元数据、播放联动与系统安全"
        actions={
          onOpenSetupWizard ? (
            <Button
              size="sm"
              data-testid="settings-open-setup-wizard"
              onClick={() => {
                if (isDirty) {
                  toast.warning('请先保存或撤销当前设置更改');
                  return;
                }
                onOpenSetupWizard();
              }}
            >
              <Sparkles size={14} aria-hidden="true" />
              首次配置引导
            </Button>
          ) : undefined
        }
      />

      <div className="settings-layout">
        <nav
          className="settings-anchor-nav crystal-lens"
          aria-label="系统设置分类"
          data-testid="settings-category-rail"
        >
          {railItems.map((item) => {
            const Icon = item.icon;
            const active = routeTab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                id={`settings-tab-${item.id}`}
                className="settings-anchor-btn"
                aria-current={active ? 'page' : undefined}
                data-testid={`settings-rail-${item.id}`}
                onClick={() => handleTabChange(item.id)}
              >
                <span className="settings-anchor-btn-main">
                  <Icon size={15} className="settings-anchor-icon" aria-hidden="true" />
                  <span className="settings-anchor-text">{item.label}</span>
                </span>
                {item.dot ? (
                  <span
                    className={`settings-anchor-dot${
                      item.dotTone === 'danger' ? ' is-danger' : ''
                    }`}
                    aria-hidden="true"
                  />
                ) : null}
              </button>
            );
          })}
        </nav>

        <div className="settings-main-stack">
          {isDirty && isEmbeddedView ? (
            <Callout
              tone="warn"
              title={dirtyText}
              actions={
                <InlineRow gap="2">
                  {jumpTarget ? (
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={saving}
                      onClick={() => handleTabChange(jumpTarget.tab, jumpTarget.sub)}
                    >
                      查看更改项
                    </Button>
                  ) : null}
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={saving}
                    onClick={handleDiscard}
                  >
                    撤销更改
                  </Button>
                  <Button
                    size="xs"
                    variant="primary"
                    loading={saving}
                    data-testid="settings-save"
                    onClick={() => void handleSaveConfig()}
                  >
                    保存设置
                  </Button>
                </InlineRow>
              }
            >
              离开系统设置前请保存或撤销其他分区的更改。
            </Callout>
          ) : null}

          {/* 1. 存储与目录 */}
          {routeTab === 'storage' ? (
            <section
              id="settings-panel-storage"
              aria-labelledby="settings-tab-storage"
              className="stack"
            >
              {config ? (
                <>
                  <Panel className="crystal-lens">
                    <StorageSection
                      config={config}
                      baselineBackend={baselineConfig?.backend ?? config.backend}
                      cd2TokenInput={secrets.cd2Token}
                      cookies115Input={secrets.cookies115}
                      onChange={setConfig}
                      onCd2TokenChange={(cd2Token) =>
                        setSecrets((s) => ({ ...s, cd2Token }))
                      }
                      onCookies115Change={(cookies115) =>
                        setSecrets((s) => ({ ...s, cookies115 }))
                      }
                      onP115QRSuccess={handleP115QRSuccess}
                    />
                  </Panel>

                  <div id="settings-routes-block" className="settings-section-anchor">
                    <Panel className="crystal-lens">
                      <Block
                        title="分类目录与收件箱路由"
                        hint="配置待整理收件箱与各分类目标媒体库目录，支持浏览云盘或本地路径。"
                      >
                        <OrganizingFolders
                          config={config}
                          onChange={setConfig}
                          onPickDir={handlePickDir}
                          onArticle={() => {
                            if (isDirty) {
                              toast.warning('请先保存或撤销当前设置更改');
                            } else {
                              handleTabChange('organize', 'article');
                            }
                          }}
                        />
                      </Block>
                    </Panel>
                  </div>

                  {onNavigate &&
                  hasDriveAccess(config) &&
                  hasOrganizingFolders(config) &&
                  !isDirty ? (
                    <div className="setup-next">
                      <Button
                        variant="primary"
                        onClick={() => onNavigate('organize', 'run')}
                      >
                        前往自动整理
                      </Button>
                    </div>
                  ) : null}
                </>
              ) : (
                renderSectionPlaceholder()
              )}
            </section>
          ) : null}

          {/* 2. 整理与自动化 */}
          {routeTab === 'organize' ? (
            <section
              id="settings-panel-organize"
              aria-labelledby="settings-tab-organize"
              className="stack"
            >
              <div className="settings-sub-bar">
                <SectionTabs<'schedule' | 'article'>
                  id="settings-organize-sub"
                  label="整理与自动化子分区"
                  className="prism-seg-glass"
                  active={organizeSub}
                  onChange={(sub) => handleTabChange('organize', sub)}
                  tabs={[
                    {
                      id: 'schedule',
                      label: '定时与策略',
                      dot: organizeDirty,
                      dotTone: 'warn',
                    },
                    { id: 'article', label: 'Article 联动' },
                  ]}
                />
              </div>

              {organizeSub === 'schedule' ? (
                config ? (
                  <div className="settings-grid-2">
                    <div className="settings-col">
                      <Panel className="crystal-lens">
                        <EngineCoreSection config={config} onChange={setConfig} />
                      </Panel>
                      <Panel className="crystal-lens">
                        <EngineDeadlinkSection config={config} onChange={setConfig} />
                      </Panel>
                    </div>
                    <Panel className="crystal-lens">
                      <EnginePolicySection config={config} onChange={setConfig} />
                    </Panel>
                  </div>
                ) : (
                  renderSectionPlaceholder()
                )
              ) : (
                <div className="settings-embedded-host">
                  <Suspense fallback={renderEmbeddedFallback()}>
                    <ArticlePage
                      embedded
                      onNavigate={safeNavigate}
                      onRefreshAll={onRefreshAll}
                      onPreview={handlePreviewRun}
                      running={Boolean(status?.running)}
                      registerDirtyGuard={registerDirtyGuard}
                    />
                  </Suspense>
                </div>
              )}
            </section>
          ) : null}

          {/* 3. 刮削与元数据 */}
          {routeTab === 'scraper' ? (
            <section
              id="settings-panel-scraper"
              aria-labelledby="settings-tab-scraper"
              className="stack"
            >
              <div className="settings-sub-bar">
                <SectionTabs<'sources' | 'translate' | 'media'>
                  id="settings-scraper-sub"
                  label="刮削与元数据子分区"
                  className="prism-seg-glass"
                  active={
                    scraperSub === 'translate' || scraperSub === 'media'
                      ? scraperSub
                      : 'sources'
                  }
                  onChange={(sub) => handleTabChange('scraper', sub)}
                  tabs={[
                    { id: 'sources', label: '数据源与优先级' },
                    { id: 'translate', label: '翻译与映射' },
                    { id: 'media', label: '输出与水印' },
                  ]}
                />
              </div>

              <div className="settings-embedded-host">
                <Suspense fallback={renderEmbeddedFallback()}>
                  <ScraperCenterPage
                    activeTab={scraperSub}
                    onTabChange={(t) =>
                      handleTabChange('scraper', t as SettingsSubSectionId)
                    }
                    versionInfo={versionInfo}
                    onNavigate={safeNavigate}
                    onRefreshAll={onRefreshAll}
                    registerDirtyGuard={registerDirtyGuard}
                  />
                </Suspense>
              </div>
            </section>
          ) : null}

          {/* 4. Emby、STRM 与字幕 */}
          {routeTab === 'streaming' ? (
            <section
              id="settings-panel-streaming"
              aria-labelledby="settings-tab-streaming"
              className="stack"
            >
              <div className="settings-sub-bar">
                <SectionTabs<'emby' | 'strm' | 'subtitles'>
                  id="settings-streaming-sub"
                  label="播放与联动子分区"
                  className="prism-seg-glass"
                  active={streamingSub}
                  onChange={(sub) => handleTabChange('streaming', sub)}
                  tabs={[
                    {
                      id: 'emby',
                      label: 'Emby 联动',
                      dot: embyDirty,
                      dotTone: 'warn',
                    },
                    { id: 'strm', label: 'STRM 与 302' },
                    { id: 'subtitles', label: '字幕设置' },
                  ]}
                />
              </div>

              {streamingSub === 'emby' ? (
                config ? (
                  <div className="settings-grid-2">
                    <div className="settings-col">
                      <Panel className="crystal-lens">
                        <EmbyServerSection
                          config={config}
                          embyApiKeyInput={secrets.embyApiKey}
                          onChange={setConfig}
                          onEmbyApiKeyChange={(embyApiKey) =>
                            setSecrets((s) => ({ ...s, embyApiKey }))
                          }
                        />
                      </Panel>
                      <Panel className="crystal-lens">
                        <EmbyWebhookSection
                          config={config}
                          openapiWebhookSecretInput={secrets.openapiWebhookSecret}
                          onChange={setConfig}
                          onOpenapiWebhookSecretChange={(openapiWebhookSecret) =>
                            setSecrets((s) => ({ ...s, openapiWebhookSecret }))
                          }
                        />
                      </Panel>
                    </div>
                    <Panel className="crystal-lens">
                      <EmbyMappingsSection config={config} onChange={setConfig} />
                    </Panel>
                  </div>
                ) : (
                  renderSectionPlaceholder()
                )
              ) : streamingSub === 'strm' ? (
                <div className="settings-embedded-host">
                  <Suspense fallback={renderEmbeddedFallback()}>
                    <StrmPage
                      activeTab="config"
                      onTabChange={() => {}}
                      status={status ?? null}
                      liveStrmProgress={liveStrmProgress ?? null}
                      onCancelRun={onCancelRun ?? (async () => {})}
                      onNavigate={safeNavigate}
                      onRefreshAll={onRefreshAll}
                      registerDirtyGuard={registerDirtyGuard}
                    />
                  </Suspense>
                </div>
              ) : (
                <div className="settings-embedded-host">
                  <Suspense fallback={renderEmbeddedFallback()}>
                    <SubtitlesPage
                      activeTab="settings"
                      onTabChange={() => {}}
                      onNavigate={safeNavigate}
                      onRefreshAll={onRefreshAll}
                      registerDirtyGuard={registerDirtyGuard}
                    />
                  </Suspense>
                </div>
              )}
            </section>
          ) : null}

          {/* 5. 消息通知 */}
          {routeTab === 'notify' ? (
            <section
              id="settings-panel-notify"
              aria-labelledby="settings-tab-notify"
              className="stack"
            >
              {config ? (
                <>
                  <div className="settings-grid-2">
                    <Panel className="crystal-lens">
                      <NotifyControlSection
                        config={config}
                        telegramBotTokenInput={secrets.telegramBotToken}
                        barkKeyInput={secrets.barkKey}
                        webhookSecretInput={secrets.webhookSecret}
                        onChange={setConfig}
                      />
                    </Panel>
                    <Panel className="crystal-lens">
                      <NotifyTelegramSection
                        config={config}
                        telegramBotTokenInput={secrets.telegramBotToken}
                        onChange={setConfig}
                        onTelegramBotTokenChange={(telegramBotToken) =>
                          setSecrets((s) => ({ ...s, telegramBotToken }))
                        }
                      />
                    </Panel>
                  </div>
                  <div className="settings-grid-2">
                    <Panel className="crystal-lens">
                      <NotifyBarkSection
                        config={config}
                        barkKeyInput={secrets.barkKey}
                        onChange={setConfig}
                        onBarkKeyChange={(barkKey) =>
                          setSecrets((s) => ({ ...s, barkKey }))
                        }
                      />
                    </Panel>
                    <Panel className="crystal-lens">
                      <NotifyWebhookSection
                        config={config}
                        webhookSecretInput={secrets.webhookSecret}
                        onChange={setConfig}
                        onWebhookSecretChange={(webhookSecret) =>
                          setSecrets((s) => ({ ...s, webhookSecret }))
                        }
                      />
                    </Panel>
                  </div>
                </>
              ) : (
                renderSectionPlaceholder()
              )}
            </section>
          ) : null}

          {/* 6. 对外 API 与安全 */}
          {routeTab === 'security' ? (
            <section
              id="settings-panel-security"
              aria-labelledby="settings-tab-security"
              className="stack"
            >
              <div className="settings-grid-2">
                <div id="settings-account-block" className="settings-section-anchor">
                  <Panel className="crystal-lens">
                    <SecuritySection
                      username={username}
                      defaultPassword={defaultPassword}
                      defaultCredentials={defaultCredentials}
                      onRefreshAll={onRefreshAll}
                    />
                  </Panel>
                </div>
                <div id="settings-openapi-block" className="settings-section-anchor">
                  {config ? (
                    <Panel className="crystal-lens">
                      <OpenApiSection
                        config={config}
                        webhookSecretInput={secrets.openapiWebhookSecret}
                        onChange={setConfig}
                        onWebhookSecretChange={(openapiWebhookSecret) =>
                          setSecrets((s) => ({ ...s, openapiWebhookSecret }))
                        }
                      />
                    </Panel>
                  ) : (
                    renderSectionPlaceholder()
                  )}
                </div>
              </div>
            </section>
          ) : null}

          {/* 7. 外观、隐私与版本 */}
          {routeTab === 'appearance' ? (
            <section
              id="settings-panel-appearance"
              aria-labelledby="settings-tab-appearance"
              className="stack"
            >
              <Panel className="crystal-lens">
                <AppearanceSection controller={appearance} />
              </Panel>
              <div id="settings-update-block" className="settings-section-anchor">
                <Panel className="crystal-lens">
                  <Block title="版本与更新">
                    <UpdateSettings
                      versionInfo={versionInfo}
                      updateCheck={updateCheck}
                      liveUpdateState={liveUpdateState}
                      checking={checkingUpdate}
                      onCheck={onCheckUpdate}
                    />
                  </Block>
                </Panel>
              </div>
            </section>
          ) : null}
        </div>
      </div>

      {isDirty && !isEmbeddedView ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存更改">
          <span className="kk-dirty-bar-text">{dirtyText}</span>
          <div className="kk-dirty-bar-actions">
            {jumpTarget ? (
              <Button
                size="sm"
                variant="ghost"
                disabled={saving}
                onClick={() => handleTabChange(jumpTarget.tab, jumpTarget.sub)}
              >
                查看更改项
              </Button>
            ) : null}
            <Button
              size="sm"
              variant="secondary"
              disabled={saving}
              onClick={handleDiscard}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              data-testid="settings-save"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存设置
            </Button>
          </div>
        </div>
      ) : null}

      {config ? (
        <DirPickerDialog
          open={pickerTarget !== null}
          title={pickerTarget ? `选择${pickerTarget.label}` : '选择目录'}
          initialRef={pickerTarget ? pickerTarget.initialRef : ''}
          backend={config.backend}
          onClose={() => setPickerTarget(null)}
          onSelect={(ref) => {
            if (!pickerTarget) return;
            pickerTarget.onSelect(ref);
            setPickerTarget(null);
          }}
        />
      ) : null}
    </div>
  );
}
