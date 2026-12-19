import { computed, inject, Service, signal } from '@angular/core';
import { AuthService } from '../../../core/auth/auth.service';

/**
 * Hinweise zu Updates, je Ziel einer (Container-ID bzw. [[stackNoticeId]]). Sie überdauern das Schließen des Dialogs, den Ablauf des
 * Verwaltungszugriffs und einen Seitenwechsel (kein Neuladen des Browsers). Nur für den Benutzer,
 * der das Update gestartet hat.
 */
/** Schlüssel eines Stacks; kollidiert nicht mit Container-IDs (Hex). */
export const stackNoticeId = (name: string) => `stack:${name}`;

@Service()
export class UpdateNotice {
  private readonly auth = inject(AuthService);
  private readonly byId = signal<ReadonlyMap<string, { text: string; user: string | null | undefined }>>(new Map());

  readonly entries = computed(() => {
    const user = this.auth.user?.();
    return [...this.byId()].filter(([, e]) => e.user === user).map(([id, e]) => ({ id, text: e.text }));
  });

  set(id: string, text: string): void {
    this.byId.update((map) => new Map(map).set(id, { text, user: this.auth.user?.() }));
  }

  clear(id: string): void {
    this.byId.update((map) => {
      const next = new Map(map);
      next.delete(id);
      return next;
    });
  }
}
