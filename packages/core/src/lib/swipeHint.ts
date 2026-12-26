/**
 * swipeHint — has this browser been told that a phone's rows can be swiped?
 *
 * Nothing on screen says a row moves, so the list says it once, above the
 * rows, until the person closes the line or swipes. Kept in the browser and
 * not on the account: it is about this device's screen. Not while the
 * first-use tour has yet to be offered (lib/tour): one thing at a time.
 */
import { TOUR_LS_KEY } from './tour';

const KEY = 'filex.swipeHint';

export function swipeHintDue(): boolean {
  try {
    return (
      !!localStorage.getItem(TOUR_LS_KEY) &&
      !localStorage.getItem(KEY) &&
      window.matchMedia('(pointer: coarse)').matches
    );
  } catch {
    return false; // no storage to remember it in: it would come back every time
  }
}

export function swipeHintSeen(): void {
  try {
    localStorage.setItem(KEY, 'seen');
  } catch {
    /* see above */
  }
}
