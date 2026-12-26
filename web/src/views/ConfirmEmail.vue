<script setup lang="ts">
/**
 * The link mailed to an address an account asks for, or to one an account has
 * and nobody confirmed (docs/SSO.md, "Changing an email address").
 *
 * ⚠⚠ Opening the link changes nothing. The address was typed by whoever asked,
 * so the mail may be in front of somebody else, and that person must not hand
 * their address to a stranger's account by opening it. The page therefore says
 * WHICH account is signed in here and waits for a click; the server accepts the
 * link only in a session of the account that asked. Nobody signed in: the page
 * says to sign in to that account, and signs nobody in itself.
 */
import { computed, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import axios from 'axios';
import { LogIn, ShieldCheck } from 'lucide-vue-next';

import { AuthApi } from '@/api/auth';
import { extractError } from '@/api/client';
import { dropConfirmToken, keepConfirmToken, keptConfirmToken, readConfirmFragment } from '@/lib/confirmEmailLink';
import { signOut } from '@/lib/signOut';
import { useAuthStore } from '@/stores/auth';
import Button from '@/components/ui/Button.vue';

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const auth = useAuthStore();

const token = ref<string | null>(keptConfirmToken());
const busy = ref(false);
const error = ref<string | null>(null);
/** The link belongs to another account than the one signed in. */
const otherAccount = ref(false);
/** The link is spent, replaced or too old. */
const dead = ref(false);
/** The address the account has now. */
const confirmed = ref<string | null>(null);

// ⚠ Watched, not read once: a second link opened in a tab already on this page
// changes the fragment without loading it again.
watch(
  () => route.hash,
  (hash) => {
    const found = readConfirmFragment(hash);
    if (!found) return;
    token.value = found;
    keepConfirmToken(found);
    error.value = null;
    otherAccount.value = false;
    dead.value = false;
    confirmed.value = null;
    void router.replace({ name: 'confirm-email' });
  },
  { immediate: true },
);

type State = 'done' | 'dead' | 'sign-in' | 'ask';
const state = computed<State>(() => {
  if (confirmed.value !== null) return 'done';
  if (dead.value || !token.value) return 'dead';
  return auth.isAuthenticated ? 'ask' : 'sign-in';
});

const signInTo = { name: 'login', query: { redirect: '/confirm-email' } };
const me = computed(() => auth.user?.email || auth.user?.username || '');

async function confirm() {
  if (!token.value || busy.value) return;
  busy.value = true;
  error.value = null;
  try {
    const { email } = await AuthApi.confirmEmail(token.value);
    dropConfirmToken();
    token.value = null;
    confirmed.value = email;
    await auth.fetchMe();
  } catch (e: unknown) {
    const refused = axios.isAxiosError(e) ? (e.response?.data as { reason?: string; error?: string } | undefined) : undefined;
    if (refused?.reason === 'verify_invalid') {
      dropConfirmToken();
      dead.value = true;
      return;
    }
    if (refused?.reason === 'other_account') otherAccount.value = true;
    error.value = extractError(e, t('errors.generic'));
  } finally {
    busy.value = false;
  }
}

/** Another account is signed in here: out of it, and back with the link. */
async function switchAccount() {
  await signOut(auth, {
    options: router.options as { history: { base: string } },
    push: () => router.push(signInTo),
  });
}
</script>

<template>
  <main class="flex min-h-screen items-center justify-center p-4">
    <div class="card card-body w-full max-w-md space-y-4" :data-testid="`confirm-email-${state}`">
      <template v-if="state === 'done'">
        <h1 class="text-lg font-semibold">{{ t('confirmEmail.doneTitle') }}</h1>
        <p class="text-sm" role="status">{{ t('confirmEmail.doneBody', { email: confirmed }) }}</p>
        <div class="flex justify-end">
          <Button data-testid="confirm-email-continue" @click="router.push('/')">{{ t('confirmEmail.continue') }}</Button>
        </div>
      </template>

      <template v-else-if="state === 'dead'">
        <h1 class="text-lg font-semibold">{{ t('confirmEmail.deadTitle') }}</h1>
        <p class="text-sm">{{ t('confirmEmail.deadBody') }}</p>
        <div class="flex justify-end">
          <Button variant="outline" @click="router.push('/')">{{ t('confirmEmail.continue') }}</Button>
        </div>
      </template>

      <template v-else-if="state === 'sign-in'">
        <h1 class="text-lg font-semibold">{{ t('confirmEmail.title') }}</h1>
        <p class="text-sm">{{ t('confirmEmail.signInBody') }}</p>
        <p class="text-sm text-zinc-600 dark:text-zinc-300">{{ t('confirmEmail.notYou') }}</p>
        <div class="flex justify-end">
          <Button data-testid="confirm-email-to-sign-in" @click="router.push(signInTo)">
            <LogIn class="h-4 w-4" />
            {{ t('confirmEmail.signIn') }}
          </Button>
        </div>
      </template>

      <template v-else>
        <h1 class="text-lg font-semibold">{{ t('confirmEmail.title') }}</h1>
        <p class="text-sm" data-testid="confirm-email-who">{{ t('confirmEmail.askBody', { account: me }) }}</p>
        <p class="text-sm text-zinc-600 dark:text-zinc-300">{{ t('confirmEmail.notYou') }}</p>
        <p v-if="error" class="text-sm text-rose-700 dark:text-rose-300" role="alert" data-testid="confirm-email-error">{{ error }}</p>
        <div class="flex flex-wrap justify-end gap-2">
          <Button v-if="otherAccount" variant="outline" data-testid="confirm-email-switch" @click="switchAccount">
            {{ t('confirmEmail.otherAccount') }}
          </Button>
          <Button :loading="busy" :disabled="otherAccount" data-testid="confirm-email-confirm" @click="confirm">
            <ShieldCheck class="h-4 w-4" />
            {{ t('confirmEmail.confirm') }}
          </Button>
        </div>
      </template>
    </div>
  </main>
</template>
