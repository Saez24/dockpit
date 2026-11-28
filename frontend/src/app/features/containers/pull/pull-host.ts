import { Injectable } from '@angular/core';

/**
 * Verbindung der Pull-Anzeige zur Seite: nach `pulled` bzw. `409 image_present` die Vorschau
 * erneut ausführen (nie automatisch anlegen oder übernehmen, Spec §9). Stellt `ContainerEdit` bereit.
 */
@Injectable()
export class PullHost {
  retryPreview: () => void = () => undefined;
}
