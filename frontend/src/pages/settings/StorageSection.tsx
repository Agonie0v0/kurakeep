import { useState } from 'react';
import { FolderOpen, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, InlineRow, Segmented } from '../../components/ui';
import { api } from '../../lib/api';
import { DEFAULT_CATEGORIES, cloneCategories } from '../../lib/categories';
import type {
  BackendType,
  CategoryConfig,
  NavPage,
  PublicAppConfig,
  StorageTestResponse,
  SystemStatus,
} from '../../types/api';
import { CategorySection, type PickDirHandler } from './CategorySection';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  ResultNote,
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

const BACKEND_OPTIONS = [
  { value: 'cd2', label: 'CloudDrive2' },
  { value: '115', label: '115 网盘' },
] as const satisfies readonly { value: BackendType; label: string }[];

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

export interface StorageSectionProps {
  config: PublicAppConfig;
  status: SystemStatus | null;
  cd2TokenInput: string;
  cookies115Input: string;
  onChange: (next: PublicAppConfig) => void;
  onCd2TokenChange: (val: string) => void;
  onCookies115Change: (val: string) => void;
  onPickDir: PickDirHandler;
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
      const override: Partial<{
        backend: BackendType;
        cd2_address: string;
        cd2_token: string;
        cookies_115: string;
      }> = {
        backend: config.backend,
        cd2_address: config.cd2_address.trim(),
      };
      if (cd2TokenInput.trim()) {
        override.cd2_token = cd2TokenInput.trim();
      }
      if (cookies115Input.trim()) {
        override.cookies_115 = cookies115Input.trim();
      }
      const res = await api.testStorage(override);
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

  const effectiveCategories = resolveFallbackCategories(config);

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
                  <SecretStatusExtra
                    isSet={config.cd2_token_set}
                    masked={config.cd2_token_masked}
                    inputValue={cd2TokenInput}
                    showUnset
                    onStageClear={() => onCd2TokenChange(CLEAR_SECRET_SENTINEL)}
                    onUndoClear={() => onCd2TokenChange('')}
                  />
                }
              >
                <TextInput
                  id="cfg-cd2-token"
                  type="password"
                  mono
                  value={cd2TokenInput === CLEAR_SECRET_SENTINEL ? '' : cd2TokenInput}
                  onChange={(e) => onCd2TokenChange(e.target.value)}
                  placeholder={
                    cd2TokenInput === CLEAR_SECRET_SENTINEL
                      ? '保存后将清空已存 Token（输入新值可覆盖）'
                      : config.cd2_token_set
                        ? '留空保持不变'
                        : 'Bearer Token'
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
                  <SecretStatusExtra
                    isSet={config.cookies_115_set}
                    masked={config.cookies_115_masked}
                    inputValue={cookies115Input}
                    showUnset
                    onStageClear={() => onCookies115Change(CLEAR_SECRET_SENTINEL)}
                    onUndoClear={() => onCookies115Change('')}
                  />
                }
              >
                <TextArea
                  id="cfg-115-cookies"
                  rows={3}
                  mono
                  value={cookies115Input === CLEAR_SECRET_SENTINEL ? '' : cookies115Input}
                  onChange={(e) => onCookies115Change(e.target.value)}
                  placeholder={
                    cookies115Input === CLEAR_SECRET_SENTINEL
                      ? '保存后将清空已存 Cookies（输入新值可覆盖）'
                      : config.cookies_115_set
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
          <div className="field-span-2">
            <Field
              label="混合收件箱"
              htmlFor="cfg-route-mixed_inbox"
              hint="未分类文件统一入口，将按下方分类识别规则自动分流"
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
                  onClick={() =>
                    onPickDir('mixed_inbox', '混合收件箱', {
                      initialRef: config.mixed_inbox,
                      onSelected: (ref) =>
                        onChange({ ...config, mixed_inbox: ref }),
                    })
                  }
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  浏览
                </Button>
              </InlineRow>
            </Field>
          </div>
        </div>
      </Block>

      <Divider />

      <CategorySection
        categories={effectiveCategories}
        onChange={(nextCats) => onChange(applyCategoriesSync(config, nextCats))}
        onPickDir={onPickDir}
      />
    </>
  );
}
