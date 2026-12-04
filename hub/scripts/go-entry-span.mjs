import { readFileSync } from 'node:fs';
import { join } from 'node:path';

// Line spans are not stored in the committed docs/adapters/INVENTORY.json (they churn on every unrelated Go edit
// and made the inventory conflict between branches). Callers that want `file#Lstart-Lend` links derive them from the
// gofmt-formatted source on demand: a top-level `func` starts at its `func` line and ends at the first following
// column-0 `}`; an inline `Fn[case:mode]` entry point spans its `case` clause inside Fn.

const sourceCache = new Map();

function readGoLines(repoRoot, file) {
  const abs = join(repoRoot, file);
  if (!sourceCache.has(abs)) {
    let lines = null;
    try {
      lines = readFileSync(abs, 'utf8').split('\n');
    } catch {
      lines = null;
    }
    sourceCache.set(abs, lines);
  }
  return sourceCache.get(abs);
}

function escapeRegExp(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function findFuncSpan(lines, funcName) {
  const re = new RegExp(`^func (\\([^)]*\\) )?${escapeRegExp(funcName)}[\\[(]`);
  for (let i = 0; i < lines.length; i++) {
    if (!re.test(lines[i])) continue;
    for (let j = i + 1; j < lines.length; j++) {
      if (lines[j] === '}') return { start: i + 1, end: j + 1 };
    }
    return null;
  }
  return null;
}

// findCaseSpan locates the `case "mode"` clause (or an `if x == "mode" {` block) for an inline entry point.
function findCaseSpan(lines, fnSpan, mode) {
  const q = escapeRegExp(mode);
  const caseRe = new RegExp(`^(\\s*)case .*"${q}"\\s*[,:]`);
  const ifRe = new RegExp(`^(\\s*)if .*== "${q}" \\{$`);
  for (let i = fnSpan.start; i < fnSpan.end; i++) {
    const line = lines[i - 1];
    const cm = caseRe.exec(line);
    if (cm) {
      // gofmt aligns `case`, `default:` and the closing `}` of the switch with the `switch` keyword.
      const indent = cm[1];
      let last = i;
      for (let j = i + 1; j < fnSpan.end; j++) {
        const next = lines[j - 1];
        if (next.startsWith(`${indent}case `) || next.startsWith(`${indent}default:`) || next.startsWith(`${indent}}`)) break;
        if (next.trim() !== '' && !next.trim().startsWith('//')) last = j;
      }
      return { start: i, end: last };
    }
    const im = ifRe.exec(line);
    if (im) {
      for (let j = i + 1; j < fnSpan.end; j++) {
        if (lines[j - 1].startsWith(`${im[1]}}`)) return { start: i, end: j };
      }
      return null;
    }
  }
  return null;
}

/**
 * Returns `{ startLine, endLine }` for an INVENTORY.json entry point (`file` + `function`), or `null` when the
 * declaration cannot be located. Spans already present on the entry point (e.g. INVENTORY.full.json) win.
 */
export function resolveGoEntrySpan(repoRoot, ep) {
  if (!ep || !ep.file || !ep.function) return null;
  if (ep.startLine > 0) return { startLine: ep.startLine, endLine: ep.endLine || ep.startLine };
  const lines = readGoLines(repoRoot, ep.file);
  if (!lines) return null;
  const label = String(ep.function);
  const inline = /^(.*)\[case:([^\]]+)\]$/.exec(label);
  const fnName = (inline ? inline[1] : label).split('.').pop();
  const fnSpan = findFuncSpan(lines, fnName);
  if (!fnSpan) return null;
  if (inline) {
    const cs = findCaseSpan(lines, fnSpan, inline[2]);
    return cs ? { startLine: cs.start, endLine: cs.end } : null;
  }
  return { startLine: fnSpan.start, endLine: fnSpan.end };
}
