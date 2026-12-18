/** Keeps the entries used last, up to a number of them and a total size. */
export class SizeCappedCache<V> {
  private readonly entries = new Map<string, { value: V; size: number }>();
  private readonly maxEntries: number;
  private readonly maxSize: number;
  private size = 0;

  constructor(maxEntries: number, maxSize = Infinity) {
    this.maxEntries = maxEntries;
    this.maxSize = maxSize;
  }

  get(key: string): V | undefined {
    const entry = this.entries.get(key);
    if (!entry) return undefined;
    this.entries.delete(key);
    this.entries.set(key, entry);
    return entry.value;
  }

  set(key: string, value: V, size = 0): void {
    this.delete(key);
    if (size > this.maxSize) return;
    this.entries.set(key, { value, size });
    this.size += size;
    for (const oldest of this.entries.keys()) {
      if (this.entries.size <= this.maxEntries && this.size <= this.maxSize) break;
      this.delete(oldest);
    }
  }

  delete(key: string): void {
    this.size -= this.entries.get(key)?.size ?? 0;
    this.entries.delete(key);
  }

  clear(): void {
    this.entries.clear();
    this.size = 0;
  }
}
