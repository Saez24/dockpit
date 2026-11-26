import { Component, DestroyRef, computed, inject } from '@angular/core';
import { reloadEvery, disksResource, dockerSummaryResource } from '../../core/api/resources';
import { DiskInfo } from '../../core/api/types';
import { LocaleService } from '../../core/i18n/locale.service';
import { MonitorService, MonitorState } from '../../core/monitor/monitor.service';

const fmt = (b: number) => {
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; }
  return `${b.toFixed(i ? 1 : 0)} ${u[i]}`;
};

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

@Component({
  styles: `
    .section { margin-top: 1.5rem; }
    .stale { opacity: .55; }
  `,
  template: `
    <h2>{{ locale.t('dashboard.title') }}</h2>
    <p class="muted">
      <!-- Nur der Status ist live; der Hinweis steht außerhalb, sonst Mehrfachansagen. -->
      <span class="status" aria-live="polite">{{ locale.format('stream.ariaStatus', { state: locale.t(stateKey()) }) }}</span>
      @if (hint(); as h) { <span class="hint"> · {{ locale.t(h) }}</span> }
    </p>
    @if (monitor.staticInfo(); as s) {
      <p class="muted">{{ s.hostname }} · {{ s.osPrettyName }} · {{ locale.format('dashboard.kernel', { version: s.kernel }) }}
        @if (s.cpuModel) { · {{ s.cpuModel }} }
        @if (frame(); as f) {
          · {{ locale.format('dashboard.uptimeLabel', { value: uptime(f.uptime) }) }}
          · {{ locale.format('dashboard.load', { value: f.cpu.load.join(' ') }) }}
        }
      </p>
    }
    @if (frame(); as f) {
      <div class="grid" [class.stale]="stale()" aria-live="off">
        <div class="card">
          <div class="muted">{{ locale.t('tiles.cpu.title') }}</div>
          <strong>{{ f.cpu.total.toFixed(0) }} %</strong>
          <div class="bar" [class.warn]="f.cpu.total > 70" [class.bad]="f.cpu.total > 90"><span [style.width.%]="f.cpu.total"></span></div>
        </div>
        <div class="card">
          <div class="muted">{{ locale.t('tiles.mem.title') }}</div>
          <strong>{{ locale.format('tiles.mem.summary', { used: fmt(f.mem.usedKB * 1024), total: fmt(f.mem.totalKB * 1024) }) }}</strong>
          <div class="bar" [class.warn]="memPct() > 70" [class.bad]="memPct() > 90"><span [style.width.%]="memPct()"></span></div>
        </div>
        <div class="card">
          <div class="muted">{{ locale.t('tiles.net.title') }} · {{ locale.t('tiles.net.total') }}</div>
          <strong>↓ {{ fmt(f.net.rxBps) }}/s · ↑ {{ fmt(f.net.txBps) }}/s</strong>
        </div>
        <div class="card">
          <div class="muted">{{ locale.t('tiles.power.title') }}</div>
          @if (f.power.available && f.power.totalW !== undefined) {
            <strong>{{ f.power.totalW.toFixed(1) }} W</strong>
          } @else {
            <strong>{{ locale.t('tiles.power.unavailableTitle') }}</strong>
            <p class="muted">{{ f.power.note || locale.t('tiles.power.unavailableHint') }}</p>
          }
        </div>
      </div>
    }
    <div class="grid section">
      <div class="card">
        <div class="muted">{{ locale.t('tiles.docker.title') }}</div>
        @if (summary.hasValue()) {
          @let d = summary.value();
          <strong>{{ d.running }} {{ locale.t('tiles.docker.running') }}</strong>
          <p class="muted">{{ d.paused }} {{ locale.t('tiles.docker.paused') }} · {{ d.stopped }} {{ locale.t('tiles.docker.stopped') }}
            · {{ d.unhealthy }} {{ locale.t('tiles.docker.unhealthy') }} · {{ locale.format('tiles.docker.total', { n: d.total }) }}</p>
        } @else if (summary.error()) {
          <p>{{ locale.t('tiles.docker.unavailable') }}</p>
          <p class="muted">{{ locale.t('tiles.docker.unavailableHint') }}</p>
        }
      </div>
    </div>
    <h2 class="section">{{ locale.t('tiles.disks.title') }}</h2>
    @if (disks.hasValue()) {
      <div class="grid">
        @for (d of disks.value(); track d.mount) {
          <div class="card">
            <div class="muted">{{ d.mount }} · {{ d.fsType }}</div>
            @switch (d.state) {
              @case ('ok') {
                <strong>{{ locale.format('tiles.disks.usage', { used: fmt(d.usedBytes), total: fmt(d.usedBytes + d.availBytes) }) }}</strong>
                <div class="bar" [class.warn]="pct(d) > 80" [class.bad]="pct(d) > 92"><span [style.width.%]="pct(d)"></span></div>
              }
              @case ('timeout') { <p class="muted">{{ locale.t('tiles.disks.timeout') }}</p> }
              @default { <p class="muted">{{ locale.t('tiles.disks.error') }}</p> }
            }
          </div>
        } @empty { <p class="muted">{{ locale.t('tiles.disks.empty') }}</p> }
      </div>
    } @else if (disks.error(); as e) {
      <p class="err">{{ locale.errorText(e) }}</p>
    }`,
})
export class Dashboard {
  protected readonly monitor = inject(MonitorService);
  protected readonly locale = inject(LocaleService);
  protected readonly fmt = fmt;
  protected readonly disks = disksResource();
  protected readonly summary = dockerSummaryResource();
  protected readonly frame = this.monitor.frame;
  protected readonly stateKey = computed(() => STATE_KEYS[this.monitor.state()]);
  protected readonly stale = computed(() => this.monitor.state() !== 'live');
  protected readonly memPct = computed(() => {
    const m = this.frame()?.mem;
    return m && m.totalKB > 0 ? (m.usedKB / m.totalKB) * 100 : 0;
  });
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

  protected uptime(s: number) {
    const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), min = Math.floor((s % 3600) / 60);
    if (d > 0) return this.locale.format('dashboard.uptime.daysHours', { d, h });
    if (h > 0) return this.locale.format('dashboard.uptime.hoursMinutes', { h, min });
    return this.locale.format('dashboard.uptime.minutes', { min });
  }

  /** Belegung wie `df`: used / (used + avail). */
  protected pct = (d: DiskInfo) => {
    const base = d.usedBytes + d.availBytes;
    return base > 0 ? (d.usedBytes / base) * 100 : 0;
  };
}
