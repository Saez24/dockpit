import { Component } from '@angular/core';
import { ElevateDialog } from './shell/elevate-dialog/elevate-dialog';
import { Shell } from './shell/shell';

@Component({
  imports: [Shell, ElevateDialog],
  selector: 'app-root',
  styles: `:host { display: block; }`,
  template: `<app-shell /><app-elevate-dialog />`,
})
export class App {}
