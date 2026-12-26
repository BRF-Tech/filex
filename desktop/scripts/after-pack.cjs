// afterPack: every step electron-builder.yml runs on a packed app, in order.
//
// electron-builder takes ONE afterPack hook, so the per-platform steps are
// collected here; each returns at once on a platform that is not its own.
//   - linux-launcher.cjs: the launcher in front of the Electron binary (Linux)
//   - appimage-apprun.cjs: electron-builder 24's AppRun for the AppImage,
//     which never adds --no-sandbox (Linux, 0.55)
//   - mas-plist.cjs: the document types the Mac App Store copy does not open
//   - adhoc-sign.cjs: the ad-hoc bundle seal of an unsigned build (macOS)
'use strict';

const linuxLauncher = require('./linux-launcher.cjs');
const appImageAppRun = require('./appimage-apprun.cjs');
const masPlist = require('./mas-plist.cjs');
const adhocSign = require('./adhoc-sign.cjs');

module.exports = async function afterPack(context) {
  await linuxLauncher(context);
  await appImageAppRun(context);
  await masPlist(context);
  await adhocSign(context);
};
