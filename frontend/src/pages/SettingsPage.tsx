import { useCallback, useEffect, useState } from 'react';
import { Archive, RotateCcw, Save } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Button, PageHeader, Panel, SectionTabs, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';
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
import { Block } from './settings/fields';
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
import { ScrapeSection } from './settings/ScrapeSection';
import { SecuritySection } from './settings/SecuritySection';
import { StorageSection, type RouteFieldKey } from './settings/StorageSection';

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

const SECTION_META: Record<
  SettingsSubRoute,
  { title: string; subtitle: string; savesConfig: boolean }
> = {
  storage: {
    title: '存储与刮削源',
    subtitle: 'CloudDrive2 / 115 连接、目录路由与 MetaTube 刮削源优先级',
    savesConfig: true,
  },
  engine: {
    title: '风控与退避',
    subtitle: '干跑模式、定时巡检、操作限流、黑名单拦截、跨轮次退避与死链定时巡检',
    savesConfig: true,
  },
  media: {
    title: '封面 · NFO · 防假片',
    subtitle: '国产封面抽帧、极简 movie.nfo 生成、防假片校验与 AI 兜底',
    savesConfig: true,
  },
  notify: {
    title: '推送与 TG 交互',
    subtitle: 'Telegram Bot / 长轮询交互确认、Bark 与通用 Webhook 通知',
    savesConfig: true,
  },
  emby: {
    title: 'Emby 联动',
    subtitle: 'Emby 服务连接、路径前缀映射、定点刷新与异步验收延迟',
    savesConfig: true,
  },
  system: {
    title: '安全 · 外观 · 更新',
    subtitle: '控制台账号与密码、5 套 OKLCH 主题与 Docker 容器在线自更新',
    savesConfig: false,
  },
};

function mapTabToSubRoute(tab?: SettingsTab): SettingsSubRoute {
  switch (tab) {
    case 'engine':
      return 'engine';
    case 'media':
      return 'media';
    case 'notify':
      return 'notify';
    case 'emby':
      return 'emby';
    case 'security':
    case 'appearance':
    case 'update':
    case 'system':
      return 'system';
    case 'storage':
    case 'metatube':
    default:
      return 'storage';
  }
}

export interface SettingsPageProps {
  activeTab?: SettingsTabId;
  subRoute?: SettingsSubRoute;
  initialTab?: SettingsTab;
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
  const [localRoute, setLocalRoute] = useState<SettingsSubRoute>(
    () => activeTab ?? subRoute ?? mapTabToSubRoute(initialTab),
  );
  const activeRoute: SettingsSubRoute =
    activeTab ?? subRoute ?? localRoute;

  useEffect(() => {
    if (activeTab) setLocalRoute(activeTab);
    else if (subRoute) setLocalRoute(subRoute);
    else if (initialTab) setLocalRoute(mapTabToSubRoute(initialTab));
  }, [activeTab, subRoute, initialTab]);

  const handleTabChange = (next: SettingsTabId) => {
    setLocalRoute(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('settings', next);
  };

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
    key: RouteFieldKey;
    label: string;
  } | null>(null);

  const applyConfigSnapshot = useCallback((cfg: PublicAppConfig) => {
    const percents = cfg.cover?.capture_percents?.length
      ? cfg.cover.capture_percents.join(', ')
      : '15, 30, 50';
    setConfig(cfg);
    setBaselineConfig(cfg);
    setBaselinePercents(percents);
    setCapturePercentsText(percents);
    setSecrets(EMPTY_SECRETS);
  }, []);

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

