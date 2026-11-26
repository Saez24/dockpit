import { Injector, Service, inject } from '@angular/core';

/** Inhalt einer destruktiven Bestätigung. Alle Texte bereits übersetzt; Serverdaten nur als Text. */
export interface ConfirmDialogData {
  title: string;
  body: string;
  /** Muss exakt (Groß-/Kleinschreibung) eingetippt werden, bevor bestätigt werden kann. */
  name: string;
  /** Vorschau dessen, was ausgeführt wird – eine Zeile je Befehl/Aufruf, sprachneutral. */
  previewCommands: string[];
  /** Optionaler Erklärtext unter der Vorschau. */
  previewNote?: string;
  submitLabel: string;
}

/**
 * Destruktive Bestätigung (Namenseingabe, Befehlsvorschau, Audit-Hinweis).
 * Der Dialog samt Material-Code wird erst beim ersten Aufruf geladen.
 */
@Service()
export class ConfirmService {
  private readonly injector = inject(Injector);

  /** `true` nur bei ausdrücklicher Bestätigung; Abbrechen, Escape und Hintergrund → `false`. */
  async ask(data: ConfirmDialogData): Promise<boolean> {
    const { openConfirmDialog } = await import('./confirm-dialog');
    return openConfirmDialog(this.injector, data);
  }
}
