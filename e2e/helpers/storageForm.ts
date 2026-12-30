/** The "Add new storage" form. */
import { expect, type Page } from '@playwright/test';
import { pickOption } from './choiceSelect';

/**
 * Picks a remote driver and waits until the form stands still. The scan advice
 * above the driver's fields is asked again for the new driver, and its new
 * sentence may take another number of lines: when the answer lands between the
 * press and the release of a click, the button under the pointer has moved
 * (WebKit, 32 px; Chromium and Firefox keep the place) and the click is lost.
 */
export async function pickDriver(page: Page, label: string, driver: string): Promise<void> {
  const advised = page.waitForResponse((r) => r.url().includes('/interval-advice') && r.url().includes(`driver=${driver}`));
  await pickOption(page.getByLabel(label, { exact: true }), driver);
  await advised;
  await expect(page.getByTestId('storage-interval-advice')).toHaveAttribute('data-state', 'unmeasured');
}
