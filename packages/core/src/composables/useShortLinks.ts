/**
 * "Get short link" (filex 0.60, docs/SHARING.md → Short links), and a code of
 * the person's own for it (0.64.0, filex-shortlink#1), written ONCE for every
 * surface that offers it: the share dialog's link, its file request, My
 * shares.
 *
 * ⚠ One answer per link, kept by its TOKEN: a surface may show the link just
 * minted or one that was already there (the listing names it by its id; its
 * token is its address's last segment, lib/shortLink).
 *
 * The app holding the link-shortener role decides whether a person may
 * choose the code (its own setting and its own permission): it says so on
 * the question every surface asks first, "which short address does this
 * link have" (`GET /api/files/short-links` → `own_code`). Only then is a
 * code field offered, and only for a link that has no short address yet.
 * An app that never says so (one made before 0.64.0) is offered no field,
 * and "Get short link" makes a code by its rule, as before.
 */
import { computed, ref, type Ref } from 'vue';

import { serverWords } from '../lib/errorWords';

/** What the server says about a link's short address. */
export interface ShortLinkState {
  /** The short address the link has, "" for none. */
  url: string;
  /** This person may give a new short address of the link a code of their own. */
  ownCode: boolean;
}

/** The two questions a surface asks, through whichever client it has. */
export interface ShortLinkSource {
  /** The address the link already has, and whether its code may be chosen. */
  state(token: string): Promise<ShortLinkState>;
  /** One made when there is none: with `code`, the person's own. */
  make(token: string, code?: string): Promise<string>;
}

/** The longest code the server hands the app (wire.ShortenMaxCode, bytes). */
export const SHORT_CODE_MAX_BYTES = 128;

export function useShortLinks(source: () => ShortLinkSource, locale: Ref<string> | (() => string)) {
  const lang = () => (typeof locale === 'function' ? locale() : locale.value);
  /** The short address of each link that has one. */
  const urls = ref<Record<string, string>>({});
  /** The links whose code this person may choose. */
  const ownCode = ref<Record<string, boolean>>({});
  /** What was typed into each link's code field. */
  const codes = ref<Record<string, string>>({});
  /** The token "Get short link" is working on, "" when none. */
  const busy = ref('');
  /** The last refusal, in the server's words (the app's own sentence). */
  const err = ref('');
  const asked = new Set<string>();

  /** Read what the link has, once per link. A failure here is not the
   *  person's problem: the button is still offered, and says why when it
   *  fails. */
  async function read(token: string): Promise<void> {
    if (!token || asked.has(token)) return;
    asked.add(token);
    try {
      const s = await source().state(token);
      if (s.url) urls.value = { ...urls.value, [token]: s.url };
      if (s.ownCode) ownCode.value = { ...ownCode.value, [token]: true };
    } catch {
      /* the button asks again */
    }
  }

  /** "Get short link": the app's answer becomes the link the surface shows.
   *  Answers the address, "" when none was made. */
  async function get(token: string): Promise<string> {
    if (!token || busy.value) return '';
    busy.value = token;
    err.value = '';
    try {
      const typed = ownCode.value[token] ? (codes.value[token] ?? '').trim() : '';
      const url = await source().make(token, typed || undefined);
      if (url) urls.value = { ...urls.value, [token]: url };
      return url;
    } catch (e) {
      err.value = serverWords(e, lang());
      return '';
    } finally {
      busy.value = '';
    }
  }

  /** Whether the code field is offered for a link: the app said this person
   *  may choose, and the link has no short address yet. */
  const offersCode = computed(() => (token: string) => !!token && ownCode.value[token] === true && !urls.value[token]);

  return { urls, ownCode, codes, busy, err, read, get, offersCode };
}
