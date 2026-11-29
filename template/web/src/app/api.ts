import { isPlatformBrowser } from '@angular/common';
import { HttpClient, httpResource } from '@angular/common/http';
import { PLATFORM_ID, Service, computed, inject, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { FileValue, Toasts, quote } from './ui';

/** An item, as api.go writes it. */
export interface Item {
  id: number;
  title: string;
  note: string;
  /** A day, "2026-12-31", or "" for none. */
  due: string;
  done: boolean;
  /** The name the server gave the item's photo, or "" for none: its address is api.itemPhoto(item). */
  photo: string;
  by: string;
  created_at: string;
}

/** What a person types for an item. */
export type ItemDraft = Pick<Item, 'title' | 'note' | 'due'>;

/** A file someone added to an item, as api.go writes it. */
export interface ItemFile {
  id: number;
  item_id: number;
  /** The name the server gave it; name is the one it had on the person's device. */
  file: string;
  name: string;
  size: number;
  by: string;
  created_at: string;
}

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

  readonly itemFiles = httpResource<ItemFile[]>(() => (this.browser ? '/api/item-files' : undefined));
  readonly itemFileList = computed(() => (this.itemFiles.hasValue() ? this.itemFiles.value().filter(f => !this.deleting().includes(`item-files/${f.id}`)) : []));

  constructor() {
    if (this.browser) this.listen({ items: this.items, 'item-files': this.itemFiles });
  }

  async addItem(draft: ItemDraft) {
    const item = await firstValueFrom(this.http.post<Item>('/api/items', draft));
    this.items.reload();
    return item;
  }

  /** The change shows at once; the reload after it confirms it, or puts it back if it failed. */
  async updateItem(id: number, change: Partial<ItemDraft & Pick<Item, 'done'>>) {
    this.items.update(items => items?.map(i => (i.id === id ? { ...i, ...change } : i)));
    try {
      return await firstValueFrom(this.http.patch<Item>(`/api/items/${id}`, change));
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

  /** Where an item's photo is, or "" when it has none. */
  itemPhoto(item: Item) {
    return item.photo ? `/api/items/${item.id}/photo/${item.photo}` : '';
  }

  /** Saves what a photo field holds once its item is saved: a photo picked is sent, a removed one deleted. */
  async setItemPhoto(item: Item, photo: FileValue) {
    if (photo instanceof File) await firstValueFrom(this.http.put(`/api/items/${item.id}/photo?name=${encodeURIComponent(photo.name)}`, photo));
    else if (!photo && item.photo) await firstValueFrom(this.http.delete(`/api/items/${item.id}/photo`));
    else return;
    this.items.reload();
  }

  /** Where a file is: a link to it downloads it. */
  itemFileAddress(file: ItemFile) {
    return `/api/item-files/${file.id}/${file.file}`;
  }

  async addItemFile(item: Item, file: File) {
    await firstValueFrom(this.http.post(`/api/item-files?item=${item.id}&name=${encodeURIComponent(file.name)}`, file));
    this.itemFiles.reload();
  }

  /** Deletes a file once its Undo toast goes; until then every screen leaves it out. */
  removeItemFile(file: ItemFile) {
    this.deleteLater(`item-files/${file.id}`, file.name, async () => {
      await firstValueFrom(this.http.delete(`/api/item-files/${file.id}`, { keepalive: true }));
      this.itemFiles.reload();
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
