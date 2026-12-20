import {
  Component,
  DestroyRef,
  InjectionToken,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import { ZBadge, ZButton, ZConsole, ZConsoleLine, ZPanel, ZPanelActions } from 'zenit-ui';
import { Api } from '../core/api';
import { SessionMessage } from '../core/models';

/** Creates the WebSocket of a CLI session. Replaced in tests. */
export const WEB_SOCKET = new InjectionToken<(url: string) => WebSocket>('WEB_SOCKET', {
  providedIn: 'root',
  factory: () => (url: string) => new WebSocket(url),
});

const MAX_LINES = 1000;
const MAX_PARTIAL_LENGTH = 4096;

/* eslint-disable no-control-regex */
const INCOMPLETE_ANSI_RE = /(?:\u001b\[[0-9;?]*[ -/]*|\u001b\][^\u0007\u001b]*\u001b?|\u001b)$/;
/* eslint-enable no-control-regex */

function splitIncompleteAnsi(text: string): { complete: string; rest: string } {
  const match = INCOMPLETE_ANSI_RE.exec(text);
  if (!match) {
    return { complete: text, rest: '' };
  }
  return { complete: text.slice(0, match.index), rest: match[0] };
}

/** Strips ANSI escape sequences (CSI/OSC) and other control characters except newline and tab. */
export function stripControl(text: string | null | undefined): string {
  if (!text) {
    return '';
  }
  /* eslint-disable no-control-regex */
  return text
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, '')
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, '')
    .replace(/[\u0000-\u0008\u000b-\u001f\u007f]/g, '');
  /* eslint-enable no-control-regex */
}

type State = 'connecting' | 'running' | 'ended' | 'failed';

/** Live output of an install, login or uninstall session over WebSocket, with line input. */
@Component({
  selector: 'app-cli-session',
  imports: [ZBadge, ZButton, ZConsole, ZPanel, ZPanelActions],
  styles: [
    `
      .cli-actions {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: flex-end;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .cli-status {
        display: inline-flex;
        align-items: center;
      }
    `,
  ],
  template: `
    <z-panel [title]="title()" headingLevel="2" flush>
      <span zPanelActions class="z-cluster cli-actions">
        <span class="cli-status" role="status" aria-live="polite" aria-atomic="true">
          <z-badge [status]="badge().status" dot>{{ badge().label }}</z-badge>
        </span>
        <button
          zBtn="ghost"
          size="sm"
          type="button"
          [attr.aria-label]="'Sitzung „' + title() + '“ schließen'"
          (click)="closed.emit()"
        >
          Schließen
        </button>
      </span>
      <z-console
        [lines]="lines()"
        [disabled]="state() !== 'running'"
        [placeholder]="consolePlaceholder()"
        [logLabel]="'Ausgabe der Sitzung ' + title()"
        [inputLabel]="'Eingabe an die CLI für ' + title()"
        (command)="send($event)"
      >
        {{ emptyText() }}
      </z-console>
    </z-panel>
  `,
})
export class CliSession {
  private readonly api = inject(Api);
  private readonly createSocket = inject(WEB_SOCKET);

  readonly sessionId = input.required<string>();
  readonly title = input('Sitzung');
  /** Emits the exit code when the CLI process ends. */
  readonly exited = output<number>();
  readonly closed = output<void>();

  protected readonly lines = signal<ZConsoleLine[]>([]);
  protected readonly state = signal<State>('connecting');
  private readonly exitCode = signal<number | null>(null);
  private socket: WebSocket | null = null;
  private partial = '';
  private pendingAnsi = '';
  private disconnectLogged = false;

  protected readonly badge = computed(() => {
    switch (this.state()) {
      case 'connecting':
        return { status: 'info' as const, label: 'Verbindet' };
      case 'running':
        return { status: 'info' as const, label: 'Sitzung läuft' };
      case 'ended': {
        const code = this.exitCode();
        if (code === 0) {
          return { status: 'success' as const, label: 'Beendet' };
        }
        return {
          status: 'danger' as const,
          label: code !== null ? `Beendet mit Code ${code}` : 'Beendet mit Fehler',
        };
      }
      default:
        return { status: 'danger' as const, label: 'Verbindung getrennt' };
    }
  });

  protected readonly consolePlaceholder = computed(() => {
    switch (this.state()) {
      case 'connecting':
        return 'Verbindung wird aufgebaut …';
      case 'running':
        return 'Eingabe, zum Beispiel einen Code, Enter sendet';
      case 'ended':
        return 'Die Sitzung ist beendet';
      default:
        return 'Verbindung getrennt';
    }
  });

  protected readonly emptyText = computed(() => {
    switch (this.state()) {
      case 'connecting':
        return 'Verbindung zur Sitzung wird aufgebaut …';
      case 'running':
        return 'Warte auf Ausgabe der CLI.';
      case 'ended':
        return 'Die Sitzung wurde ohne weitere Ausgabe beendet.';
      default:
        return 'Es konnte keine Verbindung zur Sitzung hergestellt werden.';
    }
  });

