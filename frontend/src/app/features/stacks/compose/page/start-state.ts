/** Router-State vom Anlegen zur Stack-Seite. Enthält nie YAML oder Werte. */
export interface PageStartState {
  deploy: boolean;
  pull: 'missing' | 'always';
  wait: number;
}
