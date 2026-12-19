import { LocaleService } from '../../../core/i18n/locale.service';

/** `entry` relativ zum Home als Anzeigepfad: `.` ist das Home, `''` steht für `/` und `/home`. */
export function secretFolderPlace(entry: string, home: string, locale: LocaleService): string {
  if (entry === '') return locale.t('secretFolders.finding.system');
  return entry === '.' ? home : `${home}/${entry}`;
}
