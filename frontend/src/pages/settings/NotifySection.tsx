import { useState } from 'react';
import { BellRing } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Stack } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  NotifyConfigPatch,
  NotifyTestResponse,
  PublicAppConfig,
  PublicNotifyConfig,
} from '../../types/api';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  ResultNote,
  SecretStatusExtra,
  SwitchRow,
  TextInput,
} from './fields';

export const DEFAULT_NOTIFY_CONFIG: PublicNotifyConfig = {
  enabled: false,
  notify_on_success: true,
  notify_on_error: true,
  skip_empty_run: true,
  skip_dry_run: true,
  proxy_url: '',
  telegram_enabled: false,
  telegram_bot_token_set: false,
  telegram_bot_token_masked: '',
  telegram_chat_id: '',
  telegram_base_url: '',
  telegram_polling_enabled: false,
  telegram_allowed_chat_ids: '',
  bark_enabled: false,
  bark_url: '',
  bark_key_set: false,
  bark_key_masked: '',
  webhook_enabled: false,
  webhook_url: '',
  webhook_secret_set: false,
  webhook_secret_masked: '',
};

function normalizeNotify(config: PublicAppConfig): PublicNotifyConfig {
  return {
    ...DEFAULT_NOTIFY_CONFIG,
    ...(config.notify ?? {}),
  };
}

function patchNotify(
  config: PublicAppConfig,
  patch: Partial<PublicNotifyConfig>,
  onChange: (next: PublicAppConfig) => void,
) {
  onChange({
    ...config,
    notify: { ...normalizeNotify(config), ...patch },
  });
}

export interface NotifySectionBaseProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

export interface NotifyControlSectionProps extends NotifySectionBaseProps {
  telegramBotTokenInput?: string;
  barkKeyInput?: string;
  webhookSecretInput?: string;
}

export interface NotifyTelegramSectionProps extends NotifySectionBaseProps {
  telegramBotTokenInput: string;
  onTelegramBotTokenChange: (val: string) => void;
}

export interface NotifyBarkSectionProps extends NotifySectionBaseProps {
  barkKeyInput: string;
  onBarkKeyChange: (val: string) => void;
}

export interface NotifyWebhookSectionProps extends NotifySectionBaseProps {
  webhookSecretInput: string;
  onWebhookSecretChange: (val: string) => void;
}

export interface NotifySectionProps
  extends NotifySectionBaseProps,
    NotifyTelegramSectionProps,
    NotifyBarkSectionProps,
    NotifyWebhookSectionProps {}

