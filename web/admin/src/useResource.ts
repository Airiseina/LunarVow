import { reactive, ref } from 'vue'

/** A panel owns its loading state, retry and last successful update time. */
export function useResource<T>(fetchData: () => Promise<T>) {
  const data = ref<T>()
  const loading = ref(false)
  const error = ref('')
  const updated = ref('')
  let sequence = 0

  async function load() {
    const request = ++sequence
    loading.value = true
    error.value = ''
    try {
      const result = await fetchData()
      if (request !== sequence) return
      data.value = result
      updated.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    } catch (e: any) {
      if (request === sequence) error.value = e.message
    } finally {
      if (request === sequence) loading.value = false
    }
  }
  return reactive({ data, loading, error, updated, load })
}
