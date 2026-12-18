import { useCallback, useEffect, useRef, useState } from 'react';
import { CheckCircle2, QrCode, RefreshCw } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  InlineRow,
  Modal,
  Stack,
} from '../../components/ui';
import { api } from '../../lib/api';
import type {
  BackendType,
  P115QRApp,
  P115QRPollResponse,
  P115QRStartResponse,
} from '../../types/api';
import { Field, SelectInput } from './fields';

const QR_APP_OPTIONS: readonly { value: P115QRApp; label: string }[] = [
  { value: 'tv', label: 'TV 端（推荐，不顶手机/网页）' },
  { value: 'alipaymini', label: '支付宝小程序（alipaymini）' },
  { value: 'wechatmini', label: '微信小程序（wechatmini）' },
  { value: 'qandroid', label: 'QAndroid（qandroid）' },
  { value: 'web', label: '网页端（web）' },
  { value: 'android', label: 'Android 端（android）' },
  { value: 'ios', label: 'iOS 端（ios）' },
];

type QRSessionStatus = 'idle' | 'pending' | 'confirmed' | 'cancelled' | 'expired';

export interface P115QRLoginModalProps {
  open: boolean;
  currentBackend: BackendType;
  onClose: () => void;
  onConfirmed: (
    switchedBackend: boolean,
    res: P115QRPollResponse,
  ) => Promise<void> | void;
}

