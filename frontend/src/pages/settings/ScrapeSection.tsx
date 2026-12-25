import { useEffect, useRef, useState } from 'react';
import {
  CheckCircle2,
  Code2,
  Eraser,
  Eye,
  EyeOff,
  Languages,
  Plus,
  RotateCcw,
  TestTube2,
  Trash2,
} from 'lucide-react';
import { TagListInput } from '../../components/TagListInput';
import { useToast } from '../../components/Toast';
import { Badge, Button, InlineRow, Stack } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  CustomPluginConfig,
  OnScrapeFailPolicy,
  ProviderConfigPatch,
  PublicAppConfig,
  PublicProviderConfig,
  PublicScraperConfig,
  PublicTPDBConfig,
  PublicTranslatorConfig,
  ScraperConfigPatch,
  ScraperPluginTestResponse,
  ScraperProviderTestResult,
  ScraperTestResponse,
  TranslatorConfigPatch,
  TranslatorProvider,
  TranslatorTestResponse,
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
  Switch,
  SwitchRow,
  TextArea,
  TextInput,
} from './fields';
import { DEFAULT_PROVIDERS, ProviderPriorityList } from './ProviderPriorityList';

export type ScrapeSectionMode = 'full' | 'sources' | 'translate' | 'plugins';

export interface ProviderSecretInputs {
  api_key: string;
  token: string;
  cookie: string;
}

export const EMPTY_PROVIDER_SECRET: ProviderSecretInputs = {
  api_key: '',
  token: '',
  cookie: '',
};

export const DEFAULT_TPDB_CONFIG: PublicTPDBConfig = {
  enabled: false,
  base_url: 'https://api.theporndb.net',
  api_key_set: false,
  api_key_masked: '',
  timeout_sec: 30,
};

const DEFAULT_PROVIDER_ENTRY = (
  base_url = '',
  enabled = true,
  timeout_sec = 25,
): PublicProviderConfig => ({
  enabled,
  base_url,
  api_key_set: false,
  api_key_masked: '',
  token_set: false,
  token_masked: '',
  cookie_set: false,
  cookie_masked: '',
  timeout_sec,
  rate_limit_rps: 0,
});

export const DEFAULT_BUILTIN_PROVIDERS: Record<string, PublicProviderConfig> = {
  JAVDB: DEFAULT_PROVIDER_ENTRY('https://javdb.com', true, 25),
  JAVBUS: DEFAULT_PROVIDER_ENTRY('https://www.javbus.com', true, 25),
  AVBASE: DEFAULT_PROVIDER_ENTRY('https://www.avbase.net', true, 25),
  FC2: DEFAULT_PROVIDER_ENTRY('https://adult.contents.fc2.com', true, 25),
  '1PONDO': DEFAULT_PROVIDER_ENTRY('https://www.1pondo.tv', true, 25),
  CARIBBEANCOM: DEFAULT_PROVIDER_ENTRY('https://www.caribbeancom.com', true, 25),
  HEYZO: DEFAULT_PROVIDER_ENTRY('https://www.heyzo.com', true, 25),
  FANZA: DEFAULT_PROVIDER_ENTRY('https://www.dmm.co.jp', false, 25),
  MGS: DEFAULT_PROVIDER_ENTRY('https://www.mgstage.com', false, 25),
  TPDB: DEFAULT_PROVIDER_ENTRY('https://api.theporndb.net', false, 30),
  STASHDB: DEFAULT_PROVIDER_ENTRY('https://stashdb.org', false, 30),
  LOCAL_NFO: DEFAULT_PROVIDER_ENTRY('', true, 5),
};

export const DEFAULT_SCRAPER_CONFIG: PublicScraperConfig = {
  enabled: true,
  timeout_sec: 30,
  proxy_url: '',
  user_agent: '',
  on_scrape_fail: 'review',
  cache_ttl_hours: 72,
  max_concurrency: 4,
  cooldown_sec: 60,
  provider_priority: [...DEFAULT_PROVIDERS],
  field_priorities: {},
  providers: DEFAULT_BUILTIN_PROVIDERS,
  custom_plugins: [],
  actor_alias_map: {},
  tag_alias_map: {},
  tag_blacklist: [],
  actor_blacklist: [],
};

export const DEFAULT_TRANSLATOR_CONFIG: PublicTranslatorConfig = {
  enabled: false,
  provider: 'google',
  base_url: '',
  api_key_set: false,
  api_key_masked: '',
  model: '',
  target_lang: 'zh-CN',
  translate_title: true,
  translate_summary: true,
  timeout_sec: 20,
  preserve_actors: true,
  glossary: {},
  custom_method: '',
  custom_headers: {},
  custom_body_template: '',
  custom_response_path: '',
};

const PROVIDER_META: Record<
  string,
  { desc: string; authHint?: string; supportsAuth?: boolean }
> = {
  JAVDB: { desc: 'JAVDB 番号与高覆盖标签/演员源（不锁区，可选 Cookie 绕过验证）', supportsAuth: true },
  JAVBUS: { desc: 'JAVBUS 番号、封面与剧照源（不锁区，已内置年龄确认 Cookie）', supportsAuth: true },
  AVBASE: { desc: 'AVBASE 番号关联与发行商检索源（不锁区）' },
  FC2: { desc: 'FC2-PPV 素人作品专用源（不锁区）' },
  '1PONDO': { desc: '一本道无码（1Pondo JSON/详情）' },
  CARIBBEANCOM: { desc: '加勒比无码（Caribbeancom）' },
  HEYZO: { desc: 'HEYZO 无码数据源' },
  FANZA: { desc: 'DMM / FANZA 官方主源（需日本节点，默认关闭；支持 API ID / Token 或页面抓取）', supportsAuth: true },
  MGS: { desc: 'MGStage / 素人 300MIUM 等厂牌源（部分节点锁日本，默认关闭）' },
  TPDB: { desc: 'ThePornDB 欧美/场景元数据（需 Bearer API Key）', supportsAuth: true },
  STASHDB: { desc: 'StashDB GraphQL（支持指纹/欧美场景，需 API Key）', supportsAuth: true },
  LOCAL_NFO: { desc: '本地目录已有 movie.nfo 优先复用' },
};

const FIELD_PRIORITY_ROWS: ReadonlyArray<{ field: string; label: string; hint: string }> = [
  { field: 'title', label: '影片标题 (title)', hint: '例如 FANZA, JAVDB, JAVBUS' },
  { field: 'original_title', label: '原始标题 (original_title)', hint: '保留未翻译原文来源' },
  { field: 'summary', label: '剧情简介 (summary)', hint: '例如 FANZA, MGS' },
  { field: 'actors', label: '演员名单 (actors)', hint: '例如 JAVDB, AVBASE, FANZA' },
  { field: 'poster', label: '海报与封面 (poster)', hint: '控制 poster/hd_poster 合并顺序' },
  { field: 'genres', label: '标签与类型 (genres)', hint: '例如 JAVDB, FANZA' },
  { field: 'score', label: '评分 (score)', hint: '例如 JAVDB, FANZA' },
  { field: 'release_date', label: '发行日期 (release_date)', hint: '例如 FANZA, JAVBUS' },
];

function mapToLines(map: Record<string, string> | undefined): string {
  if (!map) return '';
  return Object.entries(map)
    .map(([k, v]) => `${k}=${v}`)
    .join('\n');
}

function linesToMap(raw: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const eq = trimmed.indexOf('=');
    if (eq <= 0) continue;
    const k = trimmed.slice(0, eq).trim();
    const v = trimmed.slice(eq + 1).trim();
    if (k && v) out[k] = v;
  }
  return out;
}

function KeyValueMapEditor({
  id,
  label,
  hint,
  placeholder,
  value,
  rows = 3,
  onChange,
}: {
  id: string;
  label: string;
  hint?: string;
  placeholder?: string;
  value: Record<string, string> | undefined;
  rows?: number;
  onChange: (next: Record<string, string>) => void;
}) {
  const serialized = mapToLines(value);
  const [text, setText] = useState(serialized);
  const lastCommitted = useRef(serialized);

  useEffect(() => {
    if (serialized !== lastCommitted.current) {
      lastCommitted.current = serialized;
      setText(serialized);
    }
  }, [serialized]);

  const commit = (raw: string) => {
    const parsed = linesToMap(raw);
    lastCommitted.current = mapToLines(parsed);
    onChange(parsed);
  };

  return (
    <Field label={label} htmlFor={id} hint={hint}>
      <TextArea
        id={id}
        rows={rows}
        mono
        value={text}
        placeholder={placeholder}
        onChange={(e) => {
          setText(e.target.value);
          commit(e.target.value);
        }}
        onBlur={() => setText(mapToLines(linesToMap(text)))}
      />
    </Field>
  );
}

