import { Routes } from '@angular/router';
import { authGuard } from './core/auth/auth.guard';
import { confirmLeave } from './shared/leave-dialog/leave.guard';

/** Bearbeiten und Anlegen teilen sich Seite und Chunk (container-create.md). */
const editPage = () => import('./features/containers/container-edit').then((m) => m.ContainerEdit);
export const routes: Routes = [
  { path: 'setup', loadComponent: () => import('./features/setup/setup').then((m) => m.Setup) },
  { path: 'login', loadComponent: () => import('./features/login/login').then((m) => m.Login) },
  {
    path: '',
    canActivate: [authGuard],
    children: [
      { path: '', pathMatch: 'full', redirectTo: 'dashboard' },
      { path: 'dashboard', loadComponent: () => import('./features/dashboard/dashboard').then((m) => m.Dashboard) },
      { path: 'containers', loadComponent: () => import('./features/containers/containers').then((m) => m.Containers) },
      // `/containers/new?from=<id>` dupliziert.
      { path: 'containers/new', loadComponent: editPage, canDeactivate: [confirmLeave], data: { mode: 'create' } },
      { path: 'containers/:id/edit', loadComponent: editPage, canDeactivate: [confirmLeave] },
      { path: 'stacks', loadComponent: () => import('./features/stacks/compose/list/list').then((m) => m.ComposeStackList) },
      // Reihenfolge wichtig: `new` vor `:name`.
      {
        path: 'stacks/new', canDeactivate: [confirmLeave],
        loadComponent: () => import('./features/stacks/compose/create/create').then((m) => m.ComposeStackCreate),
      },
      {
        path: 'stacks/:name', canDeactivate: [confirmLeave],
        loadComponent: () => import('./features/stacks/compose/page/page').then((m) => m.ComposeStackPage),
      },
      // Ohne Menüpunkt: Einstieg über „Alle aktualisieren“ (Container- und Stack-Liste).
      { path: 'updates', loadComponent: () => import('./features/updates/update-all').then((m) => m.UpdateAll) },
      { path: 'settings', loadComponent: () => import('./features/settings/settings').then((m) => m.Settings) },
    ],
  },
  { path: '**', redirectTo: '' },
];
