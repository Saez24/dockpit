import type { StackAction, StackPreviewFolder } from '../../../core/api/stack';

/** Plan aus der Vorschau, ohne Werte (Reihenfolge, Aktion je Dienst, Dienste mit `rollback_data_compat`). */
export interface StackJobPlan {
  order: string[];
  actions: Readonly<Record<string, StackAction>>;
  compat: readonly string[];
  /** Stack-Update statt Bereitstellung (Texte, bis der Jobstatus `kind` liefert). */
  update?: boolean;
  /** Neue Ordner, deren Besitzer der Nutzer danach selbst ändern muss. */
  chownFolders?: readonly StackPreviewFolder[];
  /** Stack entfernen. */
  remove?: boolean;
}
