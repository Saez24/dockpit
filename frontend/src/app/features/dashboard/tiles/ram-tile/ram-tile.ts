import { Component, computed, inject, input } from '@angular/core';
import { Frame } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { Bar } from '../../../../shared/bar/bar';
import { KibPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';

/** Anteile des gestapelten Balkens in % (Summe ≤ 100). */
export interface MemSplit { used: number; cache: number; freeKB: number }

/**
 * Belegt / Cache / Frei: `used` = total − available (wie `free`), Cache aus `cachedKB`,
 * höchstens bis `total` gefüllt; Frei ist der Rest.
 */
export function memSplit(m: Frame['mem']): MemSplit {
  const total = m.totalKB > 0 ? m.totalKB : 0;
  if (total === 0) return { used: 0, cache: 0, freeKB: 0 };
  const used = Math.min(Math.max(m.usedKB, 0), total);
  const cache = Math.min(Math.max(m.cachedKB, 0), total - used);
  return { used: (used / total) * 100, cache: (cache / total) * 100, freeKB: total - used - cache };
}

/** RAM-Kachel: gestapelter Balken (SVG, `[attr.width]`), Legende mit Zahlen, Swap nur wenn vorhanden. */
@Component({
  selector: 'app-ram-tile',
  imports: [Bar, KibPipe, Sparkline],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    .stack { display: block; width: 100%; height: 8px; margin: .4rem 0; border-radius: 4px; overflow: hidden; background: var(--hover); }
    .used { fill: var(--accent); }
    .cache { fill: var(--muted); }
    .legend { display: flex; flex-wrap: wrap; gap: .25rem 1rem; margin: 0 0 .5rem; font-size: .85rem; font-variant-numeric: tabular-nums; }
    .legend div { display: flex; align-items: center; gap: .35rem; }
    .legend dt { color: var(--muted); display: flex; align-items: center; gap: .35rem; }
    .legend dd { margin: 0; }
    .sw { display: inline-block; width: .6rem; height: .6rem; border-radius: 2px; }
    .sw.used { background: var(--accent); } .sw.cache { background: var(--muted); } .sw.free { background: var(--hover); border: 1px solid var(--border); }
    .swap { margin-top: .5rem; }
    .swap .row { display: flex; justify-content: space-between; font-size: .85rem; }`,
  template: `
    @let m = mem();
    @let s = split();
    <h3 class="tile-title">{{ locale.t('tiles.mem.title') }}</h3>
    <p class="big">{{ locale.format('tiles.mem.summary', { used: (m.usedKB | kib), total: (m.totalKB | kib) }) }}</p>
    <svg class="stack" viewBox="0 0 100 1" preserveAspectRatio="none" aria-hidden="true" focusable="false">
      <rect class="used" x="0" y="0" height="1" [attr.width]="s.used" />
      <rect class="cache" y="0" height="1" [attr.x]="s.used" [attr.width]="s.cache" />
    </svg>
    <dl class="legend">
      <div><dt><span class="sw used" aria-hidden="true"></span>{{ locale.t('tiles.mem.used') }}</dt><dd>{{ m.usedKB | kib }}</dd></div>
      <div><dt><span class="sw cache" aria-hidden="true"></span>{{ locale.t('tiles.mem.cache') }}</dt><dd>{{ m.cachedKB | kib }}</dd></div>
      <div><dt><span class="sw free" aria-hidden="true"></span>{{ locale.t('tiles.mem.free') }}</dt><dd>{{ s.freeKB | kib }}</dd></div>
    </dl>
    <app-sparkline series="memPct" [max]="100" [label]="locale.t('tiles.mem.title')" />
    @if (m.swapTotalKB > 0) {
      <div class="swap">
        <div class="row">
          <span class="muted">{{ locale.t('tiles.mem.swap') }}</span>
          <span>{{ locale.format('tiles.mem.swapValue', { used: (m.swapUsedKB | kib), total: (m.swapTotalKB | kib) }) }}</span>
        </div>
        <app-bar [value]="swapPct()" [label]="locale.t('tiles.mem.swap')" [warnAt]="50" [badAt]="80" />
      </div>
    }`,
})
export class RamTile {
  protected readonly locale = inject(LocaleService);
  readonly mem = input.required<Frame['mem']>();
  protected readonly split = computed(() => memSplit(this.mem()));
  protected readonly swapPct = computed(() => {
    const m = this.mem();
    return m.swapTotalKB > 0 ? (m.swapUsedKB / m.swapTotalKB) * 100 : 0;
  });
}
