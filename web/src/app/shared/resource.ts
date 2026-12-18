import { Resource } from '@angular/core';

/** Reads a resource's value without throwing while it is in an error state. */
export function resourceValue<T>(r: Resource<T>): T | undefined {
  return r.hasValue() ? r.value() : undefined;
}
