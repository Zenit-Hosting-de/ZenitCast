import { TestBed } from '@angular/core/testing';
import { CliSession, WEB_SOCKET, stripControl } from './cli-session';

class FakeSocket {
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;
  close(): void {
    this.readyState = 3;
    this.onclose?.();
  }
  send(): void {
    // not needed
  }
}

describe('stripControl', () => {
  it('removes ANSI colour codes and control characters', () => {
    expect(stripControl('\u001b[32mOK\u001b[0m fertig\u0007')).toBe('OK fertig');
    expect(stripControl('Zeile\tmit Tab')).toBe('Zeile\tmit Tab');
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
});
