import { Component } from '@angular/core';
import { Shell } from './shell/shell';

/** Dialoge (Verwaltungszugriff, Bestätigungen) öffnet MatDialog lazy – kein fester Platz im Template. */
@Component({
  imports: [Shell],
  selector: 'app-root',
  styles: `:host { display: block; }`,
  template: `<app-shell />`,
})
export class App {}
