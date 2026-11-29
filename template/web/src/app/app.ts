import { Component, computed, inject } from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { Api } from './api';
import { Avatar, Icon, IconName, ToastOutlet } from './ui';

/** The app's name, as people call it: in the bar at the top and in the browser's tab. */
export const appName = 'Team list';

/** A screen in the app's navigation; with a group, only people in that llocal group see it there. */
interface NavLink {
  path: string;
  label: string;
  icon: IconName;
  group?: string;
}

/** The shell around every screen: the app's name, its navigation, who is signed in, toasts. */
@Component({
  selector: 'app-root',
  imports: [Avatar, Icon, RouterLink, RouterLinkActive, RouterOutlet, ToastOutlet],
  host: { class: 'shell' },
  template: `
    <header class="topbar">
      <div class="topbar-inner">
        <a class="brand" routerLink="/"><span class="brand-mark" aria-hidden="true"><ui-icon [name]="nav[0].icon" /></span><span class="brand-name">{{ name }}</span></a>
        @if (links().length > 1) {
          <nav class="topnav" aria-label="Main">
            @for (link of links(); track link.path) {
              <a [routerLink]="link.path" routerLinkActive="active" ariaCurrentWhenActive="page" [routerLinkActiveOptions]="{ exact: link.path === '/' }">{{ link.label }}</a>
            }
          </nav>
        }
        @if (api.me.hasValue()) {
          @let me = api.me.value();
          <button type="button" class="me" popovertarget="me" [attr.aria-label]="'Signed in as ' + (me.name || me.email)"><ui-avatar [name]="me.name || me.email" /></button>
          <div class="menu" id="me" popover>
            <div class="menu-head">
              <ui-avatar [name]="me.name || me.email" size="large" />
              <div><strong>{{ me.name || me.email }}</strong>@if (me.name) {<span>{{ me.email }}</span>}</div>
            </div>
            <a class="menu-item" href="/_llocal/logout"><ui-icon name="sign-out" />Sign out</a>
          </div>
        }
      </div>
    </header>
    <main class="page"><router-outlet /></main>
    @if (links().length > 1) {
      <nav class="tabbar" aria-label="Main">
        @for (link of links(); track link.path) {
          <a [routerLink]="link.path" routerLinkActive="active" ariaCurrentWhenActive="page" [routerLinkActiveOptions]="{ exact: link.path === '/' }"><ui-icon [name]="link.icon" />{{ link.label }}</a>
        }
      </nav>
    }
    <ui-toasts />
  `,
})
export class App {
  protected readonly name = appName;
  /** The screens in the navigation, the first one first: a bar at the top on a computer, at the bottom on a phone. With one screen there is none. */
  protected readonly nav: NavLink[] = [{ path: '/', label: 'Items', icon: 'list' }];
  protected readonly api = inject(Api);
  protected readonly links = computed(() => this.nav.filter(link => !link.group || this.api.inGroup(link.group)));
}