export function NotifyControlSection({
  config,
  telegramBotTokenInput = '',
  barkKeyInput = '',
  webhookSecretInput = '',
  onChange,
}: NotifyControlSectionProps) {
  const toast = useToast();
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<NotifyTestResponse | null>(null);

  const notify = normalizeNotify(config);
  const updateNotify = (patch: Partial<PublicNotifyConfig>) =>
    patchNotify(config, patch, onChange);

  const handleTestNotify = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const override: NotifyConfigPatch = {
        enabled: notify.enabled,
        notify_on_success: notify.notify_on_success,
        notify_on_error: notify.notify_on_error,
        skip_empty_run: notify.skip_empty_run,
        skip_dry_run: notify.skip_dry_run,
        proxy_url: notify.proxy_url.trim(),
        telegram_enabled: notify.telegram_enabled,
        telegram_chat_id: notify.telegram_chat_id.trim(),
        telegram_base_url: notify.telegram_base_url.trim(),
        telegram_polling_enabled: notify.telegram_polling_enabled,
        telegram_allowed_chat_ids:
          typeof notify.telegram_allowed_chat_ids === 'string'
            ? notify.telegram_allowed_chat_ids.trim()
            : '',
        bark_enabled: notify.bark_enabled,
        bark_url: notify.bark_url.trim(),
        webhook_enabled: notify.webhook_enabled,
        webhook_url: notify.webhook_url.trim(),
      };
      if (telegramBotTokenInput.trim()) {
        override.telegram_bot_token = telegramBotTokenInput.trim();
      }
      if (barkKeyInput.trim()) {
        override.bark_key = barkKeyInput.trim();
      }
      if (webhookSecretInput.trim()) {
        override.webhook_secret = webhookSecretInput.trim();
      }
      const res = await api.testNotify(override);
      setTestResult(res);
      if (res.ok) {
        toast.success('测试推送已发送', '请检查各已启用推送通道');
      } else {
        toast.warning('部分或全部推送通道发送失败', '请查看下方各通道返回详情');
      }
    } catch (err) {
      toast.error('测试推送失败', err instanceof Error ? err.message : undefined);
    } finally {
      setTesting(false);
    }
  };

  return (
    <Block
      title="通知总控"
      hint="推送失败不影响主流程；支持修改后直接测试推送"
      actions={
        <Button size="sm" loading={testing} onClick={() => void handleTestNotify()}>
          <BellRing size={14} aria-hidden="true" />
          测试推送
        </Button>
      }
    >
      <div>
        <div className="u-border-b">
          <SwitchRow
            title="启用推送通知"
            desc="开启后向已启用通道发送通知"
            checked={notify.enabled}
            onChange={(v) => updateNotify({ enabled: v })}
            ariaLabel="启用推送通知"
          />
        </div>
        <div className="switch-grid-2">
          <SwitchRow
            title="整理完成时推送摘要"
            desc="每轮整理完成后发送统计摘要"
            checked={notify.notify_on_success}
            onChange={(v) => updateNotify({ notify_on_success: v })}
            ariaLabel="整理完成时推送摘要"
          />
          <SwitchRow
            title="异常 / 风控告警"
            desc="触发限流或任务错误时立即告警"
            checked={notify.notify_on_error}
            onChange={(v) => updateNotify({ notify_on_error: v })}
            ariaLabel="发生异常或风控熔断时即时告警"
          />
          <SwitchRow
            title="空跑静默"
            desc="无新增条目时不发送通知"
            checked={notify.skip_empty_run}
            onChange={(v) => updateNotify({ skip_empty_run: v })}
            ariaLabel="空跑静默"
          />
          <SwitchRow
            title="试运行时静默"
            desc="试运行期间不推送完成摘要（异常除外）"
            checked={notify.skip_dry_run}
            onChange={(v) => updateNotify({ skip_dry_run: v })}
            ariaLabel="试运行时静默"
          />
        </div>
      </div>

      <div className="field-grid">
        <div className="field-span-2">
          <Field label="HTTP / SOCKS5 代理地址（可选）" htmlFor="cfg-notify-proxy">
            <TextInput
              id="cfg-notify-proxy"
              type="text"
              mono
              value={notify.proxy_url}
              onChange={(e) => updateNotify({ proxy_url: e.target.value })}
              placeholder="http://192.168.1.2:7890"
            />
          </Field>
        </div>
      </div>

      {testResult ? (
        <ResultNote
          tone={testResult.ok ? 'ok' : 'warn'}
          title={testResult.ok ? '测试推送执行完成' : '测试推送存在异常'}
        >
          {testResult.results?.length ? (
            <Stack gap="1">
              {testResult.results.map((r, idx) => (
                <div
                  key={`${r.channel}-${idx}`}
                  className="t-meta u-ink"
                >
                  <span
                    className={`badge ${r.ok ? 'b-ok' : 'b-danger'} u-mr-2`}
                  >
                    {r.channel} · {r.ok ? '成功' : '失败'}
                  </span>
                  <span className="mono">{r.message}</span>
                </div>
              ))}
            </Stack>
          ) : (
            <span className="t-meta">未启用任何推送通道</span>
          )}
        </ResultNote>
      ) : null}
    </Block>
  );
}

