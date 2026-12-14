import { useCallback, useEffect, useRef, useState } from 'react';
import { RotateCcw, Save } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Badge, Button, PageHeader, Panel, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import { formatDisplayVersion } from '../lib/format';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  SettingsTabId,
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
} from './settings/EmbySection';
import {
  EngineCoreSection,
  EngineDeadlinkSection,
  EnginePolicySection,
} from './settings/EngineSection';
import { Block, Divider } from './settings/fields';
import {
  MediaAiSection,
  MediaCoverSection,
  parseCapturePercents,
} from './settings/MediaSection';
import {
  DEFAULT_NOTIFY_CONFIG,
  NotifyBarkSection,
  NotifyControlSection,
  NotifyTelegramSection,
  NotifyWebhookSection,
} from './settings/NotifySection';
import { DEFAULT_TPDB_CONFIG, ScrapeSection } from './settings/ScrapeSection';
import { SecuritySection } from './settings/SecuritySection';
import {
  StorageSection,
  applyCategoriesSync,
  resolveFallbackCategories,
  type PickDirHandler,
  type RouteFieldKey,
} from './settings/StorageSection';

export type SettingsSubRoute = SettingsTabId;

/** 兼容旧版 SettingsTab 导出 */
export type SettingsTab =
  | 'storage'
  | 'metatube'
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
  { id: 'sec-appearance', label: '外观与主题', tab: 'appearance' },
  { id: 'sec-storage', label: '存储与刮削', tab: 'storage' },
  { id: 'sec-engine', label: '风控与调度', tab: 'engine' },
  { id: 'sec-media', label: '封面与 NFO', tab: 'media' },
  { id: 'sec-emby', label: '推送与 Emby', tab: 'emby' },
  { id: 'sec-system', label: '安全与更新', tab: 'system' },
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
    case 'metatube':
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
    case 'metatube':
    default:
      return 'sec-storage';
  }
}