function isSensitiveHeaderName(key: string): boolean {
  const lower = key.trim().toLowerCase();
  if (!lower) return false;
  if (
    lower === 'authorization' ||
    lower === 'cookie' ||
    lower === 'set-cookie' ||
    lower === 'proxy-authorization' ||
    lower === 'x-api-key'
  ) {
    return true;
  }
  return (
    lower.includes('token') ||
    lower.includes('key') ||
    lower.includes('secret') ||
    lower.includes('password') ||
    lower.includes('cookie')
  );
}

function isMaskedHeaderValue(raw: string): boolean {
  return raw.includes('••••') || raw.includes('******');
}

function hasResidualMaskChars(initialMaskedValue: string, nextVal: string): boolean {
  if (isMaskedHeaderValue(nextVal)) return true;
  if (initialMaskedValue.includes('•') && nextVal.includes('•')) return true;
  if (initialMaskedValue.includes('******') && nextVal.includes('*****')) return true;
  return false;
}

function extractReplacementFromMaskedEdit(
  prevMasked: string,
  nextVal: string,
): string {
  let prefix = 0;
  const minLen = Math.min(prevMasked.length, nextVal.length);
  while (prefix < minLen && prevMasked[prefix] === nextVal[prefix]) {
    prefix += 1;
  }
  let suffix = 0;
  while (
    suffix < minLen - prefix &&
    prevMasked[prevMasked.length - 1 - suffix] ===
      nextVal[nextVal.length - 1 - suffix]
  ) {
    suffix += 1;
  }
  const inserted = nextVal.slice(prefix, nextVal.length - suffix);
  if (!inserted || hasResidualMaskChars(prevMasked, inserted)) {
    return '';
  }
  return inserted;
}

interface HeaderRowItem {
  id: string;
  key: string;
  value: string;
  reveal: boolean;
  wasMasked: boolean;
  initialKey: string;
  initialMaskedValue: string;
}

function HeaderMapEditor({
  id,
  label,
  hint,
  keyPlaceholder = 'Header 名称，如 Authorization',
  valuePlaceholder = 'Header 值',
  value,
  resetKey,
  onChange,
}: {
  id: string;
  label: string;
  hint?: string;
  keyPlaceholder?: string;
  valuePlaceholder?: string;
  value: Record<string, string> | undefined;
  resetKey?: number | string;
  onChange: (next: Record<string, string>) => void;
}) {
  const rowSeqRef = useRef(0);
  const toRows = (map: Record<string, string> | undefined): HeaderRowItem[] =>
    Object.entries(map ?? {}).map(([k, v]) => {
      const masked = isMaskedHeaderValue(v);
      return {
        id: `hdr-${++rowSeqRef.current}`,
        key: k,
        value: v,
        reveal: false,
        wasMasked: masked,
        initialKey: masked ? k.trim().toLowerCase() : '',
        initialMaskedValue: masked ? v : '',
      };
    });

  const isUnmodifiedMaskedRow = (r: HeaderRowItem): boolean =>
    r.wasMasked &&
    r.initialKey !== '' &&
    r.key.trim().toLowerCase() === r.initialKey &&
    r.value.trim() === r.initialMaskedValue.trim();

  const isResidualMaskedRow = (r: HeaderRowItem): boolean => {
    const trimmed = r.value.trim();
    if (!trimmed) return false;
    if (!isMaskedHeaderValue(trimmed)) return false;
    return !isUnmodifiedMaskedRow(r);
  };

  const serialized = JSON.stringify(value ?? {});
  const lastCommittedRef = useRef(serialized);
  const lastResetKeyRef = useRef(resetKey);
  const [rows, setRows] = useState<HeaderRowItem[]>(() => toRows(value));

  useEffect(() => {
    const resetChanged = resetKey !== lastResetKeyRef.current;
    if (resetChanged || serialized !== lastCommittedRef.current) {
      lastResetKeyRef.current = resetKey;
      lastCommittedRef.current = serialized;
      setRows(toRows(value));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serialized, resetKey]);

  const commitRows = (nextRows: HeaderRowItem[]) => {
    setRows(nextRows);
    const out: Record<string, string> = {};
    for (const r of nextRows) {
      const k = r.key.trim();
      const v = r.value.trim();
      if (!k || !v) continue;
      if (isResidualMaskedRow(r)) continue;
      out[k] = v;
    }
    lastCommittedRef.current = JSON.stringify(out);
    onChange(out);
  };

  const hasEmptyValueRow = rows.some(
    (r) => r.key.trim() !== '' && r.value.trim() === '',
  );
  const hasResidualMaskRow = rows.some(isResidualMaskedRow);

  return (
    <Field
      label={label}
      htmlFor={id}
      hint={
        hint ??
        '含 Authorization / Cookie / Token / Key / Secret 等敏感请求头默认以密码框掩码显示；已脱敏项保持原占位符不变即保留原值，输入新值覆盖，点击右侧删除移除该项。'
      }
      extra={
        <Button
          size="xs"
          variant="ghost"
          onClick={() =>
            setRows((prev) => [
              ...prev,
              {
                id: `hdr-${++rowSeqRef.current}`,
                key: '',
                value: '',
                reveal: false,
                wasMasked: false,
                initialKey: '',
                initialMaskedValue: '',
              },
            ])
          }
        >
          <Plus size={12} aria-hidden="true" />
          添加请求头
        </Button>
      }
    >
      <Stack gap="2" id={id}>
        {rows.length === 0 ? (
          <span className="t-meta">暂无自定义请求头，点击右上角「添加请求头」新增。</span>
        ) : (
          rows.map((row, index) => {
            const sensitive = isSensitiveHeaderName(row.key);
            const stillMasked = isUnmodifiedMaskedRow(row);
            return (
              <InlineRow key={row.id} gap="2" wrap>
                <input
                  type="text"
                  className="input is-sm mono"
                  style={{ width: '12rem', flex: '0 1 12rem' }}
                  aria-label={`${label} 名称 ${index + 1}`}
                  placeholder={keyPlaceholder}
                  value={row.key}
                  onChange={(e) => {
                    const nextKey = e.target.value;
                    const next = rows.map((r) => {
                      if (r.id !== row.id) return r;
                      if (
                        r.wasMasked &&
                        nextKey.trim().toLowerCase() !== r.initialKey
                      ) {
                        return {
                          ...r,
                          key: nextKey,
                          value: '',
                          wasMasked: false,
                          initialKey: '',
                          initialMaskedValue: '',
                        };
                      }
                      return { ...r, key: nextKey };
                    });
                    commitRows(next);
                  }}
                />
                <input
                  type={sensitive && !row.reveal ? 'password' : 'text'}
                  className="input is-sm mono u-flex-1"
                  aria-label={`${label} 值 ${index + 1}`}
                  placeholder={
                    row.wasMasked || row.key.trim() !== ''
                      ? '输入新值覆盖，或点击右侧删除'
                      : valuePlaceholder
                  }
                  title={
                    stillMasked
                      ? '保持原脱敏占位符表示保留不变；输入新值表示覆盖，点击右侧删除移除该项'
                      : undefined
                  }
                  value={row.value}
                  onChange={(e) => {
                    const rawNextVal = e.target.value;
                    const next = rows.map((r) => {
                      if (r.id !== row.id) return r;
                      if (r.wasMasked && rawNextVal !== r.initialMaskedValue) {
                        const cleanedVal = hasResidualMaskChars(
                          r.initialMaskedValue,
                          rawNextVal,
                        )
                          ? extractReplacementFromMaskedEdit(
                              r.initialMaskedValue,
                              rawNextVal,
                            )
                          : rawNextVal;
                        return {
                          ...r,
                          value: cleanedVal,
                          wasMasked: false,
                          initialKey: '',
                          initialMaskedValue: '',
                        };
                      }
                      return { ...r, value: rawNextVal };
                    });
                    commitRows(next);
                  }}
                />
                {sensitive ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    aria-label={row.reveal ? '隐藏请求头值' : '显示请求头值'}
                    title={row.reveal ? '隐藏敏感值' : '显示敏感值'}
                    onClick={() =>
                      setRows((prev) =>
                        prev.map((r) =>
                          r.id === row.id ? { ...r, reveal: !r.reveal } : r,
                        ),
                      )
                    }
                  >
                    {row.reveal ? (
                      <EyeOff size={13} aria-hidden="true" />
                    ) : (
                      <Eye size={13} aria-hidden="true" />
                    )}
                  </Button>
                ) : null}
                <Button
                  size="xs"
                  variant="ghost"
                  aria-label={`删除请求头 ${row.key || index + 1}`}
                  onClick={() => commitRows(rows.filter((r) => r.id !== row.id))}
                >
                  <Trash2 size={13} aria-hidden="true" />
                </Button>
              </InlineRow>
            );
          })
        )}
        {hasEmptyValueRow ? (
          <span className="t-meta u-warn">
            值为空的请求头保存时将被删除；如需覆盖请输入新值，如需移除可点击右侧删除按钮。
          </span>
        ) : null}
        {hasResidualMaskRow ? (
          <span className="t-meta u-warn">
            检测到残缺掩码占位符，保存时将忽略该项；请重新输入完整的明文请求头值。
          </span>
        ) : null}
      </Stack>
    </Field>
  );
}

