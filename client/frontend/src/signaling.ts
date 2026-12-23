import type { Envelope } from './types';

export interface SignalingHandlers {
  onMessage: (msg: Envelope) => void;
  onClose: (reason: string) => void;
}

function isPrivateOrLocalHost(hostname: string): boolean {
  const h = hostname.toLowerCase().replace(/^\[|\]$/g, '');
  if (h === 'localhost' || h === '::1') return true;
  if (h.endsWith('.local') || h.endsWith('.lan') || h.endsWith('.home') || h.endsWith('.ts.net')) {
    return true;
  }

  const ipv4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(h);
  if (!ipv4) return false;
  const [a, b] = [Number(ipv4[1]), Number(ipv4[2])];
  if (a === 127 || a === 10) return true;
  if (a === 192 && b === 168) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 100 && b >= 64 && b <= 127) return true; // Tailscale / CGNAT
  return false;
}

export function normalizeServerURL(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) {
    throw new Error('Enter a server address');
  }

  const hasScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed);
  let url: URL;
  try {
    url = new URL(hasScheme ? trimmed : `https://${trimmed}`);
  } catch {
    throw new Error('Invalid server URL');
  }

  const local = isPrivateOrLocalHost(url.hostname);

  if (!hasScheme) {
    url.protocol = local ? 'ws:' : 'wss:';
  } else if (url.protocol === 'http:') {
    // Auto-upgrade http:// -> wss:// on public hosts so passwords are never sent in cleartext.
    url.protocol = local ? 'ws:' : 'wss:';
  } else if (url.protocol === 'https:') {
    url.protocol = 'wss:';
  } else if (url.protocol === 'ws:') {
    if (!local) {
      throw new Error('Insecure ws:// is not allowed for remote servers — use https:// or omit the scheme');
    }
  } else if (url.protocol !== 'wss:') {
    throw new Error('Server URL must use wss://, https://, http://, or ws:// (local only)');
  }

  if (url.pathname === '' || url.pathname === '/') {
    url.pathname = '/ws';
  }
  return url.toString();
}

export class SignalingClient {
  private ws: WebSocket | null = null;
  private manualClose = false;

  connect(
    url: string,
    name: string,
    password: string,
    handlers: SignalingHandlers,
  ): Promise<Envelope> {
    this.disconnect();
    this.manualClose = false;

    return new Promise((resolve, reject) => {
      let settled = false;
      const ws = new WebSocket(url);
      this.ws = ws;

      const fail = (err: Error) => {
        if (!settled) {
          settled = true;
          reject(err);
        }
      };

      ws.onopen = () => {
        this.send({ type: 'auth', name, password });
      };

      ws.onerror = () => {
        fail(new Error('Could not connect to server'));
      };

      ws.onmessage = (event) => {
        let msg: Envelope;
        try {
          msg = JSON.parse(String(event.data)) as Envelope;
        } catch {
          return;
        }

        if (!settled) {
          if (msg.type === 'welcome') {
            settled = true;
            resolve(msg);
            return;
          }
          if (msg.type === 'error') {
            settled = true;
            this.manualClose = true;
            ws.close();
            reject(new Error(msg.message || 'Authentication failed'));
            return;
          }
        }

        handlers.onMessage(msg);
      };

      ws.onclose = () => {
        if (!settled) {
          fail(new Error('Connection closed before login completed'));
          return;
        }
        if (!this.manualClose) {
          handlers.onClose('Disconnected from server');
        }
      };
    });
  }

  send(msg: Envelope): void {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(msg));
    }
  }

  disconnect(): void {
    this.manualClose = true;
    if (this.ws) {
      try {
        this.ws.close();
      } catch {
        // ignore close errors
      }
      this.ws = null;
    }
  }
}
