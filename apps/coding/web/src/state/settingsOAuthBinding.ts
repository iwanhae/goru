import {
  OAuthFlowController,
  type OAuthFlowControllerOptions,
} from './settingsOAuth.ts';
import type { ProviderAuthMethod, ProviderType } from './settingsTypes.ts';

interface OAuthFlowContext {
  name: string;
  type: ProviderType;
  authMethod: ProviderAuthMethod;
}

type OAuthFlowBindingOptions = Omit<OAuthFlowControllerOptions, 'providerName'>;

function contextKey(context: OAuthFlowContext | null): string | null {
  return context ? `${context.name}\u0000${context.type}\u0000${context.authMethod}` : null;
}

class OAuthFlowBinding {
  private readonly options: OAuthFlowBindingOptions;
  private controller: OAuthFlowController | null = null;
  private key: string | null = null;
  private disposed = false;

  constructor(options: OAuthFlowBindingOptions) {
    this.options = options;
  }

  bind(context: OAuthFlowContext | null): OAuthFlowController {
    if (this.disposed) throw new Error('OAuth flow binding is disposed.');
    const key = contextKey(context);
    if (this.controller && key === this.key) return this.controller;
    this.controller?.dispose();
    this.key = key;
    this.controller = new OAuthFlowController({
      ...this.options,
      providerName: context?.name ?? null,
    });
    return this.controller;
  }

  currentController(): OAuthFlowController | null {
    return this.controller;
  }

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.controller?.dispose();
    this.controller = null;
    this.key = null;
  }
}

export function createOAuthFlowBinding(options: OAuthFlowBindingOptions): OAuthFlowBinding {
  return new OAuthFlowBinding(options);
}
