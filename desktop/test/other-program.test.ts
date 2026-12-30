// Documents outside filex go to another program (src/other-program.ts).
//
// Run:  node --experimental-strip-types --test desktop/test/other-program.test.ts

import assert from 'node:assert/strict';
import test from 'node:test';

import { openWithProgram, programName } from '../src/other-program.ts';

test('the program is started with the document, as each system does it', () => {
  const win = { platform: 'win32' as const, exe: 'C:\\Apps\\filex\\filex.exe', desktopEntry: '' };
  assert.deepEqual(openWithProgram('C:\\Office\\WINWORD.EXE', 'C:\\a b.docx', win), { file: 'C:\\Office\\WINWORD.EXE', args: ['C:\\a b.docx'] });
  const mac = { platform: 'darwin' as const, exe: '/Applications/filex.app/Contents/MacOS/filex', desktopEntry: '' };
  assert.deepEqual(openWithProgram('/Applications/Pages.app', '/a.docx', mac), { file: '/usr/bin/open', args: ['-a', '/Applications/Pages.app', '/a.docx'] });
  const linux = { platform: 'linux' as const, exe: '/opt/filex/filex-app', desktopEntry: 'filex-app.desktop' };
  assert.deepEqual(openWithProgram('writer.desktop', '/a.docx', linux), { file: 'gtk-launch', args: ['writer.desktop', '/a.docx'] });
  assert.deepEqual(openWithProgram('/usr/bin/soffice', '/a.docx', linux), { file: '/usr/bin/soffice', args: ['/a.docx'] });

  // ⚠ filex itself would hand the document back here for ever.
  assert.equal(openWithProgram('c:\\apps\\FILEX\\filex.exe', 'x', win), null);
  assert.equal(openWithProgram('/Applications/filex.app/', 'x', mac), null);
  assert.equal(openWithProgram('filex-app.desktop', 'x', linux), null);
  assert.equal(openWithProgram('/opt/filex/filex-app', 'x', linux), null);
  assert.equal(openWithProgram('', 'x', linux), null);
});

test('its name for the person', () => {
  assert.equal(programName('C:\\Office\\WINWORD.EXE', 'win32'), 'WINWORD');
  assert.equal(programName('/Applications/Pages.app', 'darwin'), 'Pages');
  assert.equal(programName('writer.desktop', 'linux'), 'writer');
  assert.equal(programName('', 'linux'), '');
});
