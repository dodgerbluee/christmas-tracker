import { Component, Input } from '@angular/core';

@Component({
  selector: 'gift-ornament',
  standalone: true,
  template: `
    <svg viewBox="0 0 48 48" width="44" height="44" aria-hidden="true">
      @switch (index % 6) {
        @case (0) {
          <path fill="#925239" d="M21 35h6v10h-6z"/>
          <path fill="#19765c" d="M24 6 11 24h6L6 39q18 4 36 0L31 24h6Z"/>
          <path fill="#359779" d="M24 6 9 29q15 4 30 0Z"/>
          <path fill="#efa630" d="m24 0 2 5 6 1-4 4 1 5-5-3-5 3 1-5-4-4 6-1Z"/>
          <circle cx="20" cy="23" r="2.6" fill="#ffe193"/><circle cx="31" cy="33" r="2.6" fill="#f48064"/><circle cx="16" cy="35" r="2" fill="white"/>
        }
        @case (1) {
          <g transform="rotate(15 24 24)">
            <path fill="#d64a4f" d="M15 33 4 22q-2-11 10-4V13a12 12 0 0 1 24 0v20Z"/>
            <path stroke="#ffe2bf" stroke-width="2" fill="none" d="M26 10v16m-7-12 14 8m0-8-14 8"/>
            <rect x="13" y="32" width="26" height="11" rx="4" fill="#fefcf4" stroke="#e9c7bd"/>
          </g>
        }
        @case (2) {
          <circle fill="white" cx="24" cy="31" r="15"/><circle fill="white" cx="24" cy="17" r="11"/>
          <path fill="#244866" d="M16 11V2h16v9h6v3H10v-3Z"/>
          <path fill="#d94545" d="M12 24q12 3 24 0v5h-5l2 10h-6l-2-9-13-1Z"/>
          <path fill="#f99825" d="M23 18v5l10-2Z"/>
          <g fill="#233947"><circle cx="20" cy="18" r="1.5"/><circle cx="28" cy="18" r="1.5"/><circle cx="21" cy="34" r="1.6"/><circle cx="21" cy="40" r="1.6"/></g>
        }
        @case (3) {
          <path fill="#b96d24" d="M13 35v-9a11 14 0 0 1 22 0v9Z"/>
          <circle fill="#96521d" cx="24" cy="39" r="5"/>
          <path fill="#f7ae31" d="M7 39q6-7 6-15a11 12 0 0 1 22 0q0 8 6 15Z"/>
          <path stroke="#fff3c9" stroke-width="3" stroke-linecap="round" d="M18 25q0-5 3-6M14 34h20"/>
          <path fill="#c9433d" d="M24 9Q3-8 11 15l13-3 13 3Q45-8 24 9"/>
        }
        @case (4) {
          <path stroke="white" stroke-width="10" stroke-linecap="round" fill="none" d="M13 40 28 14a8 8 0 0 1 14 8"/>
          <path stroke="#d94343" stroke-width="10" stroke-dasharray="5 5" fill="none" d="M13 40 28 14a8 8 0 0 1 14 8"/>
        }
        @default {
          <path fill="#217b68" d="M17 5h14v11H17z"/>
          <circle cx="24" cy="28" r="17" fill="#e25050"/>
          <path fill="none" stroke="#ffe8ac" stroke-width="3" d="m7 27 6 5 6-6 5 6 6-6 5 6 6-5"/>
        }
      }
    </svg>`
})
export class GiftOrnament {
  @Input() index = 0;
}
