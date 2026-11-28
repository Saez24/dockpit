import { DOCUMENT } from '@angular/common';
import { afterNextRender, Component, computed, inject, Injector, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { ImagePullService } from '../../../../core/api/image-pull.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { ImagePull } from '../../pull/image-pull';
import { EditFieldErrors, errorsVisible } from '../edit-field-errors';
import type { EditFormContext } from '../edit-form';
import { EditSectionHead } from '../edit-section-head';

export const RESTART_POLICIES = [
  { value: 'no', key: 'edit.form.restart.no' },
  { value: 'always', key: 'edit.form.restart.always' },
  { value: 'unless-stopped', key: 'edit.form.restart.unlessStopped' },
  { value: 'on-failure', key: 'edit.form.restart.onFailure' },
] as const;

/** Grunddaten: Name, Image, Neustart-Richtlinie (Spec §4.1). */
@Component({
  selector: 'app-edit-basics',
  imports: [FormField, MatButton, MatFormFieldModule, MatInputModule, MatSelectModule, EditFieldErrors, EditSectionHead, ImagePull],
  template: `
    @let f = ctx().form;
    @let o = ctx().initial;
    @let m = ctx().model();
    @let sub = ctx().submitted();
    <section aria-labelledby="es-basics">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-basics" [title]="locale.t('edit.form.section.basics')"
        [changes]="ctx().changes().basics" [readOnly]="ctx().readOnly" (reset)="ctx().reset('basics')" />

      <div class="field-row" [class.is-changed]="ctx().marks && m.name !== o.name">
        <label for="ef-name">{{ locale.t('edit.form.name.label') }}</label>
        <div class="field">
          <mat-form-field appearance="outline" subscriptSizing="dynamic">
            <input matInput id="ef-name" class="mono" [formField]="f.name" autocomplete="off" autocapitalize="off" spellcheck="false"
              [attr.aria-invalid]="errorsVisible(f.name, sub)" aria-describedby="ef-name-help ef-name-err" />
          </mat-form-field>
          <p class="hint" id="ef-name-help">
            @if (ctx().create) {
              {{ locale.t('create.help.name') }}
            } @else {
              {{ locale.t('edit.help.name') }}
              @if (m.name !== o.name) { <strong>{{ locale.t('edit.form.name.renamed') }}</strong> }
            }
          </p>
          @if (ctx().create && suggestion() && !m.name && !ctx().readOnly) {
            <!-- Nur Vorschlag (Duplizieren): übernimmt der Nutzer ausdrücklich; danach Fokus ins Namensfeld. -->
            <button matButton type="button" class="name-suggest" data-action="suggest-name" (click)="useSuggestion()">
              {{ locale.format('create.name.suggest', { name: suggestion() }) }}
            </button>
          }
          <app-edit-field-errors [field]="f.name" errorId="ef-name-err" [submitted]="sub" />
        </div>
        @if (ctx().marks && m.name !== o.name) { <span class="visually-hidden">{{ changedText('edit.form.name.label') }}</span> }
      </div>

      <div class="field-row" [class.is-changed]="ctx().marks && (m.image !== o.image)">
        <label for="ef-image">{{ locale.t('edit.image') }}</label>
        <div class="field">
          <mat-form-field appearance="outline" subscriptSizing="dynamic">
            <input matInput id="ef-image" class="mono" [formField]="f.image" autocomplete="off" autocapitalize="off" spellcheck="false"
              [attr.aria-invalid]="errorsVisible(f.image, sub)" aria-describedby="ef-image-help ef-image-err" />
          </mat-form-field>
          <p class="hint" id="ef-image-help">{{ locale.t('edit.help.image') }}</p>
          <app-edit-field-errors [field]="f.image" errorId="ef-image-err" [submitted]="sub" />
          <!-- Image laden (Spec image-pull §9): eigener Chunk, erst bei image_missing oder laufendem Pull. -->
          @defer (when showPull()) {
            @if (showPull()) { <app-image-pull [ref]="m.image" [missing]="imageMissing()" /> }
          }
        </div>
        @if (ctx().marks && (m.image !== o.image)) { <span class="visually-hidden">{{ changedText('edit.image') }}</span> }
      </div>

      <div class="field-row" [class.is-changed]="ctx().marks && (m.restartPolicy.name !== o.restartPolicy.name)">
        <label id="ef-restartPolicy-name-label" for="ef-restartPolicy-name">{{ locale.t('edit.form.restart.label') }}</label>
        <div class="field">
          <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-select">
            <mat-select id="ef-restartPolicy-name" [formField]="f.restartPolicy.name" aria-labelledby="ef-restartPolicy-name-label"
              aria-describedby="ef-restartPolicy-name-help ef-restartPolicy-name-err" (selectionChange)="policyChanged($event.value)">
              @for (p of policies(); track p.value) { <mat-option [value]="p.value">{{ p.label }}</mat-option> }
            </mat-select>
          </mat-form-field>
          <p class="hint" id="ef-restartPolicy-name-help">{{ locale.t('edit.help.restart') }}</p>
          <app-edit-field-errors [field]="f.restartPolicy.name" errorId="ef-restartPolicy-name-err" [submitted]="sub" />
        </div>
        @if (ctx().marks && (m.restartPolicy.name !== o.restartPolicy.name)) { <span class="visually-hidden">{{ changedText('edit.form.restart.label') }}</span> }
      </div>

      @if (m.restartPolicy.name === 'on-failure') {
        @let retriesChanged = (m.restartPolicy.maximumRetryCount ?? 0) !== (o.restartPolicy.maximumRetryCount ?? 0);
        <div class="field-row" [class.is-changed]="ctx().marks && (retriesChanged)">
          <label for="ef-restartPolicy-maximumRetryCount">{{ locale.t('edit.form.restart.retries.label') }}</label>
          <div class="field">
            <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-num">
              <input matInput id="ef-restartPolicy-maximumRetryCount" type="number" step="1" inputmode="numeric"
                [formField]="f.restartPolicy.maximumRetryCount" [attr.aria-invalid]="errorsVisible(f.restartPolicy.maximumRetryCount, sub)"
                aria-describedby="ef-retries-help ef-retries-err" />
            </mat-form-field>
            <p class="hint" id="ef-retries-help">{{ locale.t('edit.help.restart.retries') }}</p>
            <app-edit-field-errors [field]="f.restartPolicy.maximumRetryCount" errorId="ef-retries-err" [submitted]="sub" />
          </div>
          @if (ctx().marks && (retriesChanged)) { <span class="visually-hidden">{{ changedText('edit.form.restart.retries.label') }}</span> }
        </div>
      } @else if (m.restartPolicy.maximumRetryCount) {
        <!-- Unerwarteter Wert ungleich 0 bei anderer Richtlinie (z. B. aus JSON): Fehler sichtbar halten. -->
        <app-edit-field-errors [field]="f.restartPolicy.maximumRetryCount" errorId="ef-restartPolicy-maximumRetryCount" [submitted]="sub" />
      }
    </section>
  `,
})
export class EditBasics {
  protected readonly locale = inject(LocaleService);
  private readonly document = inject(DOCUMENT);
  private readonly injector = inject(Injector);
  readonly ctx = input.required<EditFormContext>();
  /** Namensvorschlag beim Duplizieren (`''` = keiner). */
  readonly suggestion = input('');
  protected readonly errorsVisible = errorsVisible;
  private readonly pull = inject(ImagePullService);

  /** Vorschau meldet `image_missing` für den aktuellen Wert (verschwindet, sobald das Feld sich ändert). */
  protected readonly imageMissing = computed(() =>
    this.ctx().issues().some((i) => i.source === 'server' && i.code === 'image_missing'));
  /** Pull-Bereich: bei fehlendem Image oder einem Pull der Sitzung (auch nach Wiederöffnen). */
  protected readonly showPull = computed(() => !this.ctx().readOnly && (this.imageMissing() || !!this.pull.job()));

  /** Bekannte Richtlinien plus ein unbekannter Wert des Originals (bleibt auswählbar). */
  protected readonly policies = computed(() => {
    const current = this.ctx().initial.restartPolicy.name;
    const known = RESTART_POLICIES.map((p) => ({ value: p.value as string, label: this.locale.t(p.key) }));
    return known.some((p) => p.value === current) ? known : [...known, { value: current, label: current }];
  });

  protected useSuggestion(): void {
    this.ctx().form.name().value.set(this.suggestion());
    // Der Button verschwindet mit dem Namen: Fokus nicht im Dokument verlieren.
    afterNextRender(() => this.document.getElementById('ef-name')?.focus(), { injector: this.injector });
  }

  protected changedText(labelKey: string): string {
    return this.locale.format('edit.form.changed.aria', { field: this.locale.t(labelKey) });
  }

  /** Spec §4.1: beim Wechsel weg von „Bei Fehler“ wird der Wert 0. */
  protected policyChanged(value: string): void {
    if (value !== 'on-failure') this.ctx().form.restartPolicy.maximumRetryCount().value.set(null);
  }
}
