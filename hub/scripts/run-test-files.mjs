// Runs node:test files one process per file, at most `concurrency` at a time, with a hard per-file
// wall-clock limit. `node --test --test-timeout` cannot catch a file whose event loop is blocked (an execFileSync/
// spawnSync on a Go or workerd child that never returns) or that hangs before registering a test, and a single
// `node --test a b c ...` run gives no per-file timing. Twice a CI hub job ran ~45 min until GitHub lost the runner,
// with no log naming the file, so this guard:
//   - kills a file's whole process tree after `fileTimeoutMs` and reports the file by name;
//   - on POSIX, when host available memory falls below max(1 GiB, 8%), kills the in-flight file using the most;
//   - prints a heartbeat (in-flight files, their age and, on Linux, their session RSS, plus host free memory);
//   - on POSIX, reports and kills any process a file left running after its runner exited;
//   - prints each file's duration and the slowest files at the end.
// Each file's output is buffered and printed whole when the file finishes (or is killed), so concurrent files do
// not interleave.
import { execFileSync, spawn } from 'node:child_process';
import { basename } from 'node:path';
import { freemem, loadavg, totalmem } from 'node:os';

const isWin = process.platform === 'win32';
const GiB = 1024 ** 3;

const fmtSecs = (ms) => `${(ms / 1000).toFixed(1)}s`;

function hostStats() {
  const load = isWin ? '' : `, load ${loadavg()[0].toFixed(2)}`;
  return `host free mem ${(freemem() / GiB).toFixed(2)}/${(totalmem() / GiB).toFixed(2)} GiB${load}`;
}

// Processes still alive in a POSIX session. `detached: true` makes each file's runner a session (and process-group)
// leader, so every Go/workerd/browser process it spawns stays in that session unless it calls setsid itself.
function sessionProcesses(sid) {
  if (isWin) return [];
  try {
    const out = execFileSync('ps', ['-o', 'pid=,rss=,args=', '-s', String(sid)], { encoding: 'utf8', timeout: 5_000 });
    return out
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => {
        const [pid, rss, ...args] = line.split(/\s+/);
        return { pid: Number(pid), rssKiB: Number(rss), args: args.join(' ').slice(0, 160) };
      })
      .filter((p) => p.pid !== process.pid);
  } catch {
    return [];
  }
}

function printTopHostProcesses(n) {
  if (isWin) return;
  try {
    const top = execFileSync('ps', ['-eo', 'pid=,ppid=,rss=,args=', '--sort=-rss'], { encoding: 'utf8', timeout: 5_000 });
    console.log(`[test-runner] host processes using the most memory (pid, ppid, rss KiB, command):`);
    for (const line of top.split('\n').slice(0, n)) console.log(`[test-runner]   ${line.trim().slice(0, 160)}`);
  } catch {
    // ps unavailable.
  }
}

function killTree(pid, procs = []) {
  if (isWin) {
    try {
      execFileSync('taskkill', ['/pid', String(pid), '/T', '/F'], { stdio: 'ignore', timeout: 10_000 });
    } catch {
      // Already gone.
    }
    return;
  }
  for (const target of [-pid, ...procs.map((p) => p.pid)]) {
    try {
      process.kill(target, 'SIGKILL');
    } catch {
      // Already gone.
    }
  }
}

/**
 * @param {object} opts
 * @param {string} opts.label            pass name used in log lines
 * @param {string[]} opts.files          absolute test file paths
 * @param {number} opts.concurrency      files run at once
 * @param {NodeJS.ProcessEnv} opts.env   child environment
 * @param {number} opts.fileTimeoutMs    hard wall-clock limit per file
 * @param {number} [opts.heartbeatMs]    heartbeat interval
 * @param {Array<{file: string, ms: number, status: string}>} [opts.timings] collects per-file results across passes
 * @returns {Promise<{failed: string[], killed: string[], leaked: string[]}>}
 */
