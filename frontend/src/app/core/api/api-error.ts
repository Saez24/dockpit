/**
 * Fehlerkörper der Dockpit-API (siehe docs/API.md).
 * `message` kommt nur bei `invalid_input` und darf nur dann angezeigt werden.
 */
export interface ApiError {
  error: string;
  message?: string;
}

/** Prüft, ob ein unbekannter Wert die Form eines {@link ApiError} hat. */
export function isApiError(value: unknown): value is ApiError {
  if (typeof value !== 'object' || value === null) return false;
  const v = value as Record<string, unknown>;
  return typeof v['error'] === 'string' && (v['message'] === undefined || typeof v['message'] === 'string');
}
