import { useEffect, useRef, useState } from 'react';
import {
  Activity,
  CheckCircle2,
  Cloud,
  FolderOpen,
  Globe,
  HardDrive,
  MinusCircle,
  QrCode,
  TestTube2,
  type LucideIcon,
} from 'lucide-react';
import { LocalDirPickerDialog } from '../../components/LocalDirPickerDialog';
import { useToast } from '../../components/Toast';
import { Badge, Button, InlineRow, Panel, StatusDot } from '../../components/ui';
import { api } from '../../lib/api';
import { DEFAULT_CATEGORIES, cloneCategories } from '../../lib/categories';
import { useDiagnostics } from '../../lib/diagnostics';
import { formatShortTime } from '../../lib/format';
import type {
  BackendType,
  CategoryConfig,
  PublicAppConfig,
  StorageTestResponse,
} from '../../types/api';
import { CategorySection, type PickDirHandler } from './CategorySection';
import { P115QRLoginModal } from './P115QRLoginModal';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Field,
  SecretStatusExtra,
  TextArea,
  TextInput,
} from './fields';

export type { PickDirHandler };

export type RouteFieldKey =
  | 'mixed_inbox'
  | 'jav_inbox'
  | 'cn_inbox'
  | 'jav_library'
  | 'cn_library';

interface DriverMeta {
  value: BackendType;
  label: string;
  subtitle: string;
  summary: string;
  Icon: LucideIcon;
  capabilities: {
    browse: { supported: boolean; note: string };
    offline: { supported: boolean; note: string };
    direct302: { supported: boolean; note: string };
    hardlink: { supported: boolean; note: string };
  };
}

const DRIVER_META: Record<BackendType, DriverMeta> = {
  cd2: {
    value: 'cd2',
    label: 'CloudDrive2',
    subtitle: '多云盘统一挂载 · 支持离线与直链',
    summary: '通过 gRPC 连接 CloudDrive2，统一管理多网盘目录并支持云端移动、离线下载与 302 直链。',
    Icon: Cloud,
    capabilities: {
      browse: { supported: true, note: '全盘目录树' },
      offline: { supported: true, note: '离线下载' },
      direct302: { supported: true, note: '302 直链播放' },
      hardlink: { supported: false, note: '仅本地支持' },
    },
  },
  '115': {
    value: '115',
    label: '115 网盘',
    subtitle: '直连官方接口 · 支持扫码登录',
    summary: '无需额外挂载中间件，直接调用 115 接口进行目录整理、离线推送与 302 直链播放。',
    Icon: Globe,
    capabilities: {
      browse: { supported: true, note: '网盘目录树' },
      offline: { supported: true, note: '115 云下载' },
      direct302: { supported: true, note: 'PickCode 直链' },
      hardlink: { supported: false, note: '仅本地支持' },
    },
  },
  local: {
    value: 'local',
    label: '本地存储',
    subtitle: '直读本机挂载 · 支持硬链与软链',
    summary: '直接读写宿主机或容器挂载目录，适合本地 NAS 与 PT 保种硬链接整理场景。',
    Icon: HardDrive,
    capabilities: {
      browse: { supported: true, note: '本地目录' },
      offline: { supported: false, note: '云盘专属' },
      direct302: { supported: false, note: '本地直读' },
      hardlink: { supported: true, note: '硬链 / 软链' },
    },
  },
};

const DRIVER_LIST: readonly DriverMeta[] = [
  DRIVER_META.cd2,
  DRIVER_META['115'],
  DRIVER_META.local,
];

const CAPABILITY_ROWS = [
  { key: 'browse', label: '云盘浏览' },
  { key: 'offline', label: '离线下载' },
  { key: 'direct302', label: '302 直链' },
  { key: 'hardlink', label: '本地硬链' },
] as const;

export function resolveFallbackCategories(cfg: PublicAppConfig): CategoryConfig[] {
  if (Array.isArray(cfg.categories) && cfg.categories.length > 0) {
    return cfg.categories;
  }
  return cloneCategories(DEFAULT_CATEGORIES).map((cat) => {
    if (cat.id === 'jav') {
      return { ...cat, inbox_dir: cfg.jav_inbox, library_dir: cfg.jav_library };
    }
    if (cat.id === 'cn') {
      return { ...cat, inbox_dir: cfg.cn_inbox, library_dir: cfg.cn_library };
    }
    return cat;
  });
}

