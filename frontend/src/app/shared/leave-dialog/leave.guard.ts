import { CanDeactivateFn } from '@angular/router';

/** Seite mit Entwurf oder laufendem Vorgang: entscheidet selbst, ob sie verlassen werden darf. */
export interface LeaveGuarded {
  /** `nextUrl`: Ziel der Navigation (z. B. `/login` nach Sitzungsende). */
  canLeave(nextUrl: string): boolean | Promise<boolean>;
}

/**
 * CanDeactivate für Seiten mit ungespeicherten Änderungen. Bewusst ohne statischen Import der
 * Seite, damit deren Chunk lazy bleibt.
 */
export const confirmLeave: CanDeactivateFn<LeaveGuarded> = (component, _route, _state, next) =>
  component?.canLeave(next?.url ?? '') ?? true;
