import { expect, type Page } from '@playwright/test';

/**
 * Opens a group of the admin panel's side menu (lib/adminNav's ids). ⚠ The
 * group of the page being looked at is open already, and pressing an open
 * group closes it: so it is pressed only when it is closed.
 */
export async function openMenuGroup(page: Page, group: string): Promise<void> {
  const button = page.getByTestId(`nav-top-${group}`);
  await expect(button).toBeVisible({ timeout: 15_000 });
  if ((await button.getAttribute('aria-expanded')) !== 'true') await button.click();
  await expect(page.getByTestId(`nav-panel-${group}`)).toBeVisible();
}
