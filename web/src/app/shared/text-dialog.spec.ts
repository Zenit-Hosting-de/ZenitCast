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
  const input = el.querySelector('#text-dialog-input') as HTMLInputElement;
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
});
