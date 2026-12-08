import { useState, type FormEvent } from 'react';
import { CheckCircle2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  SettingGroup,
  SettingRow,
} from '../../components/ui';
import { api } from '../../lib/api';

export interface SecuritySectionProps {
  defaultPassword: boolean;
  onRefreshAll: () => Promise<void>;
}

export function SecuritySection({
  defaultPassword,
  onRefreshAll,
}: SecuritySectionProps) {
  const toast = useToast();
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [changingPwd, setChangingPwd] = useState(false);

  const handleChangePassword = async (e: FormEvent) => {
    e.preventDefault();
    if (!oldPassword || !newPassword) {
      toast.warning('请填写当前密码与新密码');
      return;
    }
    if (newPassword.length < 4) {
      toast.warning('新密码长度至少 4 位');
      return;
    }
    if (newPassword !== confirmPassword) {
      toast.warning('两次输入的新密码不一致');
      return;
    }
    setChangingPwd(true);
    try {
      await api.changePassword(oldPassword, newPassword);
      setOldPassword('');
      setNewPassword('');
      setConfirmPassword('');
      await onRefreshAll();
      toast.success('管理员密码已更新');
    } catch (err) {
      toast.error('修改密码失败', err instanceof Error ? err.message : undefined);
    } finally {
      setChangingPwd(false);
    }
  };

  return (
    <form onSubmit={handleChangePassword} className="settings-form">
      <SettingGroup
        title="控制台密码"
        actions={
          defaultPassword ? (
            <Badge variant="warn">默认密码 kurakeep</Badge>
          ) : undefined
        }
      >
        <SettingRow
          label="当前密码"
          htmlFor="cfg-sec-old"
          control={
            <input
              id="cfg-sec-old"
              type="password"
              value={oldPassword}
              onChange={(e) => setOldPassword(e.target.value)}
              autoComplete="current-password"
              placeholder={defaultPassword ? 'kurakeep' : '请输入当前密码'}
              className="kk-input"
            />
          }
        />
        <SettingRow
          label="新密码"
          htmlFor="cfg-sec-new"
          control={
            <input
              id="cfg-sec-new"
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="至少 4 位字符"
              className="kk-input"
            />
          }
        />
        <SettingRow
          label="确认新密码"
          htmlFor="cfg-sec-confirm"
          control={
            <input
              id="cfg-sec-confirm"
              type="password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              autoComplete="new-password"
              placeholder="再次输入新密码"
              className="kk-input"
            />
          }
        />
        <SettingRow
          label="提交更新"
          control={
            <div style={{ display: 'flex', justifyContent: 'flex-end', width: '100%' }}>
              <Button type="submit" size="sm" variant="primary" loading={changingPwd}>
                <CheckCircle2 size={14} aria-hidden="true" />
                更新登录密码
              </Button>
            </div>
          }
        />
      </SettingGroup>
    </form>
  );
}
