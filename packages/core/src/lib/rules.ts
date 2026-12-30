/**
 * Rules - what a person wants done with files by itself: the wire shapes of
 * `/api/files/rules` and of the administrator's `/api/admin/rules` (backend
 * handlers/rules.go, rules_admin.go), and one client over whatever transport
 * the surface has (lib/imports ImportsCall).
 *
 * ⚠ Nothing here decides whether a rule may run: the server's `status` says
 * where one stands, and the reasons are its sentences.
 */
import type { ManagerResponse } from '../composables/useFileApi';
import { listingAddress } from './internalPaths';
import type { ImportsCall } from './imports';
import type { TagKind } from './tags';

export type RuleTriggerType = 'arrive' | 'schedule';
export type RuleEvery = 'hour' | 'day' | 'week';
export type RuleActionType = 'tag' | 'notify' | 'copy' | 'move' | 'trash';
export type RuleStatus = 'on' | 'off' | 'paused' | 'awaiting_approval' | 'rejected';

export interface RuleTrigger {
  type: RuleTriggerType;
  /** `storage://folder`; from the server `''` when it is gone. */
  folder: string;
  subfolders?: boolean;
  every?: RuleEvery;
  /** HH:MM; an hourly one uses the minutes. */
  at?: string;
  /** 1 = Monday to 7 = Sunday. */
  weekday?: number;
  time_zone?: string;
}

export interface RuleConditions {
  name?: string;
  extensions?: string[];
  min_size?: number;
  max_size?: number;
  older_than_days?: number;
}

export interface RuleAction {
  type: RuleActionType;
  tags?: { name: string; kind: TagKind }[];
  folder?: string;
}

/** A rule as it is written. */
export interface RuleInput {
  name: string;
  enabled?: boolean;
  revision?: number;
  trigger: RuleTrigger;
  conditions: RuleConditions;
  actions: RuleAction[];
}

/** A rule as the server answers it, to its owner and to an administrator. */
export interface Rule extends RuleInput {
  id: number;
  enabled: boolean;
  revision: number;
  status: RuleStatus;
  /** Why filex or an administrator stopped it. */
  paused: { code: string; message: string; at: string } | null;
  /** It puts files in the trash, so it needs an administrator's yes. */
  deletes: boolean;
  approval: {
    state: 'pending' | 'approved' | 'rejected';
    asked_at?: string;
    decided_by?: string;
    decided_at?: string;
    note?: string;
  } | null;
  runs: number;
  files: number;
  failed: number;
  last_run: { at: string; state?: string; code?: string; message?: string } | null;
  next_run: string | null;
  created_at: string;
  /** The administrator's list only. */
  owner?: { id: number; name: string; tenant?: string };
  decidable?: boolean;
}

/** One file a rule dealt with. */
export interface RuleRun {
  id: number;
  path: string;
  state: 'waiting' | 'running' | 'done' | 'failed' | 'skipped';
  code?: string;
  message?: string;
  dest?: string;
  at: string;
  ended_at?: string;
}

export interface RuleMatch {
  path: string;
  size: number;
  modified: string;
  actions: { type: RuleActionType; dest?: string }[];
}

export interface RulePreview {
  matches: RuleMatch[];
  /** Every file it fits, `matches` being the first of them. */
  total: number;
  /** Their sizes together, bytes. */
  size: number;
  /** There are more than `matches` lists. */
  capped: boolean;
  /** Administrator: how many of them they may not see, counted and not named. */
  hidden?: number;
}

export interface RulesList {
  rules: Rule[];
  /** Rules run on this server (the administrator's switch). */
  allowed: boolean;
  /** Administrator: how many wait for this administrator's answer. */
  waiting: number;
  limits: { rules: number; actions: number; tags: number; per_hour: number };
}

