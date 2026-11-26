import { Component, OnDestroy, OnInit, inject, signal } from '@angular/core';
import { ApiService, ContainerInfo, ContainerStats } from '../../core/api/api.service';

@Component({
  styles: `.scroll-x { overflow-x: auto; }`,
  template: `
    <h2>Container</h2>
    @if (error()) { <p class="err">{{ error() }}</p> }
    <div class="card scroll-x">
      <table>
        <thead><tr><th>Name</th><th>Image</th><th>Status</th><th>CPU</th><th>RAM</th><th>Ports</th><th></th></tr></thead>
        <tbody>
          @for (c of list(); track c.id) {
            <tr>
              <td>{{ c.names[0] }}</td>
              <td class="muted">{{ c.image }}</td>
              <td [class.err]="c.state !== 'running'">{{ c.status }}</td>
              <td>{{ stats()[c.id] ? stats()[c.id].cpuPercent.toFixed(1) + ' %' : '–' }}</td>
              <td>{{ stats()[c.id] ? mb(stats()[c.id].memUsageBytes) : '–' }}</td>
              <td class="muted">{{ ports(c) }}</td>
              <td>
                @if (c.state === 'running') {
                  <button [disabled]="busy()" (click)="act(c, 'restart')">Neustart</button>
                  <button [disabled]="busy()" (click)="act(c, 'stop')">Stop</button>
                } @else {
                  <button [disabled]="busy()" (click)="act(c, 'start')">Start</button>
                }
              </td>
            </tr>
          } @empty { <tr><td colspan="7" class="muted">Keine Container gefunden.</td></tr> }
        </tbody>
      </table>
    </div>`,
})
export class Containers implements OnInit, OnDestroy {
  private api = inject(ApiService);
  protected list = signal<ContainerInfo[]>([]);
  protected stats = signal<Record<string, ContainerStats>>({});
  protected error = signal('');
  protected busy = signal(false);
  private timer?: ReturnType<typeof setInterval>;

  ngOnInit() { this.load(); this.timer = setInterval(() => this.load(), 5000); }
  ngOnDestroy() { clearInterval(this.timer); }

  protected mb = (b: number) => (b / 1048576).toFixed(0) + ' MB';
  protected ports = (c: ContainerInfo) =>
    c.ports.filter((p) => p.publicPort).map((p) => `${p.publicPort}→${p.privatePort}`).join(', ');

  protected act(c: ContainerInfo, a: 'start' | 'stop' | 'restart') {
    this.busy.set(true);
    this.api.containerAction(c.id, a).subscribe({
      next: () => { this.busy.set(false); this.load(); },
      error: (e) => { this.busy.set(false); this.error.set(e.error?.error === 'elevation_required' ? 'Dafür ist Verwaltungszugriff nötig.' : (e.error?.error ?? e.message)); },
    });
  }

  private load() {
    this.api.containers().subscribe({
      next: (l) => {
        this.list.set(l); this.error.set('');
        l.filter((c) => c.state === 'running').forEach((c) =>
          this.api.containerStats(c.id).subscribe((s) => this.stats.update((o) => ({ ...o, [c.id]: s }))));
      },
      error: (e) => this.error.set(e.error?.error ?? 'Docker nicht erreichbar'),
    });
  }
}
