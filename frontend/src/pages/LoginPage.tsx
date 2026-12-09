import { useState, type FormEvent, type KeyboardEvent } from 'react';
import {
  AlertTriangle,
  CircleAlert,
  Clapperboard,
  Eye,
  EyeOff,
  Lock,
  User,
} from 'lucide-react';
import { ThemePicker } from '../components/ThemePicker';
import { Button } from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';

export interface LoginPageProps {
  defaultPassword: boolean;
  defaultCredentials?: boolean;
  versionText?: string;
  appearance: AppearanceController;
  onLoginSuccess: (goToSettings: boolean) => void;
}

export function LoginPage({
  defaultPassword,
  defaultCredentials = false,
  versionText,
  appearance,
  onLoginSuccess,
}: LoginPageProps) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [capsLockOn, setCapsLockOn] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const showDefaultHint = Boolean(defaultCredentials || defaultPassword);
  const badgeVersion = versionText?.trim() || 'v1.0.1';

  const handlePasswordKey = (e: KeyboardEvent<HTMLInputElement>) => {
    setCapsLockOn(Boolean(e.getModifierState?.('CapsLock')));
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedUser = username.trim();
    if (!trimmedUser) {
      setError('请输入用户名');
      return;
    }
    if (!password) {
      setError('请输入控制台密码');
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await api.login(trimmedUser, password);
      onLoginSuccess(false);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : '登录失败，请检查用户名或密码',
      );
    } finally {
      setSubmitting(false);
    }
  };

  const usernameInvalid = Boolean(error && !username.trim());
  const passwordInvalid = Boolean(error && (!password || Boolean(username.trim())));

  return (
    <>
      <div className="ambient-backdrop" aria-hidden="true" />
      <div className="login-page">
        <div className="login-topbar">
          <ThemePicker controller={appearance} />
        </div>

        <section
          className="login-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby="kurakeep-login-title"
        >
          <header className="login-header">
            <div className="login-brand-row">
              <span className="login-brand-mark" aria-hidden="true">
                <Clapperboard size={18} />
              </span>
              <div className="login-brand-text">
                <div className="login-title-line">
                  <h1 id="kurakeep-login-title">KuraKeep</h1>
                  <span className="badge login-version">{badgeVersion}</span>
                </div>
                <p className="login-subtitle">云盘影音整理与资产治理控制台</p>
              </div>
            </div>
          </header>

          <form
            onSubmit={(e) => void handleSubmit(e)}
            className="login-form"
            aria-busy={submitting}
            noValidate
          >
            <div className="login-field">
              <div className="login-label-row">
                <label className="login-label" htmlFor="login-username">
                  用户名
                </label>
              </div>
              <div className="login-input-wrap">
                <span className="login-input-icon" aria-hidden="true">
                  <User size={16} />
                </span>
                <input
                  id="login-username"
                  type="text"
                  value={username}
                  onChange={(e) => {
                    setUsername(e.target.value);
                    if (error) setError('');
                  }}
                  autoComplete="username"
                  autoFocus
                  disabled={submitting}
                  aria-invalid={usernameInvalid}
                  aria-describedby={error ? 'login-error' : undefined}
                  placeholder="请输入用户名（默认 admin）"
                  className="login-input login-input-plain"
                />
              </div>
            </div>

            <div className="login-field">
              <div className="login-label-row">
                <label className="login-label" htmlFor="login-password">
                  密码
                </label>
                {capsLockOn ? (
                  <span className="badge b-warn login-capslock" role="status">
                    <AlertTriangle size={12} aria-hidden="true" />
                    大写锁定已开启
                  </span>
                ) : null}
              </div>
              <div className="login-input-wrap login-password">
                <span className="login-input-icon" aria-hidden="true">
                  <Lock size={16} />
                </span>
                <input
                  id="login-password"
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value);
                    if (error) setError('');
                  }}
                  onKeyDown={handlePasswordKey}
                  onKeyUp={handlePasswordKey}
                  onBlur={() => setCapsLockOn(false)}
                  autoComplete="current-password"
                  disabled={submitting}
                  aria-invalid={passwordInvalid}
                  aria-describedby={error ? 'login-error' : undefined}
                  placeholder="请输入控制台密码"
                  className="login-input"
                />
                <button
                  type="button"
                  onClick={() => setShowPassword((v) => !v)}
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                  aria-pressed={showPassword}
                  aria-controls="login-password"
                  disabled={submitting}
                  className="login-reveal"
                >
                  {showPassword ? (
                    <EyeOff size={16} aria-hidden="true" />
                  ) : (
                    <Eye size={16} aria-hidden="true" />
                  )}
                </button>
              </div>
            </div>

            {error ? (
              <p className="login-error" id="login-error" role="alert">
                <CircleAlert size={16} aria-hidden="true" />
                <span>{error}</span>
              </p>
            ) : null}

            <Button
              type="submit"
              variant="primary"
              loading={submitting}
              className="login-submit"
            >
              {submitting ? '正在登录…' : '登录控制台'}
            </Button>
          </form>

          {showDefaultHint ? (
            <footer className="login-footer">
              默认凭据：admin / kurakeep · 登录后建议前往设置修改
            </footer>
          ) : null}
        </section>
      </div>
    </>
  );
}
