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
  Plus,
  Save,
  Server,
  Shield,
  TestTube2,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Card,
  Skeleton,
  ToggleSwitch,
} from '../components/ui';
import { api } from '../lib/api';
import type {
  AppConfigPatch,
  BackendType,
  CoverMode,
  MetaTubeTestResponse,
  OnScrapeFailPolicy,
  PublicAppConfig,
  StorageTestResponse,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';

interface SettingsPageProps {
  versionInfo?: SystemVersionInfo | null;
  updateCheck?: UpdateCheckResponse | null;
  onOpenUpdate?: () => void;
  onConfigSaved?: () => void;
  onPasswordChanged?: () => void;
}

type RouteFieldKey =
  | 'mixed_inbox'
  | 'jav_inbox'
  | 'cn_inbox'
  | 'jav_library'
  | 'cn_library';

export function SettingsPage({
  versionInfo,
  updateCheck,
  onOpenUpdate,
  onConfigSaved,
  onPasswordChanged,
}: SettingsPageProps) {
  const toast = useToast();
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);

  // Secret inputs stay empty unless user explicitly enters a replacement value
  const [cd2TokenInput, setCd2TokenInput] = useState('');
  const [cookies115Input, setCookies115Input] = useState('');
  const [metatubeTokenInput, setMetatubeTokenInput] = useState('');
  const [aiApiKeyInput, setAiApiKeyInput] = useState('');
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');

  // Provider chip input
  const [newProviderInput, setNewProviderInput] = useState('');

  // Connection test states
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] = useState<StorageTestResponse | null>(null);
  const [testingMetaTube, setTestingMetaTube] = useState(false);
  const [metatubeResult, setMetatubeResult] = useState<MetaTubeTestResponse | null>(null);

  // Dir picker modal state
  const [pickerTarget, setPickerTarget] = useState<{
    key: RouteFieldKey;
    label: string;
  } | null>(null);

  // Password form state
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [changingPwd, setChangingPwd] = useState(false);

  const loadConfig = useCallback(async () => {
    setLoading(true);
    try {
      const cfg = await api.getConfig();
      setConfig(cfg);
      if (cfg.cover?.capture_percents?.length) {
        setCapturePercentsText(cfg.cover.capture_percents.join(', '));
      }
    } catch (err) {
      toast.error('加载系统配置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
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

  const handleSaveConfig = async (): Promise<boolean> => {
    if (!config) return false;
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
      onConfigSaved?.();
      toast.success('系统设置已保存');
      return true;
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
      return false;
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
      toast.error('测试存储连通失败', err instanceof Error ? err.message : undefined);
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
        toast.success('MetaTube 连通及实测刮削正常', res.scrape_message || res.message);
      } else if (res.ok && res.scrape_ok === false) {
        toast.warning('MetaTube 内网在线，但外网实测刮削失败', res.scrape_message);
      } else {
        toast.error('MetaTube 服务不可用', res.message);
      }
    } catch (err) {
      toast.error('探测 MetaTube 失败', err instanceof Error ? err.message : undefined);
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
      onPasswordChanged?.();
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
        provider_priority: config.metatube.provider_priority.filter((p) => p !== name),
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

  if (loading || !config) {
    return (
      <div className="space-y-5">
        <Skeleton className="h-48 w-full" />
        <Skeleton className="h-48 w-full" />
        <Skeleton className="h-48 w-full" />
      </div>
    );
  }

  const routeFields: Array<{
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

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            系统设置
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            配置存储后端凭据、收件箱/媒体库路由、MetaTube Sidecar、风控调度与访问密码
          </p>
        </div>

        <Button
          size="sm"
          variant="primary"
          loading={saving}
          onClick={() => void handleSaveConfig()}
        >
          <Save className="h-3.5 w-3.5" />
          保存全部配置
        </Button>
      </div>

      {/* 1. Storage Backend */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <HardDrive className="h-4 w-4 text-[var(--brand)]" />
            存储后端配置 (CD2 / 115)
          </span>
        }
        subtitle="密钥字段留空提交将保留当前已保存的凭据，不会覆盖"
        actions={
          <Button
            size="xs"
            variant="secondary"
            loading={testingStorage}
            onClick={() => void handleTestStorage()}
          >
            <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
            测试存储连通
          </Button>
        }
      >
        <div className="space-y-4">
          <div className="grid max-w-md grid-cols-2 gap-2">
            {(
              [
                ['cd2', 'CloudDrive2 (gRPC)'],
                ['115', '115 网盘直连'],
              ] as Array<[BackendType, string]>
            ).map(([val, label]) => (
              <button
                key={val}
                type="button"
                onClick={() => setConfig({ ...config, backend: val })}
                className={`rounded-lg border px-3 py-2 text-xs font-medium transition-colors ${
                  config.backend === val
                    ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                    : 'border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                }`}
              >
                {label}
              </button>
            ))}
          </div>

          {config.backend === 'cd2' ? (
            <div className="grid gap-4 md:grid-cols-2">
              <div>
                <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                  CloudDrive2 gRPC 地址
                </label>
                <input
                  type="text"
                  value={config.cd2_address}
                  onChange={(e) =>
                    setConfig({ ...config, cd2_address: e.target.value })
                  }
                  placeholder="127.0.0.1:19798 或 host.docker.internal:19798"
                  className="kk-input h-9 w-full px-3 font-mono text-xs"
                />
              </div>
              <div>
                <div className="mb-1 flex items-center justify-between">
                  <label className="text-xs font-medium text-[var(--text-secondary)]">
                    CD2 API Token
                  </label>
                  {config.cd2_token_set ? (
                    <Badge variant="ok">已配置 ({config.cd2_token_masked})</Badge>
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
                      ? '留空则保留当前 Token，输入即替换'
                      : '请输入 CloudDrive2 Bearer Token'
                  }
                  className="kk-input h-9 w-full px-3 font-mono text-xs"
                />
              </div>
            </div>
          ) : (
            <div>
              <div className="mb-1 flex items-center justify-between">
                <label className="text-xs font-medium text-[var(--text-secondary)]">
                  115 Cookies (UID / CID / SEID / KID)
                </label>
                {config.cookies_115_set ? (
                  <Badge variant="ok">已配置 ({config.cookies_115_masked})</Badge>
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
                    ? '留空则保留当前 Cookie，粘贴新值即覆盖'
                    : 'UID=...; CID=...; SEID=...; KID=...'
                }
                className="kk-input w-full p-2.5 font-mono text-xs"
              />
            </div>
          )}

          {storageResult ? (
            <div
              className={`rounded-lg border p-3 text-xs ${
                storageResult.ok
                  ? 'border-[var(--ok-soft-border)] bg-[var(--ok-soft)] text-[var(--ok)]'
                  : 'border-[var(--danger-soft-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
              }`}
            >
              <p className="font-semibold">
                {storageResult.ok ? '连通测试通过' : '连通测试失败'} ·{' '}
                {storageResult.message}
              </p>
              {storageResult.entries && storageResult.entries.length > 0 ? (
                <p className="mt-1 font-mono text-[11px] text-[var(--text-secondary)]">
                  根目录预览：{storageResult.entries.map((e) => e.name).join(' / ')}
                </p>
              ) : null}
            </div>
          ) : null}
        </div>
      </Card>

      {/* 2. Directory Routing */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <FolderOpen className="h-4 w-4 text-[var(--brand)]" />
            三目录路由配置
          </span>
        }
        subtitle="请先保存有效存储凭据，再点击「浏览」可视化选择网盘目录"
      >
        <div className="grid gap-4 md:grid-cols-2">
          {routeFields.map((field) => (
            <div key={field.key}>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                {field.label}
              </label>
              <div className="flex gap-1.5">
                <input
                  type="text"
                  value={config[field.key]}
                  onChange={(e) =>
                    setConfig({ ...config, [field.key]: e.target.value })
                  }
                  placeholder={field.placeholder}
                  className="kk-input h-9 min-w-0 flex-1 px-3 font-mono text-xs"
                />
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() =>
                    setPickerTarget({ key: field.key, label: field.label })
                  }
                >
                  <FolderOpen className="h-3.5 w-3.5" />
                  浏览
                </Button>
              </div>
              <p className="mt-1 text-[11px] text-[var(--text-muted)]">{field.hint}</p>
            </div>
          ))}
        </div>
      </Card>

      {/* 3. MetaTube Configuration */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <Server className="h-4 w-4 text-[var(--coral)]" />
            MetaTube 刮削服务配置
          </span>
        }
        actions={
          <Button
            size="xs"
            variant="secondary"
            loading={testingMetaTube}
            onClick={() => void handleTestMetaTube()}
          >
            <TestTube2 className="h-3.5 w-3.5 text-[var(--coral)]" />
            探测 MetaTube
          </Button>
        }
      >
        <div className="space-y-4">
          <ToggleSwitch
            checked={config.metatube.enabled}
            onChange={(v) =>
              setConfig({ ...config, metatube: { ...config.metatube, enabled: v } })
            }
            label="启用 MetaTube 元数据刮削"
            description="关闭后仅提取番号，不请求外部元数据服务"
          />

          <div className="grid gap-4 md:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                服务地址 (base_url)
              </label>
              <input
                type="text"
                value={config.metatube.base_url}
                onChange={(e) =>
                  setConfig({
                    ...config,
                    metatube: { ...config.metatube, base_url: e.target.value },
                  })
                }
                placeholder="http://metatube:8080"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <div className="mb-1 flex items-center justify-between">
                <label className="text-xs font-medium text-[var(--text-secondary)]">
                  API Token (可选)
                </label>
                {config.metatube.token_set ? (
                  <Badge variant="ok">已设置 ({config.metatube.token_masked})</Badge>
                ) : null}
              </div>
              <input
                type="password"
                value={metatubeTokenInput}
                onChange={(e) => setMetatubeTokenInput(e.target.value)}
                placeholder={
                  config.metatube.token_set
                    ? '留空则保留原 Token'
                    : '如未开启鉴权可留空'
                }
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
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
                className="kk-input h-9 w-full px-2.5 text-xs"
              >
                <option value="review">转入待确认队列 (推荐)</option>
                <option value="fallback_number">仅用番号兜底入库</option>
                <option value="skip">跳过保持原样</option>
              </select>
            </div>
          </div>

          <div className="grid gap-4 md:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                请求超时 (秒)
              </label>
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
                      timeout_sec: Number(e.target.value) || 20,
                    },
                  })
                }
                className="kk-input h-9 w-full px-3 tabular-nums text-xs"
              />
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                翻译目标语言
              </label>
              <input
                type="text"
                value={config.metatube.translate_target}
                onChange={(e) =>
                  setConfig({
                    ...config,
                    metatube: { ...config.metatube, translate_target: e.target.value },
                  })
                }
                placeholder="zh-CN"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div className="flex items-end pb-1">
              <ToggleSwitch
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

          {/* Provider Priority */}
          <div className="kk-card-subtle p-3.5">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold text-[var(--text-primary)]">
                数据源优先级排序 (provider_priority)
              </span>
              <div className="flex items-center gap-1.5">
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
                  className="kk-input h-7 w-36 px-2 font-mono text-xs"
                />
                <Button size="xs" variant="secondary" onClick={addProvider}>
                  <Plus className="h-3 w-3" />
                  添加
                </Button>
              </div>
            </div>
            <div className="flex flex-wrap gap-2">
              {config.metatube.provider_priority.map((p, idx) => (
                <div
                  key={p}
                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-2 py-1 text-xs"
                >
                  <span className="tabular-nums text-[11px] text-[var(--text-muted)]">
                    {idx + 1}.
                  </span>
                  <span className="font-mono font-medium text-[var(--text-primary)]">
                    {p}
                  </span>
                  <button
                    type="button"
                    disabled={idx === 0}
                    onClick={() => moveProvider(idx, -1)}
                    aria-label={`上移 ${p}`}
                    className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] disabled:opacity-30"
                  >
                    <ArrowUp className="h-3 w-3" />
                  </button>
                  <button
                    type="button"
                    disabled={idx === config.metatube.provider_priority.length - 1}
                    onClick={() => moveProvider(idx, 1)}
                    aria-label={`下移 ${p}`}
                    className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] disabled:opacity-30"
                  >
                    <ArrowDown className="h-3 w-3" />
                  </button>
                  <button
                    type="button"
                    onClick={() => removeProvider(p)}
                    aria-label={`移除 ${p}`}
                    className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--danger)]"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </div>
              ))}
            </div>
          </div>

          {metatubeResult ? (
            <div
              className={`space-y-1.5 rounded-lg border p-3 text-xs ${
                !metatubeResult.ok
                  ? 'border-[var(--danger-soft-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
                  : metatubeResult.scrape_ok === false
                    ? 'border-[var(--warn-soft-border)] bg-[var(--warn-soft)] text-[var(--warn)]'
                    : 'border-[var(--ok-soft-border)] bg-[var(--ok-soft)] text-[var(--ok)]'
              }`}
            >
              <p className="font-semibold">
                {!metatubeResult.ok
                  ? 'MetaTube 探测失败'
                  : metatubeResult.scrape_ok === false
                    ? 'MetaTube 内网在线 · 外网实测刮削超时/失败'
                    : 'MetaTube 服务与实测刮削正常'}{' '}
                · {metatubeResult.message}
              </p>
              {metatubeResult.scrape_message ? (
                <p className="break-words text-[11px] text-[var(--text-primary)]">
                  {metatubeResult.scrape_message}
                </p>
              ) : null}
              {metatubeResult.movie_providers ? (
                <p className="font-mono text-[11px] text-[var(--text-secondary)]">
                  可用影片数据源：
                  {Array.isArray(metatubeResult.movie_providers)
                    ? metatubeResult.movie_providers.join(', ')
                    : Object.keys(metatubeResult.movie_providers).join(', ')}
                </p>
              ) : null}
            </div>
          ) : null}

          <p className="text-[11px] text-[var(--text-muted)]">
            提示：国内网络部署时，若「探测 MetaTube」显示内网在线但实测刮削超时，请在{' '}
            <code className="font-mono">docker-compose.yml</code> 为{' '}
            <code className="font-mono">metatube</code> 服务配置{' '}
            <code className="font-mono">HTTP_PROXY</code> /{' '}
            <code className="font-mono">HTTPS_PROXY</code> 与{' '}
            <code className="font-mono">REQUEST_TIMEOUT=15s</code> 后重启容器。
          </p>
        </div>
      </Card>

      {/* 3.5 CN Cover Generation */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <ImageIcon className="h-4 w-4 text-[var(--brand)]" />
            国产资源封面自动生成
          </span>
        }
        subtitle="优先复用资源包内非广告图片，无可用图时通过 ffmpeg 远程分段抽帧生成 2:3 poster.jpg 与 16:9 fanart.jpg"
        actions={
          <Badge variant={versionInfo?.ffmpeg_available ? 'ok' : 'warn'}>
            {versionInfo?.ffmpeg_available ? 'ffmpeg 已就绪' : 'ffmpeg 未就绪'}
          </Badge>
        }
      >
        <div className="space-y-4">
          <ToggleSwitch
            checked={config.cover.enabled}
            onChange={(v) =>
              setConfig({ ...config, cover: { ...config.cover, enabled: v } })
            }
            label="启用国产资源自动封面生成"
            description="关闭后仅清洗目录与文件名，不提取或抽取封面图"
          />

          <div>
            <label className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]">
              封面输出保存位置 (cover.mode)
            </label>
            <div className="grid gap-2 md:grid-cols-3">
              {(
                [
                  ['local_strm', '本地 STRM 目录（推荐）', '零网盘写操作与风控，秒级写入挂载目录'],
                  ['cloud', '回传 115 / CD2 网盘目录', '封面与视频同目录存放，重装 Emby 不丢'],
                  ['both', '本地 STRM + 网盘双写', '两处同步落盘，兼顾安全与网盘完整度'],
                ] as Array<[CoverMode, string, string]>
              ).map(([val, title, desc]) => (
                <button
                  key={val}
                  type="button"
                  onClick={() =>
                    setConfig({ ...config, cover: { ...config.cover, mode: val } })
                  }
                  className={`rounded-lg border p-3 text-left transition-colors ${
                    config.cover.mode === val
                      ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                      : 'border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                  }`}
                >
                  <div className="text-xs font-semibold">{title}</div>
                  <div className="mt-0.5 text-[11px] opacity-80">{desc}</div>
                </button>
              ))}
            </div>
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                本地 STRM 国产媒体根目录 (local_strm_root)
              </label>
              <input
                type="text"
                value={config.cover.local_strm_root}
                onChange={(e) =>
                  setConfig({
                    ...config,
                    cover: { ...config.cover, local_strm_root: e.target.value },
                  })
                }
                placeholder="/strm_cn（需在 Compose 挂载宿主机 CMS 国产 STRM 目录）"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
              <p className="mt-1 text-[11px] text-[var(--text-muted)]">
                留空且模式为 local_strm 时仅保存在 WebUI 本地缓存用于预览
              </p>
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                ffmpeg 抽帧位置百分比 (1~95，逗号分隔)
              </label>
              <input
                type="text"
                value={capturePercentsText}
                onChange={(e) => setCapturePercentsText(e.target.value)}
                placeholder="15, 30, 50"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
              <p className="mt-1 text-[11px] text-[var(--text-muted)]">
                程序按顺序分段抓单帧（仅耗几 MB 流量），自动剔除黑屏并评分择优
              </p>
            </div>
          </div>

          <div className="grid gap-4 md:grid-cols-3">
            <ToggleSwitch
              checked={config.cover.prefer_bundled_image}
              onChange={(v) =>
                setConfig({
                  ...config,
                  cover: { ...config.cover, prefer_bundled_image: v },
                })
              }
              label="优先复用包内自带图片"
              description="自动剔除二维码、推广横幅与小于 300px 杂图"
            />
            <ToggleSwitch
              checked={config.cover.capture_enabled}
              onChange={(v) =>
                setConfig({
                  ...config,
                  cover: { ...config.cover, capture_enabled: v },
                })
              }
              label="无可用图时启用远程抽帧"
              description="通过 HTTP Range 按百分比抽取视频关键帧"
            />
            <ToggleSwitch
              checked={config.cover.generate_fanart}
              onChange={(v) =>
                setConfig({
                  ...config,
                  cover: { ...config.cover, generate_fanart: v },
                })
              }
              label="同时生成 16:9 fanart.jpg"
              description="除 2:3 竖版 poster.jpg 外额外输出背景大图"
            />
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                CD2 HTTP 访问地址覆盖 (可选，cd2_http_base_url)
              </label>
              <input
                type="text"
                value={config.cover.cd2_http_base_url}
                onChange={(e) =>
                  setConfig({
                    ...config,
                    cover: { ...config.cover, cd2_http_base_url: e.target.value },
                  })
                }
                placeholder="留空则默认使用 http(s)://<cd2_address>"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                本地 FUSE 挂载根目录覆盖 (可选，local_mount_prefix)
              </label>
              <input
                type="text"
                value={config.cover.local_mount_prefix}
                onChange={(e) =>
                  setConfig({
                    ...config,
                    cover: { ...config.cover, local_mount_prefix: e.target.value },
                  })
                }
                placeholder="例如 /CloudNAS（存在对应文件时免 HTTP 直链零流量抽帧）"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>
          </div>
        </div>
      </Card>

      {/* 4. Risk Control & Scheduler */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <Shield className="h-4 w-4 text-[var(--brand)]" />
            风控限速与定时调度
          </span>
        }
      >
        <div className="space-y-4">
          <div className="grid gap-4 md:grid-cols-2">
            <ToggleSwitch
              checked={config.engine.dry_run}
              onChange={(v) =>
                setConfig({ ...config, engine: { ...config.engine, dry_run: v } })
              }
              label="默认以干跑 (Dry-Run) 模式运行"
              description="开启后定时调度或默认点击均仅预演日志，不改动网盘文件"
            />
            <ToggleSwitch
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

          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <NumberField
              label="轮询间隔 (秒)"
              value={config.engine.poll_seconds}
              onChange={(v) =>
                setConfig({ ...config, engine: { ...config.engine, poll_seconds: v } })
              }
            />
            <NumberField
              label="文件静置时间 (分钟)"
              value={config.engine.settle_minutes}
              onChange={(v) =>
                setConfig({ ...config, engine: { ...config.engine, settle_minutes: v } })
              }
            />
            <NumberField
              label="最小主视频体积 (MB)"
              value={config.engine.min_video_mb}
              onChange={(v) =>
                setConfig({ ...config, engine: { ...config.engine, min_video_mb: v } })
              }
            />
            <NumberField
              label="单轮最多处理条目"
              value={config.engine.max_items_per_run}
              onChange={(v) =>
                setConfig({
                  ...config,
                  engine: { ...config.engine, max_items_per_run: v },
                })
              }
            />
            <NumberField
              label="单轮写操作风控上限"
              value={config.engine.max_ops_per_run}
              onChange={(v) =>
                setConfig({
                  ...config,
                  engine: { ...config.engine, max_ops_per_run: v },
                })
              }
            />
            <NumberField
              label="操作随机延时最小 (秒)"
              value={config.engine.op_delay_min_sec}
              onChange={(v) =>
                setConfig({
                  ...config,
                  engine: { ...config.engine, op_delay_min_sec: v },
                })
              }
            />
            <NumberField
              label="操作随机延时最大 (秒)"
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
      </Card>

      {/* 5. AI Advisor */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <Bot className="h-4 w-4 text-[var(--info)]" />
            AI 顾问配置 (OpenAI 兼容接口)
          </span>
        }
      >
        <div className="space-y-4">
          <div className="grid gap-4 md:grid-cols-2">
            <ToggleSwitch
              checked={config.ai.enabled}
              onChange={(v) =>
                setConfig({ ...config, ai: { ...config.ai, enabled: v } })
              }
              label="启用 AI 辅助清洗与主视频判定"
              description="仅在规则无法确定主视频或国产标题存在歧义时兜底调用"
            />
            <ToggleSwitch
              checked={config.ai.assist_jav_number}
              onChange={(v) =>
                setConfig({
                  ...config,
                  ai: { ...config.ai, assist_jav_number: v },
                })
              }
              label="允许 AI 辅助疑难番号猜测"
              description="正则未命中时请求 AI 提取可能番号（建议配合待确认队列使用）"
            />
          </div>

          <div className="grid gap-4 md:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                API Base URL
              </label>
              <input
                type="text"
                value={config.ai.base_url}
                onChange={(e) =>
                  setConfig({ ...config, ai: { ...config.ai, base_url: e.target.value } })
                }
                placeholder="https://api.openai.com/v1"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <div className="mb-1 flex items-center justify-between">
                <label className="text-xs font-medium text-[var(--text-secondary)]">
                  API Key
                </label>
                {config.ai.api_key_set ? (
                  <Badge variant="ok">已设置 ({config.ai.api_key_masked})</Badge>
                ) : null}
              </div>
              <input
                type="password"
                value={aiApiKeyInput}
                onChange={(e) => setAiApiKeyInput(e.target.value)}
                placeholder={
                  config.ai.api_key_set ? '留空则保留当前 API Key' : 'sk-...'
                }
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                模型名称 (model)
              </label>
              <input
                type="text"
                value={config.ai.model}
                onChange={(e) =>
                  setConfig({ ...config, ai: { ...config.ai, model: e.target.value } })
                }
                placeholder="gpt-4o-mini / deepseek-chat"
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>
          </div>
        </div>
      </Card>

      {/* 6. Change Password */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-[var(--warn)]" />
            控制台安全密码
          </span>
        }
      >
        <form onSubmit={handleChangePassword} className="grid gap-4 md:grid-cols-4">
          <div>
            <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
              当前密码
            </label>
            <input
              type="password"
              value={oldPassword}
              onChange={(e) => setOldPassword(e.target.value)}
              autoComplete="current-password"
              placeholder="默认密码 kurakeep"
              className="kk-input h-9 w-full px-3 text-sm"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
              新密码
            </label>
            <input
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="至少 4 位"
              className="kk-input h-9 w-full px-3 text-sm"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
              确认新密码
            </label>
            <input
              type="password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="再次输入新密码"
              className="kk-input h-9 w-full px-3 text-sm"
            />
          </div>
          <div className="flex items-end">
            <Button
              type="submit"
              variant="secondary"
              loading={changingPwd}
              className="w-full"
            >
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--ok)]" />
              更新登录密码
            </Button>
          </div>
        </form>
      </Card>

      {/* 7. Version & Self-Update */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <ArrowUpCircle className="h-4 w-4 text-[var(--brand)]" />
            系统版本与在线更新
          </span>
        }
        subtitle="支持从 GitHub 检查最新版本，挂载 /var/run/docker.sock 后可在面板一键拉取镜像并平滑切换"
        actions={
          <Button size="sm" variant="primary" onClick={onOpenUpdate}>
            <ArrowUpCircle className="h-3.5 w-3.5" />
            {updateCheck?.update_available ? '查看新版本并更新' : '检查更新 / 升级'}
          </Button>
        }
      >
        <div className="flex flex-wrap items-center justify-between gap-3 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="brand">
              版本 {versionInfo?.current.version || 'dev'}
            </Badge>
            <Badge variant="neutral" className="font-mono">
              Commit {versionInfo?.current.short_commit || 'none'}
            </Badge>
            <Badge variant={versionInfo?.can_self_update ? 'ok' : 'warn'}>
              {versionInfo?.can_self_update
                ? 'Docker Socket 自动更新可用'
                : '仅命令行手动更新模式'}
            </Badge>
          </div>
          <span className="tabular-nums text-[var(--text-muted)]">
            构建时间：{versionInfo?.current.build_time || 'unknown'}
          </span>
        </div>
      </Card>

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
    </div>
  );
}

function NumberField({
  label,
  value,
  onChange,
}: {
  label: string;
  value: number;
  onChange: (next: number) => void;
}) {
  return (
    <div>
      <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
        {label}
      </label>
      <input
        type="number"
        min={1}
        value={value}
        onChange={(e) => onChange(Math.max(1, Number(e.target.value) || 1))}
        className="kk-input h-9 w-full px-3 tabular-nums text-sm"
      />
    </div>
  );
}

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
