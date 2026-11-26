import { Component, OnDestroy, OnInit, inject, signal } from '@angular/core';
import { ApiService, Metrics, SysInfo } from '../../core/api/api.service';

const fmt = (b: number) => {
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; }
  return `${b.toFixed(i ? 1 : 0)} ${u[i]}`;
};

@Component({
  styles: `.section { margin-top: 1.5rem; }`,
  template: `
    <h2>Dashboard</h2>
    @if (error()) { <p class="err">{{ error() }}</p> }
    @if (info(); as i) {
      <p class="muted">{{ i.hostname }} · {{ i.os }} · Kernel {{ i.kernel }} · Uptime {{ uptime(i.uptimeSec) }} · Load {{ i.load.join(' ') }}</p>
    }
    @if (m(); as m) {
      <div class="grid">
        <div class="card">
          <div class="muted">CPU</div>
          <strong>{{ cpu().toFixed(0) }} %</strong>
          <div class="bar" [class.warn]="cpu() > 70" [class.bad]="cpu() > 90"><span [style.width.%]="cpu()"></span></div>
        </div>
        <div class="card">
          <div class="muted">Arbeitsspeicher</div>
          <strong>{{ fmt((m.memory.totalKB - m.memory.availableKB) * 1024) }} / {{ fmt(m.memory.totalKB * 1024) }}</strong>
          <div class="bar" [class.warn]="memPct() > 70" [class.bad]="memPct() > 90"><span [style.width.%]="memPct()"></span></div>
        </div>
        <div class="card">
          <div class="muted">Netzwerk (gesamt)</div>
          <strong>↓ {{ fmt(rx()) }}/s · ↑ {{ fmt(tx()) }}/s</strong>
        </div>
      </div>
      <h2 class="section">Laufwerke</h2>
      <div class="grid">
        @for (d of m.disks; track d.device) {
          <div class="card">
            <div class="muted">{{ d.mount }} · {{ d.fsType }}</div>
            <strong>{{ fmt(d.totalBytes - d.freeBytes) }} / {{ fmt(d.totalBytes) }}</strong>
            <div class="bar" [class.warn]="pct(d) > 80" [class.bad]="pct(d) > 92"><span [style.width.%]="pct(d)"></span></div>
          </div>
        }
      </div>
    }`,
})
export class Dashboard implements OnInit, OnDestroy {
  private api = inject(ApiService);
  protected fmt = fmt;
  protected info = signal<SysInfo | null>(null);
  protected m = signal<Metrics | null>(null);
  protected error = signal('');
  protected cpu = signal(0);
  protected memPct = signal(0);
  protected rx = signal(0);
  protected tx = signal(0);
  private prev: Metrics | null = null;
  private prevT = 0;
  private timer?: ReturnType<typeof setInterval>;

  ngOnInit() {
    this.api.info().subscribe({ next: (i) => this.info.set(i), error: (e) => this.error.set(e.message) });
    this.poll();
    this.timer = setInterval(() => this.poll(), 2000);
  }
  ngOnDestroy() { clearInterval(this.timer); }

  protected uptime(s: number) {
    const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
    return `${d ? d + 'd ' : ''}${h}h ${m}m`;
  }
  protected pct = (d: { totalBytes: number; freeBytes: number }) => ((d.totalBytes - d.freeBytes) / d.totalBytes) * 100;

  private poll() {
    this.api.metrics().subscribe({
      next: (m) => {
        const now = Date.now();
        if (this.prev) {
          const dt = Math.max((now - this.prevT) / 1000, 0.001);
          const dTot = m.cpu.total - this.prev.cpu.total;
          const dIdle = m.cpu.idle - this.prev.cpu.idle;
          this.cpu.set(dTot > 0 ? (1 - dIdle / dTot) * 100 : 0);
          const sum = (x: Metrics, k: 'rxBytes' | 'txBytes') =>
            x.net.filter((n) => n.name !== 'lo').reduce((a, n) => a + n[k], 0);
          this.rx.set(Math.max(0, (sum(m, 'rxBytes') - sum(this.prev, 'rxBytes')) / dt));
          this.tx.set(Math.max(0, (sum(m, 'txBytes') - sum(this.prev, 'txBytes')) / dt));
        }
        this.memPct.set(((m.memory.totalKB - m.memory.availableKB) / m.memory.totalKB) * 100);
        this.prev = m; this.prevT = now;
        this.m.set(m); this.error.set('');
      },
      error: () => this.error.set('Backend nicht erreichbar'),
    });
  }
}
