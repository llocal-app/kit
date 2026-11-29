import { Component, computed, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { Api, Item } from './api';
import { ItemDialog } from './item-dialog';
import { AgoPipe, DayPipe, Empty, Icon, Problem, Skeleton, Toasts, said, today } from './ui';

/** One item's page: what it is, when it's due, its note, and its next step. */
@Component({
  selector: 'app-item',
  imports: [AgoPipe, DayPipe, Empty, Icon, ItemDialog, Problem, RouterLink, Skeleton],
  template: `
    <a class="back" routerLink="/"><ui-icon name="chevron-left" />Items</a>
    @if (item(); as item) {
      <header class="page-head">
        <div>
          <h1>{{ item.title }}</h1>
          <p class="lede">Added by {{ item.by }}, {{ item.created_at | ago }}</p>
        </div>
        <div class="actions">
          <button type="button" class="btn" (click)="editing.set(true)"><ui-icon name="edit" />Edit</button>
        </div>
        <button type="button" class="btn primary" (click)="toggle(item)"><ui-icon name="check" />{{ item.done ? 'Mark not done' : 'Mark done' }}</button>
      </header>
      @let status = statusOf(item);
      <dl class="facts">
        <div><dt>Status</dt><dd><span class="badge" [class]="status.tone">{{ status.label }}</span></dd></div>
        <div><dt>Due</dt><dd>{{ item.due ? (item.due | day) : 'No due date' }}</dd></div>
      </dl>
      <section class="section">
        <div class="section-head"><h2>Note</h2></div>
        @if (item.note) {
          <p class="prose">{{ item.note }}</p>
        } @else {
          <p class="meta">No note yet.</p>
        }
      </section>
      <app-item-dialog [item]="item" [(open)]="editing" (removed)="router.navigate(['/'])" />
    } @else if (api.items.hasValue()) {
      <ui-empty icon="search" heading="There’s no such item">
        <p>Someone may have deleted it.</p>
        <a class="btn" routerLink="/">Back to the items</a>
      </ui-empty>
    } @else if (api.items.error()) {
      <ui-problem heading="The item didn’t load" (retry)="api.items.reload()" />
    } @else {
      <ui-skeleton [rows]="3" />
    }
  `,
})
export class ItemPage {
  /** The :id in items/:id, which the router hands the page. */
  readonly id = input.required<string>();
  protected readonly api = inject(Api);
  protected readonly router = inject(Router);
  private readonly toasts = inject(Toasts);
  protected readonly item = computed(() => this.api.itemList().find(i => i.id === Number(this.id())));
  protected readonly editing = signal(false);

  protected statusOf(item: Item) {
    if (item.done) return { label: 'Done', tone: 'good' };
    return item.due !== '' && item.due < today() ? { label: 'Late', tone: 'bad' } : { label: 'Open', tone: '' };
  }

  protected async toggle(item: Item) {
    try {
      await this.api.updateItem(item.id, { done: !item.done });
    } catch (e) {
      this.toasts.show(said(e));
    }
  }
}
