import { Component, computed, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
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
  adminOnly?: boolean;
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
      { label: 'Performance', icon: 'insights', route: '/analytics' },
    ],
  },
  {
    label: 'Betrieb',
    items: [
      { label: 'Autopilot', icon: 'autorenew', route: '/autopilot' },
      { label: 'Konten', icon: 'link', route: '/accounts' },
      { label: 'LLM', icon: 'smart_toy', route: '/llm' },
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
      <div class="z-panel-shell app-shell">
        <z-sidebar ariaLabel="Bereiche">
          @for (group of nav(); track $index) {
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

  protected readonly nav = computed(() => {
    const admin = this.session.isAdmin();
    return NAV.map((group) => ({
      ...group,
      items: group.items.filter((item) => admin || !item.adminOnly),
    }));
  });

  protected readonly roleLabel = computed(() => {
    const role = this.session.role();
    return role ? ROLE_LABEL[role] : '';
  });

  protected async logout(): Promise<void> {
    try {
      await this.session.logout();
    } catch (err) {
      this.toast.error(errorMessage(err));
    }
    await this.router.navigate(['/login']);
  }
}
