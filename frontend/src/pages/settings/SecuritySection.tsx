import { useEffect, useState, type FormEvent } from 'react';
import { CheckCircle2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button } from '../../components/ui';
import { api } from '../../lib/api';
import { Block, Field, TextInput } from './fields';

export interface SecuritySectionProps {
  username?: string;
  defaultPassword: boolean;
  defaultCredentials?: boolean;
  onRefreshAll: () => Promise<void>;
}

const USERNAME_MIN_LEN = 2;
const USERNAME_MAX_LEN = 32;

export function SecuritySection({
  username,
  defaultPassword,
  defaultCredentials = false,
  onRefreshAll,
}: SecuritySectionProps) {
  const toast = useToast();
  const currentUsername = username?.trim() || 'admin';

  const [nextUsername, setNextUsername] = useState(currentUsername);
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setNextUsername(currentUsername);
  }, [currentUsername]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedUser = nextUsername.trim();
    const userChanged = trimmedUser !== currentUsername;
    const hasNewPassword = newPassword.length > 0;

    if (!oldPassword) {
      toast.warning('请填写当前密码');
      return;
    }
    if (!userChanged && !hasNewPassword) {
      toast.warning('请修改用户名或填写新密码');
      return;
    }

    const userLen = Array.from(trimmedUser).length;
    if (userLen < USERNAME_MIN_LEN || userLen > USERNAME_MAX_LEN) {
      toast.warning(`用户名长度需为 ${USERNAME_MIN_LEN}-${USERNAME_MAX_LEN} 个字符`);
      return;
    }
    if (/[\s\p{C}]/u.test(trimmedUser)) {
      toast.warning('用户名不能包含空格或控制字符');
      return;
    }

    if (hasNewPassword || confirmPassword.length > 0) {
      if (newPassword.length < 4) {
        toast.warning('新密码长度至少 4 位');
        return;
      }
      if (newPassword !== confirmPassword) {
        toast.warning('两次输入的新密码不一致');
        return;
      }
    }

    setSaving(true);
    try {
      await api.changePassword(
        oldPassword,
        hasNewPassword ? newPassword : undefined,
        userChanged ? trimmedUser : undefined,
      );
      setOldPassword('');
      setNewPassword('');
      setConfirmPassword('');
      await onRefreshAll();
      if (userChanged && hasNewPassword) {
        toast.success('控制台账号与密码已更新');
      } else if (userChanged) {
        toast.success(`控制台用户名已更新为 ${trimmedUser}`);
      } else {
        toast.success('控制台登录密码已更新');
      }
    } catch (err) {
      toast.error(
        '更新账号或密码失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSaving(false);
    }
  };

  const hasDefaultWarn = Boolean(defaultCredentials || defaultPassword);

  return (
    <form onSubmit={(e) => void handleSubmit(e)} className="settings-security-form">
      <Block
        title="控制台账号与安全"
        actions={
          <>
            <Badge variant="brand">当前账号：{currentUsername}</Badge>
            {hasDefaultWarn ? (
              <Badge variant="warn">
                {defaultCredentials ? '默认凭据未修改' : '默认密码 kurakeep'}
              </Badge>
            ) : null}
          </>
        }
      >
        <div className="field-grid">
          <Field
            label="用户名"
            htmlFor="cfg-sec-username"
            hint="2–32 个字符，不可含空格"
          >
            <TextInput
              id="cfg-sec-username"
              type="text"
              value={nextUsername}
              onChange={(e) => setNextUsername(e.target.value)}
              autoComplete="username"
              minLength={USERNAME_MIN_LEN}
              maxLength={USERNAME_MAX_LEN}
              placeholder="请输入用户名（2-32 位）"
            />
          </Field>

          <Field label="当前密码" htmlFor="cfg-sec-old">
            <TextInput
              id="cfg-sec-old"
              type="password"
              value={oldPassword}
              onChange={(e) => setOldPassword(e.target.value)}
              autoComplete="current-password"
              placeholder={defaultPassword ? '当前默认密码 kurakeep' : '请输入当前密码'}
            />
          </Field>

          <Field label="新密码（选填，留空则仅改用户名）" htmlFor="cfg-sec-new">
            <TextInput
              id="cfg-sec-new"
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="至少 4 位字符"
            />
          </Field>

          <Field label="确认新密码" htmlFor="cfg-sec-confirm">
            <TextInput
              id="cfg-sec-confirm"
              type="password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="再次输入新密码"
            />
          </Field>
        </div>
      </Block>

      <div className="settings-security-foot">
        <Button type="submit" variant="primary" loading={saving}>
          <CheckCircle2 size={14} aria-hidden="true" />
          保存账号与安全设置
        </Button>
      </div>
    </form>
  );
}
