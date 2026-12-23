import { Component, computed, inject, input, output } from '@angular/core';
import { RouterLink } from '@angular/router';
import { UpdateUnit } from '../../core/api/update-all';
import { LocaleService } from '../../core/i18n/locale.service';
import { SafeText } from '../../shared/safe-text/safe-text';
import { imageChangeRows } from '../containers/update/image-change-rows';
import { LayerChangesList } from '../containers/update/layer-changes';
import { sortWarningCodes, updateWarningText } from '../containers/update/update-warnings';
import { isTruncated } from '../stacks/compose/shared/compose-texts';
import { ComposeWarnings } from '../stacks/compose/shared/warnings';
import { reasonText } from './reason-text';

const MARKS = { updated: '✓', rolled_back: '↺', failed: '✕', skipped: '–', not_run: '–' } as const;
/** Abwahlgründe der Vorauswahl (Helper: `Selected`). */
const PRESELECT_REASONS = ['origin_unverified', 'writable_layer'];

/** Eine Einheit der „Alle“-Liste. Servertexte nur als Text. */
@Component({
  selector: 'app-update-unit',
  imports: [ComposeWarnings, LayerChangesList, RouterLink, SafeText],
  styleUrl: './update-unit.scss',
  template: `
    @let u = unit();
    <h3>
      @if (selectable()) {
        <label class="check">
          <input type="checkbox" data-select [checked]="selected()" (change)="selectedChange.emit($any($event.target).checked)" />
          <span><span class="kind">{{ locale.t(kindKey()) }}</span>&ngsp;<span class="name"><app-safe-text [text]="u.name" [note]="false" /></span></span>
        </label>
      } @else {
        <span class="kind">{{ locale.t(kindKey()) }}</span>&ngsp;<span class="name"><app-safe-text [text]="u.name" [note]="false" /></span>
      }
    </h3>
    @if (u.kind === 'stack') {
      <p><app-safe-text [text]="servicesText()" [note]="false" /></p>
      @if (u.stoppedServices.length) { <p><app-safe-text [text]="stoppedText()" [note]="false" /></p> }
      <p class="warn" data-no-rollback>{{ locale.t('updateAll.noRollback') }}</p>
    } @else if (u.ref) {
      <p class="muted"><app-safe-text [text]="u.ref" [note]="false" /></p>
    }

    @if (state(); as s) {
      <p class="state" data-state [attr.data-outcome]="u.outcome || null" [class.warn]="s.tone === 'warn'"
        [class.bad]="s.tone === 'bad'" [class.muted]="s.tone === 'muted'">
        @if (s.mark) { <span aria-hidden="true">{{ s.mark }} </span> }{{ s.text }}
        @if (s.reason) { <span data-reason>{{ s.reason }}</span> }
      </p>
      @if (u.outcome === 'failed' && u.kind === 'stack') {
        <a class="link" [routerLink]="['/stacks', u.name]">{{ locale.format('updateAll.checkStack', { name: u.name }) }}</a>
      }
    }

    @if (preselectReasons().length) {
      <p class="warn" data-not-preselected>
        {{ locale.t(selected() ? 'updateAll.notPreselectedChosen' : 'updateAll.notPreselected') }}
        @for (code of preselectReasons(); track code.key) { {{ locale.t(code.key) }} }
      </p>
    }

    @if (hasDetails()) {
      <details [open]="selected()">
        <summary>{{ locale.t('updateAll.details') }}</summary>
        <div class="warnings-block" [id]="'ua-warnings-' + u.id">
          @if (u.kind === 'stack') {
            @if (u.warnings.length) { <app-compose-warnings [warnings]="u.warnings" [lineLinks]="false" /> }
            @if (truncated()) {
              <a class="link" data-truncated-link [routerLink]="['/stacks', u.name]">{{ locale.format('updateAll.checkStack', { name: u.name }) }}</a>
            }
            @if (unlisted().length) {
              <ul data-unlisted>@for (text of unlisted(); track $index) { <li>{{ text }}</li> }</ul>
            }
          } @else {
            @if (warnings().length) {
              <ul data-warnings>
                @for (w of warnings(); track w.code) {
                  <li><app-safe-text [text]="w.text" [note]="false" />@if (w.changes) { <app-layer-changes [changes]="w.changes" /> }</li>
                }
              </ul>
            }
            @if (imageRows().length) {
              <p><strong>{{ locale.t('update.imageChanges') }}</strong></p>
              <dl data-image-changes>
                @for (row of imageRows(); track row.label) {
                  <dt>{{ row.label }}</dt>
                  @for (line of row.lines; track $index) { <dd><app-safe-text [text]="line" [note]="false" /></dd> }
                }
              </dl>
            }
          }
        </div>
      </details>
    }

    @if (selectable() && selected() && u.acknowledge.length) {
      <label class="check ack">
        <input type="checkbox" data-ack [checked]="acknowledged()" [attr.aria-describedby]="'ua-warnings-' + u.id"
          (change)="acknowledgedChange.emit($any($event.target).checked)" />
        <span>{{ locale.format('updateAll.ack', { name: u.name }) }}</span>
      </label>
    }
  `,
})
export class UpdateUnitItem {
  protected readonly locale = inject(LocaleService);
  readonly unit = input.required<UpdateUnit>();
  /** `ready` mit gültiger Bestätigung: Auswahl und Warnungsbestätigung. */
  readonly selectable = input(false);
  readonly selected = input(false);
  readonly acknowledged = input(false);
  /** Ergebnis- bzw. Fortschrittszeile: beim Anwenden und danach. */
  readonly progress = input<'' | 'applying' | 'done'>('');
  /** Grund des Laufs für Einheiten, die nie ein Ergebnis bekamen. */
  readonly runReason = input('');
  readonly selectedChange = output<boolean>();
  readonly acknowledgedChange = output<boolean>();

