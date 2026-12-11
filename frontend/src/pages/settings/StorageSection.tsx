import { useState } from 'react';
import { FolderOpen, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, InlineRow, Segmented } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  BackendType,
  NavPage,
  PublicAppConfig,
  StorageTestResponse,
  SystemStatus,
} from '../../types/api';
import { Block, Divider, Field, ResultNote, TextArea, TextInput } from './fields';

export type RouteFieldKey =
  | 'mixed_inbox'
  | 'jav_inbox'
  | 'cn_inbox'
  | 'jav_library'
  | 'cn_library';

const INBOX_ROUTE_FIELDS: ReadonlyArray<{
  key: RouteFieldKey;
  label: string;
  placeholder: string;
}> = [
  { key: 'mixed_inbox', label: '混合收件箱', placeholder: '/downloads/mixed' },
  { key: 'jav_inbox', label: '日区收件箱', placeholder: '/downloads/jav' },
  { key: 'cn_inbox', label: '国产收件箱', placeholder: '/downloads/cn' },
];

const LIBRARY_ROUTE_FIELDS: ReadonlyArray<{
  key: RouteFieldKey;
  label: string;
  placeholder: string;
}> = [
  { key: 'jav_library', label: '日区媒体库', placeholder: '/media/jav' },
  { key: 'cn_library', label: '国产媒体库', placeholder: '/media/cn' },
];

const BACKEND_OPTIONS = [
  { value: 'cd2', label: 'CloudDrive2' },
  { value: '115', label: '115 网盘' },
] as const satisfies readonly { value: BackendType; label: string }[];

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

  const renderRouteField = (
    field: {
      key: RouteFieldKey;
      label: string;
      placeholder: string;
    },
    spanFull = false,
  ) => {
    const content = (
      <Field key={field.key} label={field.label} htmlFor={`cfg-route-${field.key}`}>
        <InlineRow gap="2">
          <TextInput
            id={`cfg-route-${field.key}`}
            type="text"
            mono
            value={config[field.key]}
            onChange={(e) => onChange({ ...config, [field.key]: e.target.value })}
            placeholder={field.placeholder}
          />
          <Button size="sm" onClick={() => onPickDir(field.key, field.label)}>
            <FolderOpen size={14} aria-hidden="true" />
            浏览
          </Button>
        </InlineRow>
      </Field>
    );
    return spanFull ? (
      <div key={field.key} className="field-span-2">
        {content}
      </div>
    ) : (
      content
    );
  };

  return (
    <>
      <Block
        title="后端与凭据"
        actions={
          <>
            {status?.configured && onNavigate ? (
              <Button size="sm" variant="ghost" onClick={() => onNavigate('inbox', 'browse')}>
                收件箱
              </Button>
            ) : null}
            <Button
              size="sm"
              loading={testingStorage}
              onClick={() => void handleTestStorage()}
            >
              <TestTube2 size={14} aria-hidden="true" />
              测试连通
            </Button>
          </>
        }
      >
        <div className="field-grid">
          <div className="field-span-2">
            <Field label="后端类型">
              <div>
                <Segmented
                  ariaLabel="存储后端类型"
                  value={config.backend}
                  options={BACKEND_OPTIONS}
                  onChange={(val) => onChange({ ...config, backend: val })}
                />
              </div>
            </Field>
          </div>

          {config.backend === 'cd2' ? (
            <>
              <Field label="gRPC 地址" htmlFor="cfg-cd2-addr">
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
                label="API Token"
                htmlFor="cfg-cd2-token"
                extra={
                  <Badge variant={config.cd2_token_set ? 'ok' : 'neutral'}>
                    {config.cd2_token_set
                      ? `已配置 ${config.cd2_token_masked}`
                      : '未配置'}
                  </Badge>
                }
              >
                <TextInput
                  id="cfg-cd2-token"
                  type="password"
                  mono
                  value={cd2TokenInput}
                  onChange={(e) => onCd2TokenChange(e.target.value)}
                  placeholder={
                    config.cd2_token_set ? '留空保持不变' : 'Bearer Token'
                  }
                />
              </Field>
            </>
          ) : (
            <div className="field-span-2">
              <Field
                label="115 Cookies"
                htmlFor="cfg-115-cookies"
                extra={
                  <Badge variant={config.cookies_115_set ? 'ok' : 'neutral'}>
                    {config.cookies_115_set
                      ? `已配置 ${config.cookies_115_masked}`
                      : '未配置'}
                  </Badge>
                }
              >
                <TextArea
                  id="cfg-115-cookies"
                  rows={3}
                  mono
                  value={cookies115Input}
                  onChange={(e) => onCookies115Change(e.target.value)}
                  placeholder={
                    config.cookies_115_set
                      ? '留空保持不变'
                      : 'UID=...; CID=...; SEID=...; KID=...'
                  }
                />
              </Field>
            </div>
          )}
        </div>

        {storageResult ? (
          <ResultNote
            tone={storageResult.ok ? 'ok' : 'danger'}
            title={`${storageResult.ok ? '连通测试通过' : '连通测试失败'} · ${storageResult.message}`}
          >
            {storageResult.entries && storageResult.entries.length > 0 ? (
              <span className="mono t-meta">
                根目录：{storageResult.entries.map((e) => e.name).join(' / ')}
              </span>
            ) : null}
          </ResultNote>
        ) : null}
      </Block>

      <Divider />

      <Block title="目录路由">
        <div className="field-grid">
          {INBOX_ROUTE_FIELDS.map((field) =>
            renderRouteField(field, field.key === 'mixed_inbox'),
          )}
          {LIBRARY_ROUTE_FIELDS.map((field) => renderRouteField(field))}
        </div>
      </Block>
    </>
  );
}
