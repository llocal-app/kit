import { Component, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Api, Item } from './api';
import { ItemDialog } from './item-dialog';
import { DayPipe, Empty, Icon, Problem, Search, Segmented, Skeleton, Toasts, said, today } from './ui';

type Show = 'open' | 'done' | 'all';

/** The list: everyone's items, live, to add to and tick off; each opens its own page. */
@Component({
  selector: 'app-items',
  imports: [DayPipe, Empty, Icon, ItemDialog, Problem, RouterLink, Search, Segmented, Skeleton],
  template: `
    <header class="page-head">
      <div>
        <h1>Items</h1>
        <p class="lede">What the team needs to do, soonest first.</p>
      </div>
      @if (api.itemList().length) {
        <button type="button" class="btn primary" (click)="adding.set(true)"><ui-icon name="plus" />Add item</button>
      }
    </header>

    @if (api.items.hasValue()) {
      @if (!api.itemList().length) {
        <ui-empty icon="inbox" heading="No items yet">
          <p>Add what the team needs to do. Everyone who opens the app sees it.</p>
          <button type="button" class="btn primary" (click)="adding.set(true)"><ui-icon name="plus" />Add the first item</button>
        </ui-empty>
      } @else {
        <div class="toolbar">
          <ui-search label="Search items" [(value)]="query" />
          <ui-segmented label="Show" [options]="shows" [(value)]="show" />
        </div>
        @if (shown().length) {
          <ul class="list">
            @for (item of shown().slice(0, limit()); track item.id) {
              <li class="row" [class.done]="item.done" animate.enter="enter" animate.leave="leave">
                <button type="button" class="check" role="checkbox" [attr.aria-checked]="item.done" [attr.aria-label]="'Done: ' + item.title" (click)="toggle(item)">
                  <ui-icon name="check" />
                </button>
                <a class="row-main" [routerLink]="['/items', item.id]">
                  <span class="row-title">{{ item.title }}</span>
                  <span class="row-meta">
                    @if (item.due) {
                      <span>Due {{ item.due | day: 'mid' }}</span>
                    }
                    <span>{{ item.by }}</span>
                  </span>
                </a>
                <span class="row-end">
                  @if (late(item)) {
                    <span class="badge bad">Late</span>
                  }
                  <ui-icon name="chevron-right" />
                </span>
              </li>
            }
          </ul>
          @if (shown().length > limit()) {
            <div class="more">
              <button type="button" class="btn" (click)="limit.set(limit() + 50)">Show more</button>
              <p class="meta">Showing {{ limit() }} of {{ shown().length }}</p>
            </div>
          }
        } @else {
          <ui-empty class="compact" icon="search" heading="No items match">
            <p>Try other words, or show every item.</p>
            <button type="button" class="btn" (click)="query.set(''); show.set('all')">Show all items</button>
          </ui-empty>
        }
      }
    } @else if (api.items.error()) {
      <ui-problem heading="The items didn’t load" (retry)="api.items.reload()" />
    } @else {
      <ui-skeleton />
    }

    <app-item-dialog [(open)]="adding" />
  `,
})
export class Items {
  protected readonly api = inject(Api);
  private readonly toasts = inject(Toasts);

  protected readonly shows = [
    { value: 'open', label: 'Open' },
    { value: 'done', label: 'Done' },
    { value: 'all', label: 'All' },
  ] as const;
  protected readonly show = signal<Show>('open');
  protected readonly query = signal('');
  protected readonly limit = signal(50);
  protected readonly adding = signal(false);

  protected readonly shown = computed(() => {
    const q = this.query().trim().toLowerCase();
    return this.api.itemList().filter(
      i => (this.show() === 'all' || i.done === (this.show() === 'done')) && (i.title.toLowerCase().includes(q) || i.note.toLowerCase().includes(q)),
    );
  });

  protected late(item: Item) {
    return !item.done && item.due !== '' && item.due < today();
  }

  protected async toggle(item: Item) {
    try {
      await this.api.updateItem(item.id, { done: !item.done });
    } catch (e) {
      this.toasts.show(said(e));
    }
  }
}