export interface RulesClient {
  /** The administrator's: every rule, none of which can be changed there. */
  admin: boolean;
  list(): Promise<RulesList>;
  runs(id: number, before?: number): Promise<{ runs: RuleRun[]; next: number }>;
  remove(id: number): Promise<void>;
  /** Switch it off; an administrator's holds until an administrator ends it. */
  pause(id: number): Promise<void>;
  /** Switch it on (the owner), or end an administrator's stop. */
  resume(id: number): Promise<void>;
  preview(rule: RuleInput): Promise<RulePreview>;
  /** Administrator: the files a rule that waits for them fits now. */
  affected(id: number): Promise<RulePreview>;
  save(rule: RuleInput, id?: number): Promise<Rule>;
  run(id: number): Promise<void>;
  decide(rule: Rule, approve: boolean, note: string): Promise<void>;
  /** A folder of filex, for the folder picker. */
  index(path: string): Promise<ManagerResponse>;
}

const LIMITS: RulesList['limits'] = { rules: 50, actions: 3, tags: 20, per_hour: 500 };

/** The client of a person's rules; with `admin`, of everybody's, whose `call`
 *  has its paths under `/api/admin`. */
export function rulesClient(call: ImportsCall, admin = false): RulesClient {
  const at = (id: number, what = '') => `/rules/${id}${what}`;
  const post = async (id: number, what: string, body?: unknown) => void (await call<unknown>('POST', at(id, what), body));
  return {
    admin,
    list: async () => {
      const r = await call<Partial<RulesList> & { enabled?: boolean }>('GET', '/rules');
      return { rules: r.rules ?? [], allowed: (admin ? r.enabled : r.allowed) !== false, waiting: r.waiting ?? 0, limits: { ...LIMITS, ...r.limits } };
    },
    runs: (id, before = 0) => call('GET', at(id, `/runs?before=${before}`)),
    remove: async (id) => void (await call<unknown>('DELETE', at(id))),
    pause: (id) => post(id, '/pause'),
    resume: (id) => post(id, admin ? '/resume' : '/enable'),
    preview: (rule) => call<RulePreview>('POST', '/rules/preview', rule),
    affected: (id) => call<RulePreview>('GET', at(id, '/preview')),
    save: async (rule, id) =>
      (await (id ? call<{ rule: Rule }>('PUT', at(id), rule) : call<{ rule: Rule }>('POST', '/rules', rule))).rule,
    run: (id) => post(id, '/run'),
    decide: (rule, approve, note) =>
      post(rule.id, approve ? '/approve' : '/reject', { revision: rule.revision, ...(note ? { note } : {}) }),
    index: (path) => call<ManagerResponse>('GET', `/manager?action=index&path=${encodeURIComponent(listingAddress(path))}`),
  };
}

/** `storage://folder/` as a person reads it. */
export function ruleFolder(wire: string | undefined): string {
  return (wire ?? '').replace('://', '/').replace(/\/+$/, '');
}

/** A file as the lists of a rule name it: from the rule's own folder on, which
 *  is said above them; its whole address when it is somewhere else. */
export function ruleFile(wire: string, folder: string | undefined): string {
  const lead = !folder || folder.endsWith('://') ? (folder ?? '') : `${folder.replace(/\/+$/, '')}/`;
  return lead && wire.startsWith(lead) && wire.length > lead.length ? wire.slice(lead.length) : ruleFolder(wire);
}

/** Where a file went, as a narrow column says it: the folder it is in, or the
 *  storage at the top of one. The whole address is the cell's hover text. */
export function rulePlace(wire: string | undefined): string {
  return ruleFolder(wire).split('/').slice(0, -1).pop() ?? '';
}

/** A comma or space separated list, as its parts. */
export function listOf(text: string, split = /,/): string[] {
  return [...new Set(text.split(split).map((x) => x.trim()).filter(Boolean))];
}

/** The day's name, 1 = Monday, in the language of `tag`. */
export function weekdayName(day: number, tag: string): string {
  // 2024-01-01 was a Monday.
  return new Intl.DateTimeFormat(tag, { weekday: 'long', timeZone: 'UTC' }).format(new Date(Date.UTC(2024, 0, day)));
}
