import { InjectionToken, Injector } from '@angular/core';
import { Observable } from 'rxjs';

/** Was AuthService vom offenen Passwort-Dialog braucht (strukturell erfüllt von `MatDialogRef`). */
export interface ElevateDialogHandle {
  close(ok: boolean): void;
  afterClosed(): Observable<boolean | undefined>;
}

/** Öffnet den Passwort-Dialog im angegebenen (Root-)Injector. */
export type ElevateDialogOpener = (injector: Injector) => ElevateDialogHandle;

/**
 * Lädt den Passwort-Dialog erst bei Bedarf (eigener Chunk mit Material-Dialog und Signal Forms),
 * damit nichts davon im Main-Chunk landet. In Tests überschreibbar.
 */
export const ELEVATE_DIALOG_LOADER = new InjectionToken<() => Promise<ElevateDialogOpener>>('ELEVATE_DIALOG_LOADER', {
  providedIn: 'root',
  factory: () => () => import('../../shell/elevate-dialog/elevate-dialog').then((m) => m.openElevateDialog),
});
