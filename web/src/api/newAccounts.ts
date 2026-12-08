/**
 * Admin → Settings → New accounts (task #400, GitHub discussion #148): what an
 * account filex opens by itself starts with, and whether people may sign up on
 * the sign-in page.
 *
 * ONE setting for every way an account opens by itself (a sign-up, and a first
 * sign-in through OIDC, LDAP, PAM, Windows or the header proxy); an account an
 * administrator creates or invites is not touched by it, but for its storage
 * quota (GitHub #152): the Add user form fills that in from here, and the
 * server gives it to an account made without one. The server applies it
 * (backend auth.StartNewAccount) and says what it means (`summary`), so the
 * Settings card and the Identity providers page read the same sentence.
 */
import { api } from './client';

/** A level on a storage or a folder of one: the Access section's three. */
export type NewAccountsLevel = 'viewer' | 'editor' | 'owner';

/** One place a new account is given: a storage (empty `path`) or a folder of one. */
export interface NewAccountsAccess {
  storage_id: number;
  /** A folder of the storage, `/` separated; empty is the whole storage. */
  path: string;
  level: NewAccountsLevel;
}

/**
 * A folder of its own for every new account: made under `parent` of the
 * storage, named after the account's uid (never its username or address),
 * given to it as Owner (Viewer on a viewer account). The explorer shows it to
 * the person as "My folder".
 */
export interface NewAccountsFolder {
  storage_id: number;
  /** The folder the own folders are made in, `/` separated; empty is the storage's root. */
  parent: string;
}

/**
 * A role's own storage quota: an account that starts with `role` gets
 * `quota_bytes` (0 unlimited) instead of the one for every new account.
 */
export interface NewAccountsRoleQuota {
  /** 'admin', 'user', 'viewer' or `custom:<id>`. */
  role: string;
  quota_bytes: number;
}

/** Sign-up on the sign-in page. */
export interface NewAccountsRegistration {
  /** People may create an account on the sign-in page (off unless switched on). */
  enabled: boolean;
  /** A sign-up waits for an administrator before it may sign in (on by default). */
  approval: boolean;
  /** A sign-up confirms its email address first (on by default; needs working mail). */
  verify_email: boolean;
}

/**
 * What a new account starts with, as the server reads the setting: the role,
 * the groups and the access, by name. `warn` is the server's: nothing is
 * chosen while there are storages with per-item access control on, so a new
 * account sees no storage at all.
 */
export interface NewAccountsSummary {
  role: { kind: 'builtin'; value: 'user' | 'viewer' } | { kind: 'custom'; id: number; name: string };
  groups: { id: number; name: string }[];
  access: { storage_id: number; storage_name: string; path: string; level: NewAccountsLevel }[];
  /** The own folder, when it is on and its storage is still there. */
  folder: { storage_id: number; storage_name: string; parent: string } | null;
  /** The storage quota it starts with (0 unlimited), and the roles with their own. */
  quota: {
    bytes: number;
    roles: {
      role: { kind: 'builtin'; value: 'admin' | 'user' | 'viewer' } | { kind: 'custom'; id: number; name: string };
      bytes: number;
    }[];
  };
  /** Storages with per-item access control on. */
  rbac_storages: number;
  warn: boolean;
}

/** What the card writes. */
export interface NewAccountsInput {
  registration: NewAccountsRegistration;
  /** '' is the built-in Standard user, 'viewer' the Viewer, `custom:<id>` a custom role. */
  role: string;
  groups: number[];
  access: NewAccountsAccess[];
  /** The own folder; null is off. */
  folder: NewAccountsFolder | null;
  /** The storage quota every new account starts with, in bytes; 0 is unlimited. */
  quota_bytes: number;
  /** The roles with a quota of their own; theirs wins. */
  role_quotas: NewAccountsRoleQuota[];
}

/** What the card reads: the setting, the facts it depends on, and what it means. */
export interface NewAccountsSettings extends NewAccountsInput {
  /** Mail is set up and its test went through: a confirmation mail can be sent. */
  mail_ready: boolean;
  /** Password sign-in is on: a sign-up has somewhere to sign in afterwards. */
  password_login: boolean;
  /**
   * A multi-tenant install: sign-up is never offered there (a stranger's
   * account would land in a tenant whose administrator never chose it). The
   * starting access still applies to every provider.
   */
  multi_tenant: boolean;
  summary: NewAccountsSummary;
}

export type NewAccountsField = 'role' | 'groups' | 'access' | 'folder' | 'quota' | 'role_quotas';
const FIELDS: readonly string[] = ['role', 'groups', 'access', 'folder', 'quota', 'role_quotas'];

/** The server's refusal of a save, about one field (and one access or role row). */
export interface NewAccountsRefusal {
  field: NewAccountsField;
  index?: number;
  code: string;
  message: string;
}

function asRefusal(err: unknown): NewAccountsRefusal | null {
  const res = (err as { response?: { status?: number; data?: Record<string, unknown> } })?.response;
  if (!res || res.status !== 400) return null;
  const d = res.data ?? {};
  const field = d.field;
  if (typeof field !== 'string' || !FIELDS.includes(field)) return null;
  return {
    field: field as NewAccountsField,
    index: typeof d.index === 'number' ? d.index : undefined,
    code: typeof d.code === 'string' ? d.code : '',
    message: typeof d.message === 'string' && d.message.trim() ? d.message.trim() : String(d.error ?? ''),
  };
}

function normalize(d: Partial<NewAccountsSettings>): NewAccountsSettings {
  return {
    registration: {
      enabled: d.registration?.enabled === true,
      approval: d.registration?.approval !== false,
      verify_email: d.registration?.verify_email !== false,
    },
    mail_ready: d.mail_ready === true,
    password_login: d.password_login !== false,
    multi_tenant: d.multi_tenant === true,
    role: typeof d.role === 'string' ? d.role : '',
    groups: Array.isArray(d.groups) ? d.groups : [],
    access: Array.isArray(d.access) ? d.access : [],
    folder: d.folder && typeof d.folder.storage_id === 'number' ? { storage_id: d.folder.storage_id, parent: d.folder.parent ?? '' } : null,
    quota_bytes: typeof d.quota_bytes === 'number' && d.quota_bytes > 0 ? d.quota_bytes : 0,
    role_quotas: Array.isArray(d.role_quotas) ? d.role_quotas.map((q) => ({ role: q.role, quota_bytes: q.quota_bytes > 0 ? q.quota_bytes : 0 })) : [],
    summary: d.summary
      ? { ...d.summary, folder: d.summary.folder ?? null, quota: { bytes: d.summary.quota?.bytes ?? 0, roles: d.summary.quota?.roles ?? [] } }
      : { role: { kind: 'builtin', value: 'user' }, groups: [], access: [], folder: null, quota: { bytes: 0, roles: [] }, rbac_storages: 0, warn: false },
  };
}

export const NewAccountsApi = {
  async get(): Promise<NewAccountsSettings> {
    const { data } = await api.get<Partial<NewAccountsSettings>>('/admin/new-accounts');
    return normalize(data ?? {});
  },

  async put(input: NewAccountsInput): Promise<NewAccountsSettings> {
    const { data } = await api.put<Partial<NewAccountsSettings>>('/admin/new-accounts', input);
    return normalize(data ?? {});
  },

  /** The refusal of a save the card can put under a field, or null. */
  refusalOf: asRefusal,
};
