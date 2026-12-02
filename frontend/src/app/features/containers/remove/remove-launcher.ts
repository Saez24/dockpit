import { Injector, Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { RemovePreview } from '../../../core/api/container-remove';
import { ContainerRemoveService } from '../../../core/api/container-remove.service';
import { AuthService } from '../../../core/auth/auth.service';

/** Container, der entfernt werden soll. `canStop`: der Aufrufer bietet „Stoppen“ an (Liste). */
export interface RemoveTarget {
  id: string;
  name: string;
  canStop: boolean;
}

/** Ergebnis des Entfernen-Ablaufs; Texte sind bereits übersetzt. */
export type RemoveOutcome =
  | { kind: 'removed'; name: string }
  /** Ausgang unklar (`remove_timeout`, keine Antwort): Liste neu laden und Hinweis zeigen. */
  | { kind: 'uncertain'; text: string }
  /** Container existiert nicht mehr: Liste neu laden. */
  | { kind: 'gone'; text: string }
  /** Nutzer will den Container zuerst stoppen (eigener Klick, nie automatisch). */
  | { kind: 'stop' }
  /** Vorschau verweigert (z. B. `remove_refused`, `container_not_stopped`). */
  | { kind: 'failed'; text: string; stack?: string }
  | { kind: 'cancelled' };

/** Erste Vorschau, unabhängig vom Laden des Dialog-Chunks angefordert. */
export type FirstPreview = { ok: true; preview: RemovePreview } | { ok: false; error: unknown };

/**
 * Einstieg „Entfernen…“ (Liste und Bearbeiten-Seite). Ohne Verwaltungszugriff öffnet sich zuerst
 * der Erhöhungsdialog (Spec §12). Dialog, Fehlertexte und Material-Dialog liegen in einem eigenen
 * Chunk, der parallel zur Vorschau geladen wird.
 */
@Service()
export class RemoveLauncher {
  private readonly injector = inject(Injector);
  private readonly auth = inject(AuthService);
  private readonly api = inject(ContainerRemoveService);

  async open(target: RemoveTarget): Promise<RemoveOutcome> {
    if (!(await this.auth.requestElevation())) return { kind: 'cancelled' };
    const first: Promise<FirstPreview> = firstValueFrom(this.api.preview(target.id)).then(
      (preview) => ({ ok: true, preview }),
      (error: unknown) => ({ ok: false, error }),
    );
    const { runRemoveDialog } = await import('./remove-dialog');
    return runRemoveDialog(this.injector, target, await first);
  }
}
