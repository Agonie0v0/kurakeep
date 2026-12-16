import { useCallback, useEffect, useState } from 'react';
import { RotateCcw, Save } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Badge, Button, PageHeader, Panel, Skeleton } from '../components/ui';
import { changedFields } from '../lib/changedFields';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  SettingsTabId,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { AppearanceSection } from './settings/AppearanceSection';
import {
  DEFAULT_EMBY_CONFIG,
  EmbyMappingsSection,
  EmbyServerSection,
} from './settings/EmbySection';
import {
  DEFAULT_REPLACEMENT_CONFIG,
  EngineCoreSection,
  EngineDeadlinkSection,
  EnginePolicySection,
  EngineReplacementSection,
} from './settings/EngineSection';
import { Block, Divider } from './settings/fields';
import {
  DEFAULT_ARTWORK_CONFIG,
  DEFAULT_SUBTITLE_CONFIG,
  MediaAiSection,
  MediaArtworkSection,
  MediaCoverSection,
  MediaSubtitleSection,
  parseCapturePercents,
} from './settings/MediaSection';
import {
  DEFAULT_NOTIFY_CONFIG,
  NotifyBarkSection,
  NotifyControlSection,
  NotifyTelegramSection,
  NotifyWebhookSection,
} from './settings/NotifySection';
import { DEFAULT_OPENAPI_CONFIG } from './settings/OpenApiSection';
import {
  DEFAULT_SCRAPER_CONFIG,
  DEFAULT_TPDB_CONFIG,
  DEFAULT_TRANSLATOR_CONFIG,
  EMPTY_PROVIDER_SECRET,
  ScrapeSection,
  buildScraperDraftPatch,
  buildTranslatorDraftPatch,
  type ProviderSecretInputs,
} from './settings/ScrapeSection';
import { SecuritySection } from './settings/SecuritySection';
import {
  StorageSection,
  hasDriveAccess,
  hasOrganizingFolders,
  applyCategoriesSync,
  resolveFallbackCategories,
  type PickDirHandler,
  type RouteFieldKey,
} from './settings/StorageSection';

export type SettingsSubRoute = SettingsTabId;

/** 兼容旧版 SettingsTab 导出 */
export type SettingsTab =
  | 'storage'
  | 'media'
  | 'engine'
  | 'notify'
  | 'emby'
  | 'security'
  | 'appearance'
  | 'update'
  | 'system';

type AnchorSectionId =
  | 'sec-appearance'
  | 'sec-storage'
  | 'sec-engine'
  | 'sec-media'
  | 'sec-emby'
  | 'sec-system';

interface AnchorNavItem {
  id: AnchorSectionId;
  label: string;
  tab: SettingsTabId;
}

const ANCHOR_ITEMS: readonly AnchorNavItem[] = [
  { id: 'sec-storage', label: '云盘与资料源', tab: 'storage' },
  { id: 'sec-engine', label: '整理计划', tab: 'engine' },
  { id: 'sec-media', label: '封面与资料', tab: 'media' },
  { id: 'sec-emby', label: '通知与 Emby', tab: 'emby' },
  { id: 'sec-system', label: '账号与更新', tab: 'system' },
  { id: 'sec-appearance', label: '外观与主题', tab: 'appearance' },
];

function mapTabToSubRoute(tab?: SettingsTab): SettingsSubRoute {
  switch (tab) {
    case 'appearance':
      return 'appearance';
    case 'engine':
      return 'engine';
    case 'media':
      return 'media';
    case 'notify':
      return 'notify';
    case 'emby':
      return 'emby';
    case 'security':
    case 'update':
    case 'system':
      return 'system';
    case 'storage':
    default:
      return 'storage';
  }
}

function mapTabToAnchor(tab?: SettingsTab | SettingsTabId): AnchorSectionId {
  switch (tab) {
    case 'appearance':
      return 'sec-appearance';
    case 'engine':
      return 'sec-engine';
    case 'media':
      return 'sec-media';
    case 'notify':
    case 'emby':
      return 'sec-emby';
    case 'security':
    case 'update':
    case 'system':
      return 'sec-system';
    case 'storage':
    default:
      return 'sec-storage';
  }
}

