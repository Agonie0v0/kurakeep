import { useState } from 'react';
import { RotateCcw, TestTube2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  MetaTubeTestResponse,
  OnScrapeFailPolicy,
  PublicAppConfig,
  PublicMetaTubeConfig,
  PublicTPDBConfig,
  TPDBTestResponse,
} from '../../types/api';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  NumberUnit,
  ResultNote,
  SecretStatusExtra,
  SelectInput,
  SwitchRow,
  TextInput,
} from './fields';
import { DEFAULT_PROVIDERS, ProviderPriorityList } from './ProviderPriorityList';

export const DEFAULT_TPDB_CONFIG: PublicTPDBConfig = {
  enabled: false,
  base_url: 'https://api.theporndb.net',
  api_key_set: false,
  api_key_masked: '',
  timeout_sec: 30,
};

export interface ScrapeSectionProps {
  config: PublicAppConfig;
  metatubeTokenInput: string;
  tpdbApiKeyInput: string;
  onChange: (next: PublicAppConfig) => void;
  onTokenChange: (val: string) => void;
  onTpdbApiKeyChange: (val: string) => void;
}

export function ScrapeSection({
  config,
  metatubeTokenInput,
  tpdbApiKeyInput,
  onChange,
  onTokenChange,
  onTpdbApiKeyChange,
}: ScrapeSectionProps) {
  const toast = useToast();
  const [testingMetaTube, setTestingMetaTube] = useState(false);
  const [metatubeResult, setMetatubeResult] =
    useState<MetaTubeTestResponse | null>(null);
  const [testingTpdb, setTestingTpdb] = useState(false);
  const [tpdbResult, setTpdbResult] = useState<TPDBTestResponse | null>(null);

  const tpdbCfg: PublicTPDBConfig = {
    ...DEFAULT_TPDB_CONFIG,
    ...(config.tpdb ?? {}),
  };

  const updateMetaTube = (patch: Partial<PublicMetaTubeConfig>) => {
    onChange({
      ...config,
      metatube: { ...config.metatube, ...patch },
    });
  };

  const updateTpdb = (patch: Partial<PublicTPDBConfig>) => {
    onChange({
      ...config,
      tpdb: { ...tpdbCfg, ...patch },
    });
  };

  const handleTestTpdb = async () => {
    setTestingTpdb(true);
    setTpdbResult(null);
    try {
      const override: Partial<{
        base_url: string;
        api_key: string;
        timeout_sec: number;
      }> = {
        base_url: tpdbCfg.base_url.trim(),
        timeout_sec: tpdbCfg.timeout_sec,
      };
      if (tpdbApiKeyInput.trim() && tpdbApiKeyInput.trim() !== CLEAR_SECRET_SENTINEL) {
        override.api_key = tpdbApiKeyInput.trim();
      }
      const res = await api.testTPDB(override);
      setTpdbResult(res);
      if (res.ok) {
        toast.success('ThePornDB 已连接', res.sample_title || res.message);
      } else {
        toast.error('ThePornDB 连接失败', res.message);
      }
    } catch (err) {
      toast.error(
        '测试 ThePornDB 失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setTestingTpdb(false);
    }
  };

  const handleTestMetaTube = async () => {
    setTestingMetaTube(true);
    setMetatubeResult(null);
    try {
      const override: Partial<{
        enabled: boolean;
        base_url: string;
        token: string;
        timeout_sec: number;
        provider_priority: string[];
      }> = {
        enabled: config.metatube.enabled,
        base_url: config.metatube.base_url.trim(),
        timeout_sec: config.metatube.timeout_sec,
        provider_priority: config.metatube.provider_priority,
      };
      if (metatubeTokenInput.trim()) {
        override.token = metatubeTokenInput.trim();
      }
      const res = await api.testMetaTube(override);
      setMetatubeResult(res);
      if (res.ok && res.scrape_ok !== false) {
        toast.success(
          'MetaTube 已连接，可获取影片资料',
          res.scrape_message || res.message,
        );
      } else if (res.ok && res.scrape_ok === false) {
        toast.warning('已连接 MetaTube，获取影片资料失败', res.scrape_message);
      } else {
        toast.error('MetaTube 服务不可用', res.message);
      }
    } catch (err) {
      toast.error(
        '测试 MetaTube 失败',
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
            测试 MetaTube
          </Button>
        }
      >
        <div>
          <SwitchRow
            title="从 MetaTube 获取资料"
            desc="关闭后只使用文件名里的编号和标题。"
            checked={config.metatube.enabled}
            onChange={(v) => updateMetaTube({ enabled: v })}
            ariaLabel="从 MetaTube 获取资料"
          />
          <SwitchRow
            title="自动翻译标题"
            desc="使用翻译后的标题命名目录。"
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
              <SecretStatusExtra
                isSet={config.metatube.token_set}
                masked={config.metatube.token_masked}
                inputValue={metatubeTokenInput}
                onStageClear={() => onTokenChange(CLEAR_SECRET_SENTINEL)}
                onUndoClear={() => onTokenChange('')}
              />
            }
          >
            <TextInput
              id="cfg-mt-token"
              type="password"
              mono
              value={
                metatubeTokenInput === CLEAR_SECRET_SENTINEL ? '' : metatubeTokenInput
              }
              onChange={(e) => onTokenChange(e.target.value)}
              placeholder={
                metatubeTokenInput === CLEAR_SECRET_SENTINEL
                  ? '保存后清空，输入新值可替换'
                  : config.metatube.token_set
                    ? '留空保持不变'
                    : '无需登录时留空'
              }
            />
          </Field>

          <Field label="找不到资料时" htmlFor="cfg-mt-fail">
            <SelectInput
              id="cfg-mt-fail"
              value={config.metatube.on_scrape_fail}
              onChange={(e) =>
                updateMetaTube({
                  on_scrape_fail: e.target.value as OnScrapeFailPolicy,
                })
              }
            >
              <option value="review">移到待确认</option>
              <option value="fallback_number">只用编号入库</option>
              <option value="skip">跳过</option>
            </SelectInput>
          </Field>

          <Field label="请求超时" htmlFor="cfg-mt-timeout">
            <NumberUnit
              id="cfg-mt-timeout"
              min={3}
              max={120}
              fallback={20}
              value={config.metatube.timeout_sec}
              unit="秒"
              onChange={(v) => updateMetaTube({ timeout_sec: Math.max(3, v) })}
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
                ? 'MetaTube 连接失败'
                : metatubeResult.scrape_ok === false
                  ? '已连接 MetaTube，获取资料超时'
                  : 'MetaTube 已连接，可获取影片资料'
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

      <details className="setup-fold">
        <summary>资料源顺序</summary>
        <Block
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
      </details>

      <Divider />

      <Block
        title="ThePornDB"
        actions={
          <Button
            size="sm"
            loading={testingTpdb}
            onClick={() => void handleTestTpdb()}
          >
            <TestTube2 size={14} aria-hidden="true" />
            测试 TPDB
          </Button>
        }
      >
        <div>
          <SwitchRow
            title="从 ThePornDB 获取资料"
            checked={tpdbCfg.enabled}
            onChange={(v) => updateTpdb({ enabled: v })}
            ariaLabel="从 ThePornDB 获取资料"
          />
        </div>

        <div className="field-grid">
          <div className="field-span-2">
            <Field label="服务地址" htmlFor="cfg-tpdb-url">
              <TextInput
                id="cfg-tpdb-url"
                type="text"
                mono
                value={tpdbCfg.base_url}
                onChange={(e) => updateTpdb({ base_url: e.target.value })}
                placeholder="https://api.theporndb.net"
              />
            </Field>
          </div>

          <Field
            label="API Token"
            htmlFor="cfg-tpdb-key"
            extra={
              <SecretStatusExtra
                isSet={tpdbCfg.api_key_set}
                masked={tpdbCfg.api_key_masked}
                inputValue={tpdbApiKeyInput}
                onStageClear={() => onTpdbApiKeyChange(CLEAR_SECRET_SENTINEL)}
                onUndoClear={() => onTpdbApiKeyChange('')}
              />
            }
          >
            <TextInput
              id="cfg-tpdb-key"
              type="password"
              mono
              value={tpdbApiKeyInput === CLEAR_SECRET_SENTINEL ? '' : tpdbApiKeyInput}
              onChange={(e) => onTpdbApiKeyChange(e.target.value)}
              placeholder={
                tpdbApiKeyInput === CLEAR_SECRET_SENTINEL
                  ? '保存后清空，输入新值可替换'
                  : tpdbCfg.api_key_set
                    ? '留空保持不变'
                    : 'Bearer API Token'
              }
            />
          </Field>

          <Field label="请求超时" htmlFor="cfg-tpdb-timeout">
            <NumberUnit
              id="cfg-tpdb-timeout"
              min={3}
              max={120}
              fallback={30}
              value={tpdbCfg.timeout_sec}
              unit="秒"
              onChange={(v) => updateTpdb({ timeout_sec: Math.max(3, v) })}
            />
          </Field>
        </div>

        {tpdbResult ? (
          <ResultNote
            tone={tpdbResult.ok ? 'ok' : 'danger'}
            title={`${tpdbResult.ok ? 'ThePornDB 连接成功' : 'ThePornDB 连接失败'} · ${tpdbResult.message}`}
          >
            {tpdbResult.sample_title ? (
              <span className="t-meta u-break-word">
                示例片名：{tpdbResult.sample_title}
              </span>
            ) : null}
          </ResultNote>
        ) : null}
      </Block>
    </>
  );
}
