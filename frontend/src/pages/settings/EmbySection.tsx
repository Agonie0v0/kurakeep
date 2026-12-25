import { useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Check,
  Copy,
  KeyRound,
  Plus,
  Trash2,
  Tv,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Callout, InlineRow } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  EmbyPathMapping,
  EmbyTestResponse,
  PublicAppConfig,
  PublicEmbyConfig,
} from '../../types/api';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  NumberUnit,
  ResultNote,
  SecretStatusExtra,
  SwitchRow,
  TextInput,
} from './fields';

export const DEFAULT_EMBY_CONFIG: PublicEmbyConfig = {
  enabled: false,
  base_url: '',
  api_key_set: false,
  api_key_masked: '',
  path_mappings: [],
  refresh_delay_sec: 30,
  verify_delay_min: 10,
  webhook_delete_enabled: false,
  webhook_delete_max_ops: 10,
};

function normalizeEmby(config: PublicAppConfig): PublicEmbyConfig {
  const rawMaxOps = config.emby?.webhook_delete_max_ops;
  return {
    ...DEFAULT_EMBY_CONFIG,
    ...(config.emby ?? {}),
    path_mappings: Array.isArray(config.emby?.path_mappings)
      ? config.emby.path_mappings
      : [],
    webhook_delete_enabled: Boolean(config.emby?.webhook_delete_enabled ?? false),
    webhook_delete_max_ops:
      typeof rawMaxOps === 'number' && Number.isFinite(rawMaxOps) && rawMaxOps >= 1
        ? Math.min(100, Math.round(rawMaxOps))
        : 10,
  };
}

function patchEmby(
  config: PublicAppConfig,
  patch: Partial<PublicEmbyConfig>,
  onChange: (next: PublicAppConfig) => void,
) {
  onChange({
    ...config,
    emby: { ...normalizeEmby(config), ...patch },
  });
}

export interface EmbyServerSectionProps {
  config: PublicAppConfig;
  embyApiKeyInput: string;
  onChange: (next: PublicAppConfig) => void;
  onEmbyApiKeyChange: (val: string) => void;
}

export interface EmbyMappingsSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

export interface EmbyWebhookSectionProps {
  config: PublicAppConfig;
  openapiWebhookSecretInput?: string;
  onChange: (next: PublicAppConfig) => void;
  onOpenapiWebhookSecretChange?: (val: string) => void;
}

function generateWebhookSecret(): string {
  const bytes = new Uint8Array(18);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i++) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

export interface EmbySectionProps
  extends EmbyServerSectionProps,
    EmbyMappingsSectionProps {}

