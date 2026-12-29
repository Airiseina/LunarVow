import { onBeforeUnmount, onMounted } from 'vue'

/** Measure the delay from completion, including the initial page load. */
export function usePolling(refresh: () => Promise<unknown>, delay: number, initial = refresh) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let unmounted = false
  async function poll(run = refresh) {
    await run()
    if (unmounted) return
    timer = setTimeout(poll, delay)
  }
  onMounted(() => poll(initial))
  onBeforeUnmount(() => {
    unmounted = true
    clearTimeout(timer)
  })
}
