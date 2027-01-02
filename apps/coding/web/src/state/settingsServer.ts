import type { ServerSettings, ServerUpdateBody } from './settingsTypes.ts';
import type { DraftResult } from './settingsDrafts.ts';

const SERVER_ADDR_ERROR = 'Addr must be host:port with port 1-65535; use [::1]:8080 for IPv6.';

function isValidIPv4(host: string): boolean {
  const parts = host.split('.');
  if (parts.length !== 4) return false;
  return parts.every((part) => /^\d{1,3}$/.test(part) && Number(part) <= 255);
}

function isValidHostname(host: string): boolean {
  if (host.length === 0 || host.length > 253 || host.endsWith('.')) return false;
  const labels = host.split('.');
  return labels.every(
    (label) =>
      label.length >= 1 &&
      label.length <= 63 &&
      /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(label),
  );
}

function isValidIPv6(host: string): boolean {
  if (!host.includes(':') || host.includes('%')) return false;
  try {
    new URL(`http://[${host}]/`);
    return true;
  } catch {
    return false;
  }
}

function parseServerAddr(raw: string): string | null {
  const value = raw.trim();
  if (!value) return null;
  let host: string;
  let port: string;
  if (value.startsWith('[')) {
    const close = value.indexOf(']');
    if (close === -1 || value[close + 1] !== ':') return null;
    host = value.slice(1, close);
    port = value.slice(close + 2);
  } else {
    if (value.indexOf(':') !== value.lastIndexOf(':')) return null;
    const separator = value.indexOf(':');
    if (separator === -1) return null;
    host = value.slice(0, separator);
    port = value.slice(separator + 1);
    if (host.includes(':') || host.includes('[') || host.includes(']')) return null;
  }
  if (!/^\d+$/.test(port)) return null;
  const portNumber = Number(port);
  if (!Number.isSafeInteger(portNumber) || portNumber < 1 || portNumber > 65535) return null;
  if (host) {
    if (host.includes('%')) return null;
    if (host.includes(':')) {
      if (!isValidIPv6(host)) return null;
    } else if (!isValidIPv4(host) && !isValidHostname(host)) {
      return null;
    }
  }
  const renderedHost = host.includes(':') ? `[${host}]` : host;
  return `${renderedHost}:${portNumber}`;
}

function isLoopbackHost(host: string): boolean {
  const value = host.trim().toLowerCase();
  if (value === 'localhost' || value === '::1') return true;
  return isValidIPv4(value) && value.startsWith('127.');
}

function rawServerHost(raw: string): string {
  const value = raw.trim();
  if (!value) return '';
  if (value.startsWith('[')) {
    const close = value.indexOf(']');
    return close === -1 ? value.slice(1) : value.slice(1, close);
  }
  const separator = value.lastIndexOf(':');
  return separator === -1 ? value : value.slice(0, separator);
}

export function isNonLoopbackAddr(raw: string): boolean {
  return !isLoopbackHost(rawServerHost(raw));
}

export function serverDraftFromSettings(server: ServerSettings): string {
  return server.addr;
}

export function serverUpdateBody(draft: string): DraftResult<ServerUpdateBody> {
  const addr = parseServerAddr(draft);
  if (addr === null) return { ok: false, errors: { addr: SERVER_ADDR_ERROR } };
  return { ok: true, body: { addr } };
}

export function isServerDraftDirty(draft: string, server: ServerSettings): boolean {
  const addr = parseServerAddr(draft);
  return addr === null ? draft.trim() !== server.addr : addr !== server.addr;
}

export function serverSavedMessage(server: ServerSettings): string {
  return server.restart_required
    ? `Saved. Restart goru to listen on ${server.addr}. This server is still listening on ${server.active_addr}.`
    : 'Saved.';
}
