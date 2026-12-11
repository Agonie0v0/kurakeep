import { useState } from 'react';
import { RotateCcw, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  MetaTubeTestResponse,
  OnScrapeFailPolicy,
  PublicAppConfig,
  PublicMetaTubeConfig,
} from '../../types/api';
import {
  Block,
  Divider,
  Field,
  NumberUnit,
  ResultNote,
  SelectInput,
  SwitchRow,
  TextInput,
} from './fields';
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

  const resultTone = !metatubeResult
    ? 'ok'
    : !metatubeResult.ok
      ? 'danger'
      : metatubeResult.scrape_ok === false
        ? 'warn'
        : 'ok';

  return (
    <>
      <Block
        title="MetaTube 服务"
        actions={
          <Button
            size="sm"
            loading={testingMetaTube}
            onClick={() => void handleTestMetaTube()}
          >
            <TestTube2 size={14} aria-hidden="true" />
            探测 MetaTube
          </Button>
        }
      >
        <div>
          <SwitchRow
            title="启用元数据刮削"
            desc="关闭后入库只使用本地解析出的番号与标题"
            checked={config.metatube.enabled}
            onChange={(v) => updateMetaTube({ enabled: v })}
            ariaLabel="启用元数据刮削"
          />
          <SwitchRow
            title="自动翻译标题"
            desc="将日文标题翻译为目标语言后写入目录名"
            checked={config.metatube.translate_title}
            onChange={(v) => updateMetaTube({ translate_title: v })}
            ariaLabel="自动翻译标题"
          />
        </div>

        <div className="field-grid">
          <div className="field-span-2">
            <Field label="服务地址" htmlFor="cfg-mt-url">
              <TextInput
                id="cfg-mt-url"
                type="text"
                mono
                value={config.metatube.base_url}
                onChange={(e) => updateMetaTube({ base_url: e.target.value })}
                placeholder="http://metatube:8080"
              />
            </Field>
          </div>

          <Field
            label="API Token"
            htmlFor="cfg-mt-token"
            extra={
              config.metatube.token_set ? (
                <Badge variant="ok">已配置 {config.metatube.token_masked}</Badge>
              ) : null
            }
          >
            <TextInput
              id="cfg-mt-token"
              type="password"
              mono
              value={metatubeTokenInput}
              onChange={(e) => onTokenChange(e.target.value)}
              placeholder={
                config.metatube.token_set ? '留空保持不变' : '未启用鉴权可留空'
              }
            />
          </Field>

          <Field label="失败策略" htmlFor="cfg-mt-fail">
            <SelectInput
              id="cfg-mt-fail"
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
            </SelectInput>
          </Field>

          <Field label="请求超时" htmlFor="cfg-mt-timeout">
            <NumberUnit
              id="cfg-mt-timeout"
              min={3}
              max={120}
              value={config.metatube.timeout_sec}
              unit="秒"
              onChange={(v) => updateMetaTube({ timeout_sec: Math.max(3, v || 20) })}
            />
          </Field>

          <Field label="翻译目标语言" htmlFor="cfg-mt-lang">
            <TextInput
              id="cfg-mt-lang"
              type="text"
              mono
              value={config.metatube.translate_target}
              onChange={(e) =>
                updateMetaTube({ translate_target: e.target.value })
              }
              placeholder="zh-CN"
            />
          </Field>
        </div>

        {metatubeResult ? (
          <ResultNote
            tone={resultTone}
            title={`${
              !metatubeResult.ok
                ? 'MetaTube 探测失败'
                : metatubeResult.scrape_ok === false
                  ? 'MetaTube 内网在线 · 外网刮削超时'
                  : 'MetaTube 服务与实测刮削正常'
            } · ${metatubeResult.message}`}
          >
            {metatubeResult.scrape_message ? (
              <span className="t-meta u-break-word">
                {metatubeResult.scrape_message}
              </span>
            ) : null}
            {metatubeResult.movie_providers ? (
              <span className="mono t-meta">
                可用数据源：
                {Array.isArray(metatubeResult.movie_providers)
                  ? metatubeResult.movie_providers.join(', ')
                  : Object.keys(metatubeResult.movie_providers).join(', ')}
              </span>
            ) : null}
          </ResultNote>
        ) : null}
      </Block>

      <Divider />

      <Block
        title="数据源优先级"
        hint="拖拽或方向键调整顺序"
        actions={
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              updateMetaTube({ provider_priority: [...DEFAULT_PROVIDERS] })
            }
          >
            <RotateCcw size={14} aria-hidden="true" />
            恢复默认
          </Button>
        }
      >
        <ProviderPriorityList
          providers={config.metatube.provider_priority}
          onChange={(next) => updateMetaTube({ provider_priority: next })}
        />
      </Block>
    </>
  );
}
