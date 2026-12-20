/** First error message of a Signal Forms field once it was touched. */
export function fieldError(field: {
  touched(): boolean;
  errors(): readonly { message?: string }[];
}): string {
  return field.touched() ? (field.errors().find((e) => e.message)?.message ?? '') : '';
}
