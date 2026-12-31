<script setup lang="ts">
/**
 * "filex was updated": this page is older than the server (core
 * lib/serverBuild). Drawn by InstallPrompt on the app's pages, and by App on a
 * public link once a part of that page could not be loaded.
 *
 * ⚠ A full-width bottom band, not a corner chip like the install offer: an
 * offer may be ignored for good, this is about the page in front of the person
 * and is gone the moment they reload. It blocks nothing, it can be closed, and it never reloads
 * by itself: `location.reload()` passes the page's own "leave without saving?"
 * question like any reload.
 */
import { brandName } from '@/lib/brand';

defineEmits<{ (e: 'dismiss'): void }>();

function reload(): void {
  window.location.reload();
}
</script>

<template>
  <div class="update-notice" role="status" data-testid="pwa-update-banner">
    <div class="update-notice__card">
      <span class="update-notice__text">{{ $t('install.updated', { name: brandName() }) }}</span>
      <button type="button" class="update-notice__btn" data-testid="pwa-update-reload" @click="reload">
        {{ $t('install.reload') }}
      </button>
      <button
        type="button"
        class="update-notice__close"
        :aria-label="$t('common.close')"
        data-testid="pwa-update-dismiss"
        @click="$emit('dismiss')"
      >
        <span aria-hidden="true">&times;</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.update-notice {
  position: fixed;
  z-index: 50;
  inset-inline: 0;
  bottom: 0;
  display: flex;
  justify-content: center;
  padding: 0 16px max(16px, env(safe-area-inset-bottom));
  pointer-events: none;
}
.update-notice__card {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
  max-width: 28rem;
  padding: 12px;
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius-lg);
  background: var(--fe-bg);
  box-shadow: var(--fe-shadow);
  font-family: var(--fe-font);
  pointer-events: auto;
}
.update-notice__text {
  flex: 1;
  font-size: var(--fe-text-md);
  color: var(--fe-text);
}
.update-notice__btn {
  flex: none;
  height: var(--fe-h-sm);
  padding: 0 14px;
  border: 1px solid var(--fe-primary);
  border-radius: var(--fe-radius);
  background: var(--fe-primary);
  font-family: inherit;
  font-size: var(--fe-text-md);
  font-weight: 500;
  color: var(--fe-text-on-primary);
  cursor: pointer;
}
.update-notice__btn:hover {
  background: var(--fe-primary-hover);
  border-color: var(--fe-primary-hover);
}
.update-notice__close {
  flex: none;
  width: var(--fe-h-sm);
  height: var(--fe-h-sm);
  margin-inline-start: -6px;
  padding: 0;
  border: 0;
  border-radius: var(--fe-radius-sm);
  background: none;
  font-size: 18px;
  line-height: 1;
  color: var(--fe-text-muted);
  cursor: pointer;
}
.update-notice__close:hover {
  background: var(--fe-bg-hover);
  color: var(--fe-text);
}
</style>
