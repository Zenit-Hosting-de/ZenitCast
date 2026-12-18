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

/** Strips ANSI escape sequences and other control characters except newline and tab. */
export function stripControl(text: string): string {
  /* eslint-disable no-control-regex */
  return text
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, '')
    .replace(/\u001b\][^\u0007]*\u0007/g, '')
    .replace(/[\u0000-\u0008\u000b-\u001f\u007f]/g, '');
  /* eslint-enable no-control-regex */
}

type State = 'connecting' | 'running' | 'ended' | 'failed';

/** Live output of an install, login or uninstall session over WebSocket, with line input. */
@Component({
  selector: 'app-cli-session',
  imports: [ZBadge, ZButton, ZConsole, ZPanel, ZPanelActions],
  template: `
    <z-panel [title]="title()" headingLevel="2" flush>
      <span zPanelActions class="z-cluster">
        <z-badge [status]="badge().status" dot>{{ badge().label }}</z-badge>
        <button zBtn="ghost" size="sm" type="button" (click)="closed.emit()">Schließen</button>
      </span>
      <z-console
        [lines]="lines()"
        [disabled]="state() !== 'running'"
        [placeholder]="
          state() === 'running'
            ? 'Eingabe, zum Beispiel einen Code, Enter sendet'
            : 'Die Sitzung ist beendet'
        "
        logLabel="Ausgabe der Sitzung"
        inputLabel="Eingabe an die CLI"
        (command)="send($event)"
      >
        Warte auf Ausgabe der CLI.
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

  protected readonly badge = computed(() => {
    switch (this.state()) {
      case 'connecting':
        return { status: 'info' as const, label: 'Verbindet' };
      case 'running':
        return { status: 'info' as const, label: 'Sitzung läuft' };
      case 'ended':
        return this.exitCode() === 0
          ? { status: 'success' as const, label: 'Beendet' }
          : { status: 'danger' as const, label: `Beendet mit Code ${this.exitCode()}` };
      default:
        return { status: 'danger' as const, label: 'Verbindung getrennt' };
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
    if (this.socket?.readyState === WebSocket.OPEN) {
      this.socket.send(JSON.stringify({ type: 'input', text: text + '\n' }));
      // Inputs may be codes or tokens: never echo them into the log.
      this.push('Eingabe gesendet', 'cmd');
    }
  }

  private closeSocket(): void {
    const socket = this.socket;
    this.socket = null;
    socket?.close();
  }

  private connect(id: string): void {
    this.closeSocket();
    this.lines.set([]);
    this.partial = '';
    this.exitCode.set(null);
    this.state.set('connecting');
    const socket = this.createSocket(this.api.sessionSocketUrl(id));
    this.socket = socket;
    // Events of a replaced socket must not touch the current session's state.
    const current = () => this.socket === socket;
    socket.onopen = () => {
      if (current()) {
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
      this.flush();
      if (this.state() !== 'ended') {
        this.state.set('failed');
        this.push('Die Verbindung zur Sitzung wurde getrennt.', 'error');
      }
    };
  }

  private receive(data: unknown): void {
    let message: SessionMessage;
    try {
      message = JSON.parse(String(data)) as SessionMessage;
    } catch {
      return;
    }
    if (message.type === 'output') {
      const text = this.partial + stripControl(message.text.replace(/\r\n?/g, '\n'));
      const parts = text.split('\n');
      this.partial = parts.pop() ?? '';
      for (const line of parts) {
        this.push(line, 'info');
      }
      if (this.partial.length > 0 && /[:?>]\s*$/.test(this.partial)) {
        // Prompts usually end without a newline; show them right away.
        this.flush();
      }
    } else if (message.type === 'exit') {
      this.flush();
      this.exitCode.set(message.code);
      this.state.set('ended');
      this.push(`Prozess beendet mit Code ${message.code}.`, message.code === 0 ? 'info' : 'error');
      this.exited.emit(message.code);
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
