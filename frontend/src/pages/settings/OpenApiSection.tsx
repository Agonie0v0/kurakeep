import { useCallback, useEffect, useState } from 'react';
import { Copy, KeyRound, Plus, RefreshCw, ShieldOff, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, Callout, ConfirmDialog, InlineRow, Stack } from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type {
  APIKeyInfo,
  CreatedAPIKey,
  OpenAPIConfig,
  PublicAppConfig,
} from '../../types/api';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  NumberUnit,
  SecretStatusExtra,
  SwitchRow,
  TextArea,
  TextInput,
} from './fields';

export const DEFAULT_OPENAPI_CONFIG: OpenAPIConfig = {
  enabled: false,
  default_rate_limit_rpm: 60,
  allow_organize_submit: false,
  webhook_url: '',
  webhook_secret_set: false,
  webhook_secret_masked: '',
};

const SCOPE_OPTIONS = [
  { id: 'metadata', label: 'metadata（刮削/搜索）' },
  { id: 'actors', label: 'actors（演员查询）' },
  { id: 'organize', label: 'organize（提交整理）' },
  { id: 'strm', label: 'strm（STRM Webhook）' },
  { id: '*', label: '*（全部权限）' },
] as const;

function buildMetadataScrapeExample(origin: string): string {
  return `curl -X POST ${origin}/api/integrations/metadata/scrape \\
  -H "X-API-Key: kk_your_api_key" \\
  -H "Content-Type: application/json" \\
  -d '{
    "number": "SSIS-816",
    "include_images": true,
    "include_hd_poster": true,
    "translate": true
  }'`;
}

function buildStrmWebhookExample(origin: string): string {
  return `curl -X POST ${origin}/api/integrations/strm/webhook \\
  -H "X-API-Key: kk_your_api_key" \\
  -H "Content-Type: application/json" \\
  -d '{
    "action": "file",
    "path": "/媒体库/电影/Sample.Movie.2025.mkv",
    "pick_code": "a1b2c3d4e5",
    "dry_run": false
  }'`;
}

export interface OpenApiSectionProps {
  config: PublicAppConfig;
  webhookSecretInput: string;
  onChange: (next: PublicAppConfig) => void;
  onWebhookSecretChange: (val: string) => void;
}