export function NotifyTelegramSection({
  config,
  telegramBotTokenInput,
  onChange,
  onTelegramBotTokenChange,
}: NotifyTelegramSectionProps) {
  const notify = normalizeNotify(config);
  const updateNotify = (patch: Partial<PublicNotifyConfig>) =>
    patchNotify(config, patch, onChange);

  return (
    <Block title="Telegram Bot">
      <div>
        <SwitchRow
          title="启用 Telegram 推送"
          desc="发送整理摘要、待确认卡片与告警"
          checked={notify.telegram_enabled}
          onChange={(v) => updateNotify({ telegram_enabled: v })}
          ariaLabel="启用 Telegram 推送"
        />
        <SwitchRow
          title="启用长轮询交互"
          desc="无需公网域名，仅响应白名单 Chat ID 回调"
          checked={notify.telegram_polling_enabled}
          onChange={(v) => updateNotify({ telegram_polling_enabled: v })}
          ariaLabel="启用 Telegram 长轮询交互确认"
        />
      </div>

      <div className="field-grid">
        <Field
          label="Bot Token"
          htmlFor="cfg-tg-token"
          extra={
            <SecretStatusExtra
              isSet={notify.telegram_bot_token_set}
              masked={notify.telegram_bot_token_masked}
              inputValue={telegramBotTokenInput}
              onStageClear={() => onTelegramBotTokenChange(CLEAR_SECRET_SENTINEL)}
              onUndoClear={() => onTelegramBotTokenChange('')}
            />
          }
        >
          <TextInput
            id="cfg-tg-token"
            type="password"
            mono
            value={
              telegramBotTokenInput === CLEAR_SECRET_SENTINEL
                ? ''
                : telegramBotTokenInput
            }
            onChange={(e) => onTelegramBotTokenChange(e.target.value)}
            placeholder={
              telegramBotTokenInput === CLEAR_SECRET_SENTINEL
                ? '保存后将清空已存 Bot Token（输入新值可覆盖）'
                : notify.telegram_bot_token_set
                  ? '留空保持不变'
                  : '123456:ABC-DEF...'
            }
          />
        </Field>

        <Field label="目标 Chat ID" htmlFor="cfg-tg-chatid">
          <TextInput
            id="cfg-tg-chatid"
            type="text"
            mono
            value={notify.telegram_chat_id}
            onChange={(e) => updateNotify({ telegram_chat_id: e.target.value })}
            placeholder="例如 123456789 或 -100..."
          />
        </Field>

        <Field label="API 反代地址（可选）" htmlFor="cfg-tg-baseurl">
          <TextInput
            id="cfg-tg-baseurl"
            type="text"
            mono
            value={notify.telegram_base_url}
            onChange={(e) => updateNotify({ telegram_base_url: e.target.value })}
            placeholder="默认 https://api.telegram.org"
          />
        </Field>

        <Field label="白名单 Chat ID（逗号分隔）" htmlFor="cfg-tg-allow">
          <TextInput
            id="cfg-tg-allow"
            type="text"
            mono
            value={
              typeof notify.telegram_allowed_chat_ids === 'string'
                ? notify.telegram_allowed_chat_ids
                : ''
            }
            onChange={(e) =>
              updateNotify({ telegram_allowed_chat_ids: e.target.value })
            }
            placeholder="留空默认仅允许上方 Chat ID"
          />
        </Field>
      </div>
    </Block>
  );
}

export function NotifyBarkSection({
  config,
  barkKeyInput,
  onChange,
  onBarkKeyChange,
}: NotifyBarkSectionProps) {
  const notify = normalizeNotify(config);
  const updateNotify = (patch: Partial<PublicNotifyConfig>) =>
    patchNotify(config, patch, onChange);

  return (
    <Block title="Bark 推送">
      <div>
        <SwitchRow
          title="启用 Bark 推送"
          desc="向 iOS / macOS 设备发送轻量推送通知"
          checked={notify.bark_enabled}
          onChange={(v) => updateNotify({ bark_enabled: v })}
          ariaLabel="启用 Bark 推送"
        />
      </div>
      <div className="field-grid">
        <Field label="Bark 服务地址" htmlFor="cfg-bark-url">
          <TextInput
            id="cfg-bark-url"
            type="text"
            mono
            value={notify.bark_url}
            onChange={(e) => updateNotify({ bark_url: e.target.value })}
            placeholder="https://api.day.app"
          />
        </Field>
        <Field
          label="Device Key"
          htmlFor="cfg-bark-key"
          extra={
            <SecretStatusExtra
              isSet={notify.bark_key_set}
              masked={notify.bark_key_masked}
              inputValue={barkKeyInput}
              onStageClear={() => onBarkKeyChange(CLEAR_SECRET_SENTINEL)}
              onUndoClear={() => onBarkKeyChange('')}
            />
          }
        >
          <TextInput
            id="cfg-bark-key"
            type="password"
            mono
            value={barkKeyInput === CLEAR_SECRET_SENTINEL ? '' : barkKeyInput}
            onChange={(e) => onBarkKeyChange(e.target.value)}
            placeholder={
              barkKeyInput === CLEAR_SECRET_SENTINEL
                ? '保存后将清空已存 Device Key（输入新值可覆盖）'
                : notify.bark_key_set
                  ? '留空保持不变'
                  : 'Bark Device Key'
            }
          />
        </Field>
      </div>
    </Block>
  );
}

