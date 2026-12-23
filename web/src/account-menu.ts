import { Component, ElementRef, EventEmitter, HostListener, Input, Output, ViewChild } from '@angular/core';

export type AccountAction = 'home' | 'compare' | 'checklist' | 'settings' | 'theme' | 'admin' | 'logout';

@Component({
  selector: 'account-menu',
  standalone: true,
  template: `
    <div class="avatar-menu-container">
      <button #trigger class="avatar-trigger" type="button" aria-label="User Menu"
        aria-controls="account-menu-actions" [attr.aria-expanded]="open" (click)="open = !open">
        <span class="avatar-button">
          @if (avatar) { <img [src]="avatar" alt=""> }
          @else { <span>{{ username.charAt(0).toUpperCase() }}</span> }
        </span>
        <span class="username-role"><span>{{ username }}</span><small>{{ role }}</small></span>
      </button>
      @if (open) {
        <div class="avatar-menu" id="account-menu-actions">
          <div class="avatar-menu-identity"><strong>{{ username }}</strong><small>{{ role }}</small></div>
          @for (item of actions; track item.action) {
            @if (item.action !== 'admin' || admin) {
              @if (item.action === 'logout') { <div class="avatar-menu-divider"></div> }
              <button type="button" class="avatar-menu-item" (click)="choose(item.action)">
                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                  stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  @switch (item.action) {
                    @case ('home') { <path d="m3 10 9-7 9 7v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z M9 21v-7h6v7"/> }
                    @case ('compare') { <path d="M8 3v18M16 3v18M3 8l5-5 5 5m-2 8 5 5 5-5"/> }
                    @case ('checklist') { <rect x="3" y="3" width="18" height="18" rx="4"/><path d="m7 12 3 3 7-7"/> }
                    @case ('settings') { <path d="m12 2 2 3 3-1 1 4 4 1v4l-4 1-1 4-3-1-2 3-2-3-3 1-1-4-4-1V9l4-1 1-4 3 1z"/><circle cx="12" cy="11" r="3"/> }
                    @case ('theme') {
                      @if (dark) { <circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l2 2m10 10 2 2M5 19l2-2M17 7l2-2"/> }
                      @else { <path d="M20 15a8 8 0 0 1-11-11 9 9 0 1 0 11 11Z"/> }
                    }
                    @case ('admin') { <path d="M12 22s7-3 7-10V5l-7-3-7 3v7c0 7 7 10 7 10z"/> }
                    @case ('logout') { <path d="M10 17l5-5-5-5m5 5H3m9-8h7a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-7"/> }
                  }
                </svg>
                {{ item.action === 'theme' ? (dark ? 'Light Mode' : 'Dark Mode') : item.label }}
              </button>
            }
          }
        </div>
      }
    </div>`
})
export class AccountMenu {
  @Input({ required: true }) username = '';
  @Input() avatar = '';
  @Input() admin = false;
  @Input() dark = false;
  @Output() action = new EventEmitter<AccountAction>();
  @ViewChild('trigger', {static: true}) trigger!: ElementRef<HTMLButtonElement>;

  open = false;
  readonly actions: {action: AccountAction, label: string}[] = [
    { action: 'home', label: 'Home' }, { action: 'compare', label: 'Compare years' },
    { action: 'checklist', label: 'Christmas Checklist' },
    { action: 'settings', label: 'Settings' }, { action: 'theme', label: '' },
    { action: 'admin', label: 'Admin' }, { action: 'logout', label: 'Logout' }
  ];

  constructor(private readonly host: ElementRef<HTMLElement>) {}
  get role() { return this.admin ? 'Administrator' : 'Member'; }

  choose(action: AccountAction) {
    if (action !== 'theme') this.open = false;
    this.action.emit(action);
  }

  @HostListener('document:click', ['$event'])
  outside(event: MouseEvent) {
    if (this.open && !this.host.nativeElement.contains(event.target as Node)) this.open = false;
  }

  @HostListener('keydown.escape', ['$event'])
  escape(event: Event) {
    if (!this.open) return;
    event.stopPropagation();
    this.open = false;
    this.trigger.nativeElement.focus();
  }
}
