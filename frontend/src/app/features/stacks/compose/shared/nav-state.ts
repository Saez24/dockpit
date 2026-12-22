import { Router } from '@angular/router';

/**
 * State der laufenden Navigation, aber nur bei Klick bzw. `navigate`: bei Zurück/Vor (`popstate`) liefert
 * der Browser den alten State erneut, und der darf weder bereitstellen noch Meldungen wiederholen.
 */
export function imperativeState(router: Router): Record<string, unknown> | undefined {
  const navigation = router.currentNavigation();
  return navigation?.trigger === 'imperative' ? navigation.extras.state : undefined;
}
