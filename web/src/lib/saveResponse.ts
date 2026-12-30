import type { AxiosResponse } from 'axios';

/** A file the server answered with (`responseType: 'blob'`), saved by the
 *  browser under the name the server gave it. */
export function saveResponse(res: AxiosResponse<Blob>, fallbackName: string): void {
  const cd = String(res.headers['content-disposition'] ?? '');
  const name = /filename="([^"]+)"/.exec(cd)?.[1] ?? fallbackName;
  const url = URL.createObjectURL(res.data);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}
