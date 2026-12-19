import { Component } from '@angular/core';
import { RouterOutlet } from '@angular/router';
import { ZToastOutlet } from 'zenit-ui';
import { CommandPalette } from './shared/command-palette';

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, ZToastOutlet, CommandPalette],
  template: `
    <router-outlet />
    <z-toast-outlet />
    <app-command-palette />
  `,
})
export class App {}
