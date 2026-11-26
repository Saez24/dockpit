import { Component, DestroyRef, computed, inject } from '@angular/core';
import { reloadEvery, disksResource, dockerSummaryResource } from '../../core/api/resources';
import { LocaleService } from '../../core/i18n/locale.service';
import { MonitorService, MonitorState } from '../../core/monitor/monitor.service';
import { NumPipe, UptimePipe } from '../../shared/format/unit-pipes';
import { ContainersTile } from './tiles/containers-tile/containers-tile';
import { CpuTile } from './tiles/cpu-tile/cpu-tile';
import { DisksTile } from './tiles/disks-tile/disks-tile';
import { NetTile } from './tiles/net-tile/net-tile';
import { PowerTile } from './tiles/power-tile/power-tile';
import { RamTile } from './tiles/ram-tile/ram-tile';

const STATE_KEYS: Record<MonitorState, string> = {
  idle: 'stream.state.idle',
  connecting: 'stream.state.connecting',
  live: 'stream.state.live',
  reconnecting: 'stream.state.reconnecting',
  expired: 'stream.state.expired',
  revoked: 'stream.state.revoked',
  unavailable: 'stream.state.unavailable',
};

/** Laufwerke und Docker-Übersicht höchstens alle 30 s (docs/FRONTEND.md §6.7). */
export const DASHBOARD_REFRESH_MS = 30_000;

/** Dashboard-Seite: Kopfzeile + Kacheln. Hält das Stream-Abo und die 30-s-Ressourcen. */
@Component({
  imports: [ContainersTile, CpuTile, DisksTile, NetTile, NumPipe, PowerTile, RamTile, UptimePipe],
  styles: `
    .head { margin: 0 0 1rem; }
    .section { margin-top: 1rem; }
    .stale { opacity: .55; }`,
  template: `
    <h2>{{ locale.t('dashboard.title') }}</h2>
    <p class="muted">
      <!-- Nur der Status ist live; der Hinweis steht außerhalb, sonst Mehrfachansagen. -->
      <span class="status" aria-live="polite">{{ locale.format('stream.ariaStatus', { state: locale.t(stateKey()) }) }}</span>
      @if (hint(); as h) { <span class="hint"> · {{ locale.t(h) }}</span> }
    </p>
    @if (monitor.staticInfo(); as s) {
      <p class="muted head">{{ s.hostname }} · {{ s.osPrettyName }} · {{ locale.format('dashboard.kernel', { version: s.kernel }) }}
        @if (s.cpuModel) { · {{ s.cpuModel }} }
        @if (frame(); as f) {
          · {{ locale.format('dashboard.uptimeLabel', { value: (f.uptime | uptime) }) }}
          · {{ locale.format('dashboard.load', { m1: (f.cpu.load[0] | num: 2), m5: (f.cpu.load[1] | num: 2), m15: (f.cpu.load[2] | num: 2) }) }}
        }
      </p>
    }
    @if (frame(); as f) {
      <div class="grid" [class.stale]="stale()" aria-live="off">
        <app-cpu-tile [cpu]="f.cpu" [topology]="topology()" />
        <app-ram-tile [mem]="f.mem" />
        <app-net-tile [net]="f.net" />
        <app-power-tile [power]="f.power" />
      </div>
    }
    <div class="grid section">
      <app-containers-tile [summary]="summary.hasValue() ? summary.value() : null" [unavailable]="!!summary.error()" />
      <app-disks-tile [disks]="disks.hasValue() ? disks.value() : null" [error]="disks.error()" />
    </div>`,
})
export class Dashboard {
  protected readonly monitor = inject(MonitorService);
  protected readonly locale = inject(LocaleService);
  protected readonly disks = disksResource();
  protected readonly summary = dockerSummaryResource();
  protected readonly frame = this.monitor.frame;
  /** Eigene Referenz nur bei neuem `static` – die Gruppierung in der CPU-Kachel rechnet nicht pro Frame. */
  protected readonly topology = computed(() => this.monitor.staticInfo()?.topology ?? null);
  protected readonly stateKey = computed(() => STATE_KEYS[this.monitor.state()]);
  protected readonly stale = computed(() => this.monitor.state() !== 'live');
  protected readonly hint = computed(() => {
    switch (this.monitor.state()) {
      case 'reconnecting': return 'stream.hint.reconnecting';
      case 'expired': return 'stream.hint.expired';
      case 'revoked': return 'stream.hint.revoked';
      case 'unavailable': return 'errors.too_many_streams';
      default: return null;
    }
  });

  constructor() {
    const lease = this.monitor.start();
    inject(DestroyRef).onDestroy(() => lease.stop());
    reloadEvery(DASHBOARD_REFRESH_MS, this.disks, this.summary);
  }
}
