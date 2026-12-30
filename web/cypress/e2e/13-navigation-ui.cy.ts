// 13-navigation-ui — the admin menu navigates the SPA. Catches router-link
// href regressions.
//
// The menu is down the side of the page (GitHub #215): the dashboard is a
// plain link and every other page sits in one of eight groups. Each case opens
// the group the way a person would, then presses the page's link, found by
// its test id (the route name) rather than its words.
//
// ⚠ The menu is an `overflow-y-auto` column and Cypress calls an element
// clipped by a scrolling ancestor hidden (measured 2026-09-05: seven of nine
// cases died in the hook), so a link is scrolled into view before it is asked
// whether it shows.

describe('admin menu navigation', () => {
  beforeEach(() => {
    cy.apiLogin();
    cy.visit('/admin/dashboard');
  });

  const navTargets: Array<{ entry: string; page: string; url: string }> = [
    { entry: 'storage', page: 'storages', url: '/admin/storages' },
    { entry: 'people', page: 'users', url: '/admin/users' },
    { entry: 'system', page: 'settings', url: '/admin/settings' },
    { entry: 'activity', page: 'audit', url: '/admin/audit' },
    { entry: 'storage', page: 'sync', url: '/admin/sync' },
    { entry: 'files', page: 'shares', url: '/admin/shares' },
    { entry: 'files', page: 'trash', url: '/admin/trash' },
    { entry: 'storage', page: 'replica', url: '/admin/replica' },
    { entry: 'activity', page: 'queue', url: '/admin/queue' },
  ];

  for (const t of navTargets) {
    it(`opens "${t.entry}" and clicks "${t.page}" → lands on ${t.url}`, () => {
      cy.get(`[data-testid="nav-top-${t.entry}"]`, { timeout: 10000 }).scrollIntoView().click();
      cy.get(`[data-testid="nav-panel-${t.entry}"] [data-testid="nav-${t.page}"]`).scrollIntoView().should('be.visible').click();
      cy.url({ timeout: 10000 }).should('include', t.url);
    });
  }
});