export interface SettingsPageProps {
  activeTab?: SettingsTabId;
  subRoute?: SettingsSubRoute;
  initialTab?: SettingsTab;
  anchorScrollNonce?: number;
  onTabChange?: (tab: SettingsTabId) => void;
  counts?: {
    hasUpdate?: boolean;
    hasCredentialAlert?: boolean;
  };
  appearance: AppearanceController;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checkingUpdate: boolean;
  onCheckUpdate: (force: boolean) => Promise<void>;
  onRefreshAll: () => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  username?: string;
  defaultPassword?: boolean;
  defaultCredentials?: boolean;
}

interface SecretInputs {
  cd2Token: string;
  cookies115: string;
  providerSecrets: Record<string, ProviderSecretInputs>;
  tpdbApiKey: string;
  translatorApiKey: string;
  opensubtitlesApiKey: string;
  openapiWebhookSecret: string;
  aiApiKey: string;
  telegramBotToken: string;
  barkKey: string;
  webhookSecret: string;
  embyApiKey: string;
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  providerSecrets: {},
  tpdbApiKey: '',
  translatorApiKey: '',
  opensubtitlesApiKey: '',
  openapiWebhookSecret: '',
  aiApiKey: '',
  telegramBotToken: '',
  barkKey: '',
  webhookSecret: '',
  embyApiKey: '',
};

function serializeSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
  capturePercentsRaw: string,
): string {
  return JSON.stringify({ cfg, secrets, capturePercentsRaw });
}

function editableSettings(
  config: PublicAppConfig,
  capturePercentsText: string,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const notifyCfg = {
    ...DEFAULT_NOTIFY_CONFIG,
    ...(config.notify ?? {}),
  };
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

  const categoriesPayload = resolveFallbackCategories(config);
  const syncedConfig = applyCategoriesSync(config, categoriesPayload);
  const tpdbCfg = {
    ...DEFAULT_TPDB_CONFIG,
    ...(config.tpdb ?? {}),
  };
  const scraperCfg = {
    ...DEFAULT_SCRAPER_CONFIG,
    ...(config.scraper ?? {}),
  };
  const translatorCfg = {
    ...DEFAULT_TRANSLATOR_CONFIG,
    ...(config.translator ?? {}),
  };
  const artworkCfg = {
    ...DEFAULT_ARTWORK_CONFIG,
    ...(config.artwork ?? {}),
  };
  const subtitleCfg = {
    ...DEFAULT_SUBTITLE_CONFIG,
    ...(config.subtitle ?? {}),
  };
  const replacementCfg = {
    ...DEFAULT_REPLACEMENT_CONFIG,
    ...(config.replacement ?? {}),
  };
  const openapiCfg = {
    ...DEFAULT_OPENAPI_CONFIG,
    ...(config.openapi ?? {}),
  };
  const effectiveProviderSecrets: Record<string, ProviderSecretInputs> = {
    ...secrets.providerSecrets,
    ...(secrets.tpdbApiKey.trim()
      ? {
          TPDB: {
            ...(secrets.providerSecrets.TPDB ?? EMPTY_PROVIDER_SECRET),
            api_key: secrets.tpdbApiKey.trim(),
          },
        }
      : {}),
  };

  const patch: AppConfigPatch = {
    backend: config.backend,
    cd2_address: config.cd2_address,
    local_root: config.local_root,
    mixed_inbox: config.mixed_inbox,
    jav_inbox: syncedConfig.jav_inbox,
    cn_inbox: syncedConfig.cn_inbox,
    jav_library: syncedConfig.jav_library,
    cn_library: syncedConfig.cn_library,
    categories: categoriesPayload,
    scraper: buildScraperDraftPatch(scraperCfg, effectiveProviderSecrets),
    translator: buildTranslatorDraftPatch(translatorCfg, secrets.translatorApiKey),
    artwork: artworkCfg,
    subtitle: {
      enabled: subtitleCfg.enabled,
      match_local: subtitleCfg.match_local,
      online_enabled: subtitleCfg.online_enabled,
      online_providers: subtitleCfg.online_providers,
      preferred_langs: subtitleCfg.preferred_langs,
      auto_backfill: subtitleCfg.auto_backfill,
    },
    replacement: replacementCfg,
    openapi: {
      enabled: openapiCfg.enabled,
      default_rate_limit_rpm: openapiCfg.default_rate_limit_rpm,
      allow_organize_submit: openapiCfg.allow_organize_submit,
      webhook_url: openapiCfg.webhook_url,
    },
    tpdb: {
      enabled: tpdbCfg.enabled,
      base_url: tpdbCfg.base_url.trim(),
      timeout_sec: tpdbCfg.timeout_sec,
    },
    engine: config.engine,
    ai: {
      enabled: config.ai.enabled,
      base_url: config.ai.base_url,
      model: config.ai.model,
      assist_jav_number: config.ai.assist_jav_number,
    },
    cover: {
      ...config.cover,
      capture_percents: parseCapturePercents(capturePercentsText),
    },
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
    emby: {
      enabled: embyCfg.enabled,
      base_url: embyCfg.base_url,
      path_mappings: embyCfg.path_mappings,
      refresh_delay_sec: embyCfg.refresh_delay_sec,
      verify_delay_min: embyCfg.verify_delay_min,
    },
    ...(config.deadlink ? { deadlink: config.deadlink } : {}),
  };

  if (secrets.cd2Token.trim()) patch.cd2_token = secrets.cd2Token.trim();
  if (secrets.cookies115.trim()) patch.cookies_115 = secrets.cookies115.trim();
  if (secrets.tpdbApiKey.trim() && patch.tpdb) {
    patch.tpdb.api_key = secrets.tpdbApiKey.trim();
  }
  if (secrets.opensubtitlesApiKey.trim() && patch.subtitle) {
    patch.subtitle.opensubtitles_api_key = secrets.opensubtitlesApiKey.trim();
  }
  if (secrets.openapiWebhookSecret.trim() && patch.openapi) {
    patch.openapi.webhook_secret = secrets.openapiWebhookSecret.trim();
  }
  if (secrets.aiApiKey.trim() && patch.ai) {
    patch.ai.api_key = secrets.aiApiKey.trim();
  }
  if (secrets.telegramBotToken.trim() && patch.notify) {
    patch.notify.telegram_bot_token = secrets.telegramBotToken.trim();
  }
  if (secrets.barkKey.trim() && patch.notify) {
    patch.notify.bark_key = secrets.barkKey.trim();
  }
  if (secrets.webhookSecret.trim() && patch.notify) {
    patch.notify.webhook_secret = secrets.webhookSecret.trim();
  }
  if (secrets.embyApiKey.trim() && patch.emby) {
    patch.emby.api_key = secrets.embyApiKey.trim();
  }
  return patch;
}

