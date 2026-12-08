import { useState, type FormEvent } from 'react';
import {
  CircleAlert,
  Clapperboard,
  Eye,
  EyeOff,
  Lock,
} from 'lucide-react';
import { ThemePicker } from '../components/ThemePicker';
import { Button } from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';

export interface LoginPageProps {
  defaultPassword: boolean;
  appearance: AppearanceController;
  onLoginSuccess: (goToSettings: boolean) => void;
}

export function LoginPage({
  defaultPassword,
  appearance,
  onLoginSuccess,
}: LoginPageProps) {
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password.trim()) {
      setError('请输入管理员密码');
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await api.login(password);
      onLoginSuccess(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : '登录失败，请检查密码');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <>
      <div className="ambient-backdrop" aria-hidden="true" />
      <div className="login-page">
        <div className="login-topbar">
          <ThemePicker controller={appearance} />
        </div>

        <section
          className="login-dialog"
          aria-labelledby="kurakeep-login-title"
        >
          <header className="login-header">
            <div className="login-brand">
              <span className="login-brand-mark" aria-hidden="true">
                <Clapperboard size={18} />
              </span>
              <h1 id="kurakeep-login-title">KuraKeep</h1>
            </div>
          </header>

          <form
            onSubmit={(e) => void handleSubmit(e)}
            className="login-form"
            aria-busy={submitting}
          >
            <div className="login-field">
              <label htmlFor="login-password" className="sr-only">
                管理员密码
              </label>
              <div className="login-password">
                <span className="login-input-icon" aria-hidden="true">
                  <Lock size={16} />
                </span>
                <input
                  id="login-password"
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value);
                    setError('');
                  }}
                  autoComplete="current-password"
                  autoFocus
                  disabled={submitting}
                  aria-invalid={Boolean(error)}
                  aria-describedby={error ? 'login-error' : undefined}
                  placeholder="管理员密码"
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
              {defaultPassword ? (
                <p className="login-hint">默认密码 kurakeep</p>
              ) : null}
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
              {submitting ? '正在登录…' : '登录'}
            </Button>
          </form>
        </section>
      </div>
    </>
  );
}
