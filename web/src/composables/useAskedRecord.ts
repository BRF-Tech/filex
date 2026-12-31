import { ref, watch, type Ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

/**
 * The record an address asks this page to open (`?request=12`, `?rule=3`) -
 * what a notification's click leads to (core lib/notificationTarget
 * ADMIN_PAGES). A new object each time one is asked for, and the query is taken
 * off once read: the same notification clicked again asks again, and a record
 * that was closed does not come back with a reload.
 */
export function useAskedRecord(name: string): Ref<{ id: number } | null> {
  const route = useRoute();
  const router = useRouter();
  const asked = ref<{ id: number } | null>(null);
  watch(
    () => route?.query?.[name],
    (v) => {
      if (v === undefined) return;
      const id = Number(v);
      if (Number.isSafeInteger(id) && id > 0) asked.value = { id };
      const { [name]: _read, ...query } = route.query;
      void router.replace({ query, hash: route.hash });
    },
    { immediate: true },
  );
  return asked;
}
