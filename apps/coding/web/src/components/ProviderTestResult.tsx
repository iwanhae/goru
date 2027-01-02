import type { DiscoveredModel } from '../state/settingsTypes';
import { Notice } from './SettingsForm';

export type ProviderTestState =
  | { status: 'idle' }
  | { status: 'loading' }
  | { status: 'success'; models: DiscoveredModel[] }
  | { status: 'empty' }
  | { status: 'failure'; error: string };

interface ProviderTestResultProps {
  state: ProviderTestState;
}

export function ProviderTestResult({ state }: ProviderTestResultProps) {
  if (state.status === 'success') {
    return (
      <Notice tone="success">
        <div>
          Connected. {state.models.length} {state.models.length === 1 ? 'model' : 'models'}{' '}
          available.
        </div>
        <div className="settings-test-models">
          {state.models.slice(0, 6).map((model) => (
            <span key={model.id} className="settings-mono">
              {model.id}
            </span>
          ))}
          {state.models.length > 6 && <span>+{state.models.length - 6} more</span>}
        </div>
      </Notice>
    );
  }
  if (state.status === 'empty') {
    return (
      <Notice tone="warning">
        Connected, but no models were returned. You can still save and enter a model ID manually.
      </Notice>
    );
  }
  if (state.status === 'failure') {
    return <Notice tone="danger">Connection failed: {state.error}</Notice>;
  }
  return null;
}