export async function runTestFiles({ label, files, concurrency, env, fileTimeoutMs, heartbeatMs = 60_000, timings = [] }) {
  const failed = [];
  const killed = [];
  const leaked = [];
  const running = new Map();
  const passStart = Date.now();
  console.log(
    `[test-runner] ${label}: ${files.length} file(s), concurrency ${concurrency}, per-file limit ${fmtSecs(fileTimeoutMs)}; ${hostStats()}`,
  );
  printTopHostProcesses(3);

  const heartbeat = setInterval(() => {
    const parts = [...running.values()].map((r) => {
      const rssKiB = sessionProcesses(r.pid).reduce((sum, p) => sum + p.rssKiB, 0);
      const rss = isWin ? '' : `, ${(rssKiB / 1024).toFixed(0)} MiB`;
      return `${r.name} (${fmtSecs(Date.now() - r.start)}${rss})`;
    });
    console.log(
      `[test-runner] ${label} +${fmtSecs(Date.now() - passStart)}: running ${parts.join(', ') || 'nothing'}; ${hostStats()}`,
    );
  }, heartbeatMs);
  heartbeat.unref();

  // A runner out of memory stops answering GitHub ("lost communication") long before any timeout fires, and the
  // kernel's OOM killer may pick the runner agent rather than the test. When available memory drops below the floor,
  // kill the in-flight file using the most memory and name it.
  const lowMemFloor = Number(process.env.EDGEFETCH_TEST_LOW_MEM_FLOOR_MB) * 1024 ** 2 || Math.max(GiB, totalmem() * 0.08);
  const memWatch = setInterval(() => {
    if (isWin || freemem() >= lowMemFloor || running.size === 0) return;
    let worst = null;
    for (const r of running.values()) {
      const rssKiB = sessionProcesses(r.pid).reduce((sum, p) => sum + p.rssKiB, 0);
      if (!worst || rssKiB > worst.rssKiB) worst = { r, rssKiB };
    }
    // The memory may be held outside the test files (it was: an idle esbuild service), so show the host's top users.
    printTopHostProcesses(8);
    worst?.r.abort?.(
      'LOW MEMORY',
      `holds ${(worst.rssKiB / 1024).toFixed(0)} MiB with ${hostStats()} (floor ${(lowMemFloor / GiB).toFixed(2)} GiB)`,
    );
  }, 2_000);
  memWatch.unref();

  const runOne = (file) =>
    new Promise((resolveRun) => {
      const name = basename(file);
      const start = Date.now();
      const chunks = [];
      // Without `--test`: that mode starts a second process and, with --test-force-exit on Node 22, drops the results
      // still in the pipe between the two, so a file could report 354 of its 400 tests and pass.
      const child = spawn(process.execPath, ['--test-force-exit', '--test-reporter=spec', file], {
        env,
        stdio: ['ignore', 'pipe', 'pipe'],
        detached: !isWin,
      });
      running.set(child.pid, { name, start, pid: child.pid });
      child.stdout.on('data', (c) => chunks.push(c));
      child.stderr.on('data', (c) => chunks.push(c));

      let killedFor = null;
      let strays = [];
      const abort = (reason, message) => {
        if (killedFor) return;
        killedFor = reason;
        const procs = sessionProcesses(child.pid);
        console.log(`\n[test-runner] ${reason}: ${name} ${message}; killing its process tree.`);
        for (const p of procs) console.log(`[test-runner]   pid ${p.pid} rss ${(p.rssKiB / 1024).toFixed(0)} MiB: ${p.args}`);
        killTree(child.pid, procs);
      };
      running.get(child.pid).abort = abort;
      const timer = setTimeout(() => abort('HANG', `still running after ${fmtSecs(fileTimeoutMs)}`), fileTimeoutMs);

      let exitInfo = null;
      child.on('exit', (code, signal) => {
        exitInfo = { code, signal };
        clearTimeout(timer);
        // --test-force-exit ends the runner once its tests finish, but Go, workerd or browser processes a test started
        // and never reaped keep running and keep using the runner's CPU and memory (and, if they inherited the
        // runner's stdout, keep this pipe open). Kill them and name the file that left them.
        if (!killedFor) {
          strays = sessionProcesses(child.pid);
          if (strays.length > 0) killTree(child.pid, strays);
        }
        // Never wait forever on a pipe that a process outside the session still holds.
        setTimeout(() => {
          child.stdout.destroy();
          child.stderr.destroy();
        }, 10_000).unref();
      });

      child.on('close', (code, signal) => {
        clearTimeout(timer);
        running.delete(child.pid);
        const ms = Date.now() - start;
        const exit = exitInfo ?? { code, signal };
        let status = exit.code === 0 ? 'pass' : `FAIL (exit ${exit.code ?? exit.signal})`;
        if (killedFor) {
          status = killedFor === 'HANG' ? 'TIMEOUT' : 'LOW-MEM';
          killed.push(`${name} (${status})`);
        } else if (exit.code !== 0) {
          failed.push(name);
        }
        process.stdout.write(Buffer.concat(chunks));
        for (const p of strays) {
          console.log(`[test-runner] LEAK: ${name} left pid ${p.pid} running (${p.args}); killed.`);
        }
        if (strays.length > 0) leaked.push(name);
        console.log(`[test-runner] ${status} ${name} in ${fmtSecs(ms)}\n`);
        timings.push({ file: name, ms, status });
        resolveRun();
      });
    });

  const queue = [...files];
  const workers = Array.from({ length: Math.min(concurrency, queue.length) }, async () => {
    while (queue.length > 0) {
      await runOne(queue.shift());
    }
  });
  try {
    await Promise.all(workers);
  } finally {
    clearInterval(heartbeat);
    clearInterval(memWatch);
  }
  console.log(`[test-runner] ${label} done in ${fmtSecs(Date.now() - passStart)}; ${hostStats()}`);
  return { failed, killed, leaked };
}

export function printSlowest(timings, n = 10) {
  if (timings.length === 0) return;
  console.log(`[test-runner] slowest ${Math.min(n, timings.length)} of ${timings.length} test file(s):`);
  for (const t of [...timings].sort((a, b) => b.ms - a.ms).slice(0, n)) {
    console.log(`[test-runner]   ${fmtSecs(t.ms).padStart(8)}  ${t.status.padEnd(7)} ${t.file}`);
  }
}
