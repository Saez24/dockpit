import { Component, inject, input } from '@angular/core';
import { DiskInfo } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { Bar } from '../../../../shared/bar/bar';
import { BytesPipe } from '../../../../shared/format/unit-pipes';

/** Belegung wie `df`: used / (used + avail) in %. */
export function diskPercent(d: DiskInfo): number {
  const base = d.usedBytes + d.availBytes;
  return base > 0 ? (d.usedBytes / base) * 100 : 0;
}

/** Laufwerke (`/api/system/disks`): Balken je Mount, `timeout`/`error` als neutraler Hinweis. */
@Component({
  selector: 'app-disks-tile',
  imports: [Bar, BytesPipe],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    ul { list-style: none; margin: 0; padding: 0; }
    li { padding: .4rem 0; border-top: 1px solid var(--border); }
    li:first-child { border-top: 0; }
    .head { display: flex; justify-content: space-between; gap: .75rem; font-size: .9rem; }
    .mount { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .fs { font-size: .75rem; color: var(--muted); margin-left: .35rem; }
    .usage { font-size: .85rem; font-variant-numeric: tabular-nums; }`,
  template: `
    <h3 class="tile-title">{{ locale.t('tiles.disks.title') }}</h3>
    @if (disks(); as list) {
      <ul>
        @for (d of list; track d.mount) {
          <li>
            <div class="head">
              <span class="mount">{{ d.mount }}<span class="fs">{{ d.fsType }}</span></span>
              @switch (d.state) {
                @case ('ok') { <span class="usage">{{ locale.format('tiles.disks.usage', { used: (d.usedBytes | bytes), total: (d.usedBytes + d.availBytes | bytes) }) }}</span> }
                @case ('timeout') { <span class="muted">{{ locale.t('tiles.disks.timeout') }}</span> }
                @default { <span class="muted">{{ locale.t('tiles.disks.error') }}</span> }
              }
            </div>
            @if (d.state === 'ok') {
              <app-bar [value]="percent(d)" [label]="locale.format('tiles.disks.usageAria', { mount: d.mount })" [warnAt]="80" [badAt]="90" />
            }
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
  readonly disks = input<readonly DiskInfo[] | null>(null);
  readonly error = input<unknown>(undefined);
  protected readonly percent = diskPercent;
}