function changedSettings(before: AppConfigPatch, after: AppConfigPatch): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of [
    'scraper',
    'translator',
    'artwork',
    'subtitle',
    'replacement',
    'openapi',
    'tpdb',
    'engine',
    'ai',
    'cover',
    'notify',
    'emby',
    'deadlink',
  ] as const) {
    const updated = patch[section];
    if (updated) patch[section] = changedFields(before[section], updated);
  }
  return patch;
}

export function SettingsPage({
  activeTab,
  subRoute,
  initialTab,
  anchorScrollNonce = 0,
  onTabChange,
  counts,
  appearance,
  versionInfo,
  updateCheck,
  liveUpdateState,
  checkingUpdate,
  onCheckUpdate,
  onRefreshAll,
  onNavigate,
  username,
  defaultPassword = false,
  defaultCredentials = false,
}: SettingsPageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();
  const routeTab = activeTab ?? subRoute ?? mapTabToSubRoute(initialTab);
  const activeAnchor = mapTabToAnchor(routeTab);

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(
    null,
  );
  const [baselinePercents, setBaselinePercents] = useState('15, 30, 50');
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  const [secrets, setSecrets] = useState<SecretInputs>(EMPTY_SECRETS);
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');

  const [pickerTarget, setPickerTarget] = useState<{
    initialRef: string;
    label: string;
    onSelect: (ref: string) => void;
  } | null>(null);

  const applyConfigSnapshot = useCallback(
    (rawCfg: PublicAppConfig) => {
      const normalizedCategories = resolveFallbackCategories(rawCfg);
      const cfg: PublicAppConfig = applyCategoriesSync(
        {
          ...rawCfg,
          local_root: rawCfg.local_root ?? '',
          engine: {
            ...rawCfg.engine,
            diagnostics_cache_min: rawCfg.engine?.diagnostics_cache_min ?? 30,
          },
          tpdb: {
            ...DEFAULT_TPDB_CONFIG,
            ...(rawCfg.tpdb ?? {}),
          },
          scraper: {
            ...DEFAULT_SCRAPER_CONFIG,
            ...(rawCfg.scraper ?? {}),
            providers: {
              ...DEFAULT_SCRAPER_CONFIG.providers,
              ...(rawCfg.scraper?.providers ?? {}),
            },
          },
          translator: {
            ...DEFAULT_TRANSLATOR_CONFIG,
            ...(rawCfg.translator ?? {}),
          },
          artwork: {
            ...DEFAULT_ARTWORK_CONFIG,
            ...(rawCfg.artwork ?? {}),
          },
          subtitle: {
            ...DEFAULT_SUBTITLE_CONFIG,
            ...(rawCfg.subtitle ?? {}),
          },
          replacement: {
            ...DEFAULT_REPLACEMENT_CONFIG,
            ...(rawCfg.replacement ?? {}),
          },
          openapi: {
            ...DEFAULT_OPENAPI_CONFIG,
            ...(rawCfg.openapi ?? {}),
          },
        },
        normalizedCategories,
      );
      const percents = cfg.cover?.capture_percents?.length
        ? cfg.cover.capture_percents.join(', ')
        : '15, 30, 50';
      setConfig(cfg);
      setBaselineConfig(cfg);
      setBaselinePercents(percents);
      setCapturePercentsText(percents);
      setSecrets(EMPTY_SECRETS);
      syncGlobalCategories(normalizedCategories);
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
    window.scrollTo({ top: 0 });
    const button = document.querySelector<HTMLElement>('.settings-anchor-btn[aria-current="true"]');
    if (button && button.parentElement) {
      const nav = button.parentElement;
      if (nav.scrollWidth > nav.clientWidth) {
        nav.scrollLeft = button.offsetLeft - (nav.clientWidth - button.clientWidth) / 2;
      }
    }
  }, [routeTab, anchorScrollNonce]);

  const handleAnchorClick = (item: AnchorNavItem) => {
    if (onTabChange) onTabChange(item.tab);
    else onNavigate?.('settings', item.tab);
  };

  const handleDiscard = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSaveConfig = async () => {
    if (!config || !baselineConfig || saving) return;
    const patch = changedSettings(
      editableSettings(baselineConfig, baselinePercents),
      editableSettings(config, capturePercentsText, secrets),
    );
    if (Object.keys(patch).length === 0) {
      handleDiscard();
      return;
    }
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeSnapshot(config, secrets, capturePercentsText) !==
        serializeSnapshot(baselineConfig, EMPTY_SECRETS, baselinePercents),
  );


  const showSystemDot = Boolean(
    counts?.hasUpdate ||
      counts?.hasCredentialAlert ||
      updateCheck?.update_available ||
      defaultCredentials ||
      defaultPassword,
  );

  const renderSectionPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="settings-grid-2">
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="panel" />
          </Panel>
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="tall" />
          </Panel>
        </div>
      );
    }
    return (
      <Panel>
        <div className="opt-row">
          <span className="t-meta">配置尚未加载</span>
          <Button size="sm" onClick={() => void loadConfig()}>
            重新加载
          </Button>
        </div>
      </Panel>
    );
  };

  return (
    <div
      className={`settings-anchor-page${isDirty ? ' is-dirty' : ''}`}
      data-testid="settings-page"
    >
      <PageHeader title="系统设置" />

      <div className="settings-layout">
        <nav className="settings-anchor-nav" aria-label="设置分区">
          {ANCHOR_ITEMS.map((item) => {
            const isCurrent = activeAnchor === item.id;
            return (
              <button
                key={item.id}
                type="button"
                className="settings-anchor-btn"
                data-anchor={item.id}
                aria-current={isCurrent ? 'true' : undefined}
                onClick={() => handleAnchorClick(item)}
              >
                <span>{item.label}</span>
                {item.id === 'sec-system' && showSystemDot ? (
                  <span
                    className="settings-anchor-dot"
                    aria-label="有新版本或需更改默认密码"
                  />
                ) : null}
              </button>
            );
          })}
        </nav>

        <div className="settings-main-stack">
          <section
            id="sec-storage"
            className="settings-section-anchor"
            aria-label="云盘与资料源"
            hidden={activeAnchor !== 'sec-storage'}
          >
            {config ? (
              <>
                <Panel>
                  <StorageSection
                    config={config}
                    cd2TokenInput={secrets.cd2Token}
                    onArticle={() => {
                      if (isDirty) toast.warning('请先保存或撤销设置更改');
                      else onNavigate?.('article');
                    }}
                    cookies115Input={secrets.cookies115}
                    onChange={setConfig}
                    onCd2TokenChange={(cd2Token) =>
                      setSecrets((s) => ({ ...s, cd2Token }))
                    }
                    onCookies115Change={(cookies115) =>
                      setSecrets((s) => ({ ...s, cookies115 }))
                    }
                    onPickDir={((fieldPath, label, options) => {
                      const hasUnsavedStorageCreds = Boolean(
                        baselineConfig &&
                          (config.backend !== baselineConfig.backend ||
                            config.cd2_address.trim() !==
                              baselineConfig.cd2_address.trim() ||
                            (config.local_root ?? '').trim() !==
                              (baselineConfig.local_root ?? '').trim() ||
                            secrets.cd2Token.trim() !== '' ||
                            secrets.cookies115.trim() !== ''),
                      );
                      if (!hasUnsavedStorageCreds && !hasDriveAccess(config)) {
                        toast.warning('请先连接云盘');
                        return;
                      }
                      if (hasUnsavedStorageCreds) {
                        toast.warning(
                          '请先保存云盘设置',
                          '保存后即可选择目录。',
                        );
                        return;
                      }
                      const initialRef =
                        options?.initialRef ??
                        (fieldPath in config
                          ? String(config[fieldPath as RouteFieldKey] ?? '')
                          : '');
                      const onSelect =
                        options?.onSelected ??
                        ((ref: string) => {
                          if (fieldPath in config) {
                            setConfig((prev) =>
                              prev ? { ...prev, [fieldPath as RouteFieldKey]: ref } : prev,
                            );
                          }
                        });
                      setPickerTarget({ initialRef, label, onSelect });
                    }) satisfies PickDirHandler}
                  />
                </Panel>
                <Panel>
                  <details className="setup-fold" open>
                    <summary>刮削引擎、翻译与开放接口（KuraKeep 2.0）</summary>
                    <div className="stack">
                      <ScrapeSection
                        config={config}
                        providerSecrets={secrets.providerSecrets}
                        tpdbApiKeyInput={secrets.tpdbApiKey}
                        translatorApiKeyInput={secrets.translatorApiKey}
                        openapiWebhookSecretInput={secrets.openapiWebhookSecret}
                        onChange={setConfig}
                        onProviderSecretChange={(providerId, field, val) =>
                          setSecrets((s) => ({
                            ...s,
                            providerSecrets: {
                              ...s.providerSecrets,
                              [providerId]: {
                                ...(s.providerSecrets[providerId] ?? EMPTY_PROVIDER_SECRET),
                                [field]: val,
                              },
                            },
                          }))
                        }
                        onTpdbApiKeyChange={(tpdbApiKey) =>
                          setSecrets((s) => ({ ...s, tpdbApiKey }))
                        }
                        onTranslatorApiKeyChange={(translatorApiKey) =>
                          setSecrets((s) => ({ ...s, translatorApiKey }))
                        }
                        onOpenapiWebhookSecretChange={(openapiWebhookSecret) =>
                          setSecrets((s) => ({ ...s, openapiWebhookSecret }))
                        }
                      />
                    </div>
                  </details>
                </Panel>
                {onNavigate && hasDriveAccess(config) && hasOrganizingFolders(config) && !isDirty && (
                  <div className="setup-next">
                    <Button variant="primary" onClick={() => onNavigate('auto-organize', 'run')}>前往自动整理</Button>
                  </div>
                )}
              </>
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          <section
            id="sec-engine"
            className="settings-section-anchor"
            aria-label="整理计划"
            hidden={activeAnchor !== 'sec-engine'}
          >
            {config ? (
              <div className="settings-grid-2">
                <Panel>
                  <EngineCoreSection config={config} onChange={setConfig} />
                </Panel>
                <div className="settings-col">
                  <Panel>
                    <EnginePolicySection config={config} onChange={setConfig} />
                  </Panel>
                  <Panel>
                    <EngineReplacementSection config={config} onChange={setConfig} />
                  </Panel>
                  <Panel>
                    <EngineDeadlinkSection config={config} onChange={setConfig} />
                  </Panel>
                </div>
              </div>
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          <section
            id="sec-media"
            className="settings-section-anchor"
            aria-label="封面与资料"
            hidden={activeAnchor !== 'sec-media'}
          >
            {versionInfo && !versionInfo.ffmpeg_available && (
              <Badge variant="warn">未检测到 FFmpeg，无法从视频提取封面</Badge>
            )}
            {config ? (
              <div className="settings-grid-2">
                <Panel>
                  <MediaArtworkSection config={config} onChange={setConfig} />
                  <Divider />
                  <MediaSubtitleSection
                    config={config}
                    opensubtitlesApiKeyInput={secrets.opensubtitlesApiKey}
                    onChange={setConfig}
                    onOpensubtitlesApiKeyChange={(opensubtitlesApiKey) =>
                      setSecrets((s) => ({ ...s, opensubtitlesApiKey }))
                    }
                  />
                </Panel>
                <div className="settings-col">
                  <Panel>
                    <MediaCoverSection
                      config={config}
                      capturePercentsText={capturePercentsText}
                      ffmpegAvailable={Boolean(versionInfo?.ffmpeg_available)}
                      onChange={setConfig}
                      onCapturePercentsChange={setCapturePercentsText}
                    />
                  </Panel>
                  <Panel>
                    <MediaAiSection
                      config={config}
                      aiApiKeyInput={secrets.aiApiKey}
                      onChange={setConfig}
                      onAiApiKeyChange={(aiApiKey) =>
                        setSecrets((s) => ({ ...s, aiApiKey }))
                      }
                    />
                  </Panel>
                </div>
              </div>
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          <section
            id="sec-emby"
            className="settings-section-anchor"
            aria-label="通知与 Emby"
            hidden={activeAnchor !== 'sec-emby'}
          >
            {config ? (
              <>
                <div className="settings-grid-2">
                  <Panel>
                    <EmbyServerSection
                      config={config}
                      embyApiKeyInput={secrets.embyApiKey}
                      onChange={setConfig}
                      onEmbyApiKeyChange={(embyApiKey) =>
                        setSecrets((s) => ({ ...s, embyApiKey }))
                      }
                    />
                    <Divider />
                    <details className="setup-fold">
                      <summary>Emby 目录对应关系</summary>
                      <EmbyMappingsSection config={config} onChange={setConfig} />
                    </details>
                  </Panel>
                  <Panel>
                    <NotifyControlSection
                      config={config}
                      telegramBotTokenInput={secrets.telegramBotToken}
                      barkKeyInput={secrets.barkKey}
                      webhookSecretInput={secrets.webhookSecret}
                      onChange={setConfig}
                    />
                  </Panel>
                </div>
                <div className="settings-grid-2">
                  <Panel>
                    <NotifyTelegramSection
                      config={config}
                      telegramBotTokenInput={secrets.telegramBotToken}
                      onChange={setConfig}
                      onTelegramBotTokenChange={(telegramBotToken) =>
                        setSecrets((s) => ({ ...s, telegramBotToken }))
                      }
                    />
                  </Panel>
                  <Panel>
                    <NotifyBarkSection
                      config={config}
                      barkKeyInput={secrets.barkKey}
                      onChange={setConfig}
                      onBarkKeyChange={(barkKey) =>
                        setSecrets((s) => ({ ...s, barkKey }))
                      }
                    />
                    <Divider />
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

          <section
            id="sec-system"
            className="settings-section-anchor"
            aria-label="账号与更新"
            hidden={activeAnchor !== 'sec-system'}
          >
            <div className="settings-grid-2">
              <Panel>
                <SecuritySection
                  username={username}
                  defaultPassword={defaultPassword}
                  defaultCredentials={defaultCredentials}
                  onRefreshAll={onRefreshAll}
                />
              </Panel>
              <Panel>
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
          <section
            id="sec-appearance"
            hidden={activeAnchor !== 'sec-appearance'}
            className="settings-section-anchor"
            aria-label="外观与主题"
          >
            <Panel>
              <AppearanceSection controller={appearance} />
            </Panel>
          </section>
        </div>
      </div>

      {isDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存更改">
          <span className="kk-dirty-bar-text">有未保存更改</span>
          <div className="kk-dirty-bar-actions">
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
