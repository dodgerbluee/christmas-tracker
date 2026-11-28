import { AfterViewInit, Component, ElementRef, EventEmitter, Input, OnDestroy, Output, ViewChild } from '@angular/core';

@Component({
  selector: 'tracker-modal',
  standalone: true,
  template: `
    <dialog #dialog class="tracker-dialog" [attr.aria-label]="title" (cancel)="cancel($event)" (click)="backdrop($event)">
      <div class="dialog-frame">
        <header class="dialog-heading">
          <h2>{{ title }}</h2>
          <button class="dialog-close" type="button" aria-label="Close dialog" [disabled]="busy" (click)="dismiss.emit()">×</button>
        </header>
        <div class="dialog-body">
          @if (error) { <p class="message error dialog-message" role="alert">{{ error }}</p> }
          @if (notice) { <p class="message dialog-message" role="status">{{ notice }}</p> }
          <ng-content />
        </div>
      </div>
    </dialog>`
})
export class TrackerModal implements AfterViewInit, OnDestroy {
  @Input({ required: true }) title = '';
  @Input() busy = false;
  @Input() error = '';
  @Input() notice = '';
  @Output() dismiss = new EventEmitter<void>();
  @ViewChild('dialog', { static: true }) dialog!: ElementRef<HTMLDialogElement>;

  ngAfterViewInit() { this.dialog.nativeElement.showModal(); }
  ngOnDestroy() { this.dialog.nativeElement.close(); }

  cancel(event: Event) {
    event.preventDefault();
    if (!this.busy) this.dismiss.emit();
  }

  backdrop(event: MouseEvent) {
    if (!this.busy && event.target === this.dialog.nativeElement) this.dismiss.emit();
  }
}