export function P115QRLoginModal({
  open,
  currentBackend,
  onClose,
  onConfirmed,
}: P115QRLoginModalProps) {
  const toast = useToast();
  const [app, setApp] = useState<P115QRApp>('tv');
  const [switchBackend, setSwitchBackend] = useState(true);
  const [starting, setStarting] = useState(false);
  const [session, setSession] = useState<P115QRStartResponse | null>(null);
  const [status, setStatus] = useState<QRSessionStatus>('idle');
  const [remainSec, setRemainSec] = useState(0);
  const [errorMsg, setErrorMsg] = useState('');
  const [confirmedInfo, setConfirmedInfo] = useState<P115QRPollResponse | null>(null);

  const onConfirmedRef = useRef(onConfirmed);
  onConfirmedRef.current = onConfirmed;
  const switchBackendRef = useRef(switchBackend);
  switchBackendRef.current = switchBackend;
  const startSeqRef = useRef(0);

  const resetSessionState = useCallback(() => {
    startSeqRef.current += 1;
    setStarting(false);
    setSession(null);
    setStatus('idle');
    setRemainSec(0);
    setErrorMsg('');
    setConfirmedInfo(null);
  }, []);

  useEffect(() => {
    if (!open) {
      resetSessionState();
      return;
    }
    setSwitchBackend(true);
  }, [open, resetSessionState]);

  const handleStart = async () => {
    const seq = ++startSeqRef.current;
    setStarting(true);
    setErrorMsg('');
    setConfirmedInfo(null);
    try {
      const res = await api.startP115QRLogin(app);
      if (seq !== startSeqRef.current) return;
      setSession(res);
      setStatus('pending');
      setRemainSec(Math.max(0, res.expires_at - Math.floor(Date.now() / 1000)));
    } catch (err) {
      if (seq !== startSeqRef.current) return;
      setSession(null);
      setStatus('idle');
      setErrorMsg(err instanceof Error ? err.message : '生成二维码失败');
    } finally {
      if (seq === startSeqRef.current) {
        setStarting(false);
      }
    }
  };

  useEffect(() => {
    if (!open || !session || status !== 'pending') return;

    let cancelled = false;
    let pollInFlight = false;
    const sessionId = session.session_id;
    const expiresAt = session.expires_at;

    const updateRemaining = () => {
      const left = Math.max(0, expiresAt - Math.floor(Date.now() / 1000));
      setRemainSec(left);
      if (left <= 0) {
        setStatus('expired');
      }
    };
    updateRemaining();
    const countdownTimer = window.setInterval(updateRemaining, 1000);

    const pollOnce = async () => {
      if (cancelled || pollInFlight) return;
      if (Math.floor(Date.now() / 1000) >= expiresAt) {
        setStatus('expired');
        return;
      }
      pollInFlight = true;
      try {
        const res = await api.pollP115QRLogin({
          session_id: sessionId,
          auto_save: true,
          switch_backend: switchBackendRef.current,
        });
        if (cancelled) return;
        if (res.status === 'confirmed') {
          setStatus('confirmed');
          setConfirmedInfo(res);
          const accountLabel =
            res.user_name?.trim() || (res.user_id ? `UID ${res.user_id}` : '115 账号');
          const vipLabel = res.is_vip ? '（VIP）' : '';
          toast.success(
            '115 扫码登录成功',
            `已保存「${accountLabel}${vipLabel}」Cookie${res.saved ? '' : '（未自动保存）'}`,
          );
          await onConfirmedRef.current(switchBackendRef.current, res);
          return;
        }
        if (res.status === 'cancelled') {
          setStatus('cancelled');
          return;
        }
        if (res.status === 'expired') {
          setStatus('expired');
        }
      } catch (err) {
        if (cancelled) return;
        setErrorMsg(err instanceof Error ? err.message : '轮询扫码状态失败');
      } finally {
        pollInFlight = false;
      }
    };

    const pollTimer = window.setInterval(() => {
      void pollOnce();
    }, 2000);

    return () => {
      cancelled = true;
      window.clearInterval(countdownTimer);
      window.clearInterval(pollTimer);
    };
  }, [open, session, status, toast]);

  const formatRemain = (sec: number) => {
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return `${m}:${String(s).padStart(2, '0')}`;
  };

  return (
    <Modal
      open={open}
      title="115 多端扫码登录获取 Cookie"
      onClose={onClose}
      footer={
        <>
          <Button size="sm" variant="ghost" onClick={onClose}>
            关闭
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={starting}
            onClick={() => void handleStart()}
          >
            {session ? (
              <RefreshCw size={14} aria-hidden="true" />
            ) : (
              <QrCode size={14} aria-hidden="true" />
            )}
            {session ? '重新生成二维码' : '生成二维码'}
          </Button>
        </>
      }
    >
      <Stack gap="3" data-testid="p115-qr-modal">
        <Field
          label="登录终端类型"
          htmlFor="p115-qr-app"
          hint="默认使用 TV 端登录，不会顶掉手机 App 或网页端在线状态。"
        >
          <SelectInput
            id="p115-qr-app"
            value={app}
            disabled={starting}
            onChange={(e) => {
              setApp(e.target.value as P115QRApp);
              resetSessionState();
            }}
          >
            {QR_APP_OPTIONS.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </SelectInput>
        </Field>

        <label className="u-inline-flex u-items-center u-gap-2 t-item u-pointer">
          <input
            type="checkbox"
            checked={switchBackend}
            onChange={(e) => setSwitchBackend(e.target.checked)}
          />
          <span>
            扫码成功后立即切为 115 后端
            {currentBackend === '115' ? '（当前已为 115 后端）' : ''}
          </span>
        </label>

        {errorMsg ? (
          <Callout tone="danger" role="alert" title="扫码登录异常">
            <span className="t-meta">{errorMsg}</span>
          </Callout>
        ) : null}

        {session ? (
          <div className="p115-qr-stage">
            <div className="p115-qr-box">
              <img
                src={`data:image/png;base64,${session.qr_png_base64}`}
                alt="115 扫码登录二维码"
                className="p115-qr-img"
              />
            </div>

            {status === 'pending' ? (
              <InlineRow gap="2" wrap justify="center">
                <Badge variant="brand">等待手机 115 App 扫码确认</Badge>
                <span className="t-meta mono tnum">
                  剩余有效期 {formatRemain(remainSec)}
                </span>
              </InlineRow>
            ) : status === 'confirmed' ? (
              <Callout
                tone="ok"
                icon={<CheckCircle2 size={16} />}
                title="扫码已确认并自动保存"
              >
                <span className="t-meta">
                  账号：{confirmedInfo?.user_name || `UID ${confirmedInfo?.user_id || '-'}`}
                  {confirmedInfo?.is_vip ? '（VIP）' : ''}
                </span>
              </Callout>
            ) : status === 'cancelled' ? (
              <Callout tone="warn" title="已在手机端取消授权">
                <span className="t-meta">请点击右下角「重新生成二维码」再次尝试。</span>
              </Callout>
            ) : (
              <Callout tone="warn" title="二维码已过期">
                <span className="t-meta">请点击右下角「重新生成二维码」获取新二维码。</span>
              </Callout>
            )}
          </div>
        ) : (
          <Callout tone="info" title="使用说明">
            <span className="t-meta">
              点击「生成二维码」后，使用手机 115 客户端扫码并确认登录；服务端将直接保存加密 Cookie（不明文返回前端）。
            </span>
          </Callout>
        )}
      </Stack>
    </Modal>
  );
}
