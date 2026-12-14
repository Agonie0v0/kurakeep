import { useState, type FormEvent, type KeyboardEvent } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  CircleAlert,
  Eye,
  EyeOff,
  Lock,
  User,
} from 'lucide-react';
import { BrandMark } from '../components/BrandMark';
import { Button } from '../components/ui';
import { api } from '../lib/api';
import { formatDisplayVersion } from '../lib/format';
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
  const badgeVersion = formatDisplayVersion(versionText);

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
    <main className="login-page">

      <section
        className="login-dialog"
        aria-labelledby="kurakeep-login-title"
      >
        <header className="login-header">
          <div className="login-brand-row">
            <span className="login-brand-mark" aria-hidden="true">
              <BrandMark size={22} />
            </span>
              <div className="login-brand-text">
                <div className="login-title-line">
                  <strong className="brand-name">KuraKeep</strong>
                  <span className="badge login-version">{badgeVersion}</span>
                </div>
              </div>
            </div>
            <h1 id="kurakeep-login-title">登录工作台</h1>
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
                  placeholder="请输入用户名"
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
                  placeholder="请输入密码"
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
              {submitting ? '正在登录…' : <>登录 <ArrowRight /></>}
            </Button>
          </form>

          {showDefaultHint ? (
            <footer className="login-footer">
              首次登录后，请在「账号与安全」修改默认密码。
            </footer>
          ) : null}
        </section>
        <button className="login-mode" type="button" onClick={() => appearance.setMode(appearance.resolvedScheme === 'dark' ? 'light' : 'dark')}>
          {appearance.resolvedScheme === 'dark' ? '浅色模式' : '深色模式'}
        </button>
      </main>
  );
}
