import { useCallback, useEffect, useRef, useState } from 'react';
import { RefreshCw, RotateCcw, Save } from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  InlineRow,
  PageHeader,
  Panel,
  SectionTabs,
  Skeleton,
  Stack,
} from '../components/ui';
import { api } from '../lib/api';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
  ScraperTabId,
  SystemVersionInfo,
} from '../types/api';
import { ScraperSearchLab } from './ScraperLabPage';
import { Divider } from './settings/fields';
import {
  DEFAULT_ARTWORK_CONFIG,
  DEFAULT_SUBTITLE_CONFIG,
  MediaAiSection,
  MediaArtworkSection,
  MediaCoverSection,
  MediaSubtitleSection,
  parseCapturePercents,
} from './settings/MediaSection';
import { DEFAULT_OPENAPI_CONFIG, OpenApiSection } from './settings/OpenApiSection';
import {
  DEFAULT_BUILTIN_PROVIDERS,
  DEFAULT_SCRAPER_CONFIG,
  DEFAULT_TPDB_CONFIG,
  DEFAULT_TRANSLATOR_CONFIG,
  EMPTY_PROVIDER_SECRET,
  ScrapeSection,
  buildScraperDraftPatch,
  buildTranslatorDraftPatch,
  type ProviderSecretInputs,
} from './settings/ScrapeSection';
import './settings/setup.css';

export interface ScraperCenterPageProps {
  activeTab: ScraperTabId;
  onTabChange: (tab: ScraperTabId) => void;
  versionInfo?: SystemVersionInfo | null;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

interface ScraperSecrets {
  providerSecrets: Record<string, ProviderSecretInputs>;
  tpdbApiKey: string;
  translatorApiKey: string;
  opensubtitlesApiKey: string;
  opensubtitlesPassword: string;
  assrtToken: string;
  githubToken: string;
  openapiWebhookSecret: string;
  aiApiKey: string;
}

const EMPTY_SCRAPER_SECRETS: ScraperSecrets = {
  providerSecrets: {},
  tpdbApiKey: '',
  translatorApiKey: '',
  opensubtitlesApiKey: '',
  opensubtitlesPassword: '',
  assrtToken: '',
  githubToken: '',
  openapiWebhookSecret: '',
  aiApiKey: '',
};

type ScraperCenterPatch = Pick<
  AppConfigPatch,
  'scraper' | 'tpdb' | 'translator' | 'artwork' | 'subtitle' | 'cover' | 'ai' | 'openapi'
>;

function normalizeScraperConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  return {
    ...rawCfg,
    tpdb: {
      ...DEFAULT_TPDB_CONFIG,
      ...(rawCfg.tpdb ?? {}),
    },
    scraper: {
      ...DEFAULT_SCRAPER_CONFIG,
      ...(rawCfg.scraper ?? {}),
      providers: {
        ...DEFAULT_BUILTIN_PROVIDERS,
        ...(rawCfg.scraper?.providers ?? {}),
      },
      field_priorities: rawCfg.scraper?.field_priorities ?? {},
      custom_plugins: rawCfg.scraper?.custom_plugins ?? [],
      actor_alias_map: rawCfg.scraper?.actor_alias_map ?? {},
      tag_alias_map: rawCfg.scraper?.tag_alias_map ?? {},
      tag_blacklist: rawCfg.scraper?.tag_blacklist ?? [],
    },
    translator: {
      ...DEFAULT_TRANSLATOR_CONFIG,
      ...(rawCfg.translator ?? {}),
      glossary: rawCfg.translator?.glossary ?? {},
      custom_headers: rawCfg.translator?.custom_headers ?? {},
    },
    artwork: {
      ...DEFAULT_ARTWORK_CONFIG,
      ...(rawCfg.artwork ?? {}),
      watermark_custom_rules:
        rawCfg.artwork?.watermark_custom_rules ?? DEFAULT_ARTWORK_CONFIG.watermark_custom_rules,
    },
    subtitle: {
      ...DEFAULT_SUBTITLE_CONFIG,
      ...(rawCfg.subtitle ?? {}),
      online_providers:
        rawCfg.subtitle?.online_providers ?? DEFAULT_SUBTITLE_CONFIG.online_providers,
      preferred_langs:
        rawCfg.subtitle?.preferred_langs ?? DEFAULT_SUBTITLE_CONFIG.preferred_langs,
      github_repos: rawCfg.subtitle?.github_repos ?? [],
      local_dirs: rawCfg.subtitle?.local_dirs ?? [],
      custom_sources: rawCfg.subtitle?.custom_sources ?? [],
    },
    openapi: {
      ...DEFAULT_OPENAPI_CONFIG,
      ...(rawCfg.openapi ?? {}),
    },
  };
}

