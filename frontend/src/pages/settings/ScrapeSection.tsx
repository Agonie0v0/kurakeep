import { useState } from 'react';
import { Layers, RotateCcw, Server, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, SettingGroup, Toggle } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  MetaTubeTestResponse,
  OnScrapeFailPolicy,
  PublicAppConfig,
  PublicMetaTubeConfig,
} from '../../types/api';
import { DEFAULT_PROVIDERS, ProviderPriorityList } from './ProviderPriorityList';

export interface ScrapeSectionProps {
  config: PublicAppConfig;
  metatubeTokenInput: string;
  onChange: (next: PublicAppConfig) => void;
  onTokenChange: (val: string) => void;
}

export function ScrapeSection({
  config,
  metatubeTokenInput,
  onChange,
  onTokenChange,
}: ScrapeSectionProps) {
  const toast = useToast();
  const [testingMetaTube, setTestingMetaTube] = useState(false);
  const [metatubeResult, setMetatubeResult] =
    useState<MetaTubeTestResponse | null>(null);

  const updateMetaTube = (patch: Partial<PublicMetaTubeConfig>) => {
    onChange({
      ...config,
      metatube: { ...config.metatube, ...patch },
    });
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

  return (
    <div className="settings-form">
      <SettingGroup
        title="MetaTube 服务"
        icon={<Server size={15} />}
        tone="coral"
        actions={
          <Button
            size="xs"
            variant="secondary"
            loading={testingMetaTube}
            onClick={() => void handleTestMetaTube()}
          >
            <TestTube2 size={13} aria-hidden="true" />
            探测 MetaTube
          </Button>
        }
      >
        <div className="settings-bento-grid">
          <div className="settings-switch-card">
            <Toggle
              label="启用元数据刮削"
              checked={config.metatube.enabled}
              onChange={(v) => updateMetaTube({ enabled: v })}
              ariaLabel="启用元数据刮削"
            />
          </div>

          <div className="settings-switch-card">
            <Toggle
              label="自动翻译标题"
              checked={config.metatube.translate_title}
              onChange={(v) => updateMetaTube({ translate_title: v })}
              ariaLabel="自动翻译标题"
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-mt-url">
              服务地址
            </label>
            <input
              id="cfg-mt-url"
              type="text"
              value={config.metatube.base_url}
              onChange={(e) => updateMetaTube({ base_url: e.target.value })}
              placeholder="http://metatube:8080"
              className="kk-input kk-mono"
            />
          </div>

          <div className="settings-field">
            <div className="kk-bar">
              <label className="settings-field-label" htmlFor="cfg-mt-token">
                API Token
              </label>
              {config.metatube.token_set ? (
                <Badge variant="ok">
                  已配置 {config.metatube.token_masked}
                </Badge>
              ) : null}
            </div>
            <input
              id="cfg-mt-token"
              type="password"
              value={metatubeTokenInput}
              onChange={(e) => onTokenChange(e.target.value)}
              placeholder={
                config.metatube.token_set ? '留空保持不变' : '未启用鉴权可留空'
              }
              className="kk-input kk-mono"
            />
          </div>
        </div>

        <div className="settings-bento-3">
          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-mt-fail">
              失败策略
            </label>
            <select
              id="cfg-mt-fail"
              className="kk-select"
              value={config.metatube.on_scrape_fail}
              onChange={(e) =>
                updateMetaTube({
                  on_scrape_fail: e.target.value as OnScrapeFailPolicy,
                })
              }
            >
              <option value="review">转入待确认队列</option>
              <option value="fallback_number">仅用番号兜底入库</option>
              <option value="skip">跳过保持原样</option>
            </select>
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-mt-timeout">
              请求超时
            </label>
            <div className="settings-unit-wrap">
              <input
                id="cfg-mt-timeout"
                type="number"
                min={3}
                max={120}
                value={config.metatube.timeout_sec}
                onChange={(e) =>
                  updateMetaTube({
                    timeout_sec: Math.max(3, Number(e.target.value) || 20),
                  })
                }
                className="kk-input tabular-nums"
              />
              <span className="settings-unit-suffix">秒</span>
            </div>
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-mt-lang">
              翻译目标语言
            </label>
            <input
              id="cfg-mt-lang"
              type="text"
              value={config.metatube.translate_target}
              onChange={(e) =>
                updateMetaTube({ translate_target: e.target.value })
              }
              placeholder="zh-CN"
              className="kk-input kk-mono"
            />
          </div>
        </div>
      </SettingGroup>

      {metatubeResult ? (
        <div
          className="kk-card-subtle"
          role="status"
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
                ? 'MetaTube 内网在线 · 外网刮削超时'
                : 'MetaTube 服务与实测刮削正常'}{' '}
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
            <p className="kk-mono muted" style={{ margin: 0, fontSize: 11.5 }}>
              可用数据源：
              {Array.isArray(metatubeResult.movie_providers)
                ? metatubeResult.movie_providers.join(', ')
                : Object.keys(metatubeResult.movie_providers).join(', ')}
            </p>
          ) : null}
        </div>
      ) : null}

      <SettingGroup
        title="数据源优先级"
        icon={<Layers size={15} />}
        tone="brand"
        actions={
          <Button
            size="xs"
            variant="ghost"
            onClick={() =>
              updateMetaTube({ provider_priority: [...DEFAULT_PROVIDERS] })
            }
          >
            <RotateCcw size={13} aria-hidden="true" />
            恢复默认
          </Button>
        }
      >
        <div style={{ padding: '16px 18px' }}>
          <ProviderPriorityList
            providers={config.metatube.provider_priority}
            onChange={(next) => updateMetaTube({ provider_priority: next })}
          />
        </div>
      </SettingGroup>
    </div>
  );
}
