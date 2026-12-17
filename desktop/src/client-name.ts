// The name this copy of the app gives itself when it pairs with a server: the
// sign-in address carries it as `client`, and the server lists the key under
// it on the API keys page (task #454). Before 0.70 the page named every pairing
// "filex desktop - <navigator.platform>", so two computers of one person read
// the same, and the phone app read "filex desktop - Linux armv81".
//
// Pure (no Electron), so node:test reaches it. The server cleans the name and
// cuts it to 80 characters; this only says what the person would recognise.

const OS_NAMES: Record<string, string> = {
  win32: 'Windows',
  darwin: 'macOS',
  linux: 'Linux',
  freebsd: 'FreeBSD',
  openbsd: 'OpenBSD',
};

/** "filex desktop - Windows (OFFICE-PC)": the operating system, and the
 *  computer's own name when it has one. */
export function desktopClientName(platform: string, hostname: string): string {
  const os = OS_NAMES[platform] ?? (platform || 'unknown');
  const host = hostname.trim().replace(/\s+/g, ' ').slice(0, 40);
  return host ? `filex desktop - ${os} (${host})` : `filex desktop - ${os}`;
}