function buildCenterPatchSnapshot(
  config: PublicAppConfig,
  capturePercentsText: string,
  secrets: ScraperSecrets = EMPTY_SCRAPER_SECRETS,
): ScraperCenterPatch {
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
    watermark_custom_rules:
      config.artwork?.watermark_custom_rules ?? DEFAULT_ARTWORK_CONFIG.watermark_custom_rules,
  };
  const subtitleCfg = {
    ...DEFAULT_SUBTITLE_CONFIG,
    ...(config.subtitle ?? {}),
    online_providers:
      config.subtitle?.online_providers ?? DEFAULT_SUBTITLE_CONFIG.online_providers,
    preferred_langs:
      config.subtitle?.preferred_langs ?? DEFAULT_SUBTITLE_CONFIG.preferred_langs,
    github_repos: config.subtitle?.github_repos ?? [],
    local_dirs: config.subtitle?.local_dirs ?? [],
    custom_sources: config.subtitle?.custom_sources ?? [],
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

  const patch: ScraperCenterPatch = {
    scraper: buildScraperDraftPatch(scraperCfg, effectiveProviderSecrets),
    translator: buildTranslatorDraftPatch(translatorCfg, secrets.translatorApiKey),
    artwork: artworkCfg,
    subtitle: {
      enabled: subtitleCfg.enabled,
      match_local: subtitleCfg.match_local,
      online_enabled: subtitleCfg.online_enabled,
      online_providers: subtitleCfg.online_providers,
      opensubtitles_username: (subtitleCfg.opensubtitles_username ?? '').trim(),
      github_repos: subtitleCfg.github_repos,
      github_raw_base_url: (subtitleCfg.github_raw_base_url ?? '').trim(),
      local_dirs: subtitleCfg.local_dirs,
      subtitlecat_base_url: (subtitleCfg.subtitlecat_base_url ?? '').trim(),
      subhd_base_url: (subtitleCfg.subhd_base_url ?? '').trim(),
      zimuku_base_url: (subtitleCfg.zimuku_base_url ?? '').trim(),
      custom_sources: subtitleCfg.custom_sources.map((src) => ({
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
      preferred_langs: subtitleCfg.preferred_langs,
      auto_backfill: subtitleCfg.auto_backfill,
      auto_translate: Boolean(subtitleCfg.auto_translate),
      translate_mode: subtitleCfg.translate_mode || 'zh-Hans',
    },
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
  };

  if (secrets.tpdbApiKey.trim() && patch.tpdb) {
    patch.tpdb.api_key = secrets.tpdbApiKey.trim();
  }
  if (secrets.opensubtitlesApiKey.trim() && patch.subtitle) {
    patch.subtitle.opensubtitles_api_key = secrets.opensubtitlesApiKey.trim();
  }
  if (secrets.opensubtitlesPassword.trim() && patch.subtitle) {
    patch.subtitle.opensubtitles_password = secrets.opensubtitlesPassword.trim();
  }
  if (secrets.assrtToken.trim() && patch.subtitle) {
    patch.subtitle.assrt_token = secrets.assrtToken.trim();
  }
  if (secrets.githubToken.trim() && patch.subtitle) {
    patch.subtitle.github_token = secrets.githubToken.trim();
  }
  if (secrets.openapiWebhookSecret.trim() && patch.openapi) {
    patch.openapi.webhook_secret = secrets.openapiWebhookSecret.trim();
  }
  if (secrets.aiApiKey.trim() && patch.ai) {
    patch.ai.api_key = secrets.aiApiKey.trim();
  }
  return patch;
}

function diffScraperCenterPatch(
  before: ScraperCenterPatch,
  after: ScraperCenterPatch,
): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of [
    'scraper',
    'tpdb',
    'translator',
    'artwork',
    'subtitle',
    'cover',
    'ai',
    'openapi',
  ] as const) {
    const updated = patch[section];
    if (updated) {
      patch[section] = changedFields(before[section], updated);
    }
  }
  return patch;
}

function serializeCenterState(
  cfg: PublicAppConfig,
  capturePercentsText: string,
  secrets: ScraperSecrets,
): string {
  return JSON.stringify(buildCenterPatchSnapshot(cfg, capturePercentsText, secrets));
}

export function ScraperCenterPage({
  activeTab,
  onTabChange,
  versionInfo,
  onNavigate,
  onRefreshAll,
  registerDirtyGuard,
}: ScraperCenterPageProps) {
  const toast = useToast();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');
  const [baselinePercents, setBaselinePercents] = useState('15, 30, 50');
  const [secrets, setSecrets] = useState<ScraperSecrets>(EMPTY_SCRAPER_SECRETS);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);
  const [confirmRefreshOpen, setConfirmRefreshOpen] = useState(false);
  const [snapshotRevision, setSnapshotRevision] = useState(0);

  const applyConfigSnapshot = useCallback((rawCfg: PublicAppConfig) => {
    const normalized = normalizeScraperConfig(rawCfg);
    const percents = normalized.cover?.capture_percents?.length
      ? normalized.cover.capture_percents.join(', ')
      : '15, 30, 50';
    setConfig(normalized);
    setBaselineConfig(normalized);
    setCapturePercentsText(percents);
    setBaselinePercents(percents);
    setSecrets(EMPTY_SCRAPER_SECRETS);
    setSnapshotRevision((rev) => rev + 1);
  }, []);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取刮削配置失败',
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

  const handleSave = async () => {
    if (!config || !baselineConfig || saving) return;
    const patch = diffScraperCenterPatch(
      buildCenterPatchSnapshot(baselineConfig, baselinePercents),
      buildCenterPatchSnapshot(config, capturePercentsText, secrets),
    );
    if (Object.keys(patch).length === 0) {
      handleDiscard();
      return;
    }
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('scraper-center');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('刮削中心配置已保存');
    } catch (err) {
      toast.error(
        '保存刮削配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeCenterState(config, capturePercentsText, secrets) !==
        serializeCenterState(baselineConfig, baselinePercents, EMPTY_SCRAPER_SECRETS),
  );
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('scraper', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'scraper-center' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
    });
  }, [loadConfig]);

  const showDirtyBar = isDirty && activeTab !== 'search';

  const enabledProvidersCount = config
    ? Object.values(config.scraper?.providers ?? {}).filter((p) => p.enabled).length
    : 0;
  const translatorEnabled = Boolean(config?.translator?.enabled);
  const openApiEnabled = Boolean(config?.openapi?.enabled);

  const renderPlaceholder = () => {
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
          <span className="t-meta">刮削配置尚未加载</span>
          <Button size="sm" onClick={() => void loadConfig()}>
            重新加载
          </Button>
        </div>
      </Panel>
    );
  };

  return (
    <div
      className={`stack scraper-center-page${showDirtyBar ? ' is-dirty' : ''}`}
      data-testid="scraper-center-page"
    >
      <PageHeader
        title="刮削中心"
        actions={
          <InlineRow gap="2" wrap>
            {config && !config.scraper.enabled ? (
              <Badge variant="warn">多源刮削已停用</Badge>
            ) : null}
            <Button
              size="sm"
              variant="ghost"
              loading={loadingConfig}
              onClick={() => {
                if (isDirty) setConfirmRefreshOpen(true);
                else void loadConfig();
              }}
            >
              <RefreshCw size={14} aria-hidden="true" />
              刷新
            </Button>
          </InlineRow>
        }
      />

      <SectionTabs<ScraperTabId>
        id="scraper"
        label="刮削中心分区"
        active={activeTab}
        onChange={onTabChange}
        tabs={[
          { id: 'sources', label: '数据源与优先级', badge: enabledProvidersCount },
          { id: 'search', label: '番号直搜' },
          { id: 'translate', label: '翻译与映射', dot: translatorEnabled, dotTone: 'ok' },
          { id: 'media', label: '输出与水印' },
          { id: 'openapi', label: '对外 API', dot: openApiEnabled, dotTone: 'ok' },
        ]}
      />

      {activeTab === 'search' ? (
        <Stack gap="3">
          {isDirty ? (
            <Callout
              tone="warn"
              title="刮削中心存在未保存配置"
              actions={
                <InlineRow gap="2">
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
                    onClick={() => void handleSave()}
                  >
                    保存配置
                  </Button>
                </InlineRow>
              }
            >
              测试将使用已保存配置（可直接点击保存使当前修改生效）。
            </Callout>
          ) : null}
          <ScraperSearchLab embedded onNavigate={onNavigate} />
        </Stack>
      ) : null}

      {activeTab === 'sources' ? (
        config ? (
          <Panel>
            <ScrapeSection
              mode="sources"
              config={config}
              resetKey={snapshotRevision}
              providerSecrets={secrets.providerSecrets}
              tpdbApiKeyInput={secrets.tpdbApiKey}
              translatorApiKeyInput={secrets.translatorApiKey}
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
            />
          </Panel>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'translate' ? (
        config ? (
          <Panel>
            <ScrapeSection
              mode="translate"
              config={config}
              resetKey={snapshotRevision}
              providerSecrets={secrets.providerSecrets}
              tpdbApiKeyInput={secrets.tpdbApiKey}
              translatorApiKeyInput={secrets.translatorApiKey}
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
            />
          </Panel>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'media' ? (
        config ? (
          <Stack gap="4">
            {versionInfo && !versionInfo.ffmpeg_available ? (
              <Badge variant="warn">未检测到 FFmpeg，无法从视频提取封面</Badge>
            ) : null}
            <div className="settings-grid-2">
              <Panel>
                <MediaArtworkSection
                  config={config}
                  onChange={setConfig}
                  onNavigate={onNavigate}
                />
                <Divider />
                <MediaSubtitleSection
                  config={config}
                  opensubtitlesApiKeyInput={secrets.opensubtitlesApiKey}
                  opensubtitlesPasswordInput={secrets.opensubtitlesPassword}
                  assrtTokenInput={secrets.assrtToken}
                  githubTokenInput={secrets.githubToken}
                  onChange={setConfig}
                  onOpensubtitlesApiKeyChange={(opensubtitlesApiKey) =>
                    setSecrets((s) => ({ ...s, opensubtitlesApiKey }))
                  }
                  onOpensubtitlesPasswordChange={(opensubtitlesPassword) =>
                    setSecrets((s) => ({ ...s, opensubtitlesPassword }))
                  }
                  onAssrtTokenChange={(assrtToken) =>
                    setSecrets((s) => ({ ...s, assrtToken }))
                  }
                  onGithubTokenChange={(githubToken) =>
                    setSecrets((s) => ({ ...s, githubToken }))
                  }
                  onNavigate={onNavigate}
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
          </Stack>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'openapi' ? (
        config ? (
          <Panel>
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
          renderPlaceholder()
        )
      ) : null}

      {showDirtyBar ? (
        <div className="kk-dirty-bar" role="region" aria-label="刮削中心未保存更改">
          <span className="kk-dirty-bar-text">刮削中心有未保存更改</span>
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
              data-testid="scraper-center-save"
              onClick={() => void handleSave()}
            >
              <Save size={14} aria-hidden="true" />
              保存配置
            </Button>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={confirmRefreshOpen}
        title="放弃未保存的更改并刷新？"
        tone="warning"
        confirmLabel="放弃并刷新"
        description="刷新配置将从服务端重新读取并覆盖当前未保存的草稿。"
        onCancel={() => setConfirmRefreshOpen(false)}
        onConfirm={() => {
          setConfirmRefreshOpen(false);
          void loadConfig();
        }}
      />
    </div>
  );
}

export default ScraperCenterPage;
