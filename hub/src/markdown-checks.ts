/** Cleans and checks Markdown that came from a site. Go has the rules; this file fits the text into one call. */
import { callCoreWasm, callCoreWasmRaw, MAX_WASM_INPUT_BYTES } from './wasm-bridge';

/** The rest of the call needs some of the limit. */
const MAX_TEXT_BYTES = MAX_WASM_INPUT_BYTES - 16_384;
/** A cut moves back to a line break that is this near, or in the second half of the text. */
const MAX_CHARS_TO_LINE_BREAK = 256 * 1024;

/** As much of `text` as Go takes in one call. A longer text ends at a line break, or else between two characters. */
export function fitOneCall(text: string): string {
  if (text.length * 3 <= MAX_TEXT_BYTES) return text;
  const { read } = new TextEncoder().encodeInto(text, new Uint8Array(MAX_TEXT_BYTES));
  if (read === text.length) return text;
  const lineBreak = text.lastIndexOf('\n', read - 1);
  const isNear = lineBreak > 0 && (read - lineBreak <= MAX_CHARS_TO_LINE_BREAK || lineBreak * 2 >= read);
  return text.slice(0, isNear ? lineBreak : read);
}

/** What Go knew about the open fences and lists at one place in a document, so that a page need not start from the top. */
export interface Checkpoint {
  /** Missing when the document holds line separators that Go counts differently. */
  utf16Pos?: number;
}

/** How much text after a page Go gets, to see whether a blank line follows. */
const FOLLOWING_CHARS = 512;

/**
 * One page of a clean document. A page that starts inside a code fence opens the fence again. `isCutShort` says that
 * `doc.text` ends before the stored document does, so the end of the text is not the end of a paragraph.
 */
export function cleanPage(
  doc: { text: string; checkpoints: readonly Checkpoint[]; isCutShort?: boolean },
  start: number,
  page: string,
): string {
  if (!page) return '';
  const before = start === 0 ? [] : doc.checkpoints.filter((c) => c.utf16Pos !== undefined && c.utf16Pos < start);
  const checkpoint = before.at(-1);
  const from = checkpoint?.utf16Pos ?? 0;
  const lineEnd = doc.text.indexOf('\n', start);
  const end = start + page.length;
  const isEndKnown = doc.text.startsWith(page, start) && !(doc.isCutShort && end >= doc.text.length);
  return callCoreWasm<{ out: string }>('sanitize_slice', {
    fullMd: start === 0 ? '' : doc.text.slice(from, lineEnd < 0 ? undefined : lineEnd + 1),
    safeOffset: start - from,
    sliceInput: page,
    ...(isEndKnown ? { following: doc.text.slice(end, end + FOLLOWING_CHARS) } : {}),
    ...(checkpoint ? { checkpoints: [{ ...checkpoint, pos: 0, utf16Pos: 0 }] } : {}),
  }).out;
}

/** Looks for instructions aimed at the agent that will read the text. */
export function detectPromptInjection(markdown: string): { detected: boolean; triggers: string[] } {
  const found = callCoreWasmRaw<{ detected: boolean; triggers?: string[] }>('detect_prompt_injection', null, fitOneCall(markdown));
  return { detected: found.detected, triggers: found.triggers ?? [] };
}
