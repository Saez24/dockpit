import { Routes } from '@angular/router';
import { authGuard } from './auth.guard';

export const routes: Routes = [
  { path: 'setup', loadComponent: () => import('./pages/setup').then((m) => m.Setup) },
  { path: 'login', loadComponent: () => import('./pages/login').then((m) => m.Login) },
  {
    path: '',
    canActivate: [authGuard],
    children: [
      { path: '', pathMatch: 'full', redirectTo: 'dashboard' },
      { path: 'dashboard', loadComponent: () => import('./pages/dashboard').then((m) => m.Dashboard) },
      { path: 'containers', loadComponent: () => import('./pages/containers').then((m) => m.Containers) },
      { path: 'users', loadComponent: () => import('./pages/placeholder').then((m) => m.Placeholder), data: { title: 'Benutzer', milestone: '0.3' } },
      { path: 'shares', loadComponent: () => import('./pages/placeholder').then((m) => m.Placeholder), data: { title: 'SMB-Freigaben', milestone: '0.4' } },
    ],
  },
  { path: '**', redirectTo: '' },
];
