import { resource } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { resourceValue } from './resource';

describe('resourceValue', () => {
  it('returns the value when the resource has one', async () => {
    const r = TestBed.runInInjectionContext(() =>
      resource({ loader: async () => ({ name: 'ZenitCast' }) }),
    );
    await TestBed.tick();
    await new Promise((resolve) => setTimeout(resolve));
    expect(r.hasValue()).toBe(true);
    expect(resourceValue(r)).toEqual({ name: 'ZenitCast' });
  });

  it('returns undefined instead of throwing when the resource errored', async () => {
    const r = TestBed.runInInjectionContext(() =>
      resource({
        loader: async (): Promise<string> => {
          throw new Error('kaputt');
        },
      }),
    );
    await TestBed.tick();
    await new Promise((resolve) => setTimeout(resolve));
    expect(r.error()).toBeTruthy();
    expect(r.hasValue()).toBe(false);
    expect(() => r.value()).toThrow();
    expect(resourceValue(r)).toBeUndefined();
  });
});
