import { createContext, useContext, type ReactNode } from 'react';
import type {
  SettingsActions,
  SettingsDraftAction,
  SettingsDraftState,
} from '../state/settingsDrafts';
import type {
  SettingsChangeKind,
  SettingsSection,
  SettingsSnapshot,
} from '../state/settingsTypes';

interface SettingsContextValue {
  state: SettingsDraftState;
  dispatchDraft: (action: SettingsDraftAction) => void;
  dirty: Record<SettingsSection, boolean>;
  loadGeneration: number;
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  pendingKind: SettingsChangeKind | null;
  stale: boolean;
  canMutate: boolean;
}

const SettingsContext = createContext<SettingsContextValue | null>(null);

interface SettingsProviderProps {
  value: SettingsContextValue;
  children: ReactNode;
}

export function SettingsProvider({ value, children }: SettingsProviderProps) {
  return <SettingsContext.Provider value={value}>{children}</SettingsContext.Provider>;
}

export function useSettingsContext(): SettingsContextValue {
  const value = useContext(SettingsContext);
  if (!value) throw new Error('Settings context is unavailable.');
  return value;
}
