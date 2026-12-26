// Types for fake-embed.mjs (the AI search's fake model server).

export interface FakeEmbed {
  /** The base URL to set on the AI search (OpenAI provider), ending in /v1. */
  url: string;
  /** Every request it was sent, in order. */
  requests: Array<{ path: string; body: string }>;
  close(): Promise<void>;
}

export function startFakeEmbed(opts: { tags: string[] }): Promise<FakeEmbed>;
