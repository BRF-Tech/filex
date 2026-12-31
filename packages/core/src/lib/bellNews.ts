/**
 * The server said this person's bell has something new (realtime
 * `bell.changed`, backend realtime/bell.go), or the live socket came back
 * after a drop and could have missed it: whoever polls a bell hears it and
 * asks now (lib/liveNews).
 */
import { NEWS_SPREAD_MS, createLiveNews } from './liveNews';

export const BELL_SPREAD_MS = NEWS_SPREAD_MS;

const news = createLiveNews();

/** Tell every bell on this page to ask; `all` when everybody connected was told. */
export const announceBellNews = news.announce;

/** Hear it, and hear when the page comes back on screen. The returned
 *  function stops hearing it. */
export const onBellNews = news.on;
