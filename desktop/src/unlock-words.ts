// The words of the window that asks for an encrypted folder's password.
//
// ⚠ Not a language pack's to change (own-words.ts): a pack is a server's word,
// and this is where a person types what the server must never learn.

import type { Bilingual } from './strings.ts';

export const UNLOCK_WORDS: Bilingual = {
  title: ['Open an encrypted folder', 'Şifreli klasörü aç'],
  locked: ['{folder} is end-to-end encrypted. Its files are listed on the drive, and they open once its password is given.',
    '{folder} uçtan uca şifreli. Dosyaları sürücüde listeleniyor; parolası verilince açılırlar.'],
  changed: ['The password of {folder} was changed on another computer. Give the new one: what you saved here meanwhile is uploaded then.',
    '{folder} klasörünün parolası başka bir bilgisayarda değiştirildi. Yenisini gir: bu arada burada kaydettiklerin o zaman yüklenir.'],
  password: ['Password of the folder', 'Klasörün parolası'],
  recoveryKey: ['Recovery key of the folder', 'Klasörün kurtarma anahtarı'],
  useRecovery: ['Use the recovery key instead', 'Bunun yerine kurtarma anahtarını kullan'],
  usePassword: ['Use the password instead', 'Bunun yerine parolayı kullan'],
  note: ['It stays open on {drive} until the drive is detached or the folder is locked. filex does not remember the password, and does not send it to the server.',
    'Sürücü ayrılana ya da klasör kilitlenene kadar {drive} üzerinde açık kalır. filex parolayı hatırlamaz ve sunucuya göndermez.'],
  copies: ['This system keeps readable copies of the files you open on the drive on this computer\'s disk for some time, also after you close them.',
    'Bu sistem, sürücüde açtığın dosyaların okunabilir kopyalarını sen kapattıktan sonra da bir süre bu bilgisayarın diskinde tutar.'],
  open: ['Open the folder', 'Klasörü aç'],
  opening: ['Opening…', 'Açılıyor…'],
  cancel: ['Cancel', 'Vazgeç'],
  close: ['Close', 'Kapat'],
  empty: ['Type it first.', 'Önce yaz.'],
  wrong_password: ['That is not the password of this folder.', 'Bu, klasörün parolası değil.'],
  wrong_recovery_key: ['That is not the recovery key of this folder, or the folder has none.', 'Bu, klasörün kurtarma anahtarı değil ya da klasörün kurtarma anahtarı yok.'],
  not_encrypted: ['This folder is not encrypted any more. Open it on the drive.', 'Bu klasör artık şifreli değil. Sürücüden açabilirsin.'],
  vault: ['This is a vault: one person writes in it at a time, so it does not open on a shared drive. Open it in the filex window.',
    'Bu bir kasa: içine aynı anda tek kişi yazar, bu yüzden ortak sürücüde açılmaz. filex penceresinde aç.'],
  gone: ['The drive is not attached any more. Attach it again, then open the folder.', 'Sürücü artık bağlı değil. Yeniden bağla, sonra klasörü aç.'],
  not_found: ['This folder is not on the server any more.', 'Bu klasör artık sunucuda yok.'],
  auth: ['The server refused the sign-in. Reconnect this account, then open the folder.', 'Sunucu oturumu reddetti. Bu hesapla yeniden bağlan, sonra klasörü aç.'],
  unknown: ['The server did not answer, so the password could not be checked. Try again when it can be reached.',
    'Sunucu yanıt vermediği için parola denetlenemedi. Sunucuya ulaşılabildiğinde yeniden dene.'],
  failed: ['The folder could not be opened. {detail}', 'Klasör açılamadı. {detail}'],
  unsaved: ['The folder is open, but something that waited for it is not saved yet: {detail}', 'Klasör açıldı ama onu bekleyen bir şey henüz kaydedilmedi: {detail}'],
};
