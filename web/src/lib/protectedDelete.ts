/**
 * The server's refusal of deleting something for good while the protection
 * period still holds it (409, `code: PROTECTED`; backend handlers/protected.go).
 * `canOverride`: this administrator may delete it all the same, with a reason
 * that goes to the audit log.
 */
export interface ProtectedRefusal {
  message: string;
  canOverride: boolean;
}

export function protectedRefusal(err: unknown): ProtectedRefusal | null {
  const res = (err as { response?: { status?: number; data?: Record<string, unknown> } } | undefined)?.response;
  if (res?.status !== 409 || res.data?.code !== 'PROTECTED') return null;
  return { message: String(res.data.message ?? ''), canOverride: res.data.can_override === true };
}
