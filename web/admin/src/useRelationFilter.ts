import { computed, ref, type Ref } from 'vue'

export function useRelationFilter(rows: Ref<any[]>, refresh: () => Promise<void>) {
  const target = ref('')
  const exact = ref('')
  // The API prioritizes a matching ID but still returns up to 49 unrelated rows.
  const filtered = computed(() => rows.value.filter(row =>
    exact.value ? row.ID === exact.value : row.ID.includes(target.value)))
  const suffix = computed(() => exact.value ? '?id=' + encodeURIComponent(exact.value) : '')
  async function lookup(id: string) {
    exact.value = id.trim()
    target.value = exact.value
    rows.value = []
    await refresh()
  }
  return { target, exact, filtered, suffix, lookup }
}