export function applyCategoriesSync(
  cfg: PublicAppConfig,
  nextCategories: CategoryConfig[],
): PublicAppConfig {
  const javCat = nextCategories.find((c) => c.id === 'jav');
  const cnCat = nextCategories.find((c) => c.id === 'cn');
  return {
    ...cfg,
    categories: nextCategories,
    jav_inbox: javCat ? javCat.inbox_dir : '',
    jav_library: javCat ? javCat.library_dir : '',
    cn_inbox: cnCat ? cnCat.inbox_dir : '',
    cn_library: cnCat ? cnCat.library_dir : '',
  };
}

export function hasDriveAccess(config: PublicAppConfig): boolean {
  if (config.backend === '115') {
    return config.cookies_115_set;
  }
  if (config.backend === 'local') {
    return Boolean(config.local_root?.trim());
  }
  return Boolean(config.cd2_address.trim() && config.cd2_token_set);
}

export function hasOrganizingFolders(config: PublicAppConfig): boolean {
  const sharedInbox = config.mixed_inbox.trim() || config.article?.inbox.trim();
  return resolveFallbackCategories(config).some(
    (cat) =>
      cat.enabled &&
      cat.library_dir.trim() &&
      (cat.inbox_dir.trim() || sharedInbox),
  );
}

export interface StorageSectionProps {
  config: PublicAppConfig;
  baselineBackend?: BackendType;
  cd2TokenInput: string;
  cookies115Input: string;
  onChange: (next: PublicAppConfig) => void;
  onCd2TokenChange: (val: string) => void;
  onCookies115Change: (val: string) => void;
  onP115QRSuccess?: (switchedBackend: boolean) => Promise<void> | void;
  onPickDir?: PickDirHandler;
  onArticle?: () => void;
  onOpenRoutes?: () => void;
}

