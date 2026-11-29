import { Routes } from '@angular/router';

// Each screen: its path, its title (the screen's h1; the browser's tab adds the app's name), and
// its file. The first is the one the app opens on. A record's page is <kinds>/:id.
export const routes: Routes = [
  { path: '', title: 'Items', loadComponent: () => import('./items').then(m => m.Items) },
  { path: 'items/:id', title: 'Item', loadComponent: () => import('./item').then(m => m.ItemPage) },
  { path: '**', redirectTo: '' },
];