export function EmbyServerSection({
  config,
  embyApiKeyInput,
  onChange,
  onEmbyApiKeyChange,
}: EmbyServerSectionProps) {
  const toast = useToast();
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<EmbyTestResponse | null>(null);

  const emby = normalizeEmby(config);
  const updateEmby = (patch: Partial<PublicEmbyConfig>) =>
    patchEmby(config, patch, onChange);

  const handleTestEmby = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const override: Partial<{
        enabled: boolean;
        base_url: string;
        api_key: string;
      }> = {
        enabled: emby.enabled,
        base_url: emby.base_url.trim(),
      };
      if (embyApiKeyInput.trim()) {
        override.api_key = embyApiKeyInput.trim();
      }
      const res = await api.testEmby(override);
      setTestResult(res);
      if (res.ok) {
        toast.success(
          'Emby 已连接',
          [res.server_name, res.version].filter(Boolean).join(' · ') || res.message,
        );
      } else {
        toast.error('Emby 连接失败', res.message);
      }
    } catch (err) {
      toast.error('测试 Emby 失败', err instanceof Error ? err.message : undefined);
    } finally {
      setTesting(false);
    }
  };

  return (
    <Block
      title="Emby 服务器"
      actions={
        <Button size="sm" loading={testing} onClick={() => void handleTestEmby()}>
          <Tv size={14} aria-hidden="true" />
          测试 Emby
        </Button>
      }
    >
      <div>
        <SwitchRow
          title="启用 Emby 联动"
          desc="入库后自动刷新媒体库并检查可见性"
          checked={emby.enabled}
          onChange={(v) => updateEmby({ enabled: v })}
          ariaLabel="入库后同步 Emby"
        />
      </div>

      <div className="field-grid">
        <Field label="Emby 服务地址" htmlFor="cfg-emby-url">
          <TextInput
            id="cfg-emby-url"
            type="text"
            mono
            value={emby.base_url}
            onChange={(e) => updateEmby({ base_url: e.target.value })}
            placeholder="http://192.168.1.2:8096"
          />
        </Field>

        <Field
          label="API Key"
          htmlFor="cfg-emby-key"
          extra={
            <SecretStatusExtra
              isSet={emby.api_key_set}
              masked={emby.api_key_masked}
              inputValue={embyApiKeyInput}
              onStageClear={() => onEmbyApiKeyChange(CLEAR_SECRET_SENTINEL)}
              onUndoClear={() => onEmbyApiKeyChange('')}
            />
          }
        >
          <TextInput
            id="cfg-emby-key"
            type="password"
            mono
            value={embyApiKeyInput === CLEAR_SECRET_SENTINEL ? '' : embyApiKeyInput}
            onChange={(e) => onEmbyApiKeyChange(e.target.value)}
            placeholder={
              embyApiKeyInput === CLEAR_SECRET_SENTINEL
                ? '保存后清空，输入新值可替换'
                : emby.api_key_set
                  ? '留空保持不变'
                  : 'Emby API Key'
            }
          />
        </Field>

        <Field label="入库后多久刷新" htmlFor="cfg-emby-refresh-delay">
          <NumberUnit
            id="cfg-emby-refresh-delay"
            min={0}
            max={600}
            value={emby.refresh_delay_sec}
            unit="秒"
            onChange={(v) => updateEmby({ refresh_delay_sec: Math.max(0, v) })}
          />
        </Field>

        <Field
          label="刷新后多久检查"
          htmlFor="cfg-emby-verify-delay"
          hint="0 表示不等待延迟或关闭延时验收"
        >
          <NumberUnit
            id="cfg-emby-verify-delay"
            min={0}
            max={120}
            value={emby.verify_delay_min}
            unit="分钟"
            onChange={(v) => updateEmby({ verify_delay_min: Math.max(0, v) })}
          />
        </Field>
      </div>

      {testResult ? (
        <ResultNote
          tone={testResult.ok ? 'ok' : 'danger'}
          title={
            testResult.ok
              ? `Emby 连通正常${testResult.server_name ? ` · ${testResult.server_name}` : ''}${testResult.version ? ` (${testResult.version})` : ''}`
              : 'Emby 连接失败'
          }
        >
          {testResult.message ? (
            <span className="t-meta mono">{testResult.message}</span>
          ) : null}
        </ResultNote>
      ) : null}
    </Block>
  );
}

export function EmbyMappingsSection({
  config,
  onChange,
}: EmbyMappingsSectionProps) {
  const emby = normalizeEmby(config);
  const updateEmby = (patch: Partial<PublicEmbyConfig>) =>
    patchEmby(config, patch, onChange);

  const handleUpdateMapping = (
    idx: number,
    field: keyof EmbyPathMapping,
    value: string,
  ) => {
    const next = emby.path_mappings.map((m, i) =>
      i === idx ? { ...m, [field]: value } : m,
    );
    updateEmby({ path_mappings: next });
  };

  const handleAddMapping = () => {
    updateEmby({
      path_mappings: [...emby.path_mappings, { cloud_prefix: '', emby_prefix: '' }],
    });
  };

  const handleRemoveMapping = (idx: number) => {
    updateEmby({
      path_mappings: emby.path_mappings.filter((_, i) => i !== idx),
    });
  };

  return (
    <Block
      title="目录对应关系"
      actions={
        <Button size="sm" onClick={handleAddMapping}>
          <Plus size={13} aria-hidden="true" />
          添加目录
        </Button>
      }
    >
      {emby.path_mappings.length === 0 ? (
        <div className="kv">
          <span className="t-meta">
            对应同一部影片的云盘目录和 Emby 目录。
          </span>
        </div>
      ) : (
        <div className="stack-sm">
          {emby.path_mappings.map((mapping, idx) => (
            <InlineRow key={idx} gap="2" wrap>
              <TextInput
                mono
                className="u-flex-wrap-item"
                value={mapping.cloud_prefix}
                placeholder="云盘目录，如 /115/日区库"
                aria-label={`第 ${idx + 1} 条云盘目录`}
                onChange={(e) =>
                  handleUpdateMapping(idx, 'cloud_prefix', e.target.value)
                }
              />
              <ArrowRight
                size={15}
                aria-hidden="true"
                className="u-muted u-shrink-0"
              />
              <TextInput
                mono
                className="u-flex-wrap-item"
                value={mapping.emby_prefix}
                placeholder="Emby 目录，如 /media/strm/jav"
                aria-label={`第 ${idx + 1} 条 Emby 目录`}
                onChange={(e) =>
                  handleUpdateMapping(idx, 'emby_prefix', e.target.value)
                }
              />
              <Button
                size="sm"
                variant="ghost"
                aria-label={`删除第 ${idx + 1} 条路径映射`}
                onClick={() => handleRemoveMapping(idx)}
              >
                <Trash2 size={14} aria-hidden="true" />
              </Button>
            </InlineRow>
          ))}
        </div>
      )}
    </Block>
  );
}

