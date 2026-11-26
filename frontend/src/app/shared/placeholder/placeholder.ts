import { Component, inject } from '@angular/core';
import { ActivatedRoute } from '@angular/router';
import { LocaleService } from '../../core/i18n/locale.service';

@Component({
  template: `<h2>{{ locale.t(d['titleKey']) }}</h2>
    <p class="muted">{{ locale.format('placeholder.planned', { milestone: d['milestone'] }) }}</p>`,
})
export class Placeholder {
  protected readonly locale = inject(LocaleService);
  protected d = inject(ActivatedRoute).snapshot.data;
}
