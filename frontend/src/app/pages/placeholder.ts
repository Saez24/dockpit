import { Component, inject } from '@angular/core';
import { ActivatedRoute } from '@angular/router';

@Component({
  template: `<h2>{{ d['title'] }}</h2>
    <p class="muted">Geplant für Meilenstein {{ d['milestone'] }} (siehe docs/ROADMAP.md).</p>`,
})
export class Placeholder {
  protected d = inject(ActivatedRoute).snapshot.data;
}
