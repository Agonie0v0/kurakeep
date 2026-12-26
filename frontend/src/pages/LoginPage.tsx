import {
  useState,
  type FormEvent,
  type KeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import {
  AlertTriangle,
  ArrowRight,
  CircleAlert,
  Eye,
  EyeOff,
  Lock,
  Moon,
  Sun,
  User,
} from 'lucide-react';
import { BrandMark } from '../components/BrandMark';
import { PrismBackdrop } from '../components/PrismBackdrop';
import { Button } from '../components/ui';
import { api } from '../lib/api';
import { runThemeIrisTransition } from '../lib/prism-bus';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';

export interface LoginPageProps {
  appearance: AppearanceController;
  onLoginSuccess: () => void;
}

export function LoginPage({ appearance, onLoginSuccess }: LoginPageProps) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [capsLockOn, setCapsLockOn] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const dark = appearance.resolvedScheme === 'dark';

  const handlePasswordKey = (e: KeyboardEvent<HTMLInputElement>) => {
    setCapsLockOn(Boolean(e.getModifierState?.('CapsLock')));
  };

  const handleToggleTheme = (e: ReactMouseEvent<HTMLButtonElement>) => {
    runThemeIrisTransition(e.clientX, e.clientY, () => {
      appearance.setMode(dark ? 'light' : 'dark');
    });
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedUser = username.trim();
    if (!trimmedUser) {
      setError('请输入用户名');
      return;
    }
    if (!password) {
      setError('请输入密码');
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await api.login(trimmedUser, password);
      onLoginSuccess();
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
    <main className="login-page prism-login-page">
      <PrismBackdrop
        dark={dark}
        ambientGlow={appearance.appearance.ambientGlow}
        customAccent={appearance.appearance.customAccent}
      />
      <div className="login-orbit login-orbit-inner" aria-hidden="true" />
      <div className="login-orbit login-orbit-outer" aria-hidden="true" />

      <section
        className="login-dialog crystal-lens prism-login-vault prism-view-glide"
        aria-labelledby="kurakeep-login-title"
      >
        <div className="login-content">
          <div className="prism-login-header">
            <span className="prism-login-gem" aria-hidden="true">
              <BrandMark size={28} />
            </span>
            <h1 className="prism-login-title" id="kurakeep-login-title">
              KuraKeep
            </h1>
            <p className="prism-login-sub">私有媒体库管理</p>
          </div>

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
                  placeholder="输入用户名"
                  autoComplete="username"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  enterKeyHint="next"
                  autoFocus
                  disabled={submitting}
                  aria-invalid={usernameInvalid}
                  aria-describedby={error ? 'login-error' : undefined}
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
                  placeholder="输入登录密码"
                  autoComplete="current-password"
                  enterKeyHint="go"
                  disabled={submitting}
                  aria-invalid={passwordInvalid}
                  aria-describedby={error ? 'login-error' : undefined}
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
              className="login-submit prism-btn is-prism"
            >
              {submitting ? '正在登录…' : <>登录 <ArrowRight size={16} aria-hidden="true" /></>}
            </Button>
          </form>

          <div className="prism-login-foot">
            <button
              className="prism-login-theme-btn"
              type="button"
              aria-label={dark ? '切换到浅色模式' : '切换到深色模式'}
              onClick={handleToggleTheme}
            >
              {dark ? <Sun size={15} aria-hidden="true" /> : <Moon size={15} aria-hidden="true" />}
              <span>{dark ? '浅色模式' : '深色模式'}</span>
            </button>
          </div>
        </div>
      </section>
    </main>
  );
}
