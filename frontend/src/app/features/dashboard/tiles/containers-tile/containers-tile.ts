import { Component, computed, inject, input, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { ContainerInfo } from '../../../../core/api/api.service';
import { LocaleService } from '../../../../core/i18n/locale.service';

@Component({
  selector: 'app-containers-tile',
  imports: [RouterLink],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .25rem .75rem; }
    header h3 { margin: 0; }
    label, a { display: inline-flex; align-items: center; gap: .35rem; min-height: 44px; }
    ul { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 9rem), 1fr)); gap: .5rem; list-style: none; padding: 0; margin: .5rem 0; }
    li { display: flex; align-items: start; gap: .5rem; min-width: 0; padding: .35rem 0; }
    .icon { display: grid; place-items: center; flex: none; width: 1.75rem; height: 1.75rem; border-radius: 6px; background: var(--accent-bg); color: var(--accent); font-size: .75rem; font-weight: 700; }
    .name { display: block; overflow-wrap: anywhere; font-weight: 600; }
    .state { display: block; font-size: .8rem; color: var(--muted); }
    .state::before { content: '●'; margin-inline-end: .35rem; }
    .state.running::before { color: var(--good, var(--accent)); }
  `,
  template: `
    <header>
      <h3 class="tile-title">{{ locale.t('tiles.docker.title') }}</h3>
      @if (containers()?.length) {
        <label><input type="checkbox" [checked]="onlyRunning()" (change)="onlyRunning.set($event.target.checked)" />
          {{ locale.t('tiles.docker.onlyRunning') }}
        </label>
      }
    </header>
    @if (containers()) {
      <ul>
        @for (container of visible(); track container.id) {
          @let name = container.names?.[0] || container.id;
          <li>
            <span class="icon" aria-hidden="true">{{ name.slice(0, 2).toUpperCase() }}</span>
            <span>
              <span class="name">{{ name }}</span>
              <span class="state" [class.running]="container.state === 'running'">
                {{ locale.t(container.state === 'running' ? 'tiles.docker.started' : container.state === 'paused' ? 'tiles.docker.paused' : 'tiles.docker.stopped') }}
              </span>
            </span>
          </li>
        }
      </ul>
      @if (!visible().length) {
        <p class="muted">{{ locale.t(containers()?.length ? 'tiles.docker.noneRunning' : 'containers.empty') }}</p>
      }
      @if (updates()) {
        <p data-updates><span aria-hidden="true">↑ </span>{{ locale.format(updates() === 1 ? 'updates.available.one' : 'updates.available.other', { n: updates() }) }}</p>
      }
      <a routerLink="/containers">{{ locale.t('tiles.docker.open') }}</a>
    } @else if (unavailable()) {
      <p>{{ locale.t('tiles.docker.unavailable') }}</p>
      <p class="muted">{{ locale.t('tiles.docker.unavailableHint') }}</p>
    } @else {
      <p class="muted">{{ locale.t('common.loading') }}</p>
    }
  `,
})
export class ContainersTile {
  protected readonly locale = inject(LocaleService);
  readonly containers = input<readonly ContainerInfo[] | null>(null);
  readonly unavailable = input(false);
  /** Container mit verfügbarem Update; 0 bei ausgeschaltetem Check. */
  readonly updates = input(0);
  protected readonly onlyRunning = signal(false);
  protected readonly visible = computed(() => {
    const containers = this.containers() ?? [];
    return this.onlyRunning() ? containers.filter((container) => container.state === 'running') : containers;
  });
}
