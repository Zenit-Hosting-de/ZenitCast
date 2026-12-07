import { Component } from '@angular/core';
import { RouterOutlet } from '@angular/router';
import { ZToastOutlet } from 'zenit-ui';

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, ZToastOutlet],
  template: `
    <router-outlet />
    <z-toast-outlet />
  `,
})
export class App {}
