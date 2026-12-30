import { Service, signal } from '@angular/core';

/** Null is as the device says. */
export type Choice = 'light' | 'dark' | null;

/** The look a person chose in this browser, for an app that asks for both (DESIGN.md, "Light and dark"). */
@Service()
export class Look {
  readonly isOffered = typeof document !== 'undefined' && !!document.documentElement.dataset['look'];
  readonly choice = signal<Choice>(this.isOffered ? (localStorage.getItem('look') as Choice) : null);

  choose(look: Choice): unknown {
    if (look) localStorage.setItem('look', look); else localStorage.removeItem('look');
    this.choice.set(look);
    // index.html's script shows it, as it does what another tab chose.
    return dispatchEvent(new StorageEvent('storage'));
  }
}