export function OpenApiSection({
  config,
  webhookSecretInput,
  onChange,
  onWebhookSecretChange,
}: OpenApiSectionProps) {
  const toast = useToast();
  const openapi: OpenAPIConfig = {
    ...DEFAULT_OPENAPI_CONFIG,
    ...(config.openapi ?? {}),
  };

  const [keys, setKeys] = useState<APIKeyInfo[]>([]);
  const [loadingKeys, setLoadingKeys] = useState(false);
  const [creating, setCreating] = useState(false);
  const [newName, setNewName] = useState('');
  const [newScopes, setNewScopes] = useState<string[]>(['metadata', 'actors']);
  const [newAllowedDirsText, setNewAllowedDirsText] = useState('');
  const [newRPM, setNewRPM] = useState(60);
  const [createdKey, setCreatedKey] = useState<CreatedAPIKey | null>(null);
  const [pendingKeyAction, setPendingKeyAction] = useState<{
    id: number;
    name: string;
    mode: 'revoke' | 'delete';
  } | null>(null);
  const [keyActionBusy, setKeyActionBusy] = useState(false);

  const apiOrigin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost:8080';
  const metadataScrapeExample = buildMetadataScrapeExample(apiOrigin);
  const strmWebhookExample = buildStrmWebhookExample(apiOrigin);

  const updateOpenAPI = (patch: Partial<OpenAPIConfig>) => {
    onChange({
      ...config,
      openapi: { ...openapi, ...patch },
    });
  };

  const loadKeys = useCallback(async () => {
    setLoadingKeys(true);
    try {
      const res = await api.listAPIKeys();
      setKeys(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载 API Key 失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoadingKeys(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadKeys();
  }, [loadKeys]);

  const toggleScope = (scope: string) => {
    setNewScopes((prev) =>
      prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope],
    );
  };

  const handleCreateKey = async () => {
    const name = newName.trim();
    if (!name) {
      toast.warning('请输入 API Key 名称');
      return;
    }
    if (newScopes.length === 0) {
      toast.warning('请至少选择一个权限 Scope');
      return;
    }
    setCreating(true);
    try {
      const allowed_dirs = newAllowedDirsText
        .split(/[\n,，]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await api.createAPIKey({
        name,
        scopes: newScopes,
        allowed_dirs,
        rate_limit_rpm: newRPM > 0 ? newRPM : openapi.default_rate_limit_rpm,
      });
      setCreatedKey(created);
      setNewName('');
      setNewAllowedDirsText('');
      toast.success('已创建 API Key', '请立即复制保存明文密钥');
      await loadKeys();
    } catch (err) {
      toast.error('创建 API Key 失败', err instanceof Error ? err.message : undefined);
    } finally {
      setCreating(false);
    }
  };

  const handleConfirmKeyAction = async () => {
    if (!pendingKeyAction || keyActionBusy) return;
    setKeyActionBusy(true);
    try {
      await api.deleteAPIKey(pendingKeyAction.id, pendingKeyAction.mode);
      toast.success(
        pendingKeyAction.mode === 'revoke' ? '已吊销 API Key' : '已删除 API Key',
      );
      setPendingKeyAction(null);
      await loadKeys();
    } catch (err) {
      toast.error('操作失败', err instanceof Error ? err.message : undefined);
    } finally {
      setKeyActionBusy(false);
    }
  };

  const copyText = (text: string, label: string) => {
    void navigator.clipboard
      .writeText(text)
      .then(() => toast.success(`已复制${label}`))
      .catch(() => toast.warning('复制失败，请手动复制'));
  };

  return (
    <Stack gap="4" data-testid="openapi-settings-section">
      <Block
        title="API 与 Webhook"
        hint="在请求头 X-API-Key 中传入密钥，即可按授权范围查询资料或提交整理任务。"
      >
        <div className="switch-grid-2">
          <SwitchRow
            title="启用 Open API"
            checked={openapi.enabled}
            onChange={(v) => updateOpenAPI({ enabled: v })}
            ariaLabel="启用 Open API"
          />
          <SwitchRow
            title="允许外部提交整理任务"
            desc="需配合 Key 的 organize 权限与目录白名单使用。"
            checked={openapi.allow_organize_submit}
            onChange={(v) => updateOpenAPI({ allow_organize_submit: v })}
            ariaLabel="允许外部提交整理任务"
          />
        </div>

        <div className="field-grid">
          <Field label="默认限流阈值" htmlFor="cfg-oa-rpm">
            <NumberUnit
              id="cfg-oa-rpm"
              min={1}
              max={6000}
              fallback={60}
              value={openapi.default_rate_limit_rpm}
              unit="次/分"
              onChange={(v) => updateOpenAPI({ default_rate_limit_rpm: v })}
            />
          </Field>

          <Field
            label="Webhook 签名密钥"
            htmlFor="cfg-oa-secret"
            extra={
              <SecretStatusExtra
                isSet={openapi.webhook_secret_set}
                masked={openapi.webhook_secret_masked}
                inputValue={webhookSecretInput}
                onStageClear={() => onWebhookSecretChange(CLEAR_SECRET_SENTINEL)}
                onUndoClear={() => onWebhookSecretChange('')}
              />
            }
          >
            <TextInput
              id="cfg-oa-secret"
              type="password"
              mono
              value={webhookSecretInput === CLEAR_SECRET_SENTINEL ? '' : webhookSecretInput}
              onChange={(e) => onWebhookSecretChange(e.target.value)}
              placeholder={
                webhookSecretInput === CLEAR_SECRET_SENTINEL
                  ? '保存后清空，输入新值可替换'
                  : openapi.webhook_secret_set
                    ? '留空保持不变'
                    : '用于校验 Emby Webhook 与回调签名'
              }
            />
          </Field>

          <div className="field-span-2">
            <Field label="整理完成回调 URL（Webhook）" htmlFor="cfg-oa-webhook">
              <TextInput
                id="cfg-oa-webhook"
                type="text"
                mono
                value={openapi.webhook_url}
                onChange={(e) => updateOpenAPI({ webhook_url: e.target.value })}
                placeholder="https://example.com/hooks/kurakeep"
              />
            </Field>
          </div>
        </div>
      </Block>

      <Divider />

      <Block
        title="API Key 管理"
        actions={
          <Button size="sm" variant="ghost" loading={loadingKeys} onClick={() => void loadKeys()}>
            <RefreshCw size={14} aria-hidden="true" />
            刷新列表
          </Button>
        }
      >
        {createdKey ? (
          <Callout
            tone="ok"
            title={`已创建密钥「${createdKey.name}」（仅此一次展示完整明文）`}
            actions={
              <InlineRow gap="2">
                <Button
                  size="sm"
                  onClick={() => copyText(createdKey.token, ' API Key')}
                >
                  <Copy size={13} aria-hidden="true" />
                  复制密钥
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setCreatedKey(null)}>
                  隐藏
                </Button>
              </InlineRow>
            }
          >
            <code className="mono u-break-all" data-testid="openapi-created-token">
              {createdKey.token}
            </code>
          </Callout>
        ) : null}

        <div className="field-grid">
          <Field label="新密钥名称" htmlFor="cfg-oa-key-name">
            <TextInput
              id="cfg-oa-key-name"
              type="text"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="例如：媒体服务"
            />
          </Field>

          <Field label="限流上限（RPM）" htmlFor="cfg-oa-key-rpm">
            <NumberUnit
              id="cfg-oa-key-rpm"
              min={1}
              max={6000}
              fallback={60}
              value={newRPM}
              unit="次/分"
              onChange={(v) => setNewRPM(v)}
            />
          </Field>

          <div className="field-span-2">
            <Field label="权限 Scopes">
              <div className="u-flex u-wrap u-gap-2">
                {SCOPE_OPTIONS.map((sc) => {
                  const active = newScopes.includes(sc.id);
                  return (
                    <button
                      key={sc.id}
                      type="button"
                      className={`chip mono${active ? ' on' : ''}`}
                      aria-pressed={active}
                      onClick={() => toggleScope(sc.id)}
                    >
                      {sc.label}
                    </button>
                  );
                })}
              </div>
            </Field>
          </div>

          <div className="field-span-2">
            <Field
              label="允许目录前缀（allowed_dirs，可选）"
              htmlFor="cfg-oa-key-dirs"
              hint="每行或逗号分隔；留空不限制，配置后 organize 提交与 STRM Webhook 仅允许操作白名单前缀内路径。"
            >
              <TextArea
                id="cfg-oa-key-dirs"
                rows={2}
                mono
                value={newAllowedDirsText}
                onChange={(e) => setNewAllowedDirsText(e.target.value)}
                placeholder="/downloads/inbox, /media/jav"
              />
            </Field>
          </div>
        </div>

        <InlineRow justify="end">
          <Button
            size="sm"
            variant="primary"
            loading={creating}
            data-testid="openapi-create-key-btn"
            onClick={() => void handleCreateKey()}
          >
            <Plus size={14} aria-hidden="true" />
            生成 API Key
          </Button>
        </InlineRow>

        {keys.length === 0 ? (
          <span className="t-meta">暂无 API Key</span>
        ) : (
          <Stack gap="2" data-testid="openapi-keys-list">
            {keys.map((k) => {
              const revoked = k.revoked_at > 0;
              const expired = k.expires_at > 0 && k.expires_at * 1000 < Date.now();
              const active = k.enabled && !revoked && !expired;
              return (
                <div key={k.id} className="kv u-gap-2">
                  <InlineRow justify="between" gap="2" wrap>
                    <InlineRow gap="2" wrap>
                      <KeyRound size={14} aria-hidden="true" />
                      <span className="t-item">{k.name}</span>
                      <span className="mono t-meta">{k.token_masked}</span>
                      <Badge variant={active ? 'ok' : revoked ? 'danger' : 'warn'}>
                        {revoked ? '已吊销' : expired ? '已过期' : k.enabled ? '有效' : '已停用'}
                      </Badge>
                    </InlineRow>
                    <InlineRow gap="2">
                      {!revoked ? (
                        <Button
                          size="xs"
                          variant="ghost"
                          onClick={() =>
                            setPendingKeyAction({ id: k.id, name: k.name, mode: 'revoke' })
                          }
                        >
                          <ShieldOff size={13} aria-hidden="true" />
                          吊销
                        </Button>
                      ) : null}
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() =>
                          setPendingKeyAction({ id: k.id, name: k.name, mode: 'delete' })
                        }
                      >
                        <Trash2 size={13} aria-hidden="true" />
                        删除
                      </Button>
                    </InlineRow>
                  </InlineRow>
                  <span className="t-meta mono u-break-word">
                    权限: {(k.scopes ?? []).join(', ') || '—'} · 限流: {k.rate_limit_rpm} RPM
                    {k.allowed_dirs?.length ? ` · 目录白名单: ${k.allowed_dirs.join(', ')}` : ''}
                    {k.last_used_at ? ` · 最近调用: ${formatShortTime(k.last_used_at)}` : ''}
                  </span>
                </div>
              );
            })}
          </Stack>
        )}
      </Block>

      <Divider />

      <div className="openapi-examples-grid">
        <Block
          title="番号查询示例"
          hint="仅查询并合并多源元数据，不移动文件（可选附带 Base64 封面与高清海报）。"
          actions={
            <Button
              size="sm"
              variant="secondary"
              onClick={() => copyText(metadataScrapeExample, '调用示例')}
            >
              <Copy size={13} aria-hidden="true" />
              复制 curl
            </Button>
          }
        >
          <Stack gap="2">
            <pre className="prism-code-term">{metadataScrapeExample}</pre>
            <span className="t-meta">
              番号查询每次重新获取资料，仅接受示例中的四个字段，请求体上限 4 KiB。使用 filename、url、providers 或 no_cache 时，请改用 /api/integrations/metadata/scrape/extended。
            </span>
          </Stack>
        </Block>

        <Block
          title="STRM Webhook 示例"
          hint="供外部下载/网盘监听服务触发增量生成 .strm（需要 strm 或 organize 权限，支持 file / batch_files / directory_scan）。"
          actions={
            <Button
              size="sm"
              variant="secondary"
              onClick={() => copyText(strmWebhookExample, 'STRM Webhook 示例')}
            >
              <Copy size={13} aria-hidden="true" />
              复制 curl
            </Button>
          }
        >
          <Stack gap="2">
            <pre className="prism-code-term">{strmWebhookExample}</pre>
            <span className="t-meta mono u-break-word">
              • batch_files：&#123; "action": "batch_files", "items": [&#123; "path": "...", "file_id": "...", "pick_code": "..." &#125;] &#125;
              <br />• directory_scan：&#123; "action": "directory_scan", "directory_path": "/媒体库/电影", "dry_run": false &#125;
            </span>
          </Stack>
        </Block>
      </div>

      <ConfirmDialog
        open={pendingKeyAction !== null}
        title={
          pendingKeyAction?.mode === 'revoke'
            ? `吊销 API Key「${pendingKeyAction.name}」？`
            : `删除 API Key「${pendingKeyAction?.name ?? ''}」？`
        }
        tone="danger"
        confirmLabel={pendingKeyAction?.mode === 'revoke' ? '确认吊销' : '确认删除'}
        busyLabel="处理中…"
        busy={keyActionBusy}
        description={
          pendingKeyAction?.mode === 'revoke'
            ? '吊销后使用该密钥的外部请求将立即被拒绝（401），此操作不可恢复。'
            : '删除后该 API Key 记录将被永久移除，使用该密钥的外部集成将失效。'
        }
        onCancel={() => {
          if (!keyActionBusy) setPendingKeyAction(null);
        }}
        onConfirm={() => void handleConfirmKeyAction()}
      />
    </Stack>
  );
}
