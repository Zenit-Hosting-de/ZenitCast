import { Component, computed, inject, viewChild } from '@angular/core';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { Observable, firstValueFrom, isObservable } from 'rxjs';
import {
  ZAppHeader,
  ZBrand,
  ZButton,
  ZHeaderEnd,
  ZSidebar,
  ZSidebarGroup,
  ZSidebarItem,
  ZSkipLink,
  ZToast,
} from 'zenit-ui';
import { errorMessage } from '../core/api-client';
import { ROLE_LABEL } from '../core/format';
import { Session } from '../core/session';

interface NavItem {
  label: string;
  icon: string;
  route: string;
  exact?: boolean;
}

interface NavGroup {
  label?: string;
  items: NavItem[];
}

const NAV: NavGroup[] = [
  { items: [{ label: 'Übersicht', icon: 'dashboard', route: '/', exact: true }] },
  {
    label: 'Inhalte',
    items: [
      { label: 'Quellen', icon: 'rss_feed', route: '/sources' },
      { label: 'Ideen', icon: 'lightbulb', route: '/ideas' },
      { label: 'Freigabe', icon: 'fact_check', route: '/review' },
      { label: 'Termine', icon: 'event', route: '/schedule' },
      { label: 'Kampagnen', icon: 'campaign', route: '/campaigns' },
      { label: 'Community', icon: 'forum', route: '/community' },
      { label: 'Insights & Autopilot', icon: 'insights', route: '/insights' },
      { label: 'Stil & Autonomie', icon: 'auto_fix_high', route: '/studio' },
    ],
  },
  {
    label: 'Betrieb',
    items: [
      { label: 'Konten', icon: 'link', route: '/accounts' },
      { label: 'LLM', icon: 'smart_toy', route: '/llm' },
      { label: 'Medien-KI & MCP', icon: 'auto_awesome', route: '/media-ai' },
      { label: 'Einstellungen', icon: 'settings', route: '/settings' },
    ],
  },
];

/** Application layout: header, sidebar navigation and content. */
@Component({
  selector: 'app-shell',
  imports: [
    RouterLink,
    RouterLinkActive,
    RouterOutlet,
    ZAppHeader,
    ZBrand,
    ZButton,
    ZHeaderEnd,
    ZSidebar,
    ZSidebarGroup,
    ZSidebarItem,
    ZSkipLink,
  ],
  template: `
    <a zSkipLink href="#inhalt">Zum Hauptinhalt springen</a>
    <div class="z-container">
      <z-app-header navLabel="Hauptnavigation">
        <a zBrand routerLink="/">ZenitCast</a>
        @if (session.user(); as user) {
          <span zHeaderEnd class="z-muted">{{ user.displayName }} · {{ roleLabel() }}</span>
        }
        <button zHeaderEnd zBtn="ghost" size="sm" type="button" (click)="logout()">Abmelden</button>
      </z-app-header>
    </div>
    <div class="z-container">
      <div class="z-panel-shell">
        <z-sidebar ariaLabel="Bereiche">
          @for (group of nav; track $index) {
            <z-sidebar-group [label]="group.label ?? ''">
              @for (item of group.items; track item.route) {
                <a
                  zSidebarItem
                  [icon]="item.icon"
                  [routerLink]="item.route"
                  routerLinkActive
                  [routerLinkActiveOptions]="{ exact: !!item.exact }"
                  #rla="routerLinkActive"
                  [active]="rla.isActive"
                  >{{ item.label }}</a
                >
              }
            </z-sidebar-group>
          }
        </z-sidebar>
        <main id="inhalt" tabindex="-1" class="app-main">
          <router-outlet />
        </main>
      </div>
    </div>
  `,
})
export class Shell {
  protected readonly session = inject(Session);
  private readonly router = inject(Router);
  private readonly toast = inject(ZToast);

  private readonly outlet = viewChild(RouterOutlet);
  private loggingOut = false;

  protected readonly nav = NAV;

  protected readonly roleLabel = computed(() => {
    const role = this.session.role();
    return role ? ROLE_LABEL[role] : '';
  });

  protected async logout(): Promise<void> {
    if (this.loggingOut) {
      return;
    }
    this.loggingOut = true;
    try {
      const outlet = this.outlet();
      if (outlet?.isActivated) {
        const component = outlet.component as {
          canLeave?: () => boolean | Observable<boolean> | Promise<boolean>;
        };
        if (typeof component?.canLeave === 'function') {
          const result = component.canLeave();
          const allowed = isObservable(result)
            ? await firstValueFrom(result, { defaultValue: false })
            : await result;
          if (!allowed) {
            return;
          }
        }
      }
      try {
        await this.session.logout();
      } catch (err) {
        this.toast.error(errorMessage(err));
      }
      const wasExpired = this.session.sessionExpired();
      this.session.sessionExpired.set(true);
      try {
        await this.router.navigate(['/login']);
      } finally {
        this.session.sessionExpired.set(wasExpired);
      }
    } finally {
      this.loggingOut = false;
    }
  }
}
