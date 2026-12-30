/**
 * Minimal WASI preview1 imports for instantiating `hub/src/edgefetch-core.wasm` outside the Worker
 * (budget scripts): one argv entry, an empty environment, wall clock, random bytes and a write sink.
 * Unlisted syscalls return ENOSYS (52).
 */
const utf8Encoder = new TextEncoder();

export function createMinimalWasiImports(getMemory) {
  const baseWasi = {
    args_sizes_get(argcPtr, argvBufSizePtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(argcPtr, 1, true);
      dv.setUint32(argvBufSizePtr, 15, true);
      return 0;
    },
    args_get(argvPtr, argvBufPtr) {
      const buf = getMemory().buffer;
      const dv = new DataView(buf);
      dv.setUint32(argvPtr, argvBufPtr, true);
      const name = utf8Encoder.encode('edgefetch-wasm\0');
      new Uint8Array(buf, argvBufPtr, name.byteLength).set(name);
      return 0;
    },
    environ_sizes_get(countPtr, bufSizePtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(countPtr, 0, true);
      dv.setUint32(bufSizePtr, 0, true);
      return 0;
    },
    environ_get() {
      return 0;
    },
    clock_time_get(_id, _precision, timePtr) {
      const dv = new DataView(getMemory().buffer);
      const ns = BigInt(Math.max(1, Date.now())) * 1_000_000n;
      dv.setBigUint64(timePtr, ns, true);
      return 0;
    },
    fd_write(_fd, iovsPtr, iovsLen, nwrittenPtr) {
      const dv = new DataView(getMemory().buffer);
      let total = 0;
      for (let i = 0; i < iovsLen; i++) {
        total += dv.getUint32(iovsPtr + i * 8 + 4, true);
      }
      dv.setUint32(nwrittenPtr, total, true);
      return 0;
    },
    fd_read(_fd, _iovsPtr, _iovsLen, nreadPtr) {
      const dv = new DataView(getMemory().buffer);
      dv.setUint32(nreadPtr, 0, true);
      return 0;
    },
    fd_close: () => 0,
    fd_fdstat_get(fd, statPtr) {
      if (fd < 0 || fd > 2) return 8;
      const buf = getMemory().buffer;
      new Uint8Array(buf, statPtr, 24).fill(0);
      new DataView(buf).setUint8(statPtr, 2);
      return 0;
    },
    fd_fdstat_set_flags: () => 0,
    fd_prestat_get: () => 8,
    fd_prestat_dir_name: () => 8,
    fd_seek: () => 70,
    path_open: () => 44,
    path_filestat_get: () => 44,
    poll_oneoff(_inPtr, _outPtr, _nsub, neventsPtr) {
      new DataView(getMemory().buffer).setUint32(neventsPtr, 0, true);
      return 0;
    },
    proc_exit(code) {
      throw new Error(`edgefetch-core.wasm exited with code ${code}`);
    },
    random_get(bufPtr, bufLen) {
      const target = new Uint8Array(getMemory().buffer, bufPtr, bufLen);
      let off = 0;
      while (off < bufLen) {
        const chunk = Math.min(65_536, bufLen - off);
        crypto.getRandomValues(target.subarray(off, off + chunk));
        off += chunk;
      }
      return 0;
    },
    sched_yield: () => 0,
  };
  const proxy = new Proxy(baseWasi, {
    get(target, prop) {
      if (typeof prop === 'string' && prop in target) return target[prop];
      return () => 52; // ENOSYS
    },
  });
  return { wasi_snapshot_preview1: proxy };
}
