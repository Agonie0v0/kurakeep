import { useEffect, useRef, useState } from 'react';
import { ChevronRight, FolderOpen, QrCode, TestTube2, Workflow } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, InlineRow, Segmented } from '../../components/ui';
import { api } from '../../lib/api';
import { DEFAULT_CATEGORIES, cloneCategories, getCategoryColorMeta } from '../../lib/categories';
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
  { value: 'local', label: '本地存储' },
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
  return resolveFallbackCategories(config).some(cat =>
    cat.enabled && cat.library_dir.trim() && (cat.inbox_dir.trim() || sharedInbox),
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
  onArticle: () => void;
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
  onArticle,
  onOpenRoutes,
}: StorageSectionProps) {
  const toast = useToast();
  const [testingStorage, setTestingStorage] = useState(false);
  const [storageResult, setStorageResult] =
    useState<StorageTestResponse | null>(null);
  const [qrModalOpen, setQrModalOpen] = useState(false);
  const testSequence = useRef(0);
  useEffect(() => {
    testSequence.current += 1;
    setTestingStorage(false);
    setStorageResult(null);
  }, [config.backend, config.cd2_address, config.local_root, cd2TokenInput, cookies115Input]);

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

  return (
    <>
      <Block
        title="连接云盘"
        actions={
          <Button size="sm" loading={testingStorage} onClick={() => void handleTestStorage()}>
            <TestTube2 size={14} aria-hidden="true" />
            测试连接
          </Button>
        }
      >
        <div className="field-grid">
          <div className="field-span-2">
              <Segmented
                ariaLabel="云盘类型"
                className="prism-seg-glass"
                value={config.backend}
                options={BACKEND_OPTIONS}
                onChange={(val) => onChange({ ...config, backend: val })}
              />
          </div>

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
                <TextInput
                  id="cfg-local-root"
                  type="text"
                  mono
                  value={config.local_root ?? ''}
                  onChange={(e) =>
                    onChange({ ...config, local_root: e.target.value })
                  }
                  placeholder="/media 或 D:\Media"
                />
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
                    onStageClear={() => onCookies115Change(CLEAR_SECRET_SENTINEL)}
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
                    value={cookies115Input === CLEAR_SECRET_SENTINEL ? '' : cookies115Input}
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

        {storageResult ? (
          <ResultNote
            tone={storageResult.ok ? 'ok' : 'danger'}
            title={`${storageResult.ok ? '连接成功' : '连接失败'} · ${storageResult.message}`}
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

      <CategoryRoutesSummary
        config={config}
        onOpenRoutes={onOpenRoutes ?? onArticle}
        onArticle={onArticle}
      />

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
    </>
  );
}

function CategoryRoutesSummary({
  config,
  onOpenRoutes,
  onArticle,
}: {
  config: PublicAppConfig;
  onOpenRoutes: () => void;
  onArticle: () => void;
}) {
  const categories = resolveFallbackCategories(config);
  const enabledCount = categories.filter((c) => c.enabled).length;

  return (
    <Block
      title="分类路由"
      hint="收件箱与分类存放目录统一在「整理中心 → 分类路由」配置与编辑。"
      actions={
        <InlineRow gap="2">
          <Button size="sm" onClick={onArticle}>
            <Workflow size={14} aria-hidden="true" />
            Article 联动
          </Button>
          <Button size="sm" variant="primary" onClick={onOpenRoutes}>
            前往分类路由
            <ChevronRight size={14} aria-hidden="true" />
          </Button>
        </InlineRow>
      }
    >
      <div className="kv u-gap-2" data-testid="settings-routes-summary">
        <InlineRow justify="between" gap="2" wrap>
          <span className="t-meta">
            共用收件箱：<code className="mono">{config.mixed_inbox || '未配置'}</code>
          </span>
          <span className="t-meta">
            已启用分类：<strong className="u-ink tnum">{enabledCount}</strong> / {categories.length}
          </span>
        </InlineRow>
        <div className="cat-list">
          {categories.map((cat) => {
            const colorMeta = getCategoryColorMeta(cat.color);
            return (
              <div
                key={cat.id}
                className="cat-row"
                data-disabled={!cat.enabled ? 'true' : undefined}
              >
                <div className="cat-row-main">
                  <span
                    className="cat-color-dot"
                    style={{ backgroundColor: colorMeta.dot }}
                    aria-hidden="true"
                  />
                  <div className="cat-row-copy">
                    <div className="cat-row-title">
                      <span className="cat-row-name">{cat.name}</span>
                      <Badge variant={cat.enabled ? 'ok' : 'neutral'}>
                        {cat.enabled ? '已启用' : '已停用'}
                      </Badge>
                    </div>
                    <span className="t-meta mono u-break-word">
                      存放目录：{cat.library_dir || '未选存放目录'}
                    </span>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </Block>
  );
}

export function OrganizingFolders({
  config,
  onChange,
  onPickDir,
  onArticle,
}: Pick<StorageSectionProps, 'config' | 'onChange' | 'onArticle'> & {
  onPickDir: PickDirHandler;
}) {
  const categories = resolveFallbackCategories(config);
  return (
    <>
      <Block>
        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="收件箱"
              htmlFor="cfg-route-mixed_inbox"
              hint="只接收 Article 下载时，这里可以留空。"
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

      <button type="button" className="article-link" onClick={onArticle}>
        <Workflow size={19} aria-hidden="true" />
        <strong>Article 联动（整理中心）</strong>
        <span>{config.article?.inbox || '前往整理中心设置专用收件箱与分类映射'}</span>
        <ChevronRight size={16} aria-hidden="true" />
      </button>

      <CategorySection
        categories={categories}
        onChange={(nextCats) => onChange(applyCategoriesSync(config, nextCats))}
        onPickDir={onPickDir}
      />
    </>
  );
}