export function buildScraperDraftPatch(
  scraper: PublicScraperConfig,
  providerSecrets: Record<string, ProviderSecretInputs>,
): ScraperConfigPatch {
  const providersPatch: Record<string, ProviderConfigPatch> = {};
  for (const [id, p] of Object.entries(scraper.providers ?? {})) {
    const sec = providerSecrets[id];
    const pp: ProviderConfigPatch = {
      enabled: p.enabled,
      base_url: p.base_url,
      timeout_sec: p.timeout_sec,
      rate_limit_rps: p.rate_limit_rps,
    };
    if (sec?.api_key.trim()) pp.api_key = sec.api_key.trim();
    if (sec?.token.trim()) pp.token = sec.token.trim();
    if (sec?.cookie.trim()) pp.cookie = sec.cookie.trim();
    providersPatch[id] = pp;
  }
  return {
    enabled: scraper.enabled,
    timeout_sec: scraper.timeout_sec,
    proxy_url: scraper.proxy_url,
    user_agent: scraper.user_agent,
    on_scrape_fail: scraper.on_scrape_fail,
    cache_ttl_hours: scraper.cache_ttl_hours,
    max_concurrency: scraper.max_concurrency,
    cooldown_sec: scraper.cooldown_sec,
    provider_priority: scraper.provider_priority,
    field_priorities: scraper.field_priorities,
    providers: providersPatch,
    custom_plugins: scraper.custom_plugins,
    actor_alias_map: scraper.actor_alias_map,
    tag_alias_map: scraper.tag_alias_map,
    tag_blacklist: scraper.tag_blacklist,
    actor_blacklist: scraper.actor_blacklist ?? [],
  };
}

export function buildTranslatorDraftPatch(
  tr: PublicTranslatorConfig,
  apiKeyInput: string,
): TranslatorConfigPatch {
  const patch: TranslatorConfigPatch = {
    enabled: tr.enabled,
    provider: tr.provider,
    base_url: tr.base_url,
    model: tr.model,
    target_lang: tr.target_lang,
    translate_title: tr.translate_title,
    translate_summary: tr.translate_summary,
    timeout_sec: tr.timeout_sec,
    preserve_actors: tr.preserve_actors,
    glossary: tr.glossary,
    custom_method: tr.custom_method ?? '',
    custom_headers: tr.custom_headers ?? {},
    custom_body_template: tr.custom_body_template ?? '',
    custom_response_path: tr.custom_response_path ?? '',
  };
  if (apiKeyInput.trim()) {
    patch.api_key = apiKeyInput.trim();
  }
  return patch;
}

export interface ScrapeSectionProps {
  mode?: ScrapeSectionMode;
  config: PublicAppConfig;
  resetKey?: number | string;
  providerSecrets: Record<string, ProviderSecretInputs>;
  tpdbApiKeyInput: string;
  translatorApiKeyInput: string;
  openapiWebhookSecretInput?: string;
  onChange: (next: PublicAppConfig) => void;
  onProviderSecretChange: (
    providerId: string,
    field: keyof ProviderSecretInputs,
    val: string,
  ) => void;
  onTpdbApiKeyChange: (val: string) => void;
  onTranslatorApiKeyChange: (val: string) => void;
  onOpenapiWebhookSecretChange?: (val: string) => void;
}

