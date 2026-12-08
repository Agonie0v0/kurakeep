import { useState } from 'react';
import { FolderOpen, FolderTree, HardDrive, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, SettingGroup } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  BackendType,
  NavPage,
  PublicAppConfig,
  StorageTestResponse,
  SystemStatus,
} from '../../types/api';

export type RouteFieldKey =
  | 'mixed_inbox'
  | 'jav_inbox'
  | 'cn_inbox'
  | 'jav_library'
  | 'cn_library';

const ROUTE_FIELDS: ReadonlyArray<{
  key: RouteFieldKey;
  label: string;
  placeholder: string;
}> = [
  { key: 'mixed_inbox', label: '混合收件箱', placeholder: '/downloads/mixed' },
  { key: 'jav_inbox', label: '日区收件箱', placeholder: '/downloads/jav' },
  { key: 'cn_inbox', label: '国产收件箱', placeholder: '/downloads/cn' },
  { key: 'jav_library', label: '日区媒体库', placeholder: '/media/jav' },
  { key: 'cn_library', label: '国产媒体库', placeholder: '/media/cn' },
];

export interface StorageSectionProps {
  config: PublicAppConfig;
  status: SystemStatus | null;
  cd2TokenInput: string;
  cookies115Input: string;
  onChange: (next: PublicAppConfig) => void;
  onCd2TokenChange: (val: string) => void;
  onCookies115Change: (val: string) => void;
  onPickDir: (key: RouteFieldKey, label: string) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function StorageSection({
  config,
  status,
  cd2TokenInput,
  cookies115Input,
  onChange,
  onCd2TokenChange,
  onCookies115Change,
  onPickDir,
  onNavigate,
}: StorageSectionProps) {
  const toast = useToast();
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] =
    useState<StorageTestResponse | null>(null);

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

  return (
    <div className="settings-form">
      <SettingGroup
        title="存储后端"
        icon={<HardDrive size={15} />}
        tone="brand"
        actions={
          <>
            {status?.configured && onNavigate ? (
              <Button
                size="xs"
                variant="ghost"
                onClick={() => onNavigate('inbox')}
              >
                待整理
              </Button>
            ) : null}
            <Button
              size="xs"
              variant="secondary"
              loading={testingStorage}
              onClick={() => void handleTestStorage()}
            >
              <TestTube2 size={13} aria-hidden="true" />
              测试连通
            </Button>
          </>
        }
      >
        <div className="settings-bento-grid">
          <div className="settings-field is-span-2">
            <span className="settings-field-label">后端类型</span>
            <div>
              <div
                className="kk-pill-group"
                role="group"
                aria-label="存储后端类型"
              >
                {(
                  [
                    ['cd2', 'CloudDrive2'],
                    ['115', '115 网盘'],
                  ] as Array<[BackendType, string]>
                ).map(([val, label]) => (
                  <button
                    key={val}
                    type="button"
                    aria-pressed={config.backend === val}
                    className={`kk-pill${config.backend === val ? ' active' : ''}`}
                    onClick={() => onChange({ ...config, backend: val })}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
          </div>

          {config.backend === 'cd2' ? (
            <>
              <div className="settings-field">
                <label className="settings-field-label" htmlFor="cfg-cd2-addr">
                  gRPC 地址
                </label>
                <input
                  id="cfg-cd2-addr"
                  type="text"
                  value={config.cd2_address}
                  onChange={(e) =>
                    onChange({ ...config, cd2_address: e.target.value })
                  }
                  placeholder="127.0.0.1:19798"
                  className="kk-input kk-mono"
                />
              </div>

              <div className="settings-field">
                <div className="kk-bar">
                  <label className="settings-field-label" htmlFor="cfg-cd2-token">
                    API Token
                  </label>
                  <Badge variant={config.cd2_token_set ? 'ok' : 'neutral'}>
                    {config.cd2_token_set
                      ? `已配置 ${config.cd2_token_masked}`
                      : '未配置'}
                  </Badge>
                </div>
                <input
                  id="cfg-cd2-token"
                  type="password"
                  value={cd2TokenInput}
                  onChange={(e) => onCd2TokenChange(e.target.value)}
                  placeholder={
                    config.cd2_token_set ? '留空保持不变' : 'Bearer Token'
                  }
                  className="kk-input kk-mono"
                />
              </div>
            </>
          ) : (
            <div className="settings-field is-span-2">
              <div className="kk-bar">
                <label className="settings-field-label" htmlFor="cfg-115-cookies">
                  115 Cookies
                </label>
                <Badge variant={config.cookies_115_set ? 'ok' : 'neutral'}>
                  {config.cookies_115_set
                    ? `已配置 ${config.cookies_115_masked}`
                    : '未配置'}
                </Badge>
              </div>
              <textarea
                id="cfg-115-cookies"
                rows={3}
                value={cookies115Input}
                onChange={(e) => onCookies115Change(e.target.value)}
                placeholder={
                  config.cookies_115_set
                    ? '留空保持不变'
                    : 'UID=...; CID=...; SEID=...; KID=...'
                }
                className="kk-textarea kk-mono"
              />
            </div>
          )}
        </div>
      </SettingGroup>

      {storageResult ? (
        <div
          className="kk-card-subtle"
          role="status"
          style={{
            padding: '12px 14px',
            borderColor: storageResult.ok
              ? 'var(--ok-soft-border)'
              : 'var(--danger-soft-border)',
            background: storageResult.ok
              ? 'var(--emerald-bg)'
              : 'var(--danger-soft)',
            color: storageResult.ok ? 'var(--emerald)' : 'var(--danger)',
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
              根目录：{storageResult.entries.map((e) => e.name).join(' / ')}
            </p>
          ) : null}
        </div>
      ) : null}

      <SettingGroup
        title="目录路由"
        icon={<FolderTree size={15} />}
        tone="violet"
      >
        <div className="settings-bento-grid">
          {ROUTE_FIELDS.map((field) => (
            <div
              key={field.key}
              className={
                field.key === 'mixed_inbox'
                  ? 'settings-field is-span-2'
                  : 'settings-field'
              }
            >
              <label
                className="settings-field-label"
                htmlFor={`cfg-route-${field.key}`}
              >
                {field.label}
              </label>
              <div className="kk-inline-input">
                <input
                  id={`cfg-route-${field.key}`}
                  type="text"
                  value={config[field.key]}
                  onChange={(e) =>
                    onChange({ ...config, [field.key]: e.target.value })
                  }
                  placeholder={field.placeholder}
                  className="kk-input kk-mono"
                />
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => onPickDir(field.key, field.label)}
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  浏览
                </Button>
              </div>
            </div>
          ))}
        </div>
      </SettingGroup>
    </div>
  );
}