export function StorageSection({
  config,
  baselineBackend,
  cd2TokenInput,
  cookies115Input,
  onChange,
  onCd2TokenChange,
  onCookies115Change,
  onP115QRSuccess,
}: StorageSectionProps) {
  const toast = useToast();
  const { diagnostics } = useDiagnostics();
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] =
    useState<StorageTestResponse | null>(null);
  const [qrModalOpen, setQrModalOpen] = useState(false);
  const [localPickerOpen, setLocalPickerOpen] = useState(false);
  const testSequence = useRef(0);

  useEffect(() => {
    testSequence.current += 1;
    setTestingStorage(false);
    setStorageResult(null);
  }, [
    config.backend,
    config.cd2_address,
    config.local_root,
    cd2TokenInput,
    cookies115Input,
  ]);

  const handleTestStorage = async () => {
    const request = ++testSequence.current;
    setTestingStorage(true);
    setStorageResult(null);
    try {
      const override: Partial<{
        backend: BackendType;
        cd2_address: string;
        cd2_token: string;
        cookies_115: string;
        local_root: string;
      }> = {
        backend: config.backend,
        cd2_address: config.cd2_address.trim(),
        local_root: config.local_root?.trim() ?? '',
      };
      if (cd2TokenInput.trim()) {
        override.cd2_token = cd2TokenInput.trim();
      }
      if (cookies115Input.trim()) {
        override.cookies_115 = cookies115Input.trim();
      }
      const res = await api.testStorage(override);
      if (request === testSequence.current) setStorageResult(res);
    } catch (err) {
      if (request !== testSequence.current) return;
      toast.error(
        '连接失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (request === testSequence.current) setTestingStorage(false);
    }
  };

  const activeDriver = DRIVER_META[config.backend] ?? DRIVER_META.cd2;
  const cachedStorage = diagnostics?.storage;
  const cachedMatchesBackend =
    Boolean(cachedStorage) &&
    (cachedStorage?.backend || '').trim().toLowerCase() === config.backend &&
    (baselineBackend ?? config.backend) === config.backend;

  const diagStatus: {
    tone: 'ok' | 'danger' | 'warn' | 'neutral';
    badgeVariant: 'ok' | 'danger' | 'warn' | 'neutral';
    label: string;
    detail: string;
    latencyMs?: number;
    checkedAt?: number;
  } = testingStorage
    ? {
        tone: 'warn',
        badgeVariant: 'warn',
        label: '正在检测…',
        detail: `正在向 ${activeDriver.label} 发起连通性探测…`,
      }
    : storageResult
      ? {
          tone: storageResult.ok ? 'ok' : 'danger',
          badgeVariant: storageResult.ok ? 'ok' : 'danger',
          label: storageResult.ok ? '连接正常' : '连接失败',
          detail:
            storageResult.message ||
            (storageResult.ok ? '已成功读取存储根目录' : '无法建立连接，请检查凭据或地址'),
        }
      : cachedMatchesBackend && cachedStorage
        ? {
            tone: cachedStorage.ok ? 'ok' : 'danger',
            badgeVariant: cachedStorage.ok ? 'ok' : 'danger',
            label: cachedStorage.ok ? '已连通' : '连接异常',
            detail:
              cachedStorage.message ||
              (cachedStorage.ok ? '最近一次体检连通正常' : '最近一次体检异常'),
            latencyMs: cachedStorage.latency_ms,
            checkedAt: diagnostics?.checked_at,
          }
        : hasDriveAccess(config)
          ? {
              tone: 'neutral',
              badgeVariant: 'neutral',
              label: '待测试',
              detail: '凭据已填写，点击左侧「测试连接」验证当前配置是否可用。',
            }
          : {
              tone: 'warn',
              badgeVariant: 'warn',
              label: '未完成配置',
              detail: '请填写完整的连接地址与访问凭据后测试连接。',
            };

  return (
    <>
      <div className="storage-bento-grid" data-testid="storage-bento">
        <Panel className="crystal-lens">
          <Block
            title="存储驱动与连接"
            actions={
              <Button
                size="sm"
                variant="secondary"
                loading={testingStorage}
                onClick={() => void handleTestStorage()}
              >
                <TestTube2 size={14} aria-hidden="true" />
                测试连接
              </Button>
            }
          >
            <div
              className="storage-driver-grid"
              role="radiogroup"
              aria-label="存储类型"
            >
              {DRIVER_LIST.map((driver) => {
                const DriverIcon = driver.Icon;
                const selected = config.backend === driver.value;
                return (
                  <button
                    key={driver.value}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    className={`storage-driver-card${selected ? ' is-active' : ''}`}
                    data-testid={`storage-driver-${driver.value}`}
                    onClick={() => onChange({ ...config, backend: driver.value })}
                  >
                    <span className="storage-driver-icon" aria-hidden="true">
                      <DriverIcon size={17} />
                    </span>
                    <span className="storage-driver-copy">
                      <span className="storage-driver-name">{driver.label}</span>
                      <span className="storage-driver-sub">{driver.subtitle}</span>
                    </span>
                  </button>
                );
              })}
            </div>

            <div className="field-grid">
              {config.backend === 'cd2' ? (
                <>
                  <Field label="服务器地址" htmlFor="cfg-cd2-addr">
                    <TextInput
                      id="cfg-cd2-addr"
                      type="text"
                      mono
                      value={config.cd2_address}
                      onChange={(e) =>
                        onChange({ ...config, cd2_address: e.target.value })
                      }
                      placeholder="127.0.0.1:19798"
                    />
                  </Field>

                  <Field
                    label="访问令牌（Token）"
                    htmlFor="cfg-cd2-token"
                    extra={
                      <SecretStatusExtra
                        isSet={config.cd2_token_set}
                        masked={config.cd2_token_masked}
                        inputValue={cd2TokenInput}
                        showUnset
                        onStageClear={() =>
                          onCd2TokenChange(CLEAR_SECRET_SENTINEL)
                        }
                        onUndoClear={() => onCd2TokenChange('')}
                      />
                    }
                  >
                    <TextInput
                      id="cfg-cd2-token"
                      type="password"
                      mono
                      value={
                        cd2TokenInput === CLEAR_SECRET_SENTINEL
                          ? ''
                          : cd2TokenInput
                      }
                      onChange={(e) => onCd2TokenChange(e.target.value)}
                      placeholder={
                        cd2TokenInput === CLEAR_SECRET_SENTINEL
                          ? '保存后清空令牌，输入新值可替换'
                          : config.cd2_token_set
                            ? '留空保持不变'
                            : '粘贴 CloudDrive2 令牌'
                      }
                    />
                  </Field>
                </>
              ) : config.backend === 'local' ? (
                <div className="field-span-2">
                  <Field
                    label="本地存储根目录（local_root）"
                    htmlFor="cfg-local-root"
                    hint="直接读写本机挂载目录，支持硬链接与软链接整理模式。"
                  >
                    <InlineRow gap="2" className="u-w-full">
                      <TextInput
                        id="cfg-local-root"
                        type="text"
                        mono
                        className="u-flex-1"
                        value={config.local_root ?? ''}
                        onChange={(e) =>
                          onChange({ ...config, local_root: e.target.value })
                        }
                        placeholder="/media 或 D:\Media"
                      />
                      <Button
                        size="sm"
                        data-testid="pick-local-root-btn"
                        onClick={() => setLocalPickerOpen(true)}
                      >
                        <FolderOpen size={14} aria-hidden="true" />
                        选择目录
                      </Button>
                    </InlineRow>
                  </Field>
                </div>
              ) : (
                <div className="field-span-2">
                  <Field
                    label="115 登录信息（Cookie）"
                    htmlFor="cfg-115-cookies"
                    extra={
                      <SecretStatusExtra
                        isSet={config.cookies_115_set}
                        masked={config.cookies_115_masked}
                        inputValue={cookies115Input}
                        showUnset
                        onStageClear={() =>
                          onCookies115Change(CLEAR_SECRET_SENTINEL)
                        }
                        onUndoClear={() => onCookies115Change('')}
                      />
                    }
                  >
                    <InlineRow gap="2" align="start" wrap className="u-w-full">
                      <TextArea
                        id="cfg-115-cookies"
                        rows={3}
                        mono
                        className="u-flex-wrap-item"
                        value={
                          cookies115Input === CLEAR_SECRET_SENTINEL
                            ? ''
                            : cookies115Input
                        }
                        onChange={(e) => onCookies115Change(e.target.value)}
                        placeholder={
                          cookies115Input === CLEAR_SECRET_SENTINEL
                            ? '保存后清空 Cookie，输入新值可替换'
                            : config.cookies_115_set
                              ? '留空保持不变'
                              : 'UID=...; CID=...; SEID=...; KID=...'
                        }
                      />
                      <Button
                        size="sm"
                        data-testid="p115-qr-login-btn"
                        onClick={() => {
                          if (cookies115Input === CLEAR_SECRET_SENTINEL) {
                            onCookies115Change('');
                          }
                          setQrModalOpen(true);
                        }}
                      >
                        <QrCode size={14} aria-hidden="true" />
                        扫码登录获取 Cookie
                      </Button>
                    </InlineRow>
                  </Field>
                </div>
              )}
            </div>
          </Block>
        </Panel>

        <Panel className="crystal-lens storage-diag-panel">
          <Block
            title="实时连接诊断与驱动能力"
            actions={
              <Badge variant={diagStatus.badgeVariant}>{diagStatus.label}</Badge>
            }
          >
            <div className="storage-diag-card" data-tone={diagStatus.tone}>
              <div className="storage-diag-head">
                <span className="storage-diag-driver">
                  <StatusDot tone={diagStatus.tone} live={testingStorage} />
                  <span>{activeDriver.label}</span>
                </span>
                {typeof diagStatus.latencyMs === 'number' &&
                diagStatus.latencyMs > 0 ? (
                  <span className="mono t-meta tnum">
                    <Activity
                      size={12}
                      style={{
                        display: 'inline',
                        verticalAlign: '-2px',
                        marginRight: '0.25rem',
                      }}
                      aria-hidden="true"
                    />
                    {diagStatus.latencyMs} ms
                  </span>
                ) : null}
              </div>
              <p className="storage-diag-msg">{diagStatus.detail}</p>
              {diagStatus.checkedAt ? (
                <span className="t-meta mono">
                  体检缓存 · {formatShortTime(diagStatus.checkedAt)}
                </span>
              ) : null}
            </div>

            {storageResult?.entries && storageResult.entries.length > 0 ? (
              <div className="storage-roots-box">
                <span className="t-label">可访问根目录</span>
                <div className="storage-root-chips">
                  {storageResult.entries.slice(0, 12).map((entry, idx) => (
                    <span
                      key={entry.id || `${entry.name}-${idx}`}
                      className="storage-root-chip mono"
                    >
                      {entry.name}
                    </span>
                  ))}
                  {storageResult.entries.length > 12 ? (
                    <span className="storage-root-chip t-meta">
                      +{storageResult.entries.length - 12} 项
                    </span>
                  ) : null}
                </div>
              </div>
            ) : (
              <p className="t-meta storage-driver-summary">
                {activeDriver.summary}
              </p>
            )}

            <div className="storage-cap-grid" aria-label="驱动能力矩阵">
              {CAPABILITY_ROWS.map((cap) => {
                const info = activeDriver.capabilities[cap.key];
                return (
                  <div
                    key={cap.key}
                    className={`storage-cap-item${
                      info.supported ? ' is-supported' : ' is-unsupported'
                    }`}
                  >
                    <span className="storage-cap-icon" aria-hidden="true">
                      {info.supported ? (
                        <CheckCircle2 size={14} />
                      ) : (
                        <MinusCircle size={14} />
                      )}
                    </span>
                    <span className="storage-cap-copy">
                      <span className="storage-cap-label">{cap.label}</span>
                      <span className="storage-cap-note">{info.note}</span>
                    </span>
                  </div>
                );
              })}
            </div>
          </Block>
        </Panel>
      </div>

      <P115QRLoginModal
        open={qrModalOpen}
        currentBackend={baselineBackend ?? config.backend}
        onClose={() => setQrModalOpen(false)}
        onConfirmed={async (switchedBackend) => {
          onCookies115Change('');
          await onP115QRSuccess?.(switchedBackend);
          setQrModalOpen(false);
        }}
      />

      <LocalDirPickerDialog
        open={localPickerOpen}
        title="选择本地存储根目录"
        initialPath={config.local_root ?? ''}
        onClose={() => setLocalPickerOpen(false)}
        onSelect={(p) => onChange({ ...config, local_root: p })}
      />
    </>
  );
}

