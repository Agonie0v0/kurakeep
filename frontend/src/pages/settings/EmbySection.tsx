import { useState } from 'react';
import { ArrowRight, Plus, Trash2, Tv } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, InlineRow } from '../../components/ui';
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
};

function normalizeEmby(config: PublicAppConfig): PublicEmbyConfig {
  return {
    ...DEFAULT_EMBY_CONFIG,
    ...(config.emby ?? {}),
    path_mappings: Array.isArray(config.emby?.path_mappings)
      ? config.emby.path_mappings
      : [],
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
          'Emby 连通测试通过',
          [res.server_name, res.version].filter(Boolean).join(' · ') || res.message,
        );
      } else {
        toast.error('Emby 连通失败', res.message);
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
          ariaLabel="启用 Emby 联动与异步验收"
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
                ? '保存后将清空已存 API Key（输入新值可覆盖）'
                : emby.api_key_set
                  ? '留空保持不变'
                  : 'Emby API Key'
            }
          />
        </Field>

        <Field label="定点刷新延迟" htmlFor="cfg-emby-refresh-delay">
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
          label="可见性验收延迟"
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
              : 'Emby 连通失败'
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
      title="路径前缀映射"
      actions={
        <Button size="sm" onClick={handleAddMapping}>
          <Plus size={13} aria-hidden="true" />
          添加映射
        </Button>
      }
    >
      {emby.path_mappings.length === 0 ? (
        <div className="kv">
          <span className="t-meta">
            尚未配置路径映射。例如将 <code className="mono">/115/日区库</code> 映射为{' '}
            <code className="mono">/media/strm/jav</code>，点击右上角「添加映射」即可配置。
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
                placeholder="云盘前缀，如 /115/日区库"
                aria-label={`第 ${idx + 1} 条云盘前缀`}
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
                placeholder="Emby 路径前缀，如 /media/strm/jav"
                aria-label={`第 ${idx + 1} 条 Emby 路径前缀`}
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
      <EmbyMappingsSection config={config} onChange={onChange} />
    </>
  );
}
