import { Component, effect, inject, input, model, output, signal, untracked } from '@angular/core';
import { FormField, FormRoot, form, maxLength, required } from '@angular/forms/signals';
import { Api, Item, ItemDraft } from './api';
import { Dialog, Field, FileValue, Icon, Toasts, Upload, quote, said, saving } from './ui';

/**
 * Adding and editing an item: one dialog, for the list and the item's page. With an item it
 * edits that one and offers Delete; without, it adds one.
 */
@Component({
  selector: 'app-item-dialog',
  imports: [Dialog, Field, FormField, FormRoot, Icon, Upload],
  template: `
    <ui-dialog [heading]="item() ? 'Edit item' : 'New item'" [open]="open()" (closed)="open.set(false)">
      <form class="dialog-form" [formRoot]="form">
        <div class="dialog-body">
          <ui-field label="Title"><input [formField]="form.title" autocomplete="off" autofocus /></ui-field>
          <ui-field label="Due" help="The day it needs to be done by."><input type="date" [formField]="form.due" /></ui-field>
          <ui-field label="Note"><textarea [formField]="form.note" rows="3"></textarea></ui-field>
          <ui-field label="Photo"><ui-upload [formField]="form.photo" /></ui-field>
          @for (error of form().errors(); track error) {
            <p class="form-error" role="alert"><ui-icon name="alert" />{{ error.message }}</p>
          }
        </div>
        <footer class="dialog-foot">
          @if (item(); as item) {
            <button type="button" class="btn quiet danger" (click)="remove(item)"><ui-icon name="trash" />Delete</button>
          }
          <button type="button" class="btn quiet" (click)="open.set(false)">Cancel</button>
          <button class="btn primary" [disabled]="form().submitting()">{{ item() ? 'Save' : 'Add item' }}</button>
        </footer>
      </form>
    </ui-dialog>
  `,
})
export class ItemDialog {
  readonly item = input<Item>();
  readonly open = model(false);
  /** After Delete, for a page that showed the item to go back to the list. */
  readonly removed = output();
  private readonly api = inject(Api);
  private readonly toasts = inject(Toasts);

  private readonly draft = signal<ItemDraft & { photo: FileValue }>({ title: '', due: '', note: '', photo: null });
  protected readonly form = form(
    this.draft,
    item => {
      required(item.title, { message: 'Give the item a title.' });
      maxLength(item.title, 200);
      maxLength(item.note, 2000);
    },
    {
      submission: saving(async () => {
        const { photo, ...fields } = this.draft();
        const editing = this.item();
        const item = editing ? await this.api.updateItem(editing.id, fields) : await this.api.addItem(fields);
        this.open.set(false);
        // The item is saved; a photo that fails says so without undoing it.
        await this.api.setItemPhoto(item, photo).catch(e => this.toasts.show(`Saved ${quote(item.title)}, but not its photo. ${said(e)}`));
      }),
    },
  );

  constructor() {
    // Opening starts the form afresh: from the item it edits, or empty.
    effect(() => {
      if (!this.open()) return;
      untracked(() => {
        const item = this.item();
        this.form().reset(item ? { title: item.title, due: item.due, note: item.note, photo: this.api.itemPhoto(item) || null } : { title: '', due: '', note: '', photo: null });
      });
    });
  }

  protected remove(item: Item) {
    this.open.set(false);
    this.api.removeItem(item);
    this.removed.emit();
  }
}