export function EmbyWebhookSection({
  config,
  openapiWebhookSecretInput = '',
  onChange,
  onOpenapiWebhookSecretChange,
}: EmbyWebhookSectionProps) {
  const toast = useToast();
  const [copied, setCopied] = useState(false);

  const emby = normalizeEmby(config);
  const updateEmby = (patch: Partial<PublicEmbyConfig>) =>
    patchEmby(config, patch, onChange);

  const webhookSecretSet = Boolean(config.openapi?.webhook_secret_set);
  const webhookSecretMasked = config.openapi?.webhook_secret_masked ?? '';
  const stagingClear = openapiWebhookSecretInput === CLEAR_SECRET_SENTINEL;
  const draftSecret = stagingClear ? '' : openapiWebhookSecretInput.trim();
  const effectiveSecretConfigured =
    Boolean(draftSecret) || (webhookSecretSet && !stagingClear);
  const tokenSegment = draftSecret
    ? encodeURIComponent(draftSecret)
    : '<Webhook签名密钥>';
  const webhookUrl = `${typeof window !== 'undefined' ? window.location.origin : ''}/api/webhooks/emby?token=${tokenSegment}`;

  const handleCopyWebhookUrl = async () => {
    try {
      await navigator.clipboard.writeText(webhookUrl);
      setCopied(true);
      toast.success('已复制 Emby Webhook 回调地址');
      window.setTimeout(() => setCopied(false), 1800);
    } catch (err) {
      toast.error('复制失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleGenerateSecret = () => {
    if (!onOpenapiWebhookSecretChange) return;
    onOpenapiWebhookSecretChange(generateWebhookSecret());
    toast.success('已生成随机签名密钥，请点击保存生效');
  };

  return (
    <Block title="Emby 删除联动 Webhook">
      {onOpenapiWebhookSecretChange ? (
        <Field
          label="Webhook 签名密钥"
          htmlFor="cfg-emby-webhook-secret"
          hint="可自定义输入任意密钥或点击「随机生成」（与「系统设置 → 对外 API」共用同一签名密钥）。"
          extra={
            <SecretStatusExtra
              isSet={webhookSecretSet}
              masked={webhookSecretMasked}
              inputValue={openapiWebhookSecretInput}
              onStageClear={() =>
                onOpenapiWebhookSecretChange(CLEAR_SECRET_SENTINEL)
              }
              onUndoClear={() => onOpenapiWebhookSecretChange('')}
            />
          }
        >
          <InlineRow gap="2" className="u-w-full">
            <TextInput
              id="cfg-emby-webhook-secret"
              type="text"
              mono
              autoComplete="off"
              spellCheck={false}
              value={stagingClear ? '' : openapiWebhookSecretInput}
              onChange={(e) => onOpenapiWebhookSecretChange(e.target.value)}
              placeholder={
                stagingClear
                  ? '保存后清空，输入新值可替换'
                  : webhookSecretSet
                    ? '留空保持不变，输入新密钥可替换'
                    : '输入自定义签名密钥，或点击右侧随机生成'
              }
              data-testid="emby-webhook-secret-input"
            />
            <Button
              size="sm"
              variant="secondary"
              className="u-shrink-0"
              onClick={handleGenerateSecret}
              data-testid="emby-webhook-generate-secret-btn"
            >
              <KeyRound size={14} aria-hidden="true" />
              随机生成
            </Button>
          </InlineRow>
        </Field>
      ) : null}

      <Field
        label="Emby Webhook 回调地址"
        htmlFor="cfg-emby-webhook-url"
        hint={
          draftSecret
            ? '已自动填入上方输入的签名密钥，保存设置后即可复制粘贴到 Emby。'
            : undefined
        }
      >
        <InlineRow gap="2" className="u-w-full">
          <TextInput
            id="cfg-emby-webhook-url"
            type="text"
            mono
            readOnly
            value={webhookUrl}
            aria-label="Emby Webhook 回调地址"
            onFocus={(e) => e.currentTarget.select()}
          />
          <Button
            size="sm"
            className="u-shrink-0"
            onClick={() => void handleCopyWebhookUrl()}
            data-testid="emby-webhook-copy-btn"
          >
            {copied ? (
              <Check size={14} aria-hidden="true" />
            ) : (
              <Copy size={14} aria-hidden="true" />
            )}
            {copied ? '已复制' : '复制回调地址'}
          </Button>
        </InlineRow>
      </Field>

      {!effectiveSecretConfigured ? (
        <Callout
          tone="warn"
          icon={<AlertTriangle size={15} />}
          title="尚未配置 Webhook 签名密钥"
          data-testid="emby-webhook-secret-warning"
        >
          Emby Webhook 回调校验依赖签名密钥，请直接在上方自定义输入或点击「随机生成」
          <code className="mono">Webhook 签名密钥</code>并保存设置（也可在「系统设置 → 对外 API」统一管理）。
        </Callout>
      ) : null}

      <div>
        <SwitchRow
          title="允许 Emby 删除联动删除网盘文件"
          desc="收到 Emby library.deleted 事件时，自动删除对应网盘原文件（115/CD2 移入回收站）并清理本地残留封面、NFO 与索引；多视频合集删单集仅删该视频。"
          checked={Boolean(emby.webhook_delete_enabled)}
          onChange={(v) => updateEmby({ webhook_delete_enabled: v })}
          ariaLabel="允许 Emby 删除联动删除网盘文件"
        />
      </div>

      {emby.webhook_delete_enabled ? (
        <>
          <Callout
            tone="warn"
            icon={<AlertTriangle size={15} />}
            title="已开启 Emby 删除联动"
            data-testid="emby-webhook-delete-warning"
          >
            在 Emby 中删除影片将同步删除源存储文件（115 / CloudDrive2 移入回收站，本地存储不可恢复）。请务必配置合理的熔断上限。
          </Callout>

          <div className="field-grid">
            <Field
              label="10 分钟安全熔断上限"
              htmlFor="cfg-emby-webhook-delete-max-ops"
              hint="10 分钟内超过此次数自动熔断停止并推送告警，防 Emby 异常扫描清空网盘。"
            >
              <NumberUnit
                id="cfg-emby-webhook-delete-max-ops"
                min={1}
                max={100}
                fallback={10}
                value={emby.webhook_delete_max_ops ?? 10}
                unit="次"
                onChange={(v) =>
                  updateEmby({
                    webhook_delete_max_ops: Math.min(100, Math.max(1, Math.round(v))),
                  })
                }
              />
            </Field>
          </div>
        </>
      ) : null}

      <div className="t-meta">
        <div>
          配置步骤：在 Emby 后台「通知 → Webhooks」添加上述地址（将
          <code className="mono">&lt;Webhook签名密钥&gt;</code>替换为实际密钥），勾选
          <code className="mono">媒体库 → 已删除项目</code>。
        </div>
        <div>
          并在 Emby 用户权限中开启「允许删除媒体」，方可触发删除回调。
        </div>
      </div>
    </Block>
  );
}

export function EmbySection({
  config,
  embyApiKeyInput,
  onChange,
  onEmbyApiKeyChange,
}: EmbySectionProps) {
  return (
    <>
      <EmbyServerSection
        config={config}
        embyApiKeyInput={embyApiKeyInput}
        onChange={onChange}
        onEmbyApiKeyChange={onEmbyApiKeyChange}
      />
      <Divider />
      <EmbyWebhookSection config={config} onChange={onChange} />
      <Divider />
      <EmbyMappingsSection config={config} onChange={onChange} />
    </>
  );
}
