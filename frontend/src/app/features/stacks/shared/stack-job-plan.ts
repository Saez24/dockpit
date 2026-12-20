import type { StackAction } from '../../../core/api/stack';

/** Plan aus der Vorschau, ohne Werte (Reihenfolge, Aktion je Dienst, Dienste mit `rollback_data_compat`). */
export interface StackJobPlan {
  order: string[];
  actions: Readonly<Record<string, StackAction>>;
  compat: readonly string[];
  /** Stack-Update statt Bereitstellung (Texte, bis der Jobstatus `kind` liefert). */
  update?: boolean;
  /** Stack entfernen. */
  remove?: boolean;
}
