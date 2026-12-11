import {
  AppearanceSettings,
  type AppearanceSettingsProps,
} from '../../components/AppearanceSettings';
import type { AppearanceController } from '../../lib/theme';

export interface AppearanceSectionProps {
  controller: AppearanceController;
}

export function AppearanceSection({ controller }: AppearanceSectionProps) {
  const props: AppearanceSettingsProps = { controller };
  return <AppearanceSettings {...props} />;
}
