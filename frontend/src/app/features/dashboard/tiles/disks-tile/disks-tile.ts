import { Component, inject, input } from '@angular/core';
import { DriveInfo } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { Bar } from '../../../../shared/bar/bar';
import { BytesPipe, CelsiusPipe } from '../../../../shared/format/unit-pipes';

const SMART_KEYS: ReadonlyMap<DriveInfo['smart'], string> = new Map([
  ['passed', 'tiles.disks.smartPassed'],
  ['failed', 'tiles.disks.smartFailed'],
]);

/** Kapazität und verfügbare Messwerte je Laufwerk. */
@Component({
  selector: 'app-disks-tile',
  imports: [Bar, BytesPipe, CelsiusPipe],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    ul { list-style: none; margin: 0; padding: 0; }
    li { padding: .65rem 0; border-top: 1px solid var(--border); }
    li:first-child { border-top: 0; }
    .head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: .35rem .75rem; font-size: .9rem; }
    .name { overflow-wrap: anywhere; font-weight: 600; }
    .device { margin: .25rem 0; font-size: .8rem; overflow-wrap: anywhere; }
    dl { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: .15rem .75rem; margin: .35rem 0 0; font-size: .8rem; }
    dt { color: var(--muted); }
    dd { margin: 0; text-align: right; }
    .usage { font-size: .85rem; font-variant-numeric: tabular-nums; }`,
  template: `
    <h3 class="tile-title">{{ locale.t('tiles.disks.title') }}</h3>
    @if (drives(); as list) {
      <ul>
        @for (d of list; track d.device) {
          <li>
            <div class="head">
              <span class="name">{{ d.model || d.device }}</span>
              <span>{{ locale.format('tiles.disks.capacity', { total: (d.capacityBytes | bytes) }) }}</span>
            </div>
            @if (d.model && d.model !== d.device) { <p class="device muted">{{ d.device }}</p> }
            @let used = d.usedBytes;
            @let filesystem = d.filesystemBytes;
            @if (used != null && filesystem != null && filesystem > 0) {
              <p class="usage">{{ locale.format('tiles.disks.usage', { used: (used | bytes), total: (filesystem | bytes) }) }}</p>
              <app-bar [value]="used / filesystem * 100"
                [label]="locale.format('tiles.disks.usageAria', { device: d.device })" [warnAt]="60" [badAt]="85" />
            } @else if (used != null) {
              <p class="usage">{{ locale.format('tiles.disks.used', { used: (used | bytes) }) }}</p>
            } @else {
              <p class="usage muted">{{ locale.t('tiles.disks.usageUnavailable') }}</p>
            }
            <dl>
              <dt>{{ locale.t('tiles.disks.smart') }}</dt>
              <dd [class.err]="d.smart === 'failed'">{{ locale.t(smartKeys.get(d.smart) ?? 'common.unavailable') }}</dd>
              <dt>{{ locale.t('tiles.hardware.temperature') }}</dt>
              <dd>{{ d.temperatureC == null ? locale.t('common.unavailable') : (d.temperatureC | celsius) }}</dd>
            </dl>
          </li>
        } @empty {
          <li class="muted">{{ locale.t('tiles.disks.empty') }}</li>
        }
      </ul>
    } @else if (error()) {
      <p class="err">{{ locale.errorText(error()) }}</p>
    } @else {
      <p class="muted">{{ locale.t('common.loading') }}</p>
    }`,
})
export class DisksTile {
  protected readonly locale = inject(LocaleService);
  /** `null`, solange nichts geladen ist (oder nach einem Fehler). */
  readonly drives = input<readonly DriveInfo[] | null>(null);
  readonly error = input<unknown>(undefined);
  protected readonly smartKeys = SMART_KEYS;
}