  protected readonly kindKey = computed(() => `updateAll.kind.${this.unit().kind}`);
  protected readonly servicesText = computed(() =>
    this.locale.format('updateAll.unit.services', { names: this.unit().services.join(', ') }));
  protected readonly stoppedText = computed(() =>
    this.locale.format('compose.services.stopped', { names: this.unit().stoppedServices.join(', ') }));

  protected readonly state = computed(() => {
    const u = this.unit();
    const progress = this.progress();
    if (!progress) return null;
    if (!u.outcome && progress === 'applying') {
      const text = this.locale.t(u.step ? `updateAll.step.${u.step}` : 'updateAll.waiting');
      return { mark: '', text, reason: '', tone: u.step ? '' : 'muted' };
    }
    // Abgebrochene Vorbereitung: Einheiten ohne Ergebnis wurden nicht gestartet.
    const outcome = u.outcome || 'not_run';
    const reason = u.outcome ? u.reason : this.runReason();
    return {
      mark: MARKS[outcome],
      text: this.locale.t(`updateAll.unitOutcome.${outcome}`),
      reason: reason ? reasonText(this.locale, reason, { failed: outcome === 'failed', stack: u.kind === 'stack' }) : '',
      tone: outcome === 'failed' ? 'bad' : outcome === 'rolled_back' ? 'warn' : outcome === 'updated' ? '' : 'muted',
    };
  });

  protected readonly preselectReasons = computed(() => this.selectable() && !this.unit().selected
    ? PRESELECT_REASONS.filter((code) => this.unit().acknowledge.includes(code))
      .map((code) => ({ key: `updateAll.notPreselectedReason.${code}` })) : []);

  protected readonly warnings = computed(() => {
    const u = this.unit();
    if (u.kind !== 'container') return [];
    return sortWarningCodes(u.acknowledge).map((code) => ({
      code, text: updateWarningText(this.locale, code, u), changes: code === 'writable_layer' ? u.changes : undefined,
    }));
  });

  /** Zu bestätigende Stack-Codes ohne Eintrag in `warnings`: auch sie brauchen einen Text. */
  protected readonly unlisted = computed(() => {
    const u = this.unit();
    const listed = new Set(u.warnings.map((w) => w.code));
    // `warnings` steht für die neuen Einträge der Liste.
    return u.acknowledge.filter((c) => c !== 'warnings' && !listed.has(c)).map((c) => {
      const key = `composeWarnings.${c}`;
      return this.locale.has(key) ? this.locale.t(key) : `${this.locale.t('compose.warning.unknown')} (${c})`;
    });
  });

  /** Gekürzte Werte: vollständig nur auf der Stack-Seite. */
  protected readonly truncated = computed(() => this.unit().warnings.some((w) => isTruncated(w.value)));

  protected readonly imageRows = computed(() => {
    const changes = this.unit().imageChanges;
    return changes ? imageChangeRows(changes, this.locale) : [];
  });

  protected readonly hasDetails = computed(() => {
    const u = this.unit();
    return u.acknowledge.length > 0 || u.warnings.length > 0 || this.imageRows().length > 0;
  });
}
