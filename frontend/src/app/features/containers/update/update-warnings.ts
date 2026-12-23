/** Warntexte des Einzelcontainer-Updates, für den Dialog und die „Alle“-Liste. */
import { ImageChanges } from '../../../core/api/container-update';
import { LocaleService } from '../../../core/i18n/locale.service';
import { WARNING_LABELS } from '../edit/edit-warnings';

export interface UpdateWarningContext {
  sharedTag?: { containers: string[]; stacks: string[] };
  imageChanges?: ImageChanges;
}

const WARNING_ORDER = ['rollback_data_compat', 'origin_unverified'];
const warningRank = (code: string) => (WARNING_ORDER.indexOf(code) + 1 || WARNING_ORDER.length + 1);

/** Ohne Doppelte; `rollback_data_compat` zuerst, dann `origin_unverified`. */
export const sortWarningCodes = (codes: readonly string[]): string[] =>
  [...new Set(codes)].sort((a, b) => warningRank(a) - warningRank(b));

/** Unbekannte Codes erscheinen als Code. */
export function updateWarningText(locale: LocaleService, code: string, context: UpdateWarningContext): string {
  switch (code) {
    case 'rollback_data_compat':
    case 'tag_points_elsewhere':
    case 'image_user_root':
    case 'origin_unverified':
    case 'writable_layer':
      return locale.t(`update.warning.${code}`);
    case 'shared_tag': {
      const { containers = [], stacks = [] } = context.sharedTag ?? {};
      return locale.format('update.warning.shared_tag', {
        names: [...containers, ...stacks.map((s) => locale.format('update.stackName', { name: s }))].join(', '),
      });
    }
    case 'image_new_published_ports':
      return locale.format('update.warning.image_new_published_ports', {
        ports: context.imageChanges?.exposedPorts?.added.join(', ') ?? '',
      });
    default: {
      const key = WARNING_LABELS[code];
      return key ? locale.t(key) : code;
    }
  }
}
