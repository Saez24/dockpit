import { ImageChanges } from '../../../core/api/container-update';
import { LocaleService } from '../../../core/i18n/locale.service';

export interface ImageRow { label: string; lines: string[] }

/** `imageChanges` (§7.4) als Textzeilen, für Einzelcontainer und Stack-Dienste. */
export function imageChangeRows(changes: ImageChanges, locale: LocaleService): ImageRow[] {
  const t = (key: string) => locale.t(key);
  const value = (v: string | string[] | null) => (Array.isArray(v) ? v.join(' ') : v) || t('update.change.empty');
  const rows: ImageRow[] = [];
  const push = (field: keyof ImageChanges, lines: string[]) => rows.push({ label: t(`update.change.${field}`), lines });
  for (const field of ['user', 'entrypoint', 'cmd', 'healthcheck'] as const) {
    const change = changes[field];
    if (change) push(field, [`${value(change.old)} → ${value(change.new)}`]);
  }
  for (const field of ['exposedPorts', 'volumes', 'labelKeys', 'envNames'] as const) {
    const change = changes[field] as Partial<Record<'added' | 'changed' | 'removed', string[]>> | undefined;
    if (!change) continue;
    push(field, (['added', 'changed', 'removed'] as const).flatMap((kind) => change[kind]?.length
      ? [`${t(`update.change.${kind}`)}: ${change[kind]!.join(', ')}`] : []));
  }
  return rows;
}
