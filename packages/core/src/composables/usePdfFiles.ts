/**
 * usePdfFiles - the files pdf.js fetches while it draws, as the host named
 * them: its worker, the character maps of older East Asian PDFs, and the
 * decoders of JPEG 2000 and JBIG2 pictures.
 *
 * The explorer provides its config's three addresses to everything under it,
 * so whatever draws a PDF there finds them: the viewer, and an app's screen
 * however deep its frame mounts it. A component with its own props passes
 * them, and those win.
 */
import { inject, provide, type InjectionKey } from 'vue';

export interface PdfFiles {
  /** pdf.js's worker script. */
  pdfWorkerUrl?: string | null;
  /** The folder of pdf.js's character maps (`pdfjs-dist/cmaps`). */
  pdfCMapUrl?: string | null;
  /** The folder of pdf.js's decoders (`pdfjs-dist/wasm`). */
  pdfWasmUrl?: string | null;
}

export const PDF_FILES: InjectionKey<() => PdfFiles> = Symbol('filex-pdf-files');

/** What this component uses: its own props, else the nearest provider's. */
export function usePdfFiles(own: () => PdfFiles): () => PdfFiles {
  const above = inject(PDF_FILES, () => ({}) as PdfFiles);
  return () => {
    const mine = own();
    const theirs = above();
    return {
      pdfWorkerUrl: mine.pdfWorkerUrl || theirs.pdfWorkerUrl,
      pdfCMapUrl: mine.pdfCMapUrl || theirs.pdfCMapUrl,
      pdfWasmUrl: mine.pdfWasmUrl || theirs.pdfWasmUrl,
    };
  };
}

/** `usePdfFiles`, handed on to everything under this component. */
export function passPdfFiles(own: () => PdfFiles): void {
  provide(PDF_FILES, usePdfFiles(own));
}

/**
 * A folder as pdf.js takes it: with its last slash (it refuses one without),
 * and absolute, because the worker that fetches from it resolves a relative
 * address against its own script.
 */
function folder(url: string): string {
  const at = new URL(url, document.baseURI);
  if (!at.pathname.endsWith('/')) at.pathname += '/';
  return at.href;
}

/** The part of `getDocument`'s options that names those folders. */
export function pdfFolderOptions(files: PdfFiles): { cMapUrl?: string; cMapPacked?: boolean; wasmUrl?: string } {
  return {
    ...(files.pdfCMapUrl ? { cMapUrl: folder(files.pdfCMapUrl), cMapPacked: true } : {}),
    ...(files.pdfWasmUrl ? { wasmUrl: folder(files.pdfWasmUrl) } : {}),
  };
}