export function NotifyWebhookSection({
  config,
  webhookSecretInput,
  onChange,
  onWebhookSecretChange,
}: NotifyWebhookSectionProps) {
  const notify = normalizeNotify(config);
  const updateNotify = (patch: Partial<PublicNotifyConfig>) =>
    patchNotify(config, patch, onChange);

  return (
    <Block title="Webhook">
      <div>
        <SwitchRow
          title="启用 Webhook 推送"
          desc="以 JSON POST 推送事件"
          checked={notify.webhook_enabled}
          onChange={(v) => updateNotify({ webhook_enabled: v })}
          ariaLabel="启用 Webhook 推送"
        />
      </div>
      <div className="field-grid">
        <Field label="Webhook URL" htmlFor="cfg-wh-url">
          <TextInput
            id="cfg-wh-url"
            type="text"
            mono
            value={notify.webhook_url}
            onChange={(e) => updateNotify({ webhook_url: e.target.value })}
            placeholder="https://example.com/hooks/kurakeep"
          />
        </Field>
        <Field
          label="签名密钥（可选）"
          htmlFor="cfg-wh-secret"
          extra={
            <SecretStatusExtra
              isSet={notify.webhook_secret_set}
              masked={notify.webhook_secret_masked}
              inputValue={webhookSecretInput}
              onStageClear={() => onWebhookSecretChange(CLEAR_SECRET_SENTINEL)}
              onUndoClear={() => onWebhookSecretChange('')}
            />
          }
        >
          <TextInput
            id="cfg-wh-secret"
            type="password"
            mono
            value={
              webhookSecretInput === CLEAR_SECRET_SENTINEL ? '' : webhookSecretInput
            }
            onChange={(e) => onWebhookSecretChange(e.target.value)}
            placeholder={
              webhookSecretInput === CLEAR_SECRET_SENTINEL
                ? '保存后将清空已存密钥（输入新值可覆盖）'
                : notify.webhook_secret_set
                  ? '留空保持不变'
                  : 'HMAC-SHA256 签名密钥'
            }
          />
        </Field>
      </div>
    </Block>
  );
}

export function NotifySection({
  config,
  telegramBotTokenInput,
  barkKeyInput,
  webhookSecretInput,
  onChange,
  onTelegramBotTokenChange,
  onBarkKeyChange,
  onWebhookSecretChange,
}: NotifySectionProps) {
  return (
    <>
      <NotifyControlSection
        config={config}
        telegramBotTokenInput={telegramBotTokenInput}
        barkKeyInput={barkKeyInput}
        webhookSecretInput={webhookSecretInput}
        onChange={onChange}
      />
      <Divider />
      <NotifyTelegramSection
        config={config}
        telegramBotTokenInput={telegramBotTokenInput}
        onChange={onChange}
        onTelegramBotTokenChange={onTelegramBotTokenChange}
      />
      <Divider />
      <NotifyBarkSection
        config={config}
        barkKeyInput={barkKeyInput}
        onChange={onChange}
        onBarkKeyChange={onBarkKeyChange}
      />
      <Divider />
      <NotifyWebhookSection
        config={config}
        webhookSecretInput={webhookSecretInput}
        onChange={onChange}
        onWebhookSecretChange={onWebhookSecretChange}
      />
    </>
  );
}
