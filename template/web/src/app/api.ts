import { isPlatformBrowser } from '@angular/common';
import { HttpClient, httpResource } from '@angular/common/http';
import { PLATFORM_ID, Service, computed, inject, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { Toasts, quote } from './ui';

/** An item, as api.go writes it. */
export interface Item {
  id: number;
  title: string;
  note: string;
  /** A day, "2026-12-31", or "" for none. */
  due: string;
  done: boolean;
  by: string;
  created_at: string;
}

/** What a person types for an item. */
export type ItemDraft = Pick<Item, 'title' | 'note' | 'due'>;

/** The person signed in, as llocal answers GET /_llocal/me. */
export interface Me {
  id: string;
  email: string;
  name: string;
  groups: string[];
  company: string;
  guest: boolean;
}

/**
 * The app's server: one member per endpoint in api.go, and who is signed in. A read is a
 * resource, which loads again whenever GET /api/events names what it reads; its list (the
 * records once loaded) is a computed beside it. A write reloads the read it changed when the
 * server has answered, so what shows is what the server has, in its order. A write that fails
 * throws: the caller shows why (said).
 */
@Service()
export class Api {
  private http = inject(HttpClient);
  private toasts = inject(Toasts);
  // Nothing is fetched while "/" is prerendered at build time: there is no server then.
  private browser = isPlatformBrowser(inject(PLATFORM_ID));

  readonly me = httpResource<Me>(() => (this.browser ? '/_llocal/me' : undefined));
  /** The signed-in person's id once known: what a record's user_id is compared with, for "mine". */
  readonly myId = computed(() => (this.me.hasValue() ? this.me.value().id : ''));

  /** Whether the signed-in person is in a llocal group, which is how an app has roles: api.inGroup('managers'). */
  inGroup(group: string) {
    return this.me.hasValue() && this.me.value().groups.includes(group);
  }

  readonly items = httpResource<Item[]>(() => (this.browser ? '/api/items' : undefined));
  /** The items once loaded, less those deleted a moment ago. value() is read only after hasValue(): it throws while the read has failed. */
  readonly itemList = computed(() => (this.items.hasValue() ? this.items.value().filter(i => !this.deleting().includes(`items/${i.id}`)) : []));

  constructor() {
    if (this.browser) this.listen({ items: this.items });
  }

  async addItem(draft: ItemDraft) {
    await firstValueFrom(this.http.post<Item>('/api/items', draft));
    this.items.reload();
  }

  /** The change shows at once; the reload after it confirms it, or puts it back if it failed. */
  async updateItem(id: number, change: Partial<ItemDraft & Pick<Item, 'done'>>) {
    this.items.update(items => items?.map(i => (i.id === id ? { ...i, ...change } : i)));
    try {
      await firstValueFrom(this.http.patch<Item>(`/api/items/${id}`, change));
    } finally {
      this.items.reload();
    }
  }

  /** Deletes an item once its Undo toast goes; until then every screen leaves it out. */
  removeItem(item: Item) {
    this.deleteLater(`items/${item.id}`, item.title, async () => {
      // keepalive: a delete held back by its toast is sent as the page closes, and must arrive.
      await firstValueFrom(this.http.delete(`/api/items/${item.id}`, { keepalive: true }));
      this.items.reload();
    });
  }

  /** Records deleted a moment ago, as "kind/id": every screen leaves them out while their toast can undo it. */
  private readonly deleting = signal<string[]>([]);

  private deleteLater(key: string, name: string, commit: () => Promise<unknown>) {
    this.deleting.update(keys => [...keys, key]);
    this.toasts.show(`Deleted ${quote(name)}`, {
      undo: () => this.deleting.update(keys => keys.filter(k => k !== key)),
      commit,
    });
  }

  /**
   * GET /api/events, the server's word of what changed: each message names it, and the read
   * of that name loads again. When the stream opens again (after the app slept, or the
   * page was in the background), every read loads again, for what it missed meanwhile. A
   * page in the background holds no stream open, so the app can sleep.
   */
  private listen(reads: Record<string, { reload(): unknown }>) {
    let events: EventSource | undefined;
    let opened = false;
    const open = () => {
      events = new EventSource('/api/events');
      events.onopen = () => {
        if (opened) Object.values(reads).forEach(r => r.reload());
        opened = true;
      };
      events.onmessage = e => reads[e.data]?.reload();
    };
    document.addEventListener('visibilitychange', () => {
      if (document.hidden) {
        events?.close();
        events = undefined;
      } else if (!events) {
        open();
      }
    });
    if (!document.hidden) open();
  }
}
