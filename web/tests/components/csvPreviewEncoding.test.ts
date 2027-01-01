// A CSV's table preview reads the file in the encoding the server names
// (X-Filex-Text-Dialect, lib/textDialect). Read as UTF-8, every accented
// letter of a CSV saved by Excel was a replacement character.

import { mount } from '@vue/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import CsvViewer from '@brftech/filex-core/src/viewers/CsvViewer.vue';

const dialect = (encoding: string) =>
  JSON.stringify({ delimiter: ';', bom: encoding.startsWith('utf-16'), crlf: true, encoding });

async function shown(bytes: Uint8Array, header?: string): Promise<string> {
  vi.stubGlobal('fetch', vi.fn(async () =>
    new Response(bytes, { headers: header ? { 'X-Filex-Text-Dialect': header } : {} })));
  const wrapper = mount(CsvViewer, { props: { url: '/preview', ext: 'csv' } });
  try {
    await vi.waitFor(() => expect(wrapper.text()).toContain('42'));
    return wrapper.text();
  } finally {
    wrapper.unmount();
  }
}

/** One byte per character, as windows-1252 has ü and ß and windows-1254 ş and ğ. */
const bytesOf = (s: string) => Uint8Array.from(s, (c) => c.charCodeAt(0));

describe('the table preview of a CSV that is not UTF-8', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('shows the letters of a code page', async () => {
    const german = await shown(bytesOf('Kunde;Stra\xDFe;Nr\r\nM\xFCller;Gro\xDFe Gasse;42\r\n'), dialect('windows-1252'));
    expect(german).toContain('Straße');
    expect(german).toContain('Müller');
    const turkish = await shown(bytesOf('\xFEehir;no\r\nMu\xF0la;42\r\n'), dialect('windows-1254'));
    expect(turkish).toContain('şehir');
    expect(turkish).toContain('Muğla');
  });

  it('shows a UTF-16 file, its byte order mark not part of the first cell', async () => {
    const text = await shown(bytesOf('\xFF\xFE' + [...'né;no\r\nsí;42\r\n'].map((c) => c + '\0').join('')), dialect('utf-16le'));
    expect(text).toContain('né');
    expect(text).toContain('sí');
    expect(text).not.toMatch(/[\uFEFF\uFFFD\0]/);
  });

  it('reads UTF-8 when the server names no encoding', async () => {
    expect(await shown(new TextEncoder().encode('\uFEFFürün;no\nçay;42\n'))).toContain('ürün');
  });
});
