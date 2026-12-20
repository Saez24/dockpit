import { DestroyRef, inject, signal } from '@angular/core';
import type { StackFinding } from '../../../core/api/stack';
import { LocaleService } from '../../../core/i18n/locale.service';
import type { violationMessage } from '../../containers/edit/edit-spec.validators';

type ViolationMessage = typeof violationMessage;

/** Text eines Befunds: `stackFindings.<code>`, sonst Katalog aus `violation.go`, sonst generisch. Nie der rohe Code. */
export function stackFindingText(f: StackFinding, locale: LocaleService, catalog: ViolationMessage | null): string {
  // Zwei Codes sind ohne ihren Pfad zu allgemein (stack-env-folders.md §3, §4).
  if (f.code === 'invalid_value' && f.path === 'projectDirectory') return locale.t('stackFindings.project_directory_invalid');
  if (f.code === 'required_missing' && f.path.includes('env_file')) return locale.t('stackFindings.env_file_missing');
  const key = `stackFindings.${f.code}`;
  if (locale.has(key)) return locale.t(key);
  if (catalog) {
    const message = catalog({ code: f.code, path: f.path });
    if (locale.has(message.key)) return locale.format(message.key, message.params);
  }
  return locale.t('form.invalid');
}

/** Wie `stackFindingText`, lädt den Katalog aber erst, wenn ein Befund ihn braucht. Im Injektionskontext aufrufen. */
export function injectStackFindingText() {
  const locale = inject(LocaleService);
  const destroyRef = inject(DestroyRef);
  const catalog = signal<ViolationMessage | null>(null);
  return {
    load(findings: readonly StackFinding[]): void {
      if (catalog() || findings.every((f) => locale.has(`stackFindings.${f.code}`))) return;
      void import('../../containers/edit/edit-spec.validators').then(
        (m) => { if (!destroyRef.destroyed) catalog.set(m.violationMessage); },
        () => undefined,
      );
    },
    text: (f: StackFinding): string => stackFindingText(f, locale, catalog()),
  };
}
