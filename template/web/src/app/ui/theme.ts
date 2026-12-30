import { Component, inject } from '@angular/core';
import { Segmented } from './controls';
import { Look, type Choice } from './look';

/** Light, dark or as the device says, in the person's menu: <ui-theme />. */
@Component({
  selector: 'ui-theme',
  imports: [Segmented],
  template: `<ui-segmented label="Theme" [options]="options" [value]="look.choice()" (valueChange)="look.choose($event)" />`,
})
export class Theme {
  protected readonly look = inject(Look);
  protected readonly options: { value: Choice; label: string }[] = [{ value: 'light', label: 'Light' }, { value: 'dark', label: 'Dark' }, { value: null, label: 'Device' }];
}
