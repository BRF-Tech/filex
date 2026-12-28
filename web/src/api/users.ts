import { api } from './client';
import type { PaginatedResponse, User, UserRole } from './types';

export interface UserCreateRequest {
  email: string;
  display_name: string;
  password?: string;
  role: UserRole;
  /** The login name (SFTP, FTP…); empty: derived from the address. */
  username?: string;
  /** Make a first password and e-mail it; `password` is then ignored. */
  send_invite?: boolean;
  /** Make it although an LDAP directory owns the address. */
  allow_directory_email?: boolean;
  /**
   * Its storage quota in bytes, 0 unlimited. Left out: the quota Settings →
   * New accounts gives its role (GitHub #152), which is what the form fills in
   * (startingQuota).
   */
  quota_bytes?: number;
  /**
   * The tenant it belongs to (docs/MULTI-TENANCY.md). The platform operator
   * names one; left out, the server puts it in the caller's own tenant - a
   * tenant's administrator never names another (403).
   */
  provider_id?: number;
}

/** A new account and — invited — whether the letter went out, or its first
 *  password, shown once, when no mail could be sent. */
export type CreatedUser = User & { invite?: { emailed: boolean; temp_password?: string } };

export interface UserUpdateRequest {
  display_name?: string;
  role?: UserRole;
  password?: string;
  locale?: string;
  timezone?: string;
  /** Switch the account on or off; on approves one waiting for approval. */
  enabled?: boolean;
  /** Remove the account's SSO bind: its next SSO sign-in is matched by its
   *  email address again (docs/SSO.md). */
  sso_unlink?: boolean;
  /** Confirm that the address the person wrote is theirs: the address itself,
   *  so one changed meanwhile is refused (409 `email_changed`). */
  confirm_email?: string;
  /** Turn down the address the person asked to change to (`email_change`). */
  decline_email?: boolean;
  /**
   * Move the account to another tenant - the platform operator's alone (403
   * for anybody else). The server takes it out of the groups of the tenant it
   * leaves and removes its SSO bind (handlers/users.go Update,
   * db SetUserProvider).
   */
  provider_id?: number;
}

export interface UserListParams {
  q?: string;
  role?: UserRole;
  page?: number;
  page_size?: number;
}

/** What opens an account without a sign-in. */
export interface StandingAccess {
  keys: number;
  ssh_keys: number;
  s3_keys: number;
  nfs_exports: number;
}

export const UsersApi = {
  async list(params: UserListParams = {}): Promise<PaginatedResponse<User>> {
    // Backend handler currently returns a flat User[] array (other
    // internal callers depend on that shape). Normalize to the
    // paginated envelope the admin UI expects so views can render
    // without checking both shapes inline.
    const { data } = await api.get<PaginatedResponse<User> | User[]>('/admin/users', { params });
    if (Array.isArray(data)) {
      return {
        items: data,
        total: data.length,
        page: 1,
        page_size: data.length || 1,
      };
    }
    return {
      items: data.items ?? [],
      total: data.total ?? 0,
      page: data.page ?? 1,
      page_size: data.page_size ?? 0,
    };
  },

  // What the Add user form fills in from an address (#211, audit B4): the
  // username the server's identity rule gives - the one a first SSO sign-in
  // gets too - and a display name. Both empty until the address has its @.
  async suggest(email: string): Promise<{ username: string; name: string }> {
    const { data } = await api.get<{ username?: string; name?: string }>('/admin/users/suggest', { params: { email } });
    return { username: data?.username ?? '', name: data?.name ?? '' };
  },

  // The storage quota the Add user form fills in for the role picked
  // (GitHub #152): Settings → New accounts' value for that role, else the one
  // for every new account. 0 is unlimited. `role` is 'admin', 'user',
  // 'viewer' or `custom:<id>`.
  async startingQuota(role: string): Promise<number> {
    const { data } = await api.get<{ quota_bytes?: number }>('/admin/users/starting-quota', { params: { role } });
    const q = data?.quota_bytes;
    return typeof q === 'number' && q > 0 ? q : 0;
  },

  async get(id: number): Promise<User> {
    const { data } = await api.get<User>(`/admin/users/${id}`);
    return data;
  },

  async create(payload: UserCreateRequest): Promise<CreatedUser> {
    const { data } = await api.post<CreatedUser>('/admin/users', payload);
    return data;
  },

  // The server answers {ok: true}: the account is read again with get()
  // (stores/users.ts update).
  async update(id: number, payload: UserUpdateRequest): Promise<{ ok: boolean }> {
    const { data } = await api.patch<{ ok: boolean }>(`/admin/users/${id}`, payload);
    return data;
  },

  async remove(id: number): Promise<void> {
    await api.delete(`/admin/users/${id}`);
  },

  // ⚠ The server answers `new_password` (handlers/users_admin.go). Reading
  // `password` here dropped the one-time value on the floor: the account was
  // reset and signed out, and nobody ever saw what it was reset to (issue #25).
  /** `endAllAccess`: their API keys, connected apps, SSH keys, S3 keys and NFS
   *  exports end too. */
  async resetPassword(id: number, endAllAccess = false): Promise<{ new_password: string }> {
    const { data } = await api.post<{ new_password: string }>(`/admin/users/${id}/reset-password`, {
      end_all_access: endAllAccess,
    });
    return data;
  },
  /** Somebody else's two-factor off; `password` is the caller's own. */
  async resetTwoFactor(id: number, password: string, endAllAccess = false): Promise<void> {
    await api.post(`/admin/users/${id}/reset-2fa`, { current_password: password, end_all_access: endAllAccess });
  },
  /** What a reset leaves open unless it is asked to end it. */
  async standingAccess(id: number): Promise<StandingAccess> {
    const { data } = await api.get<StandingAccess>(`/admin/users/${id}/standing-access`);
    return data;
  },
};
