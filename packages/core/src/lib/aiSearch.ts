/**
 * aiSearch — what the server's AI search offers this caller
 * (`/api/files/capabilities` → `ai_search`), held once for every surface on
 * the page: the "By meaning" scope of the search and the Suggest button of the
 * tags.
 *
 * ⚠ Off unless the server says on. An older server, one where an administrator
 * has not turned it on and an anonymous caller all say nothing, and then
 * nothing of it is drawn. The server decides again at every request.
 *
 * Fed by whoever fetches the capabilities (`useFileApi.capabilities`), like
 * lib/serverRules.
 */
import { shallowRef } from 'vue';

/** `capabilities.ai_search`. */
export interface AiSearchOffer {
  /** Search by meaning (`scope=meaning`). */
  meaning: boolean;
  /** Tag suggestions (`POST /api/files/manager/tags/suggest`). */
  tags: boolean;
}

const offer = shallowRef<AiSearchOffer>({ meaning: false, tags: false });

/** Take what a capabilities answer says: one that says nothing is off. */
export function takeAiSearch(caps: { ai_search?: Partial<AiSearchOffer> | null } | null | undefined): void {
  const a = caps?.ai_search;
  offer.value = { meaning: a?.meaning === true, tags: a?.tags === true };
}

/** May files be searched by meaning here? */
export function meaningOffered(): boolean {
  return offer.value.meaning;
}

/** May tags be suggested here? */
export function tagSuggestionsOffered(): boolean {
  return offer.value.tags;
}
