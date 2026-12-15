/**
 * Installs an in-memory window.localStorage. Node 25+ defines its own global
 * localStorage (undefined without --localstorage-file) that hides jsdom's, so
 * storage-dependent tests install this one explicitly.
 */
export function installMemoryStorage(): Storage {
  const data = new Map<string, string>()
  const storage: Storage = {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: key => (data.has(key) ? (data.get(key) as string) : null),
    key: index => Array.from(data.keys())[index] ?? null,
    removeItem: key => {
      data.delete(key)
    },
    setItem: (key, value) => {
      data.set(key, String(value))
    },
  }
  Object.defineProperty(window, 'localStorage', { value: storage, configurable: true })
  return storage
}
