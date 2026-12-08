import { useCallback, useEffect, useState, type FormEvent } from 'react';
import {
  ArrowDown,
  ArrowUp,
  ArrowUpCircle,
  Bot,
  CheckCircle2,
  FolderOpen,
  HardDrive,
  Image as ImageIcon,
  KeyRound,
  Palette,
  Plus,
  RotateCcw,
  Save,
  Server,
  Shield,
  ShieldAlert,
  Sparkles,
  TestTube2,
  X,
} from 'lucide-react';
import { AppearanceSettings } from '../components/AppearanceSettings';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { WorkspaceTabs } from '../components/WorkspaceTabs';
import {
  Badge,
  Button,
  Skeleton,
  Toggle,
} from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';
import type {
  AppConfigPatch,
  BackendType,
  CoverMode,
  MetaTubeTestResponse,
  NavPage,
  OnScrapeFailPolicy,
  PublicAppConfig,
  StorageTestResponse,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';

const SETTINGS_TABS = [
  ['storage', '存储与目录', HardDrive],
  ['metatube', 'MetaTube 刮削', Server],
  ['media', '封面与 AI', Sparkles],
  ['engine', '风控与调度', Shield],
  ['security', '安全密码', KeyRound],
  ['appearance', '外观与主题', Palette],
  ['update', '版本与更新', ArrowUpCircle],
] as const;

export type SettingsTab = (typeof SETTINGS_TABS)[number][0];

export interface SettingsPageProps {
  initialTab?: SettingsTab;
  appearance: AppearanceController;
  status: SystemStatus | null;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checkingUpdate: boolean;
  onCheckUpdate: (force: boolean) => Promise<void>;
  onRefreshAll: () => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  defaultPassword?: boolean;
}

type RouteFieldKey =
  | 'mixed_inbox'
  | 'jav_inbox'
  | 'cn_inbox'
  | 'jav_library'
  | 'cn_library';

const ROUTE_FIELDS: ReadonlyArray<{
  key: RouteFieldKey;
  label: string;
  hint: string;
  placeholder: string;
}> = [
  {
    key: 'mixed_inbox',
    label: '混合收件箱 (mixed_inbox)',
    hint: '自动分流：识别出番号走日区，未识别出走国产洗名',
    placeholder: '/downloads/mixed 或 115 目录 ID',
  },
  {
    key: 'jav_inbox',
    label: '日区专属收件箱 (jav_inbox)',
    hint: '强制按日区番号刮削并归档',
    placeholder: '/downloads/jav',
  },
  {
    key: 'cn_inbox',
    label: '国产专属收件箱 (cn_inbox)',
    hint: '强制按国产洗名去广告词归档',
    placeholder: '/downloads/cn',
  },
  {
    key: 'jav_library',
    label: '日区媒体库目标目录 (jav_library)',
    hint: '日区影片整理后的最终根库',
    placeholder: '/media/jav',
  },
  {
    key: 'cn_library',
    label: '国产媒体库目标目录 (cn_library)',
    hint: '国产影片清洗后的最终根库',
    placeholder: '/media/cn',
  },
];

function parseCapturePercents(raw: string): number[] {
  const seen = new Set<number>();
  const out: number[] = [];
  for (const part of raw.split(/[,，\s]+/)) {
    const num = Number.parseInt(part.trim(), 10);
    if (!Number.isFinite(num) || num < 1 || num > 95 || seen.has(num)) {
      continue;
    }
    seen.add(num);
    out.push(num);
  }
  return out.length > 0 ? out : [15, 30, 50];
}

export function SettingsPage({
  initialTab = 'storage',
  appearance,
  status,
  versionInfo,
  updateCheck,
  liveUpdateState,
  checkingUpdate,
  onCheckUpdate,
  onRefreshAll,
  onNavigate,
  defaultPassword = false,
}: SettingsPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<SettingsTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  // Masked secret replacement inputs (empty = keep saved)
  const [cd2TokenInput, setCd2TokenInput] = useState('');
  const [cookies115Input, setCookies115Input] = useState('');
  const [metatubeTokenInput, setMetatubeTokenInput] = useState('');
  const [aiApiKeyInput, setAiApiKeyInput] = useState('');
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');

  // MetaTube provider chip input
  const [newProviderInput, setNewProviderInput] = useState('');

  // Live probe states
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] = useState<StorageTestResponse | null>(
    null,
  );
  const [testingMetaTube, setTestingMetaTube] = useState(false);
  const [metatubeResult, setMetatubeResult] =
    useState<MetaTubeTestResponse | null>(null);

  // DirPicker modal
  const [pickerTarget, setPickerTarget] = useState<{
    key: RouteFieldKey;
    label: string;
  } | null>(null);

  // Security password form
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [changingPwd, setChangingPwd] = useState(false);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      const cfg = await api.getConfig();
      setConfig(cfg);
      if (cfg.cover?.capture_percents?.length) {
        setCapturePercentsText(cfg.cover.capture_percents.join(', '));
      }
      setCd2TokenInput('');
      setCookies115Input('');
      setMetatubeTokenInput('');
      setAiApiKeyInput('');
    } catch (err) {
      toast.error(
        '加载系统配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingConfig(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  const buildPatch = (cfg: PublicAppConfig): AppConfigPatch => {
    const patch: AppConfigPatch = {
      backend: cfg.backend,
      cd2_address: cfg.cd2_address,
      mixed_inbox: cfg.mixed_inbox,
      jav_inbox: cfg.jav_inbox,
      cn_inbox: cfg.cn_inbox,
      jav_library: cfg.jav_library,
      cn_library: cfg.cn_library,
      metatube: {
        enabled: cfg.metatube.enabled,
        base_url: cfg.metatube.base_url,
        timeout_sec: cfg.metatube.timeout_sec,
        translate_title: cfg.metatube.translate_title,
        translate_target: cfg.metatube.translate_target,
        provider_priority: cfg.metatube.provider_priority,
        on_scrape_fail: cfg.metatube.on_scrape_fail,
      },
      engine: cfg.engine,
      ai: {
        enabled: cfg.ai.enabled,
        base_url: cfg.ai.base_url,
        model: cfg.ai.model,
        assist_jav_number: cfg.ai.assist_jav_number,
      },
      cover: {
        ...cfg.cover,
        capture_percents: parseCapturePercents(capturePercentsText),
      },
    };

    if (cd2TokenInput.trim() !== '') {
      patch.cd2_token = cd2TokenInput.trim();
    }
    if (cookies115Input.trim() !== '') {
      patch.cookies_115 = cookies115Input.trim();
    }
    if (metatubeTokenInput.trim() !== '' && patch.metatube) {
      patch.metatube.token = metatubeTokenInput.trim();
    }
    if (aiApiKeyInput.trim() !== '' && patch.ai) {
      patch.ai.api_key = aiApiKeyInput.trim();
    }
    return patch;
  };

  const handleSaveConfig = async () => {
    if (!config) return;
    setSaving(true);
    try {
      const updated = await api.updateConfig(buildPatch(config));
      setConfig(updated);
      if (updated.cover?.capture_percents?.length) {
        setCapturePercentsText(updated.cover.capture_percents.join(', '));
      }
      setCd2TokenInput('');
      setCookies115Input('');
      setMetatubeTokenInput('');
      setAiApiKeyInput('');
      await onRefreshAll();
      toast.success('系统设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleTestStorage = async () => {
    setTestingStorage(true);
    setStorageResult(null);
    try {
      const res = await api.testStorage();
      setStorageResult(res);
      if (res.ok) {
        toast.success('存储后端连通正常', res.message);
      } else {
        toast.error('存储后端连通失败', res.message);
      }
    } catch (err) {
      toast.error(
        '测试存储连通失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setTestingStorage(false);
    }
  };

  const handleTestMetaTube = async () => {
    setTestingMetaTube(true);
    setMetatubeResult(null);
    try {
      const res = await api.testMetaTube();
      setMetatubeResult(res);
      if (res.ok && res.scrape_ok !== false) {
        toast.success(
          'MetaTube 连通及实测刮削正常',
          res.scrape_message || res.message,
        );
      } else if (res.ok && res.scrape_ok === false) {
        toast.warning('MetaTube 内网在线，但外网实测刮削失败', res.scrape_message);
      } else {
        toast.error('MetaTube 服务不可用', res.message);
      }
    } catch (err) {
      toast.error(
        '探测 MetaTube 失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setTestingMetaTube(false);
    }
  };

  const handleChangePassword = async (e: FormEvent) => {
    e.preventDefault();
    if (!oldPassword || !newPassword) {
      toast.warning('请填写当前密码与新密码');
      return;
    }
    if (newPassword.length < 4) {
      toast.warning('新密码长度至少 4 位');
      return;
    }
    if (newPassword !== confirmPassword) {
      toast.warning('两次输入的新密码不一致');
      return;
    }
    setChangingPwd(true);
    try {
      await api.changePassword(oldPassword, newPassword);
      setOldPassword('');
      setNewPassword('');
      setConfirmPassword('');
      await onRefreshAll();
      toast.success('管理员密码已更新');
    } catch (err) {
      toast.error('修改密码失败', err instanceof Error ? err.message : undefined);
    } finally {
      setChangingPwd(false);
    }
  };

  const moveProvider = (idx: number, delta: -1 | 1) => {
    if (!config) return;
    const list = [...config.metatube.provider_priority];
    const target = idx + delta;
    if (target < 0 || target >= list.length) return;
    const tmp = list[idx]!;
    list[idx] = list[target]!;
    list[target] = tmp;
    setConfig({
      ...config,
      metatube: { ...config.metatube, provider_priority: list },
    });
  };

  const removeProvider = (name: string) => {
    if (!config) return;
    setConfig({
      ...config,
      metatube: {
        ...config.metatube,
        provider_priority: config.metatube.provider_priority.filter(
          (p) => p !== name,
        ),
      },
    });
  };

  const addProvider = () => {
    if (!config) return;
    const val = newProviderInput.trim().toUpperCase();
    if (!val) return;
    if (!config.metatube.provider_priority.includes(val)) {
      setConfig({
        ...config,
        metatube: {
          ...config.metatube,
          provider_priority: [...config.metatube.provider_priority, val],
        },
      });
    }
    setNewProviderInput('');
  };

  const isConfigTab =
    activeTab === 'storage' ||
    activeTab === 'metatube' ||
    activeTab === 'media' ||
    activeTab === 'engine';

  const hasUpdate = Boolean(updateCheck?.update_available);

  return (
    <div className="settings-workspace">
      <aside className="settings-nav-rail" aria-label="设置导航">
        <div className="settings-nav-head">
          <strong>系统设置</strong>
          <span className="settings-nav-count">{SETTINGS_TABS.length} 项</span>
        </div>
        <WorkspaceTabs
          id="settings"
          label="设置分类"
          orientation="vertical"
          tabs={SETTINGS_TABS}
          active={activeTab}
          change={(tab) => setActiveTab(tab)}
          badges={
            versionInfo?.current.version
              ? { update: versionInfo.current.version }
              : undefined
          }
          dots={hasUpdate ? { update: true } : undefined}
        />
        <div className="settings-nav-foot" aria-label="实例运行状态">
          <div className="settings-nav-status">
            <span className="settings-nav-status-dot" aria-hidden="true" />
            <span>
              {versionInfo?.in_docker
                ? 'Docker 容器 · 运行正常'
                : '本地服务 · 运行正常'}
            </span>
          </div>
          <div className="settings-nav-meta">
            {`当前版本 ${versionInfo?.current.version || 'dev'}${
              versionInfo?.current.short_commit
                ? ` · ${versionInfo.current.short_commit}`
                : ''
            }`}
          </div>
        </div>
      </aside>

      <section
        className="view settings-panel-host"
        role="tabpanel"
        id={`settings-panel-${activeTab}`}
        aria-labelledby={`settings-tab-${activeTab}`}
      >
        {isConfigTab && (loadingConfig || !config) ? (
          <div className="kk-stack">
            <Skeleton style={{ height: 180 }} />
            <Skeleton style={{ height: 240 }} />
          </div>
        ) : null}

        {activeTab === 'storage' && config ? (
          <div className="settings-form">
            <section className="settings-section">
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 12,
                  marginBottom: 14,
                }}
              >
                <div>
                  <h2 style={{ marginBottom: 4 }}>
                    <HardDrive size={16} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                    存储后端配置 (CD2 / 115)
                  </h2>
                  <p className="kk-field-help">
                    密钥字段留空保存将保留现有凭据，不会覆盖。
                  </p>
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  {status?.configured && onNavigate ? (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => onNavigate('inbox')}
                    >
                      前往待整理
                    </Button>
                  ) : null}
                  <Button
                    size="xs"
                    variant="secondary"
                    loading={testingStorage}
                    onClick={() => void handleTestStorage()}
                  >
                    <TestTube2
                      size={13}
                      style={{ color: 'var(--accent)' }}
                      aria-hidden="true"
                    />
                    测试存储连通
                  </Button>
                </div>
              </div>

              <div className="kk-stack" style={{ gap: 16 }}>
                <div
                  className="kk-pill-group"
                  role="group"
                  aria-label="存储后端类型"
                  style={{ maxWidth: 360 }}
                >
                  {(
                    [
                      ['cd2', 'CloudDrive2 (gRPC)'],
                      ['115', '115 网盘直连'],
                    ] as Array<[BackendType, string]>
                  ).map(([val, label]) => (
                    <button
                      key={val}
                      type="button"
                      aria-pressed={config.backend === val}
                      className={`kk-pill ${config.backend === val ? 'active' : ''}`}
                      style={{ flex: 1 }}
                      onClick={() => setConfig({ ...config, backend: val })}
                    >
                      {label}
                    </button>
                  ))}
                </div>

                {config.backend === 'cd2' ? (
                  <div className="settings-grid">
                    <div className="kk-field">
                      <label className="kk-field-label">
                        CloudDrive2 gRPC 地址
                      </label>
                      <input
                        type="text"
                        value={config.cd2_address}
                        onChange={(e) =>
                          setConfig({ ...config, cd2_address: e.target.value })
                        }
                        placeholder="127.0.0.1:19798 或 host.docker.internal:19798"
                        className="kk-mono"
                      />
                    </div>
                    <div className="kk-field">
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 8,
                        }}
                      >
                        <label className="kk-field-label">CD2 API Token</label>
                        {config.cd2_token_set ? (
                          <Badge variant="ok">
                            已配置 ({config.cd2_token_masked})
                          </Badge>
                        ) : (
                          <Badge variant="neutral">未配置</Badge>
                        )}
                      </div>
                      <input
                        type="password"
                        value={cd2TokenInput}
                        onChange={(e) => setCd2TokenInput(e.target.value)}
                        placeholder={
                          config.cd2_token_set
                            ? '留空保留原 Token，输入即替换'
                            : '请输入 CloudDrive2 Bearer Token'
                        }
                        className="kk-mono"
                      />
                    </div>
                  </div>
                ) : (
                  <div className="kk-field">
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 8,
                      }}
                    >
                      <label className="kk-field-label">
                        115 Cookies (UID / CID / SEID / KID)
                      </label>
                      {config.cookies_115_set ? (
                        <Badge variant="ok">
                          已配置 ({config.cookies_115_masked})
                        </Badge>
                      ) : (
                        <Badge variant="neutral">未配置</Badge>
                      )}
                    </div>
                    <textarea
                      rows={3}
                      value={cookies115Input}
                      onChange={(e) => setCookies115Input(e.target.value)}
                      placeholder={
                        config.cookies_115_set
                          ? '留空保留原 Cookie，粘贴新值即覆盖'
                          : 'UID=...; CID=...; SEID=...; KID=...'
                      }
                      className="kk-mono"
                    />
                  </div>
                )}

                {storageResult ? (
                  <div
                    className="kk-card-subtle"
                    style={{
                      padding: '12px 14px',
                      borderColor: storageResult.ok
                        ? 'var(--ok-soft-border)'
                        : 'var(--danger-soft-border)',
                      background: storageResult.ok
                        ? 'var(--emerald-bg)'
                        : 'var(--danger-soft)',
                      color: storageResult.ok
                        ? 'var(--emerald)'
                        : 'var(--danger)',
                    }}
                  >
                    <strong style={{ fontSize: 12.5 }}>
                      {storageResult.ok ? '连通测试通过' : '连通测试失败'} ·{' '}
                      {storageResult.message}
                    </strong>
                    {storageResult.entries && storageResult.entries.length > 0 ? (
                      <p
                        className="kk-mono muted"
                        style={{ margin: '4px 0 0', fontSize: 11.5 }}
                      >
                        根目录预览：
                        {storageResult.entries.map((e) => e.name).join(' / ')}
                      </p>
                    ) : null}
                  </div>
                ) : null}
              </div>
            </section>

            <section className="settings-section">
              <h2>
                <FolderOpen
                  size={16}
                  style={{ color: 'var(--accent)' }}
                  aria-hidden="true"
                />
                三收件箱与目标媒体库目录路由
              </h2>
              <p className="kk-field-help" style={{ marginBottom: 14 }}>
                请先保存有效存储凭据，再点击「浏览」可视化选择网盘目录或 ID。
              </p>

              <div className="settings-grid">
                {ROUTE_FIELDS.map((field) => (
                  <div key={field.key} className="kk-field">
                    <label className="kk-field-label">{field.label}</label>
                    <div className="kk-input-row">
                      <input
                        type="text"
                        value={config[field.key]}
                        onChange={(e) =>
                          setConfig({ ...config, [field.key]: e.target.value })
                        }
                        placeholder={field.placeholder}
                        className="kk-mono"
                      />
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() =>
                          setPickerTarget({
                            key: field.key,
                            label: field.label,
                          })
                        }
                      >
                        <FolderOpen size={14} aria-hidden="true" />
                        浏览
                      </Button>
                    </div>
                    <p className="kk-field-help">{field.hint}</p>
                  </div>
                ))}
              </div>
            </section>

            <SettingsStickyBar
              saving={saving}
              onReset={() => void loadConfig()}
              onSave={() => void handleSaveConfig()}
            />
          </div>
        ) : null}

        {activeTab === 'metatube' && config ? (
          <div className="settings-form">
            <section className="settings-section">
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 12,
                  marginBottom: 14,
                }}
              >
                <h2 style={{ margin: 0 }}>
                  <Server
                    size={16}
                    style={{ color: 'var(--coral)' }}
                    aria-hidden="true"
                  />
                  MetaTube 元数据刮削配置
                </h2>
                <Button
                  size="xs"
                  variant="secondary"
                  loading={testingMetaTube}
                  onClick={() => void handleTestMetaTube()}
                >
                  <TestTube2
                    size={13}
                    style={{ color: 'var(--coral)' }}
                    aria-hidden="true"
                  />
                  探测 MetaTube
                </Button>
              </div>

              <div className="kk-stack" style={{ gap: 16 }}>
                <Toggle
                  checked={config.metatube.enabled}
                  onChange={(v) =>
                    setConfig({
                      ...config,
                      metatube: { ...config.metatube, enabled: v },
                    })
                  }
                  label="启用 MetaTube 元数据刮削"
                  description="关闭后仅提取番号，不请求外部元数据服务"
                />

                <div className="kk-grid-3">
                  <div className="kk-field">
                    <label className="kk-field-label">服务地址 (base_url)</label>
                    <input
                      type="text"
                      value={config.metatube.base_url}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          metatube: {
                            ...config.metatube,
                            base_url: e.target.value,
                          },
                        })
                      }
                      placeholder="http://metatube:8080"
                      className="kk-mono"
                    />
                  </div>

                  <div className="kk-field">
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 8,
                      }}
                    >
                      <label className="kk-field-label">API Token (可选)</label>
                      {config.metatube.token_set ? (
                        <Badge variant="ok">
                          已设置 ({config.metatube.token_masked})
                        </Badge>
                      ) : null}
                    </div>
                    <input
                      type="password"
                      value={metatubeTokenInput}
                      onChange={(e) => setMetatubeTokenInput(e.target.value)}
                      placeholder={
                        config.metatube.token_set
                          ? '留空保留原 Token'
                          : '如未开启鉴权可留空'
                      }
                      className="kk-mono"
                    />
                  </div>

                  <div className="kk-field">
                    <label className="kk-field-label">
                      刮削失败策略 (on_scrape_fail)
                    </label>
                    <select
                      value={config.metatube.on_scrape_fail}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          metatube: {
                            ...config.metatube,
                            on_scrape_fail: e.target.value as OnScrapeFailPolicy,
                          },
                        })
                      }
                    >
                      <option value="review">转入待确认队列 (推荐)</option>
                      <option value="fallback_number">仅用番号兜底入库</option>
                      <option value="skip">跳过保持原样</option>
                    </select>
                  </div>
                </div>

                <div className="kk-grid-3">
                  <div className="kk-field">
                    <label className="kk-field-label">请求超时 (秒)</label>
                    <input
                      type="number"
                      min={3}
                      max={120}
                      value={config.metatube.timeout_sec}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          metatube: {
                            ...config.metatube,
                            timeout_sec: Math.max(
                              3,
                              Number(e.target.value) || 20,
                            ),
                          },
                        })
                      }
                      className="tabular-nums"
                    />
                  </div>

                  <div className="kk-field">
                    <label className="kk-field-label">翻译目标语言</label>
                    <input
                      type="text"
                      value={config.metatube.translate_target}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          metatube: {
                            ...config.metatube,
                            translate_target: e.target.value,
                          },
                        })
                      }
                      placeholder="zh-CN"
                      className="kk-mono"
                    />
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center' }}>
                    <Toggle
                      checked={config.metatube.translate_title}
                      onChange={(v) =>
                        setConfig({
                          ...config,
                          metatube: { ...config.metatube, translate_title: v },
                        })
                      }
                      label="自动翻译日文标题"
                    />
                  </div>
                </div>

                <div className="kk-card-subtle" style={{ padding: '14px 16px' }}>
                  <div
                    style={{
                      display: 'flex',
                      flexWrap: 'wrap',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 10,
                      marginBottom: 10,
                    }}
                  >
                    <span className="kk-field-label">
                      数据源优先级排序 (provider_priority)
                    </span>
                    <div
                      style={{ display: 'flex', alignItems: 'center', gap: 6 }}
                    >
                      <input
                        type="text"
                        value={newProviderInput}
                        onChange={(e) => setNewProviderInput(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            addProvider();
                          }
                        }}
                        placeholder="新增数据源，如 DMM"
                        className="kk-mono"
                        style={{ width: 156, height: 30, fontSize: 12 }}
                      />
                      <Button size="xs" variant="secondary" onClick={addProvider}>
                        <Plus size={13} aria-hidden="true" />
                        添加
                      </Button>
                    </div>
                  </div>

                  <div className="rule-chip-list">
                    {config.metatube.provider_priority.map((p, idx) => (
                      <div key={p} className="rule-chip">
                        <span className="muted tabular-nums">{idx + 1}.</span>
                        <span className="kk-mono" style={{ fontWeight: 600 }}>
                          {p}
                        </span>
                        <button
                          type="button"
                          disabled={idx === 0}
                          onClick={() => moveProvider(idx, -1)}
                          aria-label={`上移 ${p}`}
                          className="rule-chip-remove"
                        >
                          <ArrowUp size={11} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          disabled={
                            idx === config.metatube.provider_priority.length - 1
                          }
                          onClick={() => moveProvider(idx, 1)}
                          aria-label={`下移 ${p}`}
                          className="rule-chip-remove"
                        >
                          <ArrowDown size={11} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          onClick={() => removeProvider(p)}
                          aria-label={`移除 ${p}`}
                          className="rule-chip-remove"
                        >
                          <X size={11} aria-hidden="true" />
                        </button>
                      </div>
                    ))}
                  </div>
                </div>

                {metatubeResult ? (
                  <div
                    className="kk-card-subtle"
                    style={{
                      padding: '12px 14px',
                      display: 'grid',
                      gap: 4,
                      borderColor: !metatubeResult.ok
                        ? 'var(--danger-soft-border)'
                        : metatubeResult.scrape_ok === false
                          ? 'var(--warn-soft-border)'
                          : 'var(--ok-soft-border)',
                      background: !metatubeResult.ok
                        ? 'var(--danger-soft)'
                        : metatubeResult.scrape_ok === false
                          ? 'var(--amber-soft)'
                          : 'var(--emerald-bg)',
                      color: !metatubeResult.ok
                        ? 'var(--danger)'
                        : metatubeResult.scrape_ok === false
                          ? 'var(--amber)'
                          : 'var(--emerald)',
                    }}
                  >
                    <strong style={{ fontSize: 12.5 }}>
                      {!metatubeResult.ok
                        ? 'MetaTube 探测失败'
                        : metatubeResult.scrape_ok === false
                          ? 'MetaTube 内网在线 · 外网实测刮削 (SSIS-001) 超时/失败'
                          : 'MetaTube 服务与实测刮削 (SSIS-001) 正常'}{' '}
                      · {metatubeResult.message}
                    </strong>
                    {metatubeResult.scrape_message ? (
                      <p
                        style={{
                          margin: 0,
                          fontSize: 12,
                          color: 'var(--ink)',
                          overflowWrap: 'anywhere',
                        }}
                      >
                        {metatubeResult.scrape_message}
                      </p>
                    ) : null}
                    {metatubeResult.movie_providers ? (
                      <p
                        className="kk-mono muted"
                        style={{ margin: 0, fontSize: 11.5 }}
                      >
                        可用影片数据源：
                        {Array.isArray(metatubeResult.movie_providers)
                          ? metatubeResult.movie_providers.join(', ')
                          : Object.keys(metatubeResult.movie_providers).join(
                              ', ',
                            )}
                      </p>
                    ) : null}
                  </div>
                ) : null}

                <p className="kk-field-help">
                  提示：国内网络部署时，若「探测 MetaTube」显示内网在线但实测刮削超时，请在{' '}
                  <code className="kk-mono">docker-compose.yml</code> 为{' '}
                  <code className="kk-mono">metatube</code> 服务配置{' '}
                  <code className="kk-mono">HTTP_PROXY</code> /{' '}
                  <code className="kk-mono">HTTPS_PROXY</code> 与{' '}
                  <code className="kk-mono">REQUEST_TIMEOUT=15s</code> 后重启容器。
                </p>
              </div>
            </section>

            <SettingsStickyBar
              saving={saving}
              onReset={() => void loadConfig()}
              onSave={() => void handleSaveConfig()}
            />
          </div>
        ) : null}

        {activeTab === 'media' && config ? (
          <div className="settings-form">
            <section className="settings-section">
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 10,
                  marginBottom: 14,
                }}
              >
                <div>
                  <h2 style={{ marginBottom: 4 }}>
                    <ImageIcon
                      size={16}
                      style={{ color: 'var(--accent)' }}
                      aria-hidden="true"
                    />
                    国产资源封面自动生成
                  </h2>
                  <p className="kk-field-help">
                    优先复用资源包内非广告图片，无可用图时通过 ffmpeg 分段抽帧生成 poster.jpg 与 fanart.jpg。
                  </p>
                </div>
                <Badge variant={versionInfo?.ffmpeg_available ? 'ok' : 'warn'}>
                  {versionInfo?.ffmpeg_available
                    ? 'ffmpeg 已就绪'
                    : 'ffmpeg 未就绪'}
                </Badge>
              </div>

              <div className="kk-stack" style={{ gap: 16 }}>
                <Toggle
                  checked={config.cover.enabled}
                  onChange={(v) =>
                    setConfig({
                      ...config,
                      cover: { ...config.cover, enabled: v },
                    })
                  }
                  label="启用国产资源自动封面生成"
                  description="关闭后仅清洗目录与文件名，不提取或抽取封面图"
                />

                <div className="kk-field">
                  <span className="kk-field-label">
                    封面输出保存位置 (cover.mode)
                  </span>
                  <div className="kk-grid-3">
                    {(
                      [
                        [
                          'local_strm',
                          '本地 STRM 目录（推荐）',
                          '零网盘写操作与风控，秒级写入挂载目录',
                        ],
                        [
                          'cloud',
                          '回传 115 / CD2 网盘目录',
                          '封面与视频同目录存放，重装 Emby 不丢',
                        ],
                        [
                          'both',
                          '本地 STRM + 网盘双写',
                          '两处同步落盘，兼顾安全与网盘完整度',
                        ],
                      ] as Array<[CoverMode, string, string]>
                    ).map(([val, title, desc]) => {
                      const active = config.cover.mode === val;
                      return (
                        <button
                          key={val}
                          type="button"
                          onClick={() =>
                            setConfig({
                              ...config,
                              cover: { ...config.cover, mode: val },
                            })
                          }
                          className={`appearance-mode-card ${active ? 'active' : ''}`}
                          style={{
                            flexDirection: 'column',
                            alignItems: 'flex-start',
                            gap: 4,
                          }}
                        >
                          <strong style={{ fontSize: 12.5 }}>{title}</strong>
                          <span style={{ fontSize: 11.5 }}>{desc}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="settings-grid">
                  <div className="kk-field">
                    <label className="kk-field-label">
                      本地 STRM 国产媒体根目录 (local_strm_root)
                    </label>
                    <input
                      type="text"
                      value={config.cover.local_strm_root}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          cover: {
                            ...config.cover,
                            local_strm_root: e.target.value,
                          },
                        })
                      }
                      placeholder="/strm_cn（挂载宿主机国产 STRM 目录）"
                      className="kk-mono"
                    />
                    <p className="kk-field-help">
                      留空且模式为 local_strm 时仅保存在 WebUI 本地缓存用于预览
                    </p>
                  </div>

                  <div className="kk-field">
                    <label className="kk-field-label">
                      ffmpeg 抽帧位置百分比 (1~95，逗号分隔)
                    </label>
                    <input
                      type="text"
                      value={capturePercentsText}
                      onChange={(e) => setCapturePercentsText(e.target.value)}
                      placeholder="15, 30, 50"
                      className="kk-mono"
                    />
                    <p className="kk-field-help">
                      按顺序分段抓单帧，自动剔除黑屏并评分择优
                    </p>
                  </div>
                </div>

                <div className="kk-grid-3">
                  <Toggle
                    checked={config.cover.prefer_bundled_image}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        cover: { ...config.cover, prefer_bundled_image: v },
                      })
                    }
                    label="优先复用包内自带图片"
                    description="剔除二维码、横幅与小图"
                  />
                  <Toggle
                    checked={config.cover.capture_enabled}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        cover: { ...config.cover, capture_enabled: v },
                      })
                    }
                    label="无可用图时远程抽帧"
                    description="通过 HTTP Range 抓关键帧"
                  />
                  <Toggle
                    checked={config.cover.generate_fanart}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        cover: { ...config.cover, generate_fanart: v },
                      })
                    }
                    label="同时生成 fanart.jpg"
                    description="输出 16:9 背景大图"
                  />
                </div>

                <div className="settings-grid">
                  <div className="kk-field">
                    <label className="kk-field-label">
                      CD2 HTTP 访问地址覆盖 (cd2_http_base_url)
                    </label>
                    <input
                      type="text"
                      value={config.cover.cd2_http_base_url}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          cover: {
                            ...config.cover,
                            cd2_http_base_url: e.target.value,
                          },
                        })
                      }
                      placeholder="留空默认使用 http(s)://<cd2_address>"
                      className="kk-mono"
                    />
                  </div>

                  <div className="kk-field">
                    <label className="kk-field-label">
                      本地 FUSE 挂载根目录覆盖 (local_mount_prefix)
                    </label>
                    <input
                      type="text"
                      value={config.cover.local_mount_prefix}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          cover: {
                            ...config.cover,
                            local_mount_prefix: e.target.value,
                          },
                        })
                      }
                      placeholder="例如 /CloudNAS（存在对应文件时免直链抽帧）"
                      className="kk-mono"
                    />
                  </div>
                </div>
              </div>
            </section>

            <section className="settings-section">
              <h2>
                <Bot
                  size={16}
                  style={{ color: 'var(--accent)' }}
                  aria-hidden="true"
                />
                AI 助手配置 (OpenAI 兼容接口)
              </h2>

              <div className="kk-stack" style={{ gap: 16 }}>
                <div className="settings-grid">
                  <Toggle
                    checked={config.ai.enabled}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        ai: { ...config.ai, enabled: v },
                      })
                    }
                    label="启用 AI 辅助清洗与主视频判定"
                    description="仅在规则无法确定主视频或国产标题存在歧义时兜底调用"
                  />
                  <Toggle
                    checked={config.ai.assist_jav_number}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        ai: { ...config.ai, assist_jav_number: v },
                      })
                    }
                    label="允许 AI 辅助疑难番号猜测"
                    description="正则未命中时请求 AI 提取可能番号"
                  />
                </div>

                <div className="kk-grid-3">
                  <div className="kk-field">
                    <label className="kk-field-label">API Base URL</label>
                    <input
                      type="text"
                      value={config.ai.base_url}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          ai: { ...config.ai, base_url: e.target.value },
                        })
                      }
                      placeholder="https://api.openai.com/v1"
                      className="kk-mono"
                    />
                  </div>

                  <div className="kk-field">
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 8,
                      }}
                    >
                      <label className="kk-field-label">API Key</label>
                      {config.ai.api_key_set ? (
                        <Badge variant="ok">
                          已设置 ({config.ai.api_key_masked})
                        </Badge>
                      ) : null}
                    </div>
                    <input
                      type="password"
                      value={aiApiKeyInput}
                      onChange={(e) => setAiApiKeyInput(e.target.value)}
                      placeholder={
                        config.ai.api_key_set
                          ? '留空保留当前 API Key'
                          : 'sk-...'
                      }
                      className="kk-mono"
                    />
                  </div>

                  <div className="kk-field">
                    <label className="kk-field-label">模型名称 (model)</label>
                    <input
                      type="text"
                      value={config.ai.model}
                      onChange={(e) =>
                        setConfig({
                          ...config,
                          ai: { ...config.ai, model: e.target.value },
                        })
                      }
                      placeholder="gpt-4o-mini / deepseek-chat"
                      className="kk-mono"
                    />
                  </div>
                </div>
              </div>
            </section>

            <SettingsStickyBar
              saving={saving}
              onReset={() => void loadConfig()}
              onSave={() => void handleSaveConfig()}
            />
          </div>
        ) : null}

        {activeTab === 'engine' && config ? (
          <div className="settings-form">
            <section className="settings-section">
              <h2>
                <Shield
                  size={16}
                  style={{ color: 'var(--accent)' }}
                  aria-hidden="true"
                />
                风控限速与自动调度策略
              </h2>

              <div className="kk-stack" style={{ gap: 16 }}>
                <div className="settings-grid">
                  <Toggle
                    checked={config.engine.dry_run}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, dry_run: v },
                      })
                    }
                    label="默认以干跑 (Dry-Run) 模式运行"
                    description="开启后定时调度或默认点击均仅预演日志，不改动网盘文件"
                  />
                  <Toggle
                    checked={config.engine.scheduler_enabled}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, scheduler_enabled: v },
                      })
                    }
                    label="启用后台定时自动巡检"
                    description="按下方轮询周期自动扫描收件箱并处理"
                  />
                </div>

                <div className="kk-grid-4">
                  <NumberField
                    label="轮询间隔 (poll_seconds)"
                    min={10}
                    value={config.engine.poll_seconds}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, poll_seconds: v },
                      })
                    }
                  />
                  <NumberField
                    label="文件静置时间 (settle_minutes)"
                    min={0}
                    value={config.engine.settle_minutes}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, settle_minutes: v },
                      })
                    }
                  />
                  <NumberField
                    label="最小主视频 MB (min_video_mb)"
                    min={1}
                    value={config.engine.min_video_mb}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, min_video_mb: v },
                      })
                    }
                  />
                  <NumberField
                    label="单轮最多处理条目 (max_items)"
                    min={1}
                    value={config.engine.max_items_per_run}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, max_items_per_run: v },
                      })
                    }
                  />
                  <NumberField
                    label="单轮写操作上限 (max_ops)"
                    min={1}
                    value={config.engine.max_ops_per_run}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, max_ops_per_run: v },
                      })
                    }
                  />
                  <NumberField
                    label="最小操作延时秒 (op_delay_min)"
                    min={0}
                    value={config.engine.op_delay_min_sec}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, op_delay_min_sec: v },
                      })
                    }
                  />
                  <NumberField
                    label="最大操作延时秒 (op_delay_max)"
                    min={0}
                    value={config.engine.op_delay_max_sec}
                    onChange={(v) =>
                      setConfig({
                        ...config,
                        engine: { ...config.engine, op_delay_max_sec: v },
                      })
                    }
                  />
                </div>
              </div>
            </section>

            <SettingsStickyBar
              saving={saving}
              onReset={() => void loadConfig()}
              onSave={() => void handleSaveConfig()}
            />
          </div>
        ) : null}

        {activeTab === 'security' ? (
          <div className="settings-form">
            <section className="settings-section">
              <h2>
                <KeyRound
                  size={16}
                  style={{ color: 'var(--amber)' }}
                  aria-hidden="true"
                />
                控制台安全密码
              </h2>

              {defaultPassword ? (
                <div
                  className="login-warn-box"
                  role="note"
                  style={{ marginBottom: 16 }}
                >
                  <ShieldAlert
                    size={16}
                    style={{ flexShrink: 0, marginTop: 2 }}
                    aria-hidden="true"
                  />
                  <div>
                    <p style={{ fontWeight: 650, marginBottom: 2 }}>
                      当前仍在使用默认管理员密码
                    </p>
                    <p style={{ color: 'var(--ink)' }}>
                      初始密码为{' '}
                      <code className="kk-mono" style={{ fontWeight: 700 }}>
                        kurakeep
                      </code>
                      ，请尽快修改为强密码以保障网盘凭据安全。
                    </p>
                  </div>
                </div>
              ) : (
                <p className="kk-field-help" style={{ marginBottom: 14 }}>
                  修改后即时生效；若容器通过环境变量锁定密码，请同步调整环境配置。
                </p>
              )}

              <form onSubmit={handleChangePassword} className="kk-stack" style={{ gap: 14 }}>
                <div className="kk-grid-3">
                  <div className="kk-field">
                    <label className="kk-field-label">当前密码</label>
                    <input
                      type="password"
                      value={oldPassword}
                      onChange={(e) => setOldPassword(e.target.value)}
                      autoComplete="current-password"
                      placeholder={
                        defaultPassword ? '默认密码 kurakeep' : '请输入当前密码'
                      }
                    />
                  </div>
                  <div className="kk-field">
                    <label className="kk-field-label">新密码</label>
                    <input
                      type="password"
                      value={newPassword}
                      onChange={(e) => setNewPassword(e.target.value)}
                      autoComplete="new-password"
                      placeholder="至少 4 位字符"
                    />
                  </div>
                  <div className="kk-field">
                    <label className="kk-field-label">确认新密码</label>
                    <input
                      type="password"
                      value={confirmPassword}
                      onChange={(e) => setConfirmPassword(e.target.value)}
                      autoComplete="new-password"
                      placeholder="再次输入新密码"
                    />
                  </div>
                </div>

                <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
                  <Button
                    type="submit"
                    variant="primary"
                    loading={changingPwd}
                  >
                    <CheckCircle2 size={14} aria-hidden="true" />
                    更新登录密码
                  </Button>
                </div>
              </form>
            </section>
          </div>
        ) : null}

        {activeTab === 'appearance' ? (
          <AppearanceSettings controller={appearance} />
        ) : null}

        {activeTab === 'update' ? (
          <UpdateSettings
            versionInfo={versionInfo}
            updateCheck={updateCheck}
            liveUpdateState={liveUpdateState}
            checking={checkingUpdate}
            onCheck={onCheckUpdate}
            onRefreshVersion={onRefreshAll}
          />
        ) : null}
      </section>

      {config ? (
        <DirPickerDialog
          open={pickerTarget !== null}
          title={pickerTarget ? `选择 ${pickerTarget.label}` : '选择目录'}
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

function SettingsStickyBar({
  saving,
  onReset,
  onSave,
}: {
  saving: boolean;
  onReset: () => void;
  onSave: () => void;
}) {
  return (
    <div className="settings-sticky-bar">
      <span className="muted" style={{ fontSize: 12.5 }}>
        更改存储、刮削或风控参数后，请点击右侧「保存配置」使修改立即生效。
      </span>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <Button
          size="sm"
          variant="secondary"
          disabled={saving}
          onClick={onReset}
        >
          <RotateCcw size={14} aria-hidden="true" />
          重新读取
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          onClick={onSave}
        >
          <Save size={14} aria-hidden="true" />
          保存配置
        </Button>
      </div>
    </div>
  );
}

function NumberField({
  label,
  min = 1,
  value,
  onChange,
}: {
  label: string;
  min?: number;
  value: number;
  onChange: (next: number) => void;
}) {
  return (
    <div className="kk-field">
      <label className="kk-field-label">{label}</label>
      <input
        type="number"
        min={min}
        value={value}
        onChange={(e) => {
          const parsed = Number(e.target.value);
          onChange(Number.isFinite(parsed) ? Math.max(min, parsed) : min);
        }}
        className="tabular-nums"
      />
    </div>
  );
}
