import { Component, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { DockerSummary } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';

/** Container-Kachel (`/api/docker/summary`). Docker weg → neutraler Hinweis, Rest läuft weiter. */
@Component({
  selector: 'app-containers-tile',
  imports: [RouterLink],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    dl { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .25rem 1rem; margin: 0 0 .5rem; }
    dl div { display: flex; justify-content: space-between; gap: .5rem; }
    dt { color: var(--muted); }
    dd { margin: 0; font-variant-numeric: tabular-nums; }
    .bad-count { color: var(--bad); font-weight: 600; }
    a { display: inline-flex; align-items: center; min-height: 44px; color: var(--accent); }`,
  template: `
    <h3 class="tile-title">{{ locale.t('tiles.docker.title') }}</h3>
    @if (summary(); as d) {
      <p class="big">{{ d.running }} <span class="unit">{{ locale.t('tiles.docker.running') }}</span></p>
      <dl>
        <div><dt>{{ locale.t('tiles.docker.paused') }}</dt><dd>{{ d.paused }}</dd></div>
        <div><dt>{{ locale.t('tiles.docker.stopped') }}</dt><dd>{{ d.stopped }}</dd></div>
        <div>
          <dt>{{ locale.t('tiles.docker.unhealthy') }}<span class="visually-hidden"> ({{ locale.t('tiles.docker.unhealthyAria') }})</span></dt>
          <dd [class.bad-count]="d.unhealthy > 0">{{ d.unhealthy }}</dd>
        </div>
      </dl>
      <p class="muted">{{ locale.format('tiles.docker.total', { n: d.total }) }}</p>
      <a routerLink="/containers">{{ locale.t('tiles.docker.open') }}</a>
    } @else if (unavailable()) {
      <p>{{ locale.t('tiles.docker.unavailable') }}</p>
      <p class="muted">{{ locale.t('tiles.docker.unavailableHint') }}</p>
    } @else {
      <p class="muted">{{ locale.t('common.loading') }}</p>
    }`,
})
export class ContainersTile {
  protected readonly locale = inject(LocaleService);
  readonly summary = input<DockerSummary | null>(null);
  /** Abruf fehlgeschlagen (`503 docker_unavailable`, `502 docker_error`, Netz). */
  readonly unavailable = input(false);
}
