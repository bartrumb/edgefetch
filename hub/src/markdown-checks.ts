/** Cleans and checks Markdown that came from a site. Go has the rules; this file fits the text into one call. */
import { callCoreWasm, callCoreWasmRaw, callCoreWasmRawString, MAX_WASM_INPUT_BYTES } from './wasm-bridge';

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

/** Removes characters that a reader cannot see but a model can. */
export function stripInvisible(text: string): string {
  return text && callCoreWasmRawString('strip_invisible', null, fitOneCall(text));
}

/** Makes a whole Markdown document safe to show: no HTML, no script links, and code fences that end. */
export function cleanDocument(markdown: string): string {
  return markdown && callCoreWasmRawString('full_artifact_markdown', null, fitOneCall(markdown));
}

/** What Go knew about the open fences and lists at one place in a document, so that a page need not start from the top. */
export interface Checkpoint {
  /** Missing when the document holds line separators that Go counts differently. */
  utf16Pos?: number;
}

export function checkpointsOf(markdown: string, stepChars = 16_384): Checkpoint[] {
  return callCoreWasmRaw<{ checkpoints: Checkpoint[] | null }>('slice_checkpoints', { stepChars }, markdown).checkpoints ?? [];
}

/** One page of a clean document. A page that starts inside a code fence opens the fence again. */
export function cleanPage(doc: { text: string; checkpoints: readonly Checkpoint[] }, start: number, page: string): string {
  if (!page) return '';
  const before = start === 0 ? [] : doc.checkpoints.filter((c) => c.utf16Pos !== undefined && c.utf16Pos < start);
  const checkpoint = before.at(-1);
  const from = checkpoint?.utf16Pos ?? 0;
  const lineEnd = doc.text.indexOf('\n', start);
  return callCoreWasm<{ out: string }>('sanitize_slice', {
    fullMd: start === 0 ? '' : doc.text.slice(from, lineEnd < 0 ? undefined : lineEnd + 1),
    safeOffset: start - from,
    sliceInput: page,
    ...(checkpoint ? { checkpoints: [{ ...checkpoint, pos: 0, utf16Pos: 0 }] } : {}),
  }).out;
}

/** Looks for instructions aimed at the agent that will read the text. */
export function detectPromptInjection(markdown: string): { detected: boolean; triggers: string[] } {
  const found = callCoreWasmRaw<{ detected: boolean; triggers?: string[] }>('detect_prompt_injection', null, fitOneCall(markdown));
  return { detected: found.detected, triggers: found.triggers ?? [] };
}
