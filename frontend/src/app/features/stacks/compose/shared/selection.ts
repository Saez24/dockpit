import { Component, computed, inject, input } from '@angular/core';
import { Selection } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';

/** `check.selection` eines Dienst-Updates: gewählte, mitgewählte und gestoppte Dienste (Spec §6.3). */
@Component({
  selector: 'app-compose-selection',
  imports: [SafeText],
  styles: `
    :host { display: block; margin-block: var(--space-2); }
    p { margin: var(--space-1) 0; overflow-wrap: anywhere; }
  `,
  template: `
    @for (line of lines(); track line.key) {
      <p [attr.data-selection]="line.key"><app-safe-text [text]="line.text" [note]="false" /></p>
    }
  `,
})
export class ComposeSelection {
  private readonly locale = inject(LocaleService);
  readonly selection = input.required<Selection>();
  protected readonly lines = computed(() => {
    const s = this.selection();
    return (['selected', 'added', 'stopped'] as const)
      .filter((key) => s[key].length > 0)
      .map((key) => ({ key, text: this.locale.format(`compose.services.${key}`, { names: s[key].join(', ') }) }));
  });
}
