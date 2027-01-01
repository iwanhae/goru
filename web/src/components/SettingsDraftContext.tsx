import { createContext, useContext, type ReactNode } from 'react';
import type {
  SettingsDraftAction,
  SettingsDraftState,
} from '../state/settingsDrafts';
import type { SettingsSection } from '../state/settingsTypes';

export interface SettingsDraftsValue {
  state: SettingsDraftState;
  dispatchDraft: (action: SettingsDraftAction) => void;
  dirty: Record<SettingsSection, boolean>;
}

const SettingsDraftsContext = createContext<SettingsDraftsValue | null>(null);

interface SettingsDraftsProviderProps {
  value: SettingsDraftsValue;
  children: ReactNode;
}

export function SettingsDraftsProvider({ value, children }: SettingsDraftsProviderProps) {
  return (
    <SettingsDraftsContext.Provider value={value}>{children}</SettingsDraftsContext.Provider>
  );
}

export function useSettingsDrafts(): SettingsDraftsValue {
  const value = useContext(SettingsDraftsContext);
  if (!value) throw new Error('Settings drafts context is unavailable.');
  return value;
}
