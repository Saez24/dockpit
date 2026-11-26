import { Component, computed, inject, input } from '@angular/core';
import { Frame } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { NumPipe, WattPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';

/** Beschriftung der Summenquelle (docs/FRONTEND.md §4); unbekannte Quellen ohne Beschriftung. */
const SOURCE_KEYS: ReadonlyMap<string, string> = new Map([
  ['rapl-package', 'tiles.power.sourceRaplPackage'],
  ['rapl-psys', 'tiles.power.sourceRaplPsys'],
  ['battery', 'tiles.power.sourceBattery'],
]);

/** Hochrechnung „≈ x kWh / Monat“: W × 24 × 30 / 1000. */
export function monthlyKwh(watts: number): number {
  return (watts * 24 * 30) / 1000;
}

/**
 * Energie-Kachel. `available === false` (VM) ist ein normaler Zustand: neutrale Erklärung aus
 * `note`, kein Fehler. Unterzonen (`nested`) nur in der Liste, nie zur Summe addiert – die Summe
 * kommt fertig aus `totalW`. `note` und Sensornamen nur als Text interpoliert.
 */
@Component({
  selector: 'app-power-tile',
  imports: [NumPipe, Sparkline, WattPipe],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    .src { margin: 0; color: var(--muted); font-size: .85rem; }
    .note { margin: .35rem 0 0; color: var(--muted); font-size: .8rem; }
    .sub { margin: .75rem 0 0; font-size: .8rem; font-weight: 500; color: var(--muted); }
    ul { list-style: none; margin: .25rem 0 0; padding: 0; }
    li { display: flex; justify-content: space-between; gap: .75rem; padding: .25rem 0; border-top: 1px solid var(--border); font-size: .85rem; font-variant-numeric: tabular-nums; }
    li.nested { padding-left: 1rem; color: var(--muted); }
    .tag { margin-left: .35rem; font-size: .75rem; color: var(--muted); }`,
  template: `
    @let p = power();
    <h3 class="tile-title">{{ locale.t('tiles.power.title') }}</h3>
    @if (!p.available) {
      <p class="big muted">{{ locale.t('tiles.power.unavailableTitle') }}</p>
      <p class="note">{{ p.note || locale.t('tiles.power.unavailableHint') }}</p>
    } @else {
      <p class="big">{{ p.totalW | watt }}</p>
      @if (sourceKey(); as k) { <p class="src">{{ locale.t(k) }}</p> }
      <app-sparkline series="power" [label]="locale.t('tiles.power.title')" />
      @if (p.totalW !== undefined) {
        <p class="note">{{ locale.format('tiles.power.estimate', { kwh: (kwh() | num: 1) }) }} · {{ locale.t('tiles.power.estimateNote') }}</p>
      }
      @if (p.totalSource === 'rapl-package' || p.totalSource === 'rapl-psys') {
        <p class="note">{{ locale.t('tiles.power.info') }}</p>
      }
      @if (p.sources?.length) {
        <h4 class="sub">{{ locale.t('tiles.power.sourcesTitle') }}</h4>
        <ul>
          @for (s of p.sources; track s.id) {
            <li [class.nested]="s.nested">
              <span>{{ s.name }}@if (s.nested) {<span class="tag">{{ locale.t('tiles.power.nested') }}</span>}</span>
              <span>{{ s.watts | watt }}</span>
            </li>
          }
        </ul>
      }
    }`,
})
export class PowerTile {
  protected readonly locale = inject(LocaleService);
  readonly power = input.required<Frame['power']>();
  protected readonly sourceKey = computed(() => SOURCE_KEYS.get(this.power().totalSource ?? '') ?? null);
  protected readonly kwh = computed(() => {
    const w = this.power().totalW;
    return typeof w === 'number' ? monthlyKwh(w) : null;
  });
}
