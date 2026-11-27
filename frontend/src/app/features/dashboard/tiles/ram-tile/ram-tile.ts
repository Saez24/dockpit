import { Component, computed, inject, input } from '@angular/core';
import { Frame } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { KibPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';

/** Aufteilung in KiB für Legende und Diagramm. */
export interface MemSplit { usedKB: number; cacheKB: number; freeKB: number }

/**
 * Belegt / Cache / Frei: `used` = total − available (wie `free`), Cache aus `cachedKB`,
 * höchstens bis `total` gefüllt; Frei ist der Rest.
 */
export function memSplit(m: Frame['mem']): MemSplit {
  const total = m.totalKB > 0 ? m.totalKB : 0;
  const usedKB = Math.min(Math.max(m.usedKB, 0), total);
  const cacheKB = Math.min(Math.max(m.cachedKB, 0), total - usedKB);
  return { usedKB, cacheKB, freeKB: total - usedKB - cacheKB };
}

/** RAM-Kachel mit SVG-Ringdiagrammen und lesbaren Legenden für RAM und optional Swap. */
@Component({
  selector: 'app-ram-tile',
  imports: [KibPipe, Sparkline],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    .usage { display: flex; align-items: center; flex-wrap: wrap; gap: .75rem; margin: .5rem 0; }
    .ring { width: 6.5rem; height: 6.5rem; flex: 0 0 auto; transform: rotate(-90deg); }
    .ring circle { fill: none; stroke-width: 12; }
    .ram { --ram-used: var(--usage-orange); --ram-free: var(--ok); }
    .ram.critical { --ram-used: var(--bad); }
    .ring .used { stroke: var(--ram-used, var(--accent)); }
    .ring .cache { stroke: var(--muted); }
    .ring .free { stroke: var(--ram-free, var(--border)); }
    .legend { display: grid; gap: .25rem; flex: 1; margin: 0; font-size: .85rem; font-variant-numeric: tabular-nums; font-size: small; }
    .legend div { display: flex; align-items: center; justify-content: space-between; gap: .75rem; }
    .legend dt { color: var(--muted); display: flex; align-items: center; gap: .35rem; }
    .legend dd { margin: 0; }
    .sw { display: inline-block; width: .6rem; height: .6rem; border-radius: 2px; }
    .sw.used { background: var(--ram-used, var(--accent)); } .sw.cache { background: var(--muted); } .sw.free { background: var(--ram-free, var(--border)); }
    .swap-title { margin: .75rem 0 0; font-size: .85rem; font-weight: 500; color: var(--muted); }`,
  template: `
    @let m = mem();
    @let s = split();
    <h3 class="tile-title">{{ locale.t('tiles.mem.title') }}</h3>
    <p class="big">{{ locale.format('tiles.mem.summary', { used: (s.usedKB | kib), total: (m.totalKB | kib) }) }}</p>
    @let used = m.totalKB > 0 ? s.usedKB / m.totalKB * 100 : 0;
    <div class="usage ram" [class.critical]="used >= 80">
      @if (m.totalKB > 0) {
        @let cache = s.cacheKB / m.totalKB * 100;
        <svg class="ring" viewBox="0 0 80 80" aria-hidden="true" focusable="false">
          <circle class="free" cx="40" cy="40" r="33" />
          <circle class="used" cx="40" cy="40" r="33" pathLength="100" [attr.stroke-dasharray]="used + ' 100'" />
          <circle class="cache" cx="40" cy="40" r="33" pathLength="100"
            [attr.stroke-dasharray]="cache + ' 100'" [attr.stroke-dashoffset]="-used" />
        </svg>
      }
      <dl class="legend">
        <div><dt><span class="sw used" aria-hidden="true"></span>{{ locale.t('tiles.mem.used') }}</dt><dd>{{ s.usedKB | kib }}</dd></div>
        <div><dt><span class="sw cache" aria-hidden="true"></span>{{ locale.t('tiles.mem.cache') }}</dt><dd>{{ s.cacheKB | kib }}</dd></div>
        <div><dt><span class="sw free" aria-hidden="true"></span>{{ locale.t('tiles.mem.free') }}</dt><dd>{{ s.freeKB | kib }}</dd></div>
      </dl>
    </div>
    <app-sparkline series="memPct" [max]="100" [label]="locale.t('tiles.mem.title')" />
    @if (m.swapTotalKB > 0) {
      @let usedKB = swapUsedKB();
      <h4 class="swap-title">{{ locale.t('tiles.mem.swap') }}</h4>
      <div class="usage swap">
        <svg class="ring" viewBox="0 0 80 80" aria-hidden="true" focusable="false">
          <circle class="free" cx="40" cy="40" r="33" />
          <circle class="used" cx="40" cy="40" r="33" pathLength="100"
            [attr.stroke-dasharray]="(usedKB / m.swapTotalKB * 100) + ' 100'" />
        </svg>
        <dl class="legend">
          <div><dt><span class="sw used" aria-hidden="true"></span>{{ locale.t('tiles.mem.used') }}</dt><dd>{{ usedKB | kib }}</dd></div>
          <div><dt><span class="sw free" aria-hidden="true"></span>{{ locale.t('tiles.mem.free') }}</dt><dd>{{ m.swapTotalKB - usedKB | kib }}</dd></div>
        </dl>
      </div>
    }`,
})
export class RamTile {
  protected readonly locale = inject(LocaleService);
  readonly mem = input.required<Frame['mem']>();
  protected readonly split = computed(() => memSplit(this.mem()));
  protected readonly swapUsedKB = computed(() => {
    const m = this.mem();
    return Math.min(Math.max(0, m.swapUsedKB), m.swapTotalKB);
  });
}