export function OrganizingFolders({
  config,
  onChange,
  onPickDir,
}: Pick<StorageSectionProps, 'config' | 'onChange'> & {
  onPickDir: PickDirHandler;
  onArticle?: () => void;
}) {
  const categories = resolveFallbackCategories(config);
  return (
    <>
      <Block>
        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="混合收件箱"
              htmlFor="cfg-route-mixed_inbox"
              hint="多类型资源共用同一入口时填写；若仅使用 Article 联动或各分类独立收件箱，可留空。"
            >
              <InlineRow gap="2">
                <TextInput
                  id="cfg-route-mixed_inbox"
                  type="text"
                  mono
                  value={config.mixed_inbox}
                  onChange={(e) =>
                    onChange({ ...config, mixed_inbox: e.target.value })
                  }
                  placeholder="/downloads/mixed"
                />
                <Button
                  size="sm"
                  aria-label="选择收件箱"
                  onClick={() =>
                    onPickDir('mixed_inbox', '混合收件箱', {
                      initialRef: config.mixed_inbox,
                      onSelected: (ref) =>
                        onChange({ ...config, mixed_inbox: ref }),
                    })
                  }
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  选择目录
                </Button>
              </InlineRow>
            </Field>
          </div>
        </div>
      </Block>

      <CategorySection
        categories={categories}
        onChange={(nextCats) => onChange(applyCategoriesSync(config, nextCats))}
        onPickDir={onPickDir}
      />
    </>
  );
}
