import { api } from './client';

/** Admin → Settings → AI search (GET /api/admin/ai-search). ⚠ No key in it:
 *  `has_key` says whether one is stored. */
export interface AiSearchSettings {
  search_enabled: boolean;
  tags_enabled: boolean;
  provider: '' | 'ollama' | 'openai';
  base_url: string;
  allow_private: boolean;
  embed_model: string;
  tag_model: string;
  max_file_chars: number;
  tag_chars: number;
  max_files: number;
  index_per_minute: number;
  requests_per_minute: number;
  timeout_seconds: number;
  has_key: boolean;
  needs_key: boolean;
  secret_key_configured: boolean;
  /** Where everything is sent: the address set, or the provider's own. */
  address: string;
  search_state: AiSearchState;
  tags_state: AiSearchState;
  /** The server has a search index and a job queue. */
  can_index: boolean;
  /** Text is extracted from files at all (the Search page's switch). */
  content_on: boolean;
  index: AiSearchIndex;
  providers: { kind: 'ollama' | 'openai'; default_base_url: string }[];
  bounds: Record<string, [number, number]>;
}

export type AiSearchState = 'on' | 'off' | 'not_configured';

/** The index and its worker, in files. */
export interface AiSearchIndex {
  indexed: number;
  refused: number;
  waiting: number;
  full: boolean;
  running: boolean;
  paused_seconds: number;
  last_error?: string;
}

export type AiSearchPatch = Partial<
  Omit<
    AiSearchSettings,
    | 'has_key'
    | 'needs_key'
    | 'secret_key_configured'
    | 'address'
    | 'search_state'
    | 'tags_state'
    | 'can_index'
    | 'content_on'
    | 'index'
    | 'providers'
    | 'bounds'
  >
> & { api_key?: string; clear_api_key?: boolean; confirm_plain_http?: boolean };

/** What the connection test found; `message` is the server's sentence. */
export interface AiSearchTestResult {
  ok: boolean;
  models: string[];
  message: string;
  detail?: string;
}

export const AiSearchAdminApi = {
  async get(): Promise<AiSearchSettings> {
    return (await api.get<AiSearchSettings>('/admin/ai-search')).data;
  },
  async update(patch: AiSearchPatch): Promise<AiSearchSettings> {
    return (await api.patch<AiSearchSettings>('/admin/ai-search', patch)).data;
  },
  async test(
    form: Pick<AiSearchPatch, 'provider' | 'base_url' | 'allow_private' | 'embed_model' | 'tag_model' | 'api_key' | 'confirm_plain_http'>,
  ): Promise<AiSearchTestResult> {
    return (await api.post<AiSearchTestResult>('/admin/ai-search/test', form)).data;
  },
  async rebuild(): Promise<AiSearchSettings> {
    return (await api.post<AiSearchSettings>('/admin/ai-search/rebuild')).data;
  },
};
