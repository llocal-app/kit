import { Component, computed, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { Api, Item } from './api';
import { ItemDialog } from './item-dialog';
import { AgoPipe, BytesPipe, DayPipe, Empty, FileButton, Icon, Problem, Skeleton, Thumb, Toasts, said, today } from './ui';

/** One item's page: what it is, when it's due, its photo, note and files, and its next step. */
@Component({
  selector: 'app-item',
  imports: [AgoPipe, BytesPipe, DayPipe, Empty, FileButton, Icon, ItemDialog, Problem, RouterLink, Skeleton, Thumb],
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
      @if (api.itemPhoto(item); as photo) {
        <a class="photo" [href]="photo" target="_blank"><img [src]="photo" [alt]="'Photo of ' + item.title" /></a>
      }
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
      <section class="section">
        <div class="section-head">
          <h2>Files</h2>
          <ui-file-button label="Add a file" [send]="addFile" />
        </div>
        @if (files().length) {
          <ul class="list">
            @for (file of files(); track file.id) {
              <li class="row" animate.enter="enter" animate.leave="leave">
                <ui-thumb [src]="api.itemFileAddress(file)" [name]="file.name" />
                <a class="row-main" [href]="api.itemFileAddress(file)" [attr.download]="file.name">
                  <span class="row-title">{{ file.name }}</span>
                  <span class="row-meta"><span>{{ file.size | bytes }}</span><span>{{ file.by }}, {{ file.created_at | ago }}</span></span>
                </a>
                <span class="row-end">
                  <button type="button" class="btn quiet icon" [attr.aria-label]="'Delete ' + file.name" (click)="api.removeItemFile(file)"><ui-icon name="trash" /></button>
                </span>
              </li>
            }
          </ul>
        } @else {
          <p class="meta">No files yet.</p>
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
  protected readonly files = computed(() => this.api.itemFileList().filter(f => f.item_id === this.item()?.id));
  protected readonly editing = signal(false);
  protected readonly addFile = (file: File) => this.api.addItemFile(this.item()!, file);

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
