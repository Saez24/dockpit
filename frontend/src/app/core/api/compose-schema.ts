/**
 * Kleine typisierte Antwortprüfung für die Compose-API: ein `Schema<T>` wirft bei falscher Form
 * {@link ComposeResponseError}, sonst liefert es `T`. Der Ergebnistyp folgt aus dem Schema.
 */
export class ComposeResponseError extends Error {
  constructor() {
    super('compose_response_invalid');
  }
}

export type Schema<T> = (value: unknown) => T;
export type Infer<S> = S extends Schema<infer T> ? T : never;

const fail = (): never => {
  throw new ComposeResponseError();
};

export const str: Schema<string> = (v) => (typeof v === 'string' ? v : fail());
export const num: Schema<number> = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : fail());
export const bool: Schema<boolean> = (v) => (typeof v === 'boolean' ? v : fail());
/** Feld, das der Server weglassen darf (`omitempty`). */
export const optional = <T>(s: Schema<T>): Schema<T | undefined> => (v) => (v === undefined ? undefined : s(v));
export const nullable = <T>(s: Schema<T>): Schema<T | null> => (v) => (v === null || v === undefined ? null : s(v));
/** Liste; eine leere Go-Slice darf auch als `null` ankommen. */
export const arr = <T>(s: Schema<T>): Schema<T[]> => (v) => (v === null ? [] : Array.isArray(v) ? v.map(s) : fail());
export const oneOf = <const T extends string>(values: readonly T[]): Schema<T> => (v) =>
  values.includes(v as T) ? (v as T) : fail();

type Shape = Record<string, Schema<unknown>>;
type OptionalKeys<S extends Shape> = { [K in keyof S]: undefined extends Infer<S[K]> ? K : never }[keyof S];
/** Felder, die `undefined` sein dürfen, sind im Ergebnistyp optional. */
export type ObjectOf<S extends Shape> = { [K in Exclude<keyof S, OptionalKeys<S>>]: Infer<S[K]> }
  & { [K in OptionalKeys<S>]?: Infer<S[K]> };

export function obj<S extends Shape>(shape: S): Schema<ObjectOf<S>> {
  return (v) => {
    if (typeof v !== 'object' || v === null || Array.isArray(v)) return fail();
    const source = v as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const [key, schema] of Object.entries(shape)) out[key] = schema(source[key]);
    return out as ObjectOf<S>;
  };
}
