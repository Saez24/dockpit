import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, inject, input, signal } from '@angular/core';
import { Frame } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { BytesPerSecPipe, LinkSpeedPipe, NumPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';

type Iface = Frame['net']['ifaces'][number];

/**
 * Auslastung einer Schnittstelle in % relativ zu `speedMbps` (Vollduplex: die stärkere Richtung).
 * Ohne bekannte Geschwindigkeit → `null`.
 */
export function utilization(i: Iface): number | null {
  if (typeof i.speedMbps !== 'number' || !(i.speedMbps > 0)) return null;
  const bits = Math.max(i.rxBps, i.txBps) * 8;
  return Math.min(100, (bits / (i.speedMbps * 1_000_000)) * 100);
}

/**
 * Netzwerk-Kachel: Summe ↓/↑ der physischen Schnittstellen, Liste (physisch zuerst, virtuelle
 * eingeklappt). Pfeile sind rein visuell (`aria-hidden`); Screenreader lesen `tiles.net.ratesAria`.
 * Schnittstellennamen nur als Text interpoliert.
 */
@Component({
  selector: 'app-net-tile',
  imports: [BytesPerSecPipe, LinkSpeedPipe, NgTemplateOutlet, NumPipe, Sparkline],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    ul { list-style: none; margin: .25rem 0 0; padding: 0; }
    li { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 0 .75rem; padding: .3rem 0; border-top: 1px solid var(--border); font-size: .85rem; font-variant-numeric: tabular-nums; }
    .name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .util { grid-column: 1 / -1; color: var(--muted); font-size: .75rem; }
    .sub { margin: .75rem 0 0; font-size: .8rem; font-weight: 500; color: var(--muted); }
    .toggle { min-height: 44px; margin-top: .25rem; }`,
  template: `
    @let n = net();
    <h3 class="tile-title">{{ locale.t('tiles.net.title') }} · {{ locale.t('tiles.net.total') }}</h3>
    <p class="big">
      <span aria-hidden="true">{{ locale.format('tiles.net.rates', { rx: (n.rxBps | bytesPerSec), tx: (n.txBps | bytesPerSec) }) }}</span>
      <span class="visually-hidden">{{ locale.format('tiles.net.ratesAria', { rx: (n.rxBps | bytesPerSec), tx: (n.txBps | bytesPerSec) }) }}</span>
    </p>
    <h4 class="sub">{{ locale.t('tiles.net.rx') }}</h4>
    <app-sparkline series="rx" [label]="locale.t('tiles.net.rx')" />
    @if (physical().length > 0) {
      <h4 class="sub">{{ locale.t('tiles.net.interfaces') }}</h4>
      <ul>
        @for (i of physical(); track i.name) { <ng-container *ngTemplateOutlet="row; context: { $implicit: i }" /> }
      </ul>
    }
    @if (virtual().length > 0) {
      <button type="button" class="toggle" aria-controls="net-virtual" [attr.aria-expanded]="showVirtual()" (click)="showVirtual.set(!showVirtual())">
        {{ locale.t(showVirtual() ? 'tiles.net.hideVirtual' : 'tiles.net.showVirtual') }}
      </button>
      <ul id="net-virtual" [hidden]="!showVirtual()">
        @if (showVirtual()) {
          @for (i of virtual(); track i.name) { <ng-container *ngTemplateOutlet="row; context: { $implicit: i }" /> }
        }
      </ul>
    }
    <ng-template #row let-i>
      <li>
        <span class="name">{{ i.name }}</span>
        <span>
          <span aria-hidden="true">{{ locale.format('tiles.net.rates', { rx: (i.rxBps | bytesPerSec), tx: (i.txBps | bytesPerSec) }) }}</span>
          <span class="visually-hidden">{{ locale.format('tiles.net.ratesAria', { rx: (i.rxBps | bytesPerSec), tx: (i.txBps | bytesPerSec) }) }}</span>
        </span>
        @let u = utilization(i);
        @if (u !== null) {
          <span class="util">{{ locale.format('tiles.net.utilization', { percent: (u | num), speed: (i.speedMbps | linkSpeed) }) }}</span>
        }
      </li>
    </ng-template>`,
})
export class NetTile {
  protected readonly locale = inject(LocaleService);
  readonly net = input.required<Frame['net']>();
  protected readonly showVirtual = signal(false);
  protected readonly physical = computed(() => this.net().ifaces.filter((i) => i.physical));
  protected readonly virtual = computed(() => this.net().ifaces.filter((i) => !i.physical));
  protected readonly utilization = utilization;
}
