import { computed, reactive, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import axios from 'axios';
import { captchaAnswerOf, foreignText, type CaptchaReply, type CaptchaStore } from '@brftech/filex-core';

import { AuthApi } from '@/api/auth';
import type { RegisterStatus } from '@/api/types';

/**
 * The sign-up on the sign-in page (task #400, GitHub discussion #148): the
 * form's state, the request, and what the page says afterwards. The page
 * (views/Login.vue at `/register`) only draws it.
 *
 * Nothing here decides anything. Whether sign-up is open, whether the address
 * must be confirmed and whether an administrator approves the account are
 * the server's (Admin → Settings → New accounts); its answer says which way
 * it went (`verify_email`, `pending_approval`, `active`), and a refusal
 * carries its own sentence (`message`) in the language of the form, which
 * travels with the request (`locale`, and Accept-Language as for a sign-in) so
 * the confirmation mail is written in it too.
 *
 * The confirmation mail links to `<base>/drive/register#verify=<token>`: the
 * token rides in the fragment, which no server log and no Referer ever sees,
 * and leaves the address bar before it is sent (`readVerifyFragment`).
 *
 * ⚠ The link alone does not open the account: the page asks for the password
 * chosen at the sign-up (`confirm`), because anybody can sign up with somebody
 * else's address, and that person opening the mail must not vouch for it.
 */

/** Where the page stands. */
export type RegisterPhase = 'form' | 'done' | 'confirm' | 'verified' | 'invalid' | 'closed';

/** The panel shown instead of the form once something happened. */
export interface RegisterResult {
  id: string;
  title: string;
  body: string;
  /** Offer "Sign in": the account may sign in now. */
  signIn: boolean;
  /** Offer the form again: the link did not work. */
  again: boolean;
}

/** The confirmation token in a `#verify=<token>` fragment, or null. */
export function readVerifyFragment(hash: string | null | undefined): string | null {
  const m = /^#verify=([^&]+)/.exec(hash ?? '');
  if (!m) return null;
  try {
    const token = decodeURIComponent(m[1]).trim();
    return token || null;
  } catch {
    return null;
  }
}

interface Refused {
  status: number;
  data: Record<string, unknown>;
}

function refusedOf(err: unknown): Refused | null {
  if (!axios.isAxiosError(err) || !err.response) return null;
  return { status: err.response.status, data: (err.response.data ?? {}) as Record<string, unknown> };
}

const textOf = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() ? v.trim() : undefined);

export function useRegistration(opts: { captcha: CaptchaStore }) {
  const { t, locale } = useI18n();
  /** A sentence the server wrote, isolated for the reader's direction. */
  const said = (text: string): string => foreignText(String(locale.value), text);

  const email = ref('');
  const name = ref('');
  const password = ref('');
  const phase = ref<RegisterPhase>('form');
  const status = ref<RegisterStatus | null>(null);
  /** The address the answer named (the server's spelling of it). */
  const sentTo = ref('');
  const busy = ref(false);
  /** The form's sentence: a refusal not about one field. */
  const error = ref<string | null>(null);
  /** A refusal about one field, under it. */
  const fieldError = reactive<{ email: string | null; password: string | null }>({ email: null, password: null });
  /** The last refusal, for the bot check (core useCaptcha). */
  const captchaReply = ref<CaptchaReply | null>(null);
  /** The confirmation mail's token, while the page asks for the password. */
  let linkToken = '';

  function clearErrors() {
    error.value = null;
    fieldError.email = null;
    fieldError.password = null;
  }

  /** Back to an empty form (after a link that did not work). */
  function reset() {
    clearErrors();
    phase.value = 'form';
    status.value = null;
  }

  function refused(err: unknown) {
    const r = refusedOf(err);
    if (!r) {
      error.value = t('login.register.errGeneric');
      return;
    }
    // The bot check said no: its own sentence stands under the widget.
    if (captchaAnswerOf(captchaReply.value) !== null) return;
    if (r.status === 403 && r.data.reason === 'registration_closed') {
      phase.value = 'closed';
      return;
    }
    const message = textOf(r.data.message);
    const field = r.data.field;
    if ((field === 'email' || field === 'password') && message) {
      fieldError[field] = said(message);
      return;
    }
    error.value = message ? said(message) : t('login.register.errGeneric');
  }

  async function submit() {
    if (busy.value) return;
    clearErrors();
    const payload = {
      email: email.value.trim(),
      password: password.value,
      display_name: name.value.trim() || undefined,
      locale: String(locale.value) || undefined,
    };
    busy.value = true;
    captchaReply.value = null;
    try {
      const res = await opts.captcha.protect(
        (f) => AuthApi.register({ ...payload, ...f }, String(locale.value)),
        (out) => {
          if (out.ok) return null;
          const r = refusedOf(out.error);
          captchaReply.value = r ? { status: r.status, body: r.data } : null;
          return captchaReply.value;
        },
      );
      status.value = res.status;
      sentTo.value = res.email || payload.email;
      password.value = '';
      phase.value = 'done';
    } catch (e: unknown) {
      refused(e);
    } finally {
      busy.value = false;
    }
  }

  /** The link in the confirmation mail was opened: ask for the password. */
  function openLink(token: string) {
    clearErrors();
    linkToken = token;
    password.value = '';
    phase.value = 'confirm';
  }

  /** The link and the password of the sign-up. */
  async function verify() {
    if (busy.value) return;
    clearErrors();
    captchaReply.value = null;
    busy.value = true;
    try {
      const res = await AuthApi.verifyRegistration(linkToken, password.value, String(locale.value));
      linkToken = '';
      password.value = '';
      status.value = res.status;
      phase.value = 'verified';
    } catch (e: unknown) {
      // A link that is wrong, spent or too old is one answer. Anything else (a
      // wrong password, too many tries, the server unreachable) is said on the
      // form, and the same link can be tried again.
      const r = refusedOf(e);
      if (r?.status === 400 && r.data.reason === 'verify_invalid') phase.value = 'invalid';
      else refused(e);
    } finally {
      busy.value = false;
    }
  }

  const result = computed<RegisterResult | null>(() => {
    const s = status.value;
    if (phase.value === 'done' && s) {
      return {
        id: s,
        title: t(`login.register.done.${s}.title`),
        body: t(`login.register.done.${s}.body`, { email: sentTo.value }),
        signIn: s === 'active',
        again: false,
      };
    }
    if (phase.value === 'verified' && s && s !== 'verify_email') {
      return {
        id: `verified-${s}`,
        title: t('login.register.verified.title'),
        body: t(`login.register.done.${s}.body`),
        signIn: s === 'active',
        again: false,
      };
    }
    if (phase.value === 'invalid') {
      return {
        id: 'invalid',
        title: t('login.register.verified.invalidTitle'),
        body: t('login.register.verified.invalidBody'),
        signIn: false,
        again: true,
      };
    }
    return null;
  });

  return { email, name, password, phase, status, sentTo, busy, error, fieldError, result, submit, openLink, verify, reset };
}
