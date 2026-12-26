<script setup lang="ts">
// The filex mark — the ONE copy of it in the product's own code.
//
// A folder with "fx" on it, the app icon's drawing (web/public/icons/icon.svg)
// closer in, so it reads at 28 px; the letters are an outline, so no font
// decides how they look. Inline SVG: it needs no asset pipeline. `class` falls
// through to the root element, so a caller sizes it.
//
// ⚠ The places that cannot import this file (the server's pages, the desktop
// window, the site, the favicon) carry a copy of the two <path>s below,
// written by `node scripts/sync-brand-mark.mjs`. Run it after a change here;
// web/tests/quality/brandMark.test.ts fails while a copy differs.
//
// ⚠⚠ It lives in `packages/core` and not in `web/` because the public shell
// (`components/public/PublicShell.vue`) draws it too, and `packages/core`
// cannot import out of the web app. `web/src/components/LogoMark.vue` is a
// re-export of this file; every existing call site keeps working.
// `scripts/dup-scan.mjs` names THIS path as the concept's home
// (`brand-mark`), and `web/tests/quality/duplication.test.ts` fails on a
// second hand-typed copy — for a reason with a date on it: the public share
// page carried the pre-rebrand indigo for a whole release because its mark
// was re-typed in Go rather than generated from here.
//
// gorunum:v1 — flat product blue, not the old indigo→violet gradient ("maviye
// çekelim"). The fill is the palette's own `--fe-primary`, so the mark is
// #2f6ceb on a light page and #5b8cff on a dark one, and it follows any theme
// the product ever ships rather than being a colour no theme can reach. On a
// public link with an instance accent set the same token carries the
// operator's colour (`accentStyleOf`), which is the behaviour a brandable
// mark should have.
//
// ⚠ The literal is a floor, not the value in use: `fill` has no inherited
// value to fall back to, so an unstyled context (core's stylesheet missing)
// would paint the mark BLACK rather than blue. Measured in the browser on
// /admin/login, /admin/dashboard and /admin/about: the computed fill is the
// token in all three, in both variants — the literal never renders today.
//
// The same blue is written out by hand in three static files that have no
// token scope at all: web/public/favicon.svg, web/public/icons/icon.svg and
// the `theme-color` meta in web/index.html (plus the PWA manifest's
// theme_color in web/pwa.config.ts). Change one, change all four.
</script>

<template>
  <svg viewBox="0 0 32 32" aria-hidden="true">
    <rect width="32" height="32" rx="7" fill="var(--fe-primary, #2f6ceb)" />
    <path
      d="M7.11 9.04h6.22l2.07 2.52h9.48a0.89 0.89 0 0 1 0.89 0.89v9.63a0.89 0.89 0 0 1 -0.89 0.89H7.11a0.89 0.89 0 0 1 -0.89 -0.89V9.93a0.89 0.89 0 0 1 0.89 -0.89z"
      fill="#fff"
      fill-opacity=".14"
      stroke="#fff"
      stroke-width="1.63"
      stroke-linejoin="round"
    />
    <path
      d="M15.59 13.53Q15.26 13.4 14.96 13.4Q14.13 13.4 14.13 14.3V14.89H15.4V16.16H14.13V20.44H12.42V16.16H11.49V14.89H12.42V14.2Q12.42 13.25 13.04 12.67Q13.66 12.09 14.73 12.09Q15.24 12.09 15.59 12.2ZM21.15 14.89 19.32 17.58 21.14 20.44H19.16L18.36 18.95Q18.26 18.77 18.13 18.44H18.1Q18.02 18.67 17.88 18.93L17.07 20.44H15.1L16.99 17.67L15.22 14.89H17.21L18 16.44Q18.16 16.76 18.22 16.97H18.24Q18.33 16.71 18.47 16.44L19.28 14.89Z"
      fill="#fff"
    />
  </svg>
</template>
