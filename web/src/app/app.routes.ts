import { Routes } from '@angular/router';
import { Observable } from 'rxjs';
import { authGuard, guestGuard, setupGuard, setupPageGuard } from './core/guards';
import { Shell } from './layout/shell';

export const routes: Routes = [
  {
    path: 'setup',
    title: 'Einrichtung · ZenitCast',
    canActivate: [setupPageGuard],
    loadComponent: () => import('./pages/setup').then((m) => m.SetupPage),
  },
  {
    path: 'login',
    title: 'Anmelden · ZenitCast',
    canActivate: [setupGuard, guestGuard],
    loadComponent: () => import('./pages/login').then((m) => m.LoginPage),
  },
  {
    path: '',
    component: Shell,
    canActivate: [setupGuard, authGuard],
    children: [
      {
        path: '',
        pathMatch: 'full',
        title: 'Übersicht · ZenitCast',
        loadComponent: () => import('./pages/overview').then((m) => m.OverviewPage),
      },
      {
        path: 'sources',
        title: 'Quellen · ZenitCast',
        loadComponent: () => import('./pages/sources').then((m) => m.SourcesPage),
      },
      {
        path: 'ideas',
        title: 'Ideen · ZenitCast',
        loadComponent: () => import('./pages/ideas').then((m) => m.IdeasPage),
      },
      {
        path: 'review',
        title: 'Freigabe · ZenitCast',
        loadComponent: () => import('./pages/review-list').then((m) => m.ReviewListPage),
      },
      {
        path: 'review/:id',
        title: 'Entwurf · ZenitCast',
        // Asks before unsaved text is lost (also when switching variants or platforms).
        canDeactivate: [(page: { canLeave(): boolean | Observable<boolean> }) => page.canLeave()],
        loadComponent: () => import('./pages/review-editor').then((m) => m.ReviewEditorPage),
      },
      {
        path: 'schedule',
        title: 'Termine · ZenitCast',
        loadComponent: () => import('./pages/schedule').then((m) => m.SchedulePage),
      },
      {
        path: 'campaigns',
        title: 'Kampagnen · ZenitCast',
        loadComponent: () => import('./pages/campaigns').then((m) => m.CampaignsPage),
      },
      {
        path: 'community',
        title: 'Community & Interaktion · ZenitCast',
        loadComponent: () => import('./pages/community').then((m) => m.CommunityPage),
      },
      {
        path: 'insights',
        title: 'Insights & Autopilot · ZenitCast',
        loadComponent: () => import('./pages/insights').then((m) => m.InsightsPage),
      },
      {
        path: 'studio',
        title: 'Stil & Autonomie · ZenitCast',
        loadComponent: () => import('./pages/studio').then((m) => m.StudioPage),
      },
      {
        path: 'accounts',
        title: 'Konten · ZenitCast',
        loadComponent: () => import('./pages/accounts').then((m) => m.AccountsPage),
      },
      {
        path: 'llm',
        title: 'LLM · ZenitCast',
        loadComponent: () => import('./pages/llm').then((m) => m.LlmPage),
      },
      {
        path: 'media-ai',
        title: 'Medien-KI & MCP · ZenitCast',
        loadComponent: () => import('./pages/media-ai').then((m) => m.MediaAiPage),
      },
      {
        path: 'settings',
        title: 'Einstellungen · ZenitCast',
        // Open to everyone for "Mein Konto"; the admin tabs check the role.
        canDeactivate: [(page: { canLeave(): boolean | Observable<boolean> }) => page.canLeave()],
        loadComponent: () => import('./pages/settings').then((m) => m.SettingsPage),
      },
    ],
  },
  { path: '**', redirectTo: '' },
];