  constructor() {
    effect(() => {
      const id = this.sessionId();
      untracked(() => this.connect(id));
    });
    inject(DestroyRef).onDestroy(() => this.closeSocket());
  }

  protected send(text: string): void {
    if (this.state() !== 'running' || this.socket?.readyState !== WebSocket.OPEN) {
      return;
    }
    try {
      this.socket.send(JSON.stringify({ type: 'input', text: text + '\n' }));
      // Inputs may be codes or tokens: never echo them into the log.
      this.push('Eingabe gesendet', 'cmd');
    } catch {
      this.closeSocket();
      this.markDisconnected('Die Eingabe konnte nicht gesendet werden.');
    }
  }

  private closeSocket(): void {
    const socket = this.socket;
    this.socket = null;
    if (!socket) {
      return;
    }
    socket.onopen = null;
    socket.onmessage = null;
    socket.onerror = null;
    socket.onclose = null;
    try {
      socket.close();
    } catch {
      // Socket may already be closed.
    }
  }

  private markDisconnected(reason: string): void {
    this.flush();
    this.pendingAnsi = '';
    if (this.state() !== 'ended') {
      this.state.set('failed');
      if (!this.disconnectLogged) {
        this.disconnectLogged = true;
        this.push(reason, 'error');
      }
    }
  }

  private connect(id: string): void {
    this.closeSocket();
    this.lines.set([]);
    this.partial = '';
    this.pendingAnsi = '';
    this.exitCode.set(null);
    this.disconnectLogged = false;

    const trimmedId = typeof id === 'string' ? id.trim() : '';
    if (!trimmedId) {
      this.state.set('failed');
      this.disconnectLogged = true;
      this.push('Keine gültige Sitzungs-ID vorhanden.', 'error');
      return;
    }

    this.state.set('connecting');
    let socket: WebSocket;
    try {
      socket = this.createSocket(this.api.sessionSocketUrl(trimmedId));
    } catch {
      this.state.set('failed');
      this.disconnectLogged = true;
      this.push('Die Verbindung zur Sitzung konnte nicht aufgebaut werden.', 'error');
      return;
    }
    this.socket = socket;
    // Events of a replaced socket must not touch the current session's state.
    const current = () => this.socket === socket;
    socket.onopen = () => {
      if (current() && this.state() === 'connecting') {
        this.state.set('running');
      }
    };
    socket.onmessage = (event: MessageEvent) => {
      if (current()) {
        this.receive(event.data);
      }
    };
    socket.onerror = () => {
      if (current() && this.state() !== 'ended') {
        this.state.set('failed');
      }
    };
    socket.onclose = () => {
      if (!current()) {
        return;
      }
      this.markDisconnected('Die Verbindung zur Sitzung wurde getrennt.');
    };
  }

  private receive(data: unknown): void {
    if (typeof data !== 'string') {
      return;
    }
    let message: SessionMessage;
    try {
      const parsed = JSON.parse(data) as unknown;
      if (!parsed || typeof parsed !== 'object') {
        return;
      }
      message = parsed as SessionMessage;
    } catch {
      return;
    }
    if (message.type === 'output') {
      if (typeof message.text !== 'string') {
        return;
      }
      const combined = this.pendingAnsi + message.text.replace(/\r\n?/g, '\n');
      const { complete, rest } = splitIncompleteAnsi(combined);
      this.pendingAnsi = rest.length <= MAX_PARTIAL_LENGTH ? rest : '';
      const text = this.partial + stripControl(complete);
      const parts = text.split('\n');
      this.partial = parts.pop() ?? '';
      for (const line of parts) {
        this.push(line, 'info');
      }
      while (this.partial.length > MAX_PARTIAL_LENGTH) {
        this.push(this.partial.slice(0, MAX_PARTIAL_LENGTH), 'info');
        this.partial = this.partial.slice(MAX_PARTIAL_LENGTH);
      }
      if (this.partial.length > 0 && /[:?>]\s*$/.test(this.partial)) {
        // Prompts usually end without a newline; show them right away.
        this.flush();
      }
    } else if (message.type === 'exit' && this.state() !== 'ended') {
      this.flush();
      this.pendingAnsi = '';
      const code =
        typeof message.code === 'number' && Number.isFinite(message.code) ? message.code : 1;
      this.exitCode.set(code);
      this.state.set('ended');
      this.push(`Prozess beendet mit Code ${code}.`, code === 0 ? 'info' : 'error');
      this.exited.emit(code);
      this.closeSocket();
    }
  }

  private flush(): void {
    if (this.partial) {
      this.push(this.partial, 'info');
      this.partial = '';
    }
  }

  private push(text: string, level: ZConsoleLine['level']): void {
    const time = new Date().toLocaleTimeString('de-DE');
    this.lines.update((old) => [...old.slice(-(MAX_LINES - 1)), { time, text, level }]);
  }
}
