/**
 * The install's public address (task #408, backend handlers/public_address.go):
 * `GET/PUT /api/admin/public-address`. FILEX_PUBLIC_URL, then `public_url` in
 * config.yaml, then the value saved here, then the built-in guess; the first
 * two pin it, and the panel then shows it read-only with its source.
 */
import { api } from '@/api/client';

export interface PublicAddress {
  /** The address links are built on now (the guess while nobody named one). */
  url: string;
  /** Somebody named it: the environment, the file or this page. */
  set: boolean;
  /** `env`, `config`, `panel`, or '' while nobody named one. */
  source: '' | 'env' | 'config' | 'panel';
  /** The environment or the file names it: read-only here. */
  pinned: boolean;
  /** The value saved on this page ('' for none), kept under a pinned one. */
  stored: string;
  /** The built-in address an install nobody configured uses. */
  guess: string;
  /** The path filex is served under ('' at the root). */
  base_path: string;
  /** The address this administrator reached filex at, offered with one
   *  click - never saved by itself. '' when there is nothing to offer. */
  suggestion: string;
  env_var: string;
  config_key: string;
}

export const PublicAddressApi = {
  async get(): Promise<PublicAddress> {
    const { data } = await api.get<PublicAddress>('/admin/public-address');
    return data;
  },
  /** '' clears it. A refusal answers 400 with `field` + `message` (the
   *  reader's language), a pinned address 409. */
  async save(url: string): Promise<PublicAddress> {
    const { data } = await api.put<PublicAddress>('/admin/public-address', { url });
    return data;
  },
};
