import { Routes } from '@angular/router';
import { authGuard } from './core/auth/auth.guard';
import { confirmLeave } from './shared/leave-dialog/leave.guard';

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
      {
        path: 'containers/:id/edit',
        loadComponent: () => import('./features/containers/container-edit').then((m) => m.ContainerEdit),
        canDeactivate: [confirmLeave],
      },
      { path: 'users', loadComponent: () => import('./shared/placeholder/placeholder').then((m) => m.Placeholder), data: { titleKey: 'nav.users', milestone: '0.3' } },
      { path: 'shares', loadComponent: () => import('./shared/placeholder/placeholder').then((m) => m.Placeholder), data: { titleKey: 'nav.shares', milestone: '0.4' } },
    ],
  },
  { path: '**', redirectTo: '' },
];
