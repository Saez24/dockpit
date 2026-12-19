import { computed, inject, Service, signal } from '@angular/core';
import { AuthService } from '../../../core/auth/auth.service';

/**
 * Hinweis zu einem Update, der das Schließen des Dialogs, den Ablauf des Verwaltungszugriffs und
 * einen Seitenwechsel überdauert. Nur für den Benutzer, der das Update gestartet hat.
 */
@Service()
export class UpdateNotice {
  private readonly auth = inject(AuthService);
  private readonly entry = signal<{ text: string; user: string | null | undefined } | null>(null);

  readonly text = computed(() => {
    const entry = this.entry();
    return entry && entry.user === this.auth.user?.() ? entry.text : '';
  });

  set(text: string): void {
    this.entry.set({ text, user: this.auth.user?.() });
  }

  clear(): void {
    this.entry.set(null);
  }
}
