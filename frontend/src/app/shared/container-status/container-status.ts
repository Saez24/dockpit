import { Component, input } from '@angular/core';

/** Health-Werte der Stack-Liste; die Container-Liste kennt nur `healthy` bzw. `none`. */
export type ContainerHealth = 'healthy' | 'unhealthy' | 'starting' | 'none';

/**
 * Zustand eines Containers bzw. Stack-Diensts (stack-ui.md §3.2): Form **und** Text tragen die
 * Bedeutung, nie die Farbe allein. Dreieck `--ok` = läuft, Quadrat `--bad` = sonst, Kontur muted =
 * `missing`. Health: Schild `--ok` (gesund), Schild als Kontur `--bad` mit Text (nicht gesund),
 * muted Text (startet). Texte kommen übersetzt vom Aufrufer.
 */
@Component({
  selector: 'app-container-status',
  host: { class: 'status' },
  styles: `
    :host { display: flex; align-items: center; gap: .4rem; margin: .2rem 0; font-weight: 400; }
    .status-icon { flex: none; inline-size: .7rem; block-size: .7rem; background: var(--bad); }
    .status-running { background: var(--ok); clip-path: polygon(0 0, 100% 50%, 0 100%); }
    .status-missing { background: none; box-shadow: inset 0 0 0 1.5px var(--muted); }
    .health { flex: none; inline-size: .8rem; block-size: .9rem; color: var(--ok); }
    .health svg { display: block; width: 100%; height: 100%; }
    .health-bad { color: var(--bad); }
    .health-text { color: var(--bad); }
    @media (forced-colors: active) {
      .status-icon, .status-running { forced-color-adjust: none; background: CanvasText; }
      .status-missing { background: none; box-shadow: inset 0 0 0 1.5px CanvasText; }
      .health, .health-bad { color: CanvasText; }
    }`,
  template: `
    <span class="status-icon" [class.status-running]="state() === 'running'" [class.status-missing]="state() === 'missing'"
      aria-hidden="true"></span>
    {{ label() }}
    @switch (health()) {
      @case ('healthy') {
        <span class="health" role="img" [attr.aria-label]="healthLabel()" [attr.title]="healthLabel()">
          <svg viewBox="0 0 16 18" aria-hidden="true" focusable="false">
            <path fill="currentColor" d="M8 0 16 3v5c0 4.5-2.9 8-8 10C2.9 16 0 12.5 0 8V3z" />
            <path fill="none" stroke="var(--bg)" stroke-width="1.5" d="m4.5 8.5 2.3 2.3 4.7-4.7" />
          </svg>
        </span>
      }
      @case ('unhealthy') {
        <span class="health health-bad" aria-hidden="true">
          <svg viewBox="0 0 16 18" focusable="false">
            <path fill="none" stroke="currentColor" stroke-width="1.5" d="M8 .8 15.2 3.5V8c0 4-2.5 7.2-7.2 9.1C3.3 15.2.8 12 .8 8V3.5z" />
          </svg>
        </span>
        <span class="health-text">{{ healthLabel() }}</span>
      }
      @case ('starting') { <span class="muted">{{ healthLabel() }}</span> }
    }`,
})
export class ContainerStatus {
  /** Docker- bzw. Dienstzustand (`running`, `exited`, …, `missing`). */
  readonly state = input.required<string>();
  /** Sichtbarer Zustandstext. */
  readonly label = input.required<string>();
  readonly health = input<ContainerHealth | string>('none');
  /** Text zur Health (Label des Schilds bzw. sichtbarer Text). */
  readonly healthLabel = input('');
}
