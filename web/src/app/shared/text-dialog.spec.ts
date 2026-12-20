import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { TextDialog, TextDialogData } from './text-dialog';

function open(data: TextDialogData, value: string) {
  const ref = { close: vi.fn() };
  TestBed.configureTestingModule({
    providers: [
      { provide: DIALOG_DATA, useValue: data },
      { provide: DialogRef, useValue: ref },
    ],
  });
  const fixture = TestBed.createComponent(TextDialog);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const input = el.querySelector('input, textarea') as HTMLInputElement;
  input.value = value;
  input.dispatchEvent(new Event('input'));
  fixture.detectChanges();
  [...el.querySelectorAll('button')]
    .find((b) => b.textContent?.trim() === data.confirmLabel)!
    .click();
  return ref;
}

describe('TextDialog', () => {
  it('trims the entered text', () => {
    const ref = open({ title: 'T', label: 'L', confirmLabel: 'OK' }, '  Hallo  ');
    expect(ref.close).toHaveBeenCalledWith('Hallo');
  });

  it('keeps a password as entered', () => {
    const ref = open(
      { title: 'T', label: 'L', confirmLabel: 'OK', inputType: 'password', trim: false },
      ' Sommerwind-2026 ',
    );
    expect(ref.close).toHaveBeenCalledWith(' Sommerwind-2026 ');
  });

  it('submits on Enter, ignores composing Enter, enforces minLength, and clears error on typing', () => {
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        {
          provide: DIALOG_DATA,
          useValue: {
            title: 'T',
            label: 'L',
            confirmLabel: 'OK',
            minLength: 4,
            minLengthMessage: 'Zu kurz',
          } satisfies TextDialogData,
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(TextDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const input = el.querySelector('input') as HTMLInputElement;

    input.value = 'ab';
    input.dispatchEvent(new Event('input'));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    fixture.detectChanges();
    expect(ref.close).not.toHaveBeenCalled();
    expect(el.textContent).toContain('Zu kurz');

    input.value = 'abcd';
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).not.toContain('Zu kurz');

    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true }));
    expect(ref.close).not.toHaveBeenCalled();

    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    expect(ref.close).toHaveBeenCalledWith('abcd');
  });

  it('assigns unique input ids across instances', () => {
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: DIALOG_DATA, useValue: { title: 'T', label: 'L', confirmLabel: 'OK' } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const f1 = TestBed.createComponent(TextDialog);
    const f2 = TestBed.createComponent(TextDialog);
    f1.detectChanges();
    f2.detectChanges();
    const id1 = (f1.nativeElement as HTMLElement).querySelector('input')?.id;
    const id2 = (f2.nativeElement as HTMLElement).querySelector('input')?.id;
    expect(id1).toBeTruthy();
    expect(id2).toBeTruthy();
    expect(id1).not.toBe(id2);
  });
});
