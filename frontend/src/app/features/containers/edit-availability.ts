import { Service, signal } from '@angular/core';

/**
 * Merkt sich, wenn die Bearbeitung serverseitig fehlt (`503 edit_unsupported`) oder ein Container
 * nicht unterstützt wird (`501 edit_unsupported`). Die Bearbeitungsseite meldet es, die Liste
 * sperrt danach den Menüeintrag. Gilt bis zum Neuladen der App.
 */
@Service()
export class EditAvailability {
  readonly unavailable = signal(false);
  readonly unsupported = signal<ReadonlySet<string>>(new Set());

  markUnsupported(id: string) {
    this.unsupported.update((ids) => new Set([...ids, id]));
  }
}
