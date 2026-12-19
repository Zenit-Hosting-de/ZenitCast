import { TestBed } from '@angular/core/testing';
import { CliSession, WEB_SOCKET, stripControl } from './cli-session';

class FakeSocket {
  readyState = 0;
  sent: string[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;
  close(): void {
    this.readyState = 3;
    this.onclose?.();
  }
  send(data: string): void {
    this.sent.push(data);
  }
}

describe('stripControl', () => {
  it('removes ANSI CSI/OSC colour codes and control characters', () => {
    expect(stripControl('\u001b[32mOK\u001b[0m fertig\u0007')).toBe('OK fertig');
    expect(stripControl('\u001b]0;Titel\u001b\\Zeile\tmit Tab')).toBe('Zeile\tmit Tab');
    expect(stripControl('')).toBe('');
    expect(stripControl(null)).toBe('');
  });
});

describe('CliSession', () => {
  it('ignores events of the previous socket after switching sessions', async () => {
    const sockets: FakeSocket[] = [];
    TestBed.configureTestingModule({
      providers: [
        {
          provide: WEB_SOCKET,
          useValue: () => {
            const socket = new FakeSocket();
            sockets.push(socket);
            return socket as unknown as WebSocket;
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(CliSession);
    fixture.componentRef.setInput('sessionId', 'a');
    await fixture.whenStable();
    sockets[0].onopen?.();

    fixture.componentRef.setInput('sessionId', 'b');
    await fixture.whenStable();
    expect(sockets.length).toBe(2);
    sockets[1].onopen?.();
    // The old socket's close event arrives late.
    sockets[0].onerror?.();
    sockets[0].onclose?.();
    await fixture.whenStable();

    const text = (fixture.nativeElement as HTMLElement).textContent ?? '';
    expect(text).toContain('Sitzung läuft');
    expect(text).not.toContain('Verbindung zur Sitzung wurde getrennt');
  });

  it('announces status changes via live region and uses contextual labels', async () => {
    const sockets: FakeSocket[] = [];
    TestBed.configureTestingModule({
      providers: [
        {
          provide: WEB_SOCKET,
          useValue: () => {
            const socket = new FakeSocket();
            sockets.push(socket);
            return socket as unknown as WebSocket;
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(CliSession);
    fixture.componentRef.setInput('sessionId', 's1');
    fixture.componentRef.setInput('title', 'Claude Login');
    await fixture.whenStable();

    const el = fixture.nativeElement as HTMLElement;
    const status = el.querySelector('[role="status"]') as HTMLElement;
    const closeBtn = el.querySelector('button[zBtn]') as HTMLButtonElement;
    const input = el.querySelector('input') as HTMLInputElement;

    expect(status.getAttribute('aria-live')).toBe('polite');
    expect(status.textContent?.trim()).toBe('Verbindet');
    expect(closeBtn.getAttribute('aria-label')).toBe('Sitzung „Claude Login“ schließen');
    expect(input.placeholder).toBe('Verbindung wird aufgebaut …');

    sockets[0].readyState = WebSocket.OPEN;
    sockets[0].onopen?.();
    await fixture.whenStable();
    expect(status.textContent?.trim()).toBe('Sitzung läuft');
    expect(input.placeholder).toContain('Enter sendet');

    sockets[0].onmessage?.({ data: JSON.stringify({ type: 'exit', code: 0 }) } as MessageEvent);
    await fixture.whenStable();
    expect(status.textContent?.trim()).toBe('Beendet');
    expect(input.disabled).toBe(true);
    expect(input.placeholder).toBe('Die Sitzung ist beendet');
  });

  it('handles malformed messages, blank session IDs, and secret-safe input logging', async () => {
    const sockets: FakeSocket[] = [];
    TestBed.configureTestingModule({
      providers: [
        {
          provide: WEB_SOCKET,
          useValue: () => {
            const socket = new FakeSocket();
            sockets.push(socket);
            return socket as unknown as WebSocket;
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(CliSession);
    fixture.componentRef.setInput('sessionId', '   ');
    await fixture.whenStable();
    expect(sockets.length).toBe(0);
    expect((fixture.nativeElement as HTMLElement).textContent).toContain(
      'Keine gültige Sitzungs-ID vorhanden.',
    );

    fixture.componentRef.setInput('sessionId', 'ok');
    await fixture.whenStable();
    sockets[0].readyState = WebSocket.OPEN;
    sockets[0].onopen?.();
    await fixture.whenStable();

    // Malformed payloads are ignored safely.
    sockets[0].onmessage?.({ data: 'not json' } as MessageEvent);
    sockets[0].onmessage?.({ data: JSON.stringify({ type: 'output', text: null }) } as MessageEvent);
    sockets[0].onmessage?.({ data: 42 } as MessageEvent);
    sockets[0].onmessage?.({ data: JSON.stringify({ type: 'output', text: 'Code:' }) } as MessageEvent);
    await fixture.whenStable();

    const input = (fixture.nativeElement as HTMLElement).querySelector('input') as HTMLInputElement;
    input.value = 'SECRET-12345';
    input.dispatchEvent(new Event('input'));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    await fixture.whenStable();

    const text = (fixture.nativeElement as HTMLElement).textContent ?? '';
    expect(text).toContain('Code:');
    expect(text).toContain('Eingabe gesendet');
    expect(text).not.toContain('SECRET-12345');
    expect(sockets[0].sent).toEqual([JSON.stringify({ type: 'input', text: 'SECRET-12345\n' })]);
  });

  it('handles socket creation errors without throwing', async () => {
    TestBed.configureTestingModule({
      providers: [
        {
          provide: WEB_SOCKET,
          useValue: () => {
            throw new Error('blocked');
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(CliSession);
    fixture.componentRef.setInput('sessionId', 'err-id');
    await fixture.whenStable();

    const text = (fixture.nativeElement as HTMLElement).textContent ?? '';
    expect(text).toContain('Verbindung getrennt');
    expect(text).toContain('konnte nicht aufgebaut werden');
  });
});