export function ScrapeSection({
  mode = 'full',
  config,
  resetKey,
  providerSecrets,
  tpdbApiKeyInput,
  translatorApiKeyInput,
  onChange,
  onProviderSecretChange,
  onTpdbApiKeyChange,
  onTranslatorApiKeyChange,
}: ScrapeSectionProps) {
  const toast = useToast();

  const scraper: PublicScraperConfig = {
    ...DEFAULT_SCRAPER_CONFIG,
    ...(config.scraper ?? {}),
    providers: {
      ...DEFAULT_BUILTIN_PROVIDERS,
      ...(config.scraper?.providers ?? {}),
    },
    field_priorities: config.scraper?.field_priorities ?? {},
    custom_plugins: config.scraper?.custom_plugins ?? [],
    actor_alias_map: config.scraper?.actor_alias_map ?? {},
    tag_alias_map: config.scraper?.tag_alias_map ?? {},
    tag_blacklist: config.scraper?.tag_blacklist ?? [],
    actor_blacklist: config.scraper?.actor_blacklist ?? [],
  };

  const translator: PublicTranslatorConfig = {
    ...DEFAULT_TRANSLATOR_CONFIG,
    ...(config.translator ?? {}),
    glossary: config.translator?.glossary ?? {},
    custom_headers: config.translator?.custom_headers ?? {},
  };

  const tpdbCfg: PublicTPDBConfig = {
    ...DEFAULT_TPDB_CONFIG,
    ...(config.tpdb ?? {}),
  };

  const [testingBatch, setTestingBatch] = useState(false);
  const [batchResult, setBatchResult] = useState<ScraperTestResponse | null>(null);
  const [testingProvId, setTestingProvId] = useState<string | null>(null);
  const [provTestSample, setProvTestSample] = useState('SSIS-816');
  const [provResults, setProvResults] = useState<Record<string, ScraperProviderTestResult>>({});
  const [clearingCache, setClearingCache] = useState(false);

  const [translatorSample, setTranslatorSample] = useState('新人女優デビュー作品');
  const [testingTranslator, setTestingTranslator] = useState(false);
  const [translatorResult, setTranslatorResult] = useState<TranslatorTestResponse | null>(null);

  const [pluginTestSamples, setPluginTestSamples] = useState<Record<string, string>>({});
  const [testingPluginKey, setTestingPluginKey] = useState<string | null>(null);
  const [pluginResults, setPluginResults] = useState<Record<string, ScraperPluginTestResponse>>({});
  const pluginKeySeqRef = useRef(0);
  const pluginKeysRef = useRef<string[]>([]);

  while (pluginKeysRef.current.length < scraper.custom_plugins.length) {
    pluginKeysRef.current.push(`plugin-${++pluginKeySeqRef.current}`);
  }
  if (pluginKeysRef.current.length > scraper.custom_plugins.length) {
    pluginKeysRef.current.length = scraper.custom_plugins.length;
  }

  const updateScraper = (patch: Partial<PublicScraperConfig>) => {
    onChange({
      ...config,
      scraper: { ...scraper, ...patch },
    });
  };

  const updateProvider = (id: string, patch: Partial<PublicProviderConfig>) => {
    const cur = scraper.providers[id] ?? DEFAULT_PROVIDER_ENTRY();
    const nextProviders = {
      ...scraper.providers,
      [id]: { ...cur, ...patch },
    };
    const nextCfg: PublicAppConfig = {
      ...config,
      scraper: {
        ...scraper,
        providers: nextProviders,
      },
    };
    if (id === 'TPDB') {
      nextCfg.tpdb = {
        ...tpdbCfg,
        enabled: nextProviders.TPDB?.enabled ?? tpdbCfg.enabled,
        base_url: nextProviders.TPDB?.base_url ?? tpdbCfg.base_url,
        timeout_sec: nextProviders.TPDB?.timeout_sec ?? tpdbCfg.timeout_sec,
      };
    }
    onChange(nextCfg);
  };

  const updateTranslator = (patch: Partial<PublicTranslatorConfig>) => {
    onChange({
      ...config,
      translator: { ...translator, ...patch },
    });
  };

  const effectiveSecrets: Record<string, ProviderSecretInputs> = {
    ...providerSecrets,
    ...(tpdbApiKeyInput
      ? {
          TPDB: {
            ...(providerSecrets.TPDB ?? EMPTY_PROVIDER_SECRET),
            api_key: tpdbApiKeyInput,
          },
        }
      : {}),
  };

  const handleTestAll = async () => {
    setTestingBatch(true);
    setBatchResult(null);
    try {
      const res = await api.testScraper({
        sample: provTestSample.trim() || undefined,
        scraper: buildScraperDraftPatch(scraper, effectiveSecrets),
        tpdb: {
          enabled: tpdbCfg.enabled,
          base_url: tpdbCfg.base_url,
          timeout_sec: tpdbCfg.timeout_sec,
          ...(tpdbApiKeyInput.trim() ? { api_key: tpdbApiKeyInput.trim() } : {}),
        },
      });
      setBatchResult(res);
      const nextMap: Record<string, ScraperProviderTestResult> = { ...provResults };
      for (const item of res.results ?? []) {
        nextMap[item.provider] = item;
      }
      setProvResults(nextMap);
      if (res.ok) toast.success('刮削源测试完成', res.message);
      else toast.warning('刮削源测试完成', res.message);
    } catch (err) {
      toast.error('测试刮削源失败', err instanceof Error ? err.message : undefined);
    } finally {
      setTestingBatch(false);
    }
  };

  const handleTestSingleProvider = async (id: string) => {
    setTestingProvId(id);
    try {
      const res = await api.testScraper({
        provider: id,
        sample: provTestSample.trim() || undefined,
        scraper: buildScraperDraftPatch(scraper, effectiveSecrets),
        tpdb: {
          enabled: tpdbCfg.enabled,
          base_url: tpdbCfg.base_url,
          timeout_sec: tpdbCfg.timeout_sec,
          ...(tpdbApiKeyInput.trim() ? { api_key: tpdbApiKeyInput.trim() } : {}),
        },
      });
      const item =
        res.result ??
        res.results?.find((r) => r.provider.toUpperCase() === id.toUpperCase()) ??
        res.results?.[0];
      if (item) {
        setProvResults((prev) => ({ ...prev, [id]: item }));
        if (item.ok) toast.success(`${id} 连接正常`, item.title || item.message);
        else toast.error(`${id} 测试失败`, item.message || res.message);
      } else {
        const msg = (res.message || '').trim() || (res.ok ? '测试完成' : '测试失败');
        const fallbackItem: ScraperProviderTestResult = {
          provider: id,
          ok: Boolean(res.ok),
          message: msg,
          latency_ms: 0,
          candidates: 0,
        };
        setProvResults((prev) => ({ ...prev, [id]: fallbackItem }));
        if (res.ok) toast.success(`${id} 连接正常`, msg);
        else toast.error(`${id} 测试失败`, msg);
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : '测试请求失败';
      setProvResults((prev) => ({
        ...prev,
        [id]: {
          provider: id,
          ok: false,
          message: msg,
          latency_ms: 0,
          candidates: 0,
        },
      }));
      toast.error(`测试 ${id} 失败`, msg);
    } finally {
      setTestingProvId(null);
    }
  };

  const handleClearCache = async () => {
    setClearingCache(true);
    try {
      const res = await api.clearScraperCache();
      toast.success('刮削缓存已清理', `共清除 ${res.deleted} 条缓存`);
    } catch (err) {
      toast.error('清理缓存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setClearingCache(false);
    }
  };

  const handleTestTranslator = async () => {
    setTestingTranslator(true);
    setTranslatorResult(null);
    try {
      const patch = buildTranslatorDraftPatch(translator, translatorApiKeyInput);
      const res = await api.testTranslator({
        text: translatorSample.trim() || '新人女優デビュー作品',
        translator: patch,
      });
      setTranslatorResult(res);
      if (res.ok) toast.success('翻译测试成功', res.translated || res.message);
      else toast.error('翻译测试失败', res.message);
    } catch (err) {
      toast.error('测试翻译失败', err instanceof Error ? err.message : undefined);
    } finally {
      setTestingTranslator(false);
    }
  };

  const handleAddPlugin = () => {
    const idx = scraper.custom_plugins.length + 1;
    const nextPlugin: CustomPluginConfig = {
      id: `custom_${idx}`,
      name: `自定义插件 ${idx}`,
      enabled: true,
      kind: 'json_rule',
      base_url: '',
      url_template: 'https://example.com/api/search?q={{number}}',
      allowed_domains: ['example.com'],
      timeout_sec: 15,
      max_bytes: 1048576,
      headers: {},
      rules: {
        results_path: 'items',
        title: 'title',
        number: 'number',
      },
      script: '',
    };
    pluginKeysRef.current = [
      ...pluginKeysRef.current.slice(0, scraper.custom_plugins.length),
      `plugin-${++pluginKeySeqRef.current}`,
    ];
    updateScraper({ custom_plugins: [...scraper.custom_plugins, nextPlugin] });
  };

  const updatePlugin = (index: number, patch: Partial<CustomPluginConfig>) => {
    updateScraper({
      custom_plugins: scraper.custom_plugins.map((pl, i) =>
        i === index ? { ...pl, ...patch } : pl,
      ),
    });
  };

  const removePlugin = (index: number) => {
    const removedKey = pluginKeysRef.current[index];
    pluginKeysRef.current = pluginKeysRef.current.filter((_, i) => i !== index);
    if (removedKey) {
      setPluginTestSamples((prev) => {
        if (!(removedKey in prev)) return prev;
        const next = { ...prev };
        delete next[removedKey];
        return next;
      });
      setPluginResults((prev) => {
        if (!(removedKey in prev)) return prev;
        const next = { ...prev };
        delete next[removedKey];
        return next;
      });
    }
    updateScraper({
      custom_plugins: scraper.custom_plugins.filter((_, i) => i !== index),
    });
  };

  const handleTestPlugin = async (
    pl: CustomPluginConfig,
    pluginKey: string,
    mode: 'validate' | 'live',
  ) => {
    setTestingPluginKey(pluginKey);
    try {
      const sample = (pluginTestSamples[pluginKey] ?? 'SSIS-816').trim();
      const res = await api.testScraperPlugin({
        plugin: pl,
        mode,
        sample: mode === 'live' ? sample || 'SSIS-816' : undefined,
      });
      setPluginResults((prev) => ({ ...prev, [pluginKey]: res }));
      if (res.ok) toast.success(`${pl.name || pl.id} ${mode === 'validate' ? '校验通过' : '实测成功'}`, res.message);
      else toast.error(`${pl.name || pl.id} 测试未通过`, res.message || res.error);
    } catch (err) {
      toast.error('插件测试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setTestingPluginKey(null);
    }
  };

  const providerOrder = Array.from(
    new Set([
      ...Object.keys(DEFAULT_BUILTIN_PROVIDERS),
      ...Object.keys(scraper.providers ?? {}),
    ]),
  );

  const customPluginIDs = scraper.custom_plugins
    .map((p) => p.id.trim().toUpperCase())
    .filter(Boolean);

  const providerEnabledMap: Record<string, boolean> = {};
  for (const [id, entry] of Object.entries(scraper.providers ?? {})) {
    providerEnabledMap[id.toUpperCase()] = Boolean(entry.enabled);
  }
  for (const pl of scraper.custom_plugins ?? []) {
    const pid = pl.id.trim().toUpperCase();
    if (pid) providerEnabledMap[pid] = Boolean(pl.enabled);
  }

  const fieldPriorityOverrideCount = Object.values(
    scraper.field_priorities ?? {},
  ).filter((list) => Array.isArray(list) && list.length > 0).length;

  const showSources = mode === 'full' || mode === 'sources';
  const showTranslate = mode === 'full' || mode === 'translate';
  const showPlugins = mode === 'full' || mode === 'sources' || mode === 'plugins';
  const enabledProviderCount = providerOrder.filter(
    (id) => (scraper.providers[id] ?? DEFAULT_PROVIDER_ENTRY()).enabled,
  ).length;

  return (
    <Stack gap="4" data-testid="scrape-settings-section" data-scrape-mode={mode}>
      {showSources ? (
        <>
          <Block
            title="多源刮削"
            actions={
              <InlineRow gap="2" wrap>
                <Button
                  size="sm"
                  variant="ghost"
                  loading={clearingCache}
                  onClick={() => void handleClearCache()}
                >
                  <Eraser size={14} aria-hidden="true" />
                  清空缓存
                </Button>
                <Button
                  size="sm"
                  loading={testingBatch}
                  data-testid="scraper-test-all-btn"
                  onClick={() => void handleTestAll()}
                >
                  <TestTube2 size={14} aria-hidden="true" />
                  测试已启用源
                </Button>
              </InlineRow>
            }
          >
        <SwitchRow
          title="启用多源刮削"
          desc="关闭后只使用文件名中的编号与标题进行整理。"
          checked={scraper.enabled}
          onChange={(v) => updateScraper({ enabled: v })}
          ariaLabel="启用多源刮削"
        />

        <div className="field-grid">
          <Field label="找不到资料时" htmlFor="cfg-scr-fail">
            <SelectInput
              id="cfg-scr-fail"
              value={scraper.on_scrape_fail}
              onChange={(e) =>
                updateScraper({ on_scrape_fail: e.target.value as OnScrapeFailPolicy })
              }
            >
              <option value="review">移到待确认</option>
              <option value="fallback_number">只用编号入库</option>
              <option value="skip">跳过</option>
            </SelectInput>
          </Field>

          <Field label="单源请求超时" htmlFor="cfg-scr-timeout">
            <NumberUnit
              id="cfg-scr-timeout"
              min={3}
              max={180}
              fallback={30}
              value={scraper.timeout_sec}
              unit="秒"
              onChange={(v) => updateScraper({ timeout_sec: v })}
            />
          </Field>

          <Field label="缓存有效期" htmlFor="cfg-scr-cache">
            <NumberUnit
              id="cfg-scr-cache"
              min={0}
              max={720}
              fallback={72}
              value={scraper.cache_ttl_hours}
              unit="小时"
              onChange={(v) => updateScraper({ cache_ttl_hours: v })}
            />
          </Field>

          <Field label="最大并发源数" htmlFor="cfg-scr-conc">
            <NumberUnit
              id="cfg-scr-conc"
              min={1}
              max={32}
              fallback={4}
              value={scraper.max_concurrency}
              unit="并发"
              onChange={(v) => updateScraper({ max_concurrency: v })}
            />
          </Field>

          <Field label="失败熔断冷却" htmlFor="cfg-scr-cd">
            <NumberUnit
              id="cfg-scr-cd"
              min={0}
              max={3600}
              fallback={60}
              value={scraper.cooldown_sec}
              unit="秒"
              onChange={(v) => updateScraper({ cooldown_sec: v })}
            />
          </Field>

          <Field label="测试示例番号" htmlFor="cfg-scr-sample">
            <TextInput
              id="cfg-scr-sample"
              type="text"
              mono
              value={provTestSample}
              onChange={(e) => setProvTestSample(e.target.value)}
              placeholder="SSIS-816"
            />
          </Field>

          <div className="field-span-2">
            <Field
              label="网络代理（Proxy URL）"
              htmlFor="cfg-scr-proxy"
              hint={
                scraper.proxy_url.includes('******')
                  ? '检测到代理密码掩码（******）：保留 ****** 仅修改地址或端口时将自动保留原密码；输入新密码可替换，清空或填 __CLEAR__ 可移除代理。'
                  : '支持 http://user:pass@host:port 或 socks5://...（含密码时保存后将以 ****** 掩码显示）。'
              }
            >
              <TextInput
                id="cfg-scr-proxy"
                type="text"
                mono
                value={scraper.proxy_url}
                onChange={(e) => updateScraper({ proxy_url: e.target.value })}
                placeholder="http://127.0.0.1:7890 或 socks5://127.0.0.1:1080"
              />
            </Field>
          </div>

          <div className="field-span-2">
            <Field label="自定义 User-Agent（可选）" htmlFor="cfg-scr-ua">
              <TextInput
                id="cfg-scr-ua"
                type="text"
                mono
                value={scraper.user_agent}
                onChange={(e) => updateScraper({ user_agent: e.target.value })}
                placeholder="留空使用内置浏览器 UA"
              />
            </Field>
          </div>
        </div>

        {batchResult ? (
          <ResultNote
            tone={batchResult.ok ? 'ok' : 'warn'}
            title={batchResult.message}
          >
            {batchResult.results?.length ? (
              <div className="u-flex u-wrap u-gap-2 u-mt-1">
                {batchResult.results.map((r) => (
                  <span
                    key={r.provider}
                    className={`badge mono ${r.ok ? 'b-ok' : 'b-danger'}`}
                    title={r.message}
                  >
                    {r.provider}: {r.ok ? `${r.latency_ms}ms` : '失败'}
                  </span>
                ))}
              </div>
            ) : null}
          </ResultNote>
        ) : null}
      </Block>

      <Divider />

      {/* 2. Per-Provider Config + Individual Test */}
      <Block title={`数据源（已启用 ${enabledProviderCount} / ${providerOrder.length}）`}>
        <div className="scraper-providers-grid" data-testid="scraper-providers-list">
          {providerOrder.map((id) => {
            const p = scraper.providers[id] ?? DEFAULT_PROVIDER_ENTRY();
            const meta = PROVIDER_META[id];
            const sec = providerSecrets[id] ?? EMPTY_PROVIDER_SECRET;
            const testRes = provResults[id];
            const isTPDB = id === 'TPDB';
            const apiKeyVal = isTPDB ? tpdbApiKeyInput : sec.api_key;
            const apiKeySet = isTPDB ? (tpdbCfg.api_key_set || p.api_key_set) : p.api_key_set;
            const apiKeyMasked = isTPDB ? (tpdbCfg.api_key_masked || p.api_key_masked) : p.api_key_masked;
            const setApiKey = (val: string) => {
              if (isTPDB) onTpdbApiKeyChange(val);
              onProviderSecretChange(id, 'api_key', val);
            };
            const hasAuthConfigured = Boolean(apiKeySet || p.token_set || p.cookie_set);

            return (
              <div
                key={id}
                className={`scraper-provider-card${p.enabled ? ' is-enabled' : ''}`}
                data-testid={`provider-card-${id}`}
              >
                <InlineRow justify="between" gap="2" wrap>
                  <InlineRow gap="2" wrap>
                    <Switch
                      checked={p.enabled}
                      onChange={(next) => updateProvider(id, { enabled: next })}
                      ariaLabel={`启用 ${id}`}
                    />
                    <span className="t-item mono u-fw-semibold">{id}</span>
                    {hasAuthConfigured ? <Badge variant="ok">已配凭据</Badge> : null}
                  </InlineRow>
                  <InlineRow gap="2">
                    {testRes ? (
                      <Badge variant={testRes.ok ? 'ok' : 'danger'}>
                        <span title={testRes.message}>
                          {testRes.ok
                            ? `正常 ${testRes.latency_ms}ms`
                            : `失败: ${testRes.message.slice(0, 18)}`}
                        </span>
                      </Badge>
                    ) : null}
                    <Button
                      size="xs"
                      loading={testingProvId === id}
                      onClick={() => void handleTestSingleProvider(id)}
                      data-testid={`provider-test-${id}`}
                    >
                      <TestTube2 size={13} aria-hidden="true" />
                      测试
                    </Button>
                  </InlineRow>
                </InlineRow>

                {meta ? <span className="t-meta">{meta.desc}</span> : null}

                {testRes?.ok && testRes.title ? (
                  <span className="t-meta trunc" title={testRes.title}>
                    实测命中：{testRes.title}
                  </span>
                ) : testRes && !testRes.ok && testRes.message ? (
                  <span className="t-meta u-danger u-break-word" title={testRes.message}>
                    失败原因：{testRes.message}
                  </span>
                ) : null}

                <details className="setup-fold">
                  <summary className="t-meta">
                    参数{meta?.supportsAuth ? '与认证' : ''}设置
                    {id !== 'LOCAL_NFO' && p.base_url ? ` · ${p.base_url}` : ''}
                    {` · ${p.timeout_sec}s`}
                  </summary>
                  <div className="field-grid u-mt-2">
                    {id !== 'LOCAL_NFO' ? (
                      <Field label="镜像 / 服务地址" htmlFor={`cfg-prov-${id}-url`}>
                        <TextInput
                          id={`cfg-prov-${id}-url`}
                          type="text"
                          mono
                          value={p.base_url}
                          onChange={(e) => updateProvider(id, { base_url: e.target.value })}
                          placeholder={DEFAULT_BUILTIN_PROVIDERS[id]?.base_url || 'https://...'}
                        />
                      </Field>
                    ) : null}

                    <Field label="超时秒数" htmlFor={`cfg-prov-${id}-to`}>
                      <NumberUnit
                        id={`cfg-prov-${id}-to`}
                        min={1}
                        max={180}
                        fallback={DEFAULT_BUILTIN_PROVIDERS[id]?.timeout_sec ?? 25}
                        value={p.timeout_sec}
                        unit="秒"
                        onChange={(v) => updateProvider(id, { timeout_sec: v })}
                      />
                    </Field>

                    {id !== 'LOCAL_NFO' ? (
                      <Field label="限速（RPS，0 为不限）" htmlFor={`cfg-prov-${id}-rps`}>
                        <NumberUnit
                          id={`cfg-prov-${id}-rps`}
                          min={0}
                          max={60}
                          fallback={0}
                          value={p.rate_limit_rps}
                          unit="req/s"
                          onChange={(v) => updateProvider(id, { rate_limit_rps: v })}
                        />
                      </Field>
                    ) : null}

                    {meta?.supportsAuth ? (
                      <>
                        <Field
                          label={id === 'FANZA' ? 'API ID / Key' : 'API Key'}
                          htmlFor={`cfg-prov-${id}-key`}
                          extra={
                            <SecretStatusExtra
                              isSet={apiKeySet}
                              masked={apiKeyMasked}
                              inputValue={apiKeyVal}
                              onStageClear={() => setApiKey(CLEAR_SECRET_SENTINEL)}
                              onUndoClear={() => setApiKey('')}
                            />
                          }
                        >
                          <TextInput
                            id={`cfg-prov-${id}-key`}
                            type="password"
                            mono
                            value={apiKeyVal === CLEAR_SECRET_SENTINEL ? '' : apiKeyVal}
                            onChange={(e) => setApiKey(e.target.value)}
                            placeholder={apiKeySet ? '留空保持不变' : '可选 / 按需填写'}
                          />
                        </Field>

                        <Field
                          label={id === 'FANZA' ? 'Affiliate ID / Token' : 'Token'}
                          htmlFor={`cfg-prov-${id}-tok`}
                          extra={
                            <SecretStatusExtra
                              isSet={p.token_set}
                              masked={p.token_masked}
                              inputValue={sec.token}
                              onStageClear={() =>
                                onProviderSecretChange(id, 'token', CLEAR_SECRET_SENTINEL)
                              }
                              onUndoClear={() => onProviderSecretChange(id, 'token', '')}
                            />
                          }
                        >
                          <TextInput
                            id={`cfg-prov-${id}-tok`}
                            type="password"
                            mono
                            value={sec.token === CLEAR_SECRET_SENTINEL ? '' : sec.token}
                            onChange={(e) => onProviderSecretChange(id, 'token', e.target.value)}
                            placeholder={p.token_set ? '留空保持不变' : '可选'}
                          />
                        </Field>

                        <div className="field-span-2">
                          <Field
                            label="Cookie（可选）"
                            htmlFor={`cfg-prov-${id}-cookie`}
                            extra={
                              <SecretStatusExtra
                                isSet={p.cookie_set}
                                masked={p.cookie_masked}
                                inputValue={sec.cookie}
                                onStageClear={() =>
                                  onProviderSecretChange(id, 'cookie', CLEAR_SECRET_SENTINEL)
                                }
                                onUndoClear={() => onProviderSecretChange(id, 'cookie', '')}
                              />
                            }
                          >
                            <TextInput
                              id={`cfg-prov-${id}-cookie`}
                              type="password"
                              mono
                              value={sec.cookie === CLEAR_SECRET_SENTINEL ? '' : sec.cookie}
                              onChange={(e) => onProviderSecretChange(id, 'cookie', e.target.value)}
                              placeholder={p.cookie_set ? '留空保持不变' : '如遇验证可粘贴浏览器 Cookie'}
                            />
                          </Field>
                        </div>
                      </>
                    ) : null}
                  </div>
                </details>
              </div>
            );
          })}
        </div>
      </Block>

      <Divider />

      {/* 3. Global Priority + Field-Level Priority Matrix */}
      <Block
        title="全局数据源优先级"
        hint="拖动或使用方向键调整顺序。"
        actions={
          <Button
            size="sm"
            variant="ghost"
            onClick={() => updateScraper({ provider_priority: [...DEFAULT_PROVIDERS] })}
          >
            <RotateCcw size={14} aria-hidden="true" />
            恢复默认
          </Button>
        }
      >
        <ProviderPriorityList
          providers={scraper.provider_priority}
          extraPresets={customPluginIDs}
          enabledMap={providerEnabledMap}
          onChange={(next) => updateScraper({ provider_priority: next })}
        />
      </Block>

      <Divider />

      <details className="setup-fold">
        <summary>
          高级 · 字段融合优先级矩阵
          {fieldPriorityOverrideCount > 0
            ? `（已自定义 ${fieldPriorityOverrideCount} 项）`
            : '（全部跟随全局）'}
        </summary>
        <div className="stack-sm u-mt-2">
          <span className="t-meta">
            用逗号分隔数据源，例如 FANZA, JAVDB。留空时沿用全局顺序。
          </span>
          <div className="field-grid" data-testid="field-priorities-matrix">
            {FIELD_PRIORITY_ROWS.map((row) => {
              const curList = scraper.field_priorities?.[row.field] ?? [];
              return (
                <Field
                  key={row.field}
                  label={row.label}
                  htmlFor={`cfg-fp-${row.field}`}
                  hint={row.hint}
                  extra={
                    curList.length > 0 ? (
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => {
                          const next = { ...scraper.field_priorities };
                          delete next[row.field];
                          updateScraper({ field_priorities: next });
                        }}
                      >
                        重置跟随全局
                      </button>
                    ) : undefined
                  }
                >
                  <TagListInput
                    id={`cfg-fp-${row.field}`}
                    mono
                    uppercase
                    separator={/[,，\s]+/}
                    value={curList}
                    placeholder="跟随全局顺序"
                    onChange={(list) => {
                      const next = { ...scraper.field_priorities };
                      if (list.length === 0) delete next[row.field];
                      else next[row.field] = list;
                      updateScraper({ field_priorities: next });
                    }}
                  />
                </Field>
              );
            })}
          </div>
        </div>
      </details>
        </>
      ) : null}

      {showSources && showTranslate ? <Divider /> : null}

      {showTranslate ? (
        <>
          {/* 4. Translator settings */}
          <Block
            title="翻译设置"
            hint="翻译标题和简介时保留原文。"
        actions={
          <Button
            size="sm"
            loading={testingTranslator}
            data-testid="translator-test-btn"
            onClick={() => void handleTestTranslator()}
          >
            <Languages size={14} aria-hidden="true" />
            测试翻译
          </Button>
        }
      >
        <div className="switch-grid-2">
          <SwitchRow
            title="启用翻译"
            checked={translator.enabled}
            onChange={(v) => updateTranslator({ enabled: v })}
            ariaLabel="启用翻译"
          />
          <SwitchRow
            title="翻译影片标题"
            checked={translator.translate_title}
            onChange={(v) => updateTranslator({ translate_title: v })}
            ariaLabel="翻译影片标题"
          />
          <SwitchRow
            title="翻译剧情简介"
            checked={translator.translate_summary}
            onChange={(v) => updateTranslator({ translate_summary: v })}
            ariaLabel="翻译剧情简介"
          />
          <SwitchRow
            title="保护演员姓名"
            checked={translator.preserve_actors}
            onChange={(v) => updateTranslator({ preserve_actors: v })}
            ariaLabel="保护演员姓名"
          />
        </div>

        <div className="field-grid">
          <Field label="翻译服务" htmlFor="cfg-tr-provider">
            <SelectInput
              id="cfg-tr-provider"
              value={translator.provider}
              onChange={(e) =>
                updateTranslator({ provider: e.target.value as TranslatorProvider })
              }
            >
              <option value="openai">OpenAI 兼容接口 (openai)</option>
              <option value="deepl">DeepL 官方 API (deepl)</option>
              <option value="deeplx">DeepLX 自建网关 (deeplx)</option>
              <option value="google">Google 翻译 (google)</option>
              <option value="custom">自定义兼容接口 (custom)</option>
            </SelectInput>
          </Field>

          <Field label="目标语言" htmlFor="cfg-tr-lang">
            <TextInput
              id="cfg-tr-lang"
              type="text"
              mono
              value={translator.target_lang}
              onChange={(e) => updateTranslator({ target_lang: e.target.value })}
              placeholder="zh-CN"
            />
          </Field>

          <div className="field-span-2">
            <Field label="服务地址 (Base URL)" htmlFor="cfg-tr-url">
              <TextInput
                id="cfg-tr-url"
                type="text"
                mono
                value={translator.base_url}
                onChange={(e) => updateTranslator({ base_url: e.target.value })}
                placeholder="https://api.openai.com/v1 或 http://127.0.0.1:1188/translate"
              />
            </Field>
          </div>

          <Field
            label="API Key"
            htmlFor="cfg-tr-key"
            extra={
              <SecretStatusExtra
                isSet={translator.api_key_set}
                masked={translator.api_key_masked}
                inputValue={translatorApiKeyInput}
                onStageClear={() => onTranslatorApiKeyChange(CLEAR_SECRET_SENTINEL)}
                onUndoClear={() => onTranslatorApiKeyChange('')}
              />
            }
          >
            <TextInput
              id="cfg-tr-key"
              type="password"
              mono
              value={translatorApiKeyInput === CLEAR_SECRET_SENTINEL ? '' : translatorApiKeyInput}
              onChange={(e) => onTranslatorApiKeyChange(e.target.value)}
              placeholder={
                translatorApiKeyInput === CLEAR_SECRET_SENTINEL
                  ? '保存后清空，输入新值可替换'
                  : translator.api_key_set
                    ? '留空保持不变'
                    : 'sk-... / DeepL Auth Key'
              }
            />
          </Field>

          <Field label="模型名称（OpenAI / Custom）" htmlFor="cfg-tr-model">
            <TextInput
              id="cfg-tr-model"
              type="text"
              mono
              value={translator.model}
              onChange={(e) => updateTranslator({ model: e.target.value })}
              placeholder="gpt-4o-mini"
            />
          </Field>

          <Field label="翻译超时" htmlFor="cfg-tr-timeout">
            <NumberUnit
              id="cfg-tr-timeout"
              min={3}
              max={180}
              fallback={20}
              value={translator.timeout_sec}
              unit="秒"
              onChange={(v) => updateTranslator({ timeout_sec: v })}
            />
          </Field>

          <Field label="测试翻译样本文本" htmlFor="cfg-tr-sample">
            <TextInput
              id="cfg-tr-sample"
              type="text"
              value={translatorSample}
              onChange={(e) => setTranslatorSample(e.target.value)}
              placeholder="新人女優デビュー作品"
            />
          </Field>

          {translator.provider === 'custom' ? (
            <>
              <Field
                label="自定义请求方法 (custom_method)"
                htmlFor="cfg-tr-custom-method"
                hint="留空默认 POST；GET 时可在 Base URL 中使用 {{text}} / {{target}} / {{source}} / {{api_key}}。"
              >
                <SelectInput
                  id="cfg-tr-custom-method"
                  value={translator.custom_method ?? ''}
                  onChange={(e) =>
                    updateTranslator({ custom_method: e.target.value })
                  }
                >
                  <option value="">默认 (POST)</option>
                  <option value="POST">POST</option>
                  <option value="GET">GET</option>
                  <option value="PUT">PUT</option>
                </SelectInput>
              </Field>

              <Field
                label="响应提取路径 (custom_response_path)"
                htmlFor="cfg-tr-custom-resp"
                hint="点分隔 JSON 路径（支持数组下标，如 data.0.text）；留空直接取响应纯文本。"
              >
                <TextInput
                  id="cfg-tr-custom-resp"
                  type="text"
                  mono
                  value={translator.custom_response_path ?? ''}
                  onChange={(e) =>
                    updateTranslator({ custom_response_path: e.target.value })
                  }
                  placeholder="data.translated_text"
                />
              </Field>

              <div className="field-span-2">
                <Field
                  label="请求体模板 (custom_body_template)"
                  htmlFor="cfg-tr-custom-body"
                  hint="支持占位符 {{text}}、{{source}}、{{target}}、{{api_key}}，留空使用默认 JSON 结构。"
                >
                  <TextArea
                    id="cfg-tr-custom-body"
                    rows={3}
                    mono
                    value={translator.custom_body_template ?? ''}
                    onChange={(e) =>
                      updateTranslator({ custom_body_template: e.target.value })
                    }
                    placeholder={'{"text":"{{text}}","source":"{{source}}","target":"{{target}}"}'}
                  />
                </Field>
              </div>

              <div className="field-span-2">
                <HeaderMapEditor
                  id="cfg-tr-custom-headers"
                  label="自定义请求头 (custom_headers)"
                  hint="支持在值中使用 {{api_key}}；敏感请求头默认掩码显示，已脱敏项保持原占位符不变即保留原值，输入新值覆盖，点击右侧删除移除该项。"
                  value={translator.custom_headers}
                  resetKey={resetKey}
                  onChange={(custom_headers) => updateTranslator({ custom_headers })}
                />
              </div>
            </>
          ) : null}

          <div className="field-span-2">
            <KeyValueMapEditor
              id="cfg-tr-glossary"
              label="翻译术语表（每行 原文=译文）"
              hint="命中的专有名词将按约定译文替换。"
              placeholder={'巨乳=巨乳\n中出し=中出'}
              value={translator.glossary}
              rows={2}
              onChange={(glossary) => updateTranslator({ glossary })}
            />
          </div>
        </div>

        {translatorResult ? (
          <ResultNote
            tone={translatorResult.ok ? 'ok' : 'danger'}
            title={`${translatorResult.ok ? '翻译成功' : '翻译失败'} · ${translatorResult.message}`}
          >
            {translatorResult.translated ? (
              <span className="t-meta u-break-word">
                {translatorResult.original} → {translatorResult.translated}
                {translatorResult.latency_ms ? ` (${translatorResult.latency_ms}ms)` : ''}
              </span>
            ) : null}
          </ResultNote>
        ) : null}
      </Block>

      <Divider />

      {/* 5. Actor Alias & Tag Mapping/Blacklist */}
      <Block title="演员别名与标签">
        <div className="field-grid">
          <KeyValueMapEditor
            id="cfg-scr-actor-alias"
            label="演员别名（每行 原名=规范名）"
            placeholder={'三上悠亜=三上悠亚\nYua Mikami=三上悠亚'}
            value={scraper.actor_alias_map}
            rows={4}
            onChange={(actor_alias_map) => updateScraper({ actor_alias_map })}
          />

          <KeyValueMapEditor
            id="cfg-scr-tag-alias"
            label="标签同义词（每行 原标签=规范标签）"
            placeholder={'単体作品=单体作品\nハイビジョン=高清'}
            value={scraper.tag_alias_map}
            rows={4}
            onChange={(tag_alias_map) => updateScraper({ tag_alias_map })}
          />

          <div className="field-span-2">
            <Field
              label="过滤标签（逗号或换行分隔）"
              htmlFor="cfg-scr-tag-blacklist"
            >
              <TagListInput
                id="cfg-scr-tag-blacklist"
                multiline
                rows={2}
                value={scraper.tag_blacklist ?? []}
                onChange={(tag_blacklist) => updateScraper({ tag_blacklist })}
                placeholder="例如：サンプル動画, 限定セール, DMM獨家"
              />
            </Field>
          </div>

          <div className="field-span-2">
            <Field
              label="演员黑名单（逗号或换行分隔）"
              htmlFor="cfg-scr-actor-blacklist"
              hint="命中列表中的演员将在刮削合并、入库与演员同步时永久忽略（在演员管理页删除男优时也会自动追加到此列表）"
            >
              <TagListInput
                id="cfg-scr-actor-blacklist"
                multiline
                rows={2}
                value={scraper.actor_blacklist ?? []}
                onChange={(actor_blacklist) => updateScraper({ actor_blacklist })}
                placeholder="输入要忽略的演员姓名"
              />
            </Field>
          </div>
        </div>
      </Block>
        </>
      ) : null}

      {(showSources || showTranslate) && showPlugins ? <Divider /> : null}

      {showPlugins ? (
        /* 6. Custom JSON / Script Plugin Editor + Tester */
        <details className="setup-fold">
          <summary>
            高级 · 自定义刮削插件（{scraper.custom_plugins.length} 个）
          </summary>
          <div className="u-mt-2">
            <Block
              title={`自定义刮削插件（${scraper.custom_plugins.length} 个）`}
              hint="插件只能访问白名单内的域名，超时后会停止运行。"
              actions={
                <Button size="sm" onClick={handleAddPlugin} data-testid="add-plugin-btn">
                  <Plus size={14} aria-hidden="true" />
                  添加插件
                </Button>
              }
            >
              <Stack gap="3" data-testid="custom-plugins-editor">

          {scraper.custom_plugins.length === 0 ? (
            <span className="t-meta">暂无自定义插件</span>
          ) : (
            scraper.custom_plugins.map((pl, idx) => {
              const pluginKey = pluginKeysRef.current[idx] ?? `plugin-idx-${idx}`;
              const pRes = pluginResults[pluginKey];
              const testing = testingPluginKey === pluginKey;
              return (
                <div key={pluginKey} className="kv u-gap-2" data-testid={`plugin-card-${pl.id}`}>
                  <InlineRow justify="between" gap="2" wrap>
                    <InlineRow gap="2">
                      <Switch
                        checked={pl.enabled}
                        onChange={(enabled) => updatePlugin(idx, { enabled })}
                        ariaLabel={`启用插件 ${pl.name || pl.id}`}
                      />
                      <Code2 size={14} aria-hidden="true" />
                      <span className="t-item mono">{pl.id || '未命名'}</span>
                      <Badge>{pl.kind === 'script_rule' ? 'Script DSL' : 'JSON Rule'}</Badge>
                    </InlineRow>
                    <InlineRow gap="2">
                      <Button
                        size="xs"
                        loading={testing}
                        onClick={() => void handleTestPlugin(pl, pluginKey, 'validate')}
                      >
                        <CheckCircle2 size={13} aria-hidden="true" />
                        校验规则
                      </Button>
                      <Button
                        size="xs"
                        loading={testing}
                        onClick={() => void handleTestPlugin(pl, pluginKey, 'live')}
                      >
                        <TestTube2 size={13} aria-hidden="true" />
                        实测抓取
                      </Button>
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => removePlugin(idx)}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                        删除
                      </Button>
                    </InlineRow>
                  </InlineRow>

                  <div className="field-grid">
                    <Field label="插件 ID（大写后即数据源名）" htmlFor={`pl-id-${idx}`}>
                      <TextInput
                        id={`pl-id-${idx}`}
                        type="text"
                        mono
                        value={pl.id}
                        onChange={(e) => updatePlugin(idx, { id: e.target.value })}
                      />
                    </Field>

                    <Field label="显示名称" htmlFor={`pl-name-${idx}`}>
                      <TextInput
                        id={`pl-name-${idx}`}
                        type="text"
                        value={pl.name}
                        onChange={(e) => updatePlugin(idx, { name: e.target.value })}
                      />
                    </Field>

                    <Field label="插件类型" htmlFor={`pl-kind-${idx}`}>
                      <SelectInput
                        id={`pl-kind-${idx}`}
                        value={pl.kind}
                        onChange={(e) => updatePlugin(idx, { kind: e.target.value })}
                      >
                        <option value="json_rule">JSON 提取规则 (json_rule)</option>
                        <option value="script_rule">沙盒脚本规则 (script_rule)</option>
                      </SelectInput>
                    </Field>

                    <Field label="允许域名白名单（逗号分隔）" htmlFor={`pl-domains-${idx}`}>
                      <TagListInput
                        id={`pl-domains-${idx}`}
                        mono
                        separator={/[,，\s]+/}
                        value={pl.allowed_domains ?? []}
                        onChange={(allowed_domains) =>
                          updatePlugin(idx, { allowed_domains })
                        }
                        placeholder="api.example.com"
                      />
                    </Field>

                    <Field label="Base URL" htmlFor={`pl-baseurl-${idx}`}>
                      <TextInput
                        id={`pl-baseurl-${idx}`}
                        type="text"
                        mono
                        value={pl.base_url}
                        onChange={(e) => updatePlugin(idx, { base_url: e.target.value })}
                        placeholder="https://api.example.com"
                      />
                    </Field>

                    <Field label="搜索 URL 模板" htmlFor={`pl-urltpl-${idx}`}>
                      <TextInput
                        id={`pl-urltpl-${idx}`}
                        type="text"
                        mono
                        value={pl.url_template}
                        onChange={(e) => updatePlugin(idx, { url_template: e.target.value })}
                        placeholder="https://api.example.com/search?q={{number}}"
                      />
                    </Field>

                    <Field label="超时（秒）" htmlFor={`pl-to-${idx}`}>
                      <NumberUnit
                        id={`pl-to-${idx}`}
                        min={1}
                        max={60}
                        fallback={15}
                        value={pl.timeout_sec}
                        unit="秒"
                        onChange={(v) => updatePlugin(idx, { timeout_sec: v })}
                      />
                    </Field>

                    <Field label="实测样本番号" htmlFor={`pl-sample-${idx}`}>
                      <TextInput
                        id={`pl-sample-${idx}`}
                        type="text"
                        mono
                        value={pluginTestSamples[pluginKey] ?? 'SSIS-816'}
                        onChange={(e) =>
                          setPluginTestSamples((prev) => ({
                            ...prev,
                            [pluginKey]: e.target.value,
                          }))
                        }
                      />
                    </Field>

                    <div className="field-span-2">
                      <HeaderMapEditor
                        id={`pl-headers-${idx}`}
                        label="自定义请求头"
                        valuePlaceholder="application/json 或 Bearer ..."
                        value={pl.headers}
                        resetKey={resetKey}
                        onChange={(headers) => updatePlugin(idx, { headers })}
                      />
                    </div>

                    {pl.kind === 'script_rule' ? (
                      <div className="field-span-2">
                        <Field label="脚本规则 DSL（script）" htmlFor={`pl-script-${idx}`}>
                          <TextArea
                            id={`pl-script-${idx}`}
                            rows={6}
                            mono
                            value={pl.script ?? ''}
                            onChange={(e) => updatePlugin(idx, { script: e.target.value })}
                            placeholder={'set title json("data.title")\nset actors json("data.actors")'}
                          />
                        </Field>
                      </div>
                    ) : (
                      <div className="field-span-2">
                        <KeyValueMapEditor
                          id={`pl-rules-${idx}`}
                          label="JSON 提取映射规则（字段=路径，如 results_path / detail_url / title / number / actors / poster_url）"
                          placeholder={'results_path=data.items\ntitle=title\nnumber=code\nactors=actors'}
                          value={pl.rules}
                          rows={4}
                          onChange={(rules) => updatePlugin(idx, { rules })}
                        />
                      </div>
                    )}
                  </div>

                  {pRes ? (
                    <ResultNote
                      tone={pRes.ok ? 'ok' : 'danger'}
                      title={pRes.message || pRes.error || (pRes.ok ? '测试通过' : '测试失败')}
                    >
                      {pRes.movie?.title ? (
                        <span className="t-meta u-break-word">
                          解析片名：{pRes.movie.title}
                          {pRes.latency_ms ? ` (${pRes.latency_ms}ms)` : ''}
                        </span>
                      ) : null}
                    </ResultNote>
                  ) : null}
                </div>
              );
            })
          )}
          </Stack>
        </Block>
          </div>
        </details>
      ) : null}

      {/* Open API 已升级为刮削中心独立标签页（#scraper?tab=openapi），此处不再嵌套渲染 OpenApiSection */}
    </Stack>
  );
}