    const patch: AppConfigPatch = {
      backend: config.backend,
      cd2_address: config.cd2_address,
      mixed_inbox: config.mixed_inbox,
      jav_inbox: config.jav_inbox,
      cn_inbox: config.cn_inbox,
      jav_library: config.jav_library,
      cn_library: config.cn_library,
      metatube: {
        enabled: config.metatube.enabled,
        base_url: config.metatube.base_url,
        timeout_sec: config.metatube.timeout_sec,
        translate_title: config.metatube.translate_title,
        translate_target: config.metatube.translate_target,
        provider_priority: config.metatube.provider_priority,
        on_scrape_fail: config.metatube.on_scrape_fail,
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
      await onRefreshAll();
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

  const meta = SECTION_META[activeRoute];
  const instanceVersion = versionInfo?.current?.version || 'v1.0.1';
  const shortCommit = versionInfo?.current?.short_commit;
  const instanceLabel = versionInfo?.in_docker ? 'Docker 容器' : '本地服务';

  const renderConfigPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="settings-grid-2">
          <Panel>
            <Skeleton style={{ height: '1.5rem', width: '9rem' }} />
            <Skeleton style={{ height: '12rem' }} />
          </Panel>
          <Panel>
            <Skeleton style={{ height: '1.5rem', width: '9rem' }} />
            <Skeleton style={{ height: '14rem' }} />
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

  const renderSection = () => {
    if (activeRoute === 'system') {
      return (
        <div className="settings-grid-2-wide">
          <Panel>
            <AppearanceSection controller={appearance} />
          </Panel>
          <div className="settings-col">
            <Panel>
              <SecuritySection
                username={username}
                defaultPassword={defaultPassword}
                defaultCredentials={defaultCredentials}
                onRefreshAll={onRefreshAll}
              />
            </Panel>
            <Panel>
              <Block
                title="版本与更新"
                hint={`${instanceLabel} · ${instanceVersion}${shortCommit ? ` · ${shortCommit}` : ''}`}
                actions={
                  onNavigate ? (
                    <Button
                      size="sm"
                      onClick={() => onNavigate('ops', 'backup')}
                    >
                      <Archive size={13} aria-hidden="true" />
                      备份与配置迁移 →
                    </Button>
                  ) : undefined
                }
              >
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
        </div>
      );
    }

    if (!config) {
      return renderConfigPlaceholder();
    }

    switch (activeRoute) {
      case 'storage':
        return (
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
                onPickDir={(key, label) => setPickerTarget({ key, label })}
                onNavigate={onNavigate}
              />
            </Panel>
            <Panel>
              <ScrapeSection
                config={config}
                metatubeTokenInput={secrets.metatubeToken}
                onChange={setConfig}
                onTokenChange={(metatubeToken) =>
                  setSecrets((s) => ({ ...s, metatubeToken }))
                }
              />
            </Panel>
          </div>
        );

      case 'engine':
        return (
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
        );

      case 'media':
        return (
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
        );

      case 'notify':
        return (
          <div className="settings-grid-2">
            <div className="settings-col">
              <Panel>
                <NotifyControlSection config={config} onChange={setConfig} />
              </Panel>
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
            </div>
            <div className="settings-col">
              <Panel>
                <NotifyBarkSection
                  config={config}
                  barkKeyInput={secrets.barkKey}
                  onChange={setConfig}
                  onBarkKeyChange={(barkKey) =>
                    setSecrets((s) => ({ ...s, barkKey }))
                  }
                />
              </Panel>
              <Panel>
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
          </div>
        );

      case 'emby':
        return (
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
            </Panel>
            <Panel>
              <EmbyMappingsSection config={config} onChange={setConfig} />
            </Panel>
          </div>
        );
    }
  };

  const showSystemDot = Boolean(
    counts?.hasUpdate ||
      counts?.hasCredentialAlert ||
      updateCheck?.update_available ||
      defaultCredentials ||
      defaultPassword,
  );

  return (
    <div
      className="stack settings-single"
      data-testid="settings-page"
      style={isDirty ? { paddingBottom: '4.75rem' } : undefined}
    >
      <PageHeader
        title="设置"
        meta={meta.subtitle}
        actions={
          meta.savesConfig ? (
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
          ) : undefined
        }
      />

      <SectionTabs<SettingsTabId>
        id="settings"
        label="系统设置标签"
        active={activeRoute}
        onChange={handleTabChange}
        tabs={[
          { id: 'storage', label: '存储与刮削源' },
          { id: 'engine', label: '风控与退避' },
          { id: 'media', label: '封面 · NFO · 防假片' },
          { id: 'notify', label: '推送与 TG' },
          { id: 'emby', label: 'Emby 联动' },
          {
            id: 'system',
            label: '安全 · 外观 · 更新',
            dot: showSystemDot,
            dotTone: 'warn',
          },
        ]}
      />

      {renderSection()}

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
          initialRef={pickerTarget ? config[pickerTarget.key] : ''}
          backend={config.backend}
          onClose={() => setPickerTarget(null)}
          onSelect={(ref) => {
            if (!pickerTarget) return;
            setConfig({ ...config, [pickerTarget.key]: ref });
          }}
        />
      ) : null}
    </div>
  );
}