function hasExplicitTabInHash(): boolean {
  if (typeof window === 'undefined') return false;
  const raw = window.location.hash.replace(/^#\/?/, '').trim().toLowerCase();
  return raw.includes('?tab=') || raw.startsWith('set-');
}

function scrollToAnchorElement(anchorId: AnchorSectionId, smooth = true): void {
  const el = document.getElementById(anchorId);
  if (!el) return;
  const prefersReduced =
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  el.scrollIntoView({
    behavior: smooth && !prefersReduced ? 'smooth' : 'auto',
    block: 'start',
  });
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
  status: SystemStatus | null;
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
  metatubeToken: string;
  tpdbApiKey: string;
  aiApiKey: string;
  telegramBotToken: string;
  barkKey: string;
  webhookSecret: string;
  embyApiKey: string;
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  metatubeToken: '',
  tpdbApiKey: '',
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

export function SettingsPage({
  activeTab,
  subRoute,
  initialTab,
  anchorScrollNonce = 0,
  onTabChange,
  counts,
  appearance,
  status,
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
  const initialRoute = activeTab ?? subRoute ?? mapTabToSubRoute(initialTab);
  const shouldScrollOnMount = Boolean(
    initialTab || hasExplicitTabInHash() || (activeTab && activeTab !== 'storage'),
  );

  const [activeAnchor, setActiveAnchor] = useState<AnchorSectionId>(() =>
    shouldScrollOnMount
      ? mapTabToAnchor(initialTab ?? activeTab ?? subRoute)
      : 'sec-appearance',
  );

  const prevExternalRouteRef = useRef<SettingsSubRoute>(initialRoute);
  const lastInternalClickRef = useRef<{
    tab: SettingsTabId;
    anchor: AnchorSectionId;
  } | null>(null);
  const pendingScrollAnchorRef = useRef<AnchorSectionId | null>(
    shouldScrollOnMount ? mapTabToAnchor(initialTab ?? activeTab ?? subRoute) : null,
  );
  const ignoreSpyUntilRef = useRef(0);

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
          engine: {
            ...rawCfg.engine,
            diagnostics_cache_min: rawCfg.engine?.diagnostics_cache_min ?? 30,
          },
          tpdb: {
            ...DEFAULT_TPDB_CONFIG,
            ...(rawCfg.tpdb ?? {}),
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
        '加载系统配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingConfig(false);
    }
  }, [applyConfigSnapshot, toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  // 响应外部 activeTab / subRoute / anchorScrollNonce 变更：高亮对应锚点并平滑滚动
  const prevScrollNonceRef = useRef(anchorScrollNonce);
  useEffect(() => {
    const nextRoute = activeTab ?? subRoute;
    const nonceChanged = prevScrollNonceRef.current !== anchorScrollNonce;
    prevScrollNonceRef.current = anchorScrollNonce;
    if (!nextRoute) return;

    const internal = lastInternalClickRef.current;
    if (internal && internal.tab === nextRoute && !nonceChanged) {
      lastInternalClickRef.current = null;
      prevExternalRouteRef.current = nextRoute;
      return;
    }

    if (prevExternalRouteRef.current !== nextRoute || nonceChanged) {
      prevExternalRouteRef.current = nextRoute;
      const targetAnchor = mapTabToAnchor(nextRoute);
      setActiveAnchor(targetAnchor);
      ignoreSpyUntilRef.current = Date.now() + 700;
      if (loadingConfig) {
        pendingScrollAnchorRef.current = targetAnchor;
      } else {
        requestAnimationFrame(() => scrollToAnchorElement(targetAnchor, true));
      }
    }
  }, [activeTab, subRoute, anchorScrollNonce, loadingConfig]);

  // 配置加载完成后执行挂起的锚点定位（例如从媒体库直达 #/settings?tab=emby）
  useEffect(() => {
    if (loadingConfig || !pendingScrollAnchorRef.current) return;
    const target = pendingScrollAnchorRef.current;
    pendingScrollAnchorRef.current = null;
    ignoreSpyUntilRef.current = Date.now() + 700;
    const raf = requestAnimationFrame(() => {
      scrollToAnchorElement(target, false);
    });
    return () => cancelAnimationFrame(raf);
  }, [loadingConfig]);

  // 滚动监听：根据视口位置自动同步左侧激活锚点
  useEffect(() => {
    if (typeof window === 'undefined') return;
    let frame = 0;

    const updateActiveByScroll = () => {
      frame = 0;
      if (Date.now() < ignoreSpyUntilRef.current) return;

      const docEl = document.documentElement;
      if (
        window.innerHeight + window.scrollY >=
        docEl.scrollHeight - 24
      ) {
        setActiveAnchor('sec-system');
        return;
      }

      const threshold = 136;
      let current: AnchorSectionId = 'sec-appearance';
      for (const item of ANCHOR_ITEMS) {
        const el = document.getElementById(item.id);
        if (!el) continue;
        const rect = el.getBoundingClientRect();
        if (rect.top <= threshold) {
          current = item.id;
        }
      }
      setActiveAnchor(current);
    };

    const onScroll = () => {
      if (frame) return;
      frame = window.requestAnimationFrame(updateActiveByScroll);
    };

    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      window.removeEventListener('scroll', onScroll);
      if (frame) window.cancelAnimationFrame(frame);
    };
  }, []);

  const handleAnchorClick = (item: AnchorNavItem) => {
    setActiveAnchor(item.id);
    ignoreSpyUntilRef.current = Date.now() + 750;
    scrollToAnchorElement(item.id, true);

    const currentPropTab = activeTab ?? subRoute;
    lastInternalClickRef.current =
      item.tab !== currentPropTab
        ? { tab: item.tab, anchor: item.id }
        : null;
    if (onTabChange) onTabChange(item.tab);
    else onNavigate?.('settings', item.tab);
  };

  const handleDiscard = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSaveConfig = async () => {
    if (!config) return;
    setSaving(true);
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

    const patch: AppConfigPatch = {
      backend: config.backend,
      cd2_address: config.cd2_address,
      mixed_inbox: config.mixed_inbox,
      jav_inbox: syncedConfig.jav_inbox,
      cn_inbox: syncedConfig.cn_inbox,
      jav_library: syncedConfig.jav_library,
      cn_library: syncedConfig.cn_library,
      categories: categoriesPayload,
      metatube: {
        enabled: config.metatube.enabled,
        base_url: config.metatube.base_url,
        timeout_sec: config.metatube.timeout_sec,
        translate_title: config.metatube.translate_title,
        translate_target: config.metatube.translate_target,
        provider_priority: config.metatube.provider_priority,
        on_scrape_fail: config.metatube.on_scrape_fail,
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
    if (secrets.metatubeToken.trim() && patch.metatube) {
      patch.metatube.token = secrets.metatubeToken.trim();
    }
    if (secrets.tpdbApiKey.trim() && patch.tpdb) {
      patch.tpdb.api_key = secrets.tpdbApiKey.trim();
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

    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      await Promise.all([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('系统设置已保存');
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

  const instanceVersion = formatDisplayVersion(versionInfo?.current?.version);
  const shortCommit = versionInfo?.current?.short_commit;
  const instanceLabel = versionInfo?.in_docker ? 'Docker 容器' : '本地服务';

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
      <PageHeader
        title="系统设置"
        meta={isDirty ? '有未保存的设置更改' : undefined}
        actions={
          <>
            {isDirty ? (
              <Button
                size="sm"
                variant="secondary"
                disabled={saving}
                onClick={handleDiscard}
              >
                <RotateCcw size={14} aria-hidden="true" />
                还原
              </Button>
            ) : null}
            <Button
              variant="primary"
              loading={saving}
              disabled={!config}
              data-testid="settings-save-header"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存设置
            </Button>
          </>
        }
      />

      <div className="settings-layout">
        <nav className="settings-anchor-nav" aria-label="设置分区锚点">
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
                    aria-label="有可用更新或默认凭据提醒"
                  />
                ) : null}
              </button>
            );
          })}
        </nav>

        <div className="settings-main-stack">
          {/* 1. 外观与主题（顶部全宽卡） */}
          <section
            id="sec-appearance"
            className="settings-section-anchor"
            aria-label="外观与主题"
          >
            <Panel>
              <AppearanceSection controller={appearance} />
            </Panel>
          </section>

          {/* 2. 存储与刮削 */}
          <section
            id="sec-storage"
            className="settings-section-anchor"
            aria-labelledby="sec-storage-heading"
          >
            <div className="settings-section-head-line">
              <h2 id="sec-storage-heading" className="settings-section-label">
                存储与刮削
              </h2>
              {config ? (
                <div className="row-act">
                  <Badge variant="brand">
                    {config.backend === '115' ? '115 网盘' : 'CloudDrive2'}
                  </Badge>
                  <Badge variant={config.metatube.enabled ? 'ok' : 'neutral'}>
                    {config.metatube.enabled ? 'MetaTube 已启用' : 'MetaTube 已关闭'}
                  </Badge>
                  {config.tpdb?.enabled ? (
                    <Badge variant="ok">TPDB 已启用</Badge>
                  ) : null}
                </div>
              ) : null}
            </div>
            {config ? (
              <div className="settings-grid-2">
                <Panel>
                  <StorageSection
                    config={config}
                    status={status}
                    cd2TokenInput={secrets.cd2Token}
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
                            secrets.cd2Token.trim() !== '' ||
                            secrets.cookies115.trim() !== ''),
                      );
                      if (hasUnsavedStorageCreds) {
                        toast.warning(
                          '存储连接配置有未保存更改',
                          '请先点击右上角「保存设置」使新存储凭据生效，再浏览云端目录',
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
                    onNavigate={onNavigate}
                  />
                </Panel>
                <Panel>
                  <ScrapeSection
                    config={config}
                    metatubeTokenInput={secrets.metatubeToken}
                    tpdbApiKeyInput={secrets.tpdbApiKey}
                    onChange={setConfig}
                    onTokenChange={(metatubeToken) =>
                      setSecrets((s) => ({ ...s, metatubeToken }))
                    }
                    onTpdbApiKeyChange={(tpdbApiKey) =>
                      setSecrets((s) => ({ ...s, tpdbApiKey }))
                    }
                  />
                </Panel>
              </div>
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          {/* 3. 风控与调度 */}
          <section
            id="sec-engine"
            className="settings-section-anchor"
            aria-labelledby="sec-engine-heading"
          >
            <div className="settings-section-head-line">
              <h2 id="sec-engine-heading" className="settings-section-label">
                风控与调度
              </h2>
              {config ? (
                <div className="row-act">
                  <Badge variant={config.engine.dry_run ? 'warn' : 'ok'}>
                    {config.engine.dry_run ? '默认试运行' : '正式整理'}
                  </Badge>
                  <Badge
                    variant={config.engine.scheduler_enabled ? 'ok' : 'neutral'}
                  >
                    {config.engine.scheduler_enabled
                      ? `每 ${config.engine.poll_seconds}s 巡检`
                      : '手动触发'}
                  </Badge>
                </div>
              ) : null}
            </div>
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
                    <EngineDeadlinkSection config={config} onChange={setConfig} />
                  </Panel>
                </div>
              </div>
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          {/* 4. 封面与 NFO */}
          <section
            id="sec-media"
            className="settings-section-anchor"
            aria-labelledby="sec-media-heading"
          >
            <div className="settings-section-head-line">
              <h2 id="sec-media-heading" className="settings-section-label">
                封面与 NFO
              </h2>
              <div className="row-act">
                <Badge variant={versionInfo?.ffmpeg_available ? 'ok' : 'warn'}>
                  {versionInfo?.ffmpeg_available ? 'FFmpeg 就绪' : 'FFmpeg 未就绪'}
                </Badge>
                {config ? (
                  <Badge variant={config.ai.enabled ? 'brand' : 'neutral'}>
                    {config.ai.enabled ? 'AI 兜底已开启' : 'AI 兜底未开启'}
                  </Badge>
                ) : null}
              </div>
            </div>
            {config ? (
              <div className="settings-grid-2">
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
            ) : (
              renderSectionPlaceholder()
            )}
          </section>

          {/* 5. 推送与 Emby */}
          <section
            id="sec-emby"
            className="settings-section-anchor"
            aria-labelledby="sec-emby-heading"
          >
            <div className="settings-section-head-line">
              <h2 id="sec-emby-heading" className="settings-section-label">
                推送与 Emby
              </h2>
              {config ? (
                <div className="row-act">
                  <Badge variant={config.emby?.enabled ? 'ok' : 'neutral'}>
                    {config.emby?.enabled ? 'Emby 已启用' : 'Emby 未启用'}
                  </Badge>
                  <Badge variant={config.notify?.enabled ? 'ok' : 'neutral'}>
                    {config.notify?.enabled ? '推送已开启' : '推送未开启'}
                  </Badge>
                </div>
              ) : null}
            </div>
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
                    <EmbyMappingsSection config={config} onChange={setConfig} />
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

          {/* 6. 安全与更新 */}
          <section
            id="sec-system"
            className="settings-section-anchor"
            aria-labelledby="sec-system-heading"
          >
            <div className="settings-section-head-line">
              <h2 id="sec-system-heading" className="settings-section-label">
                安全与更新
              </h2>
              <Badge variant={updateCheck?.update_available ? 'warn' : 'neutral'}>
                {`${instanceLabel} · ${instanceVersion}${shortCommit ? ` · ${shortCommit}` : ''}`}
              </Badge>
            </div>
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
                    onRefreshVersion={onRefreshAll}
                  />
                </Block>
              </Panel>
            </div>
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
              还原
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              data-testid="settings-save"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存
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
