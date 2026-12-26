# Privacy: filex for Android

[Türkçe](#gizlilik-android-için-filex)

Last changed: 25 December 2026

The filex app is published by BRF Tech (BRF TEKNOLOJİ LİMİTED ŞİRKETİ). It
connects to a filex server that you, or an organization you belong to, runs. We
do not run that server and cannot see it.

**We do not collect any data through the app.** It has no analytics, no
advertising, no advertising ID, no tracking and no crash reporting service.

This page describes the next version, the one after 0.2.0-beta.2. What is
different in [older versions](#older-versions) is near the end.

## What the app sends, and to whom

- **To your filex server:** your sign-in, the folders you open, and the files
  you upload, download or keep on the phone. The connection uses https, except
  in two cases: you typed the address with `http://`, or you typed an address on
  your local network without `https://` and the server there does not answer
  over https. The app then says "Connection not encrypted". Ask whoever runs the
  server how it keeps your data.
- **To addresses a document or your server names:** pictures a Markdown file or
  a book takes from the web load only when you say so. Office files and diagrams
  open with the ONLYOFFICE or draw.io address your server's administrator set.
  Your server's own web interface, when you open it in the app, loads what that
  server tells it to, as in a browser.
- **To apps you choose:** a file you share with or open in another app goes to
  that app. From the next version, your server's folders are in the phone's
  Files app: another app reads one of their files only when you pick it there.
  You can turn this off in the app's settings, and signing out takes back what
  apps were given.
- **To your browser:** signing in opens your server's own page in your phone's
  browser.

## What stays on the phone

- The address of each server you add and the account's name.
- From the next version: the language each account speaks and, from your server's
  language pack, the app's texts in it.
- The account's key, in the Android Keystore. You can lock it behind your
  fingerprint, face or screen lock.
- Files you save offline and folders you keep on the phone.
- For each kept folder, for the camera backup and for uploads in the
  background, a key of its own that opens that folder only. These work while
  the account is locked, so they are kept without the lock.
- A copy of a file you upload in the background, until the server has it.
- From the next version: a file you open through the Files app, until room is
  needed or the account locks. A file another app saves there, until the server
  has it, also while the account is locked; the app does not encrypt that copy
  itself.

They stay until you remove them. Removing an account deletes them from the
phone and revokes its keys on servers that support this. From the next version,
files that did not reach your server yet are kept for the same account; the
Connect screen names them and lets you delete them. Uninstalling the app deletes
them all.

## Photos

The camera backup may be missing from the version on Google Play; that version
does not ask for your photos. Where it exists, it is off until you turn it on. The app then reads your photos
and, if you choose, your videos, and copies them, including the place stored in
a photo, to the folder you picked on your server. They go nowhere else. If you
allow only some photos, only those are copied. The app keeps a list of what it
sent, not copies. Photos already on your server stay there when you turn the
backup off or remove the account.

## Notifications

Notifications are off until you turn them on.

They come through UnifiedPush: a distributor app you install and choose yourself,
not Google. The app gives your server the address that distributor made for this
phone. Your server encrypts each message. The distributor and its server see
when a message comes and how large it is, not what it says; their own privacy
policy applies.

## Permissions

- **Biometrics:** only to unlock an account you chose to lock.
- **Notifications:** progress of a long sync or upload, what a kept folder, an
  upload or the backup needs from you, and your server's notifications.
- **Local network** (Android 17 and later; "Nearby devices" in the phone's
  settings): only when your server is on your local network, asked before the
  app connects to it. The app connects to your server and does not look for
  other devices.
- **Camera:** only when you tap Scan a code to connect the phone to your filex.
  The picture is looked at on the phone and is neither kept nor sent. You can
  type the server's address instead. Also when an app on your server, such as a
  document scanner, asks for pictures and you take them: those you keep go to
  your server. On an iPhone also when you take a photo or video to upload; the
  microphone is asked for then. Sound is recorded only in a video you take, and
  goes only to your server. On Android the app asks for no microphone.
- **Photos and videos**, and the place stored in a photo: only for the camera
  backup, asked when you turn it on.
- Granted at install: internet and network state, and what background work needs
  (staying awake while it runs, starting again after a restart, finishing an
  upload you started).

## Older versions

- 0.2.0-beta.2 and older have no camera backup, no uploads in the background,
  no notifications through UnifiedPush and no scanning of a code, and do not ask
  for your photos or the camera. In the phone's Files app they have only the
  folders you keep on the phone.
- On a page that draws a PDF inside the app, as the one for signing does,
  0.2.0-beta.1 and 0.2.0-beta.2 fetch a piece of the PDF viewer from a public
  address, `cdn.jsdelivr.net`. That request carries your IP address and the
  piece's version, not the file or its name. The next version carries the piece
  itself.

## Your data and your rights

We hold no data about you from the app, so there is nothing for us to show,
correct or delete. For data on your filex server, contact whoever runs it.
Accounts are created and deleted on that server, not in the app.

The app is not directed at children.

## Contact

security@brf.sh, or an [issue](https://github.com/BRF-Tech/filex-mobile/issues)
for anything that is not private. If this page changes, the date above changes;
older versions are in the public source history.

---

<a id="tr"></a>

# Gizlilik: Android için filex

Son değişiklik: 25 Aralık 2026

filex uygulamasını BRF Tech (BRF TEKNOLOJİ LİMİTED ŞİRKETİ) yayımlar. Uygulama
sizin ya da bağlı olduğunuz bir kurumun çalıştırdığı filex sunucusuna bağlanır.
O sunucuyu biz çalıştırmayız ve göremeyiz.

**Uygulama üzerinden hiçbir veri toplamayız.** Kullanım istatistiği, reklam,
reklam kimliği, izleme ve çökme raporu servisi yoktur.

Bu sayfa bir sonraki sürümü, 0.2.0-beta.2'den sonrakini anlatır. Eski
sürümlerde neyin farklı olduğu sonlarda yazılıdır.

## Uygulama neyi, kime gönderir

- **filex sunucunuza:** oturum açma bilgileriniz, açtığınız klasörler ve
  yüklediğiniz, indirdiğiniz ya da telefonda tuttuğunuz dosyalar. Bağlantı
  https'dir; iki durum dışında: adresi `http://` ile yazdıysanız ya da yerel
  ağınızdaki bir adresi `https://` olmadan yazdıysanız ve oradaki sunucu https ile
  yanıt vermiyorsa. O zaman uygulama "Bağlantı şifresiz" yazar.
  Verilerinizin nasıl saklandığını sunucuyu çalıştırana sorun.
- **Bir belgenin ya da sunucunuzun gösterdiği adreslere:** Markdown dosyasının ya
  da kitabın web'den aldığı resimler yalnız siz isterseniz yüklenir. Office
  dosyaları ve diyagramlar, sunucu yöneticinizin belirlediği ONLYOFFICE ya da
  draw.io adresiyle açılır. Sunucunuzun kendi web arayüzünü uygulamada açarsanız
  o arayüz, tarayıcıda olduğu gibi sunucunuzun belirlediği şeyleri yükler.
- **Seçtiğiniz uygulamalara:** başka bir uygulamayla paylaştığınız ya da orada
  açtığınız dosya o uygulamaya gider. Bir sonraki sürümden başlayarak sunucunuzun
  klasörleri telefonun Dosyalar uygulamasında görünür: başka bir uygulama oradaki
  bir dosyayı yalnız siz seçince okur. Bunu uygulamanın ayarlarından
  kapatabilirsiniz; hesaptan çıkınca uygulamalara verilen izinler geri alınır.
- **Tarayıcınıza:** oturum açarken sunucunuzun kendi sayfası telefonunuzun
  tarayıcısında açılır.

## Telefonda kalanlar

- Eklediğiniz her sunucunun adresi ve hesabın adı.
- Bir sonraki sürümden başlayarak: her hesabın dili ve sunucunuzun dil paketinden
  uygulamanın o dildeki metinleri.
- Hesabın anahtarı, Android Keystore'da. İsterseniz parmak izi, yüz ya da ekran
  kilidiyle kilitlersiniz.
- Çevrimdışı sakladığınız dosyalar ve telefonda tuttuğunuz klasörler.
- Telefonda tutulan her klasör, kamera yedeği ve arka plandaki yüklemeler için
  yalnız o klasörü açan ayrı bir anahtar. Bunlar hesap kilitliyken de çalışır,
  bu yüzden kilitsiz saklanır.
- Arka planda yüklediğiniz dosyanın, sunucuya ulaşana kadar bir kopyası.
- Bir sonraki sürümden başlayarak: Dosyalar uygulamasından açtığınız dosya, yer
  gerekene ya da hesap kilitlenene kadar. Başka bir uygulamanın oraya kaydettiği
  dosya, hesap kilitliyken de, sunucuya ulaşana kadar; uygulama bu kopyayı ayrıca
  şifrelemez.

Siz kaldırana kadar dururlar. Hesabı kaldırınca telefondan silinir, anahtarları
da bunu destekleyen sunucularda iptal edilir. Bir sonraki sürümden başlayarak
sunucunuza henüz ulaşmamış dosyalar aynı hesap için saklanır; bağlanma ekranı
onları gösterir ve oradan silebilirsiniz. Uygulamayı silmek hepsini siler.

## Fotoğraflar

Kamera yedeği Google Play'deki sürümde olmayabilir; o sürüm fotoğraf izni
istemez. Olduğu sürümlerde siz açana kadar kapalıdır. Açınca uygulama fotoğraflarınızı,
seçerseniz videolarınızı da okur ve fotoğrafın içindeki konum bilgisiyle
birlikte sunucunuzda seçtiğiniz klasöre kopyalar. Başka hiçbir yere gitmezler.
Yalnız bazı fotoğraflara izin verirseniz yalnız onlar kopyalanır. Uygulama neyi
gönderdiğinin listesini tutar, kopyasını tutmaz. Yedeği kapatınca ya da hesabı
kaldırınca sunucunuza gitmiş fotoğraflar orada kalır.

## Bildirimler

Bildirimler siz açana kadar kapalıdır.

UnifiedPush ile gelirler: Google üzerinden değil, kendi kurup seçtiğiniz bir
dağıtıcı uygulama üzerinden. Uygulama, dağıtıcının bu telefon için ürettiği
adresi sunucunuza verir. Sunucunuz her bildirimi şifreler. Dağıtıcı ve sunucusu
bir bildirimin ne zaman geldiğini ve boyutunu görür, içeriğini göremez; onların
kendi gizlilik politikası geçerlidir.

## İzinler

- **Biyometri:** yalnız kilitlemeyi seçtiğiniz hesabı açmak için.
- **Bildirimler:** uzun bir eşitlemenin ya da yüklemenin ilerlemesi, telefonda
  tutulan bir klasörün, yüklemenin ya da yedeğin sizden beklediği işler ve
  sunucunuzun bildirimleri.
- **Yerel ağ** (Android 17 ve sonrası; telefonun ayarlarında "Yakındaki
  cihazlar"): yalnız sunucunuz yerel ağınızdaysa, uygulama ona bağlanmadan önce
  sorulur. Uygulama sunucunuza bağlanır, başka cihaz aramaz.
- **Kamera:** yalnız telefonu filex'inize bağlamak için Kod okut'a dokunduğunuzda.
  Görüntü telefonda incelenir; saklanmaz, gönderilmez. Kod okutmak yerine
  sunucunun adresini yazabilirsiniz. Bir de sunucunuzdaki bir uygulama, örneğin
  bir belge tarayıcı, fotoğraf istediğinde ve siz çektiğinizde: sakladıklarınız
  sunucunuza gider. iPhone'da ayrıca yüklemek için fotoğraf ya da video
  çektiğinizde; o sırada mikrofon izni de sorulur. Ses yalnız çektiğiniz videoda
  kaydedilir ve yalnız sunucunuza gider. Android'de uygulama mikrofon istemez.
- **Fotoğraflar ve videolar** ile fotoğrafın içindeki konum: yalnız kamera yedeği
  için, siz yedeği açarken sorulur.
- Kurulumda verilenler: internet ve ağ durumu, bir de arka plan işlerinin
  gerektirdikleri (iş sürerken uyanık kalmak, yeniden başlatmadan sonra devam
  etmek, başlattığınız yüklemeyi bitirmek).

## Eski sürümler

- 0.2.0-beta.2 ve öncesinde kamera yedeği, arka planda yükleme, UnifiedPush
  bildirimleri ve kod okutma yoktur; bu sürümler fotoğraf ya da kamera izni
  istemez. Telefonun Dosyalar uygulamasında yalnız telefonda tuttuğunuz klasörler
  görünür.
- Uygulamanın içinde PDF çizen bir sayfada, örneğin imza sayfasında,
  0.2.0-beta.1 ve 0.2.0-beta.2 PDF görüntüleyicinin bir parçasını herkese açık
  bir adresten, `cdn.jsdelivr.net`'ten alır. Bu istek IP adresinizi ve parçanın
  sürümünü taşır, dosyayı ya da adını taşımaz. Bir sonraki sürüm bu parçayı
  kendi içinde taşır.

## Verileriniz ve haklarınız

Uygulamadan gelen, size ait hiçbir veri tutmayız; bu yüzden gösterecek,
düzeltecek ya da silecek bir şey yoktur. filex sunucunuzdaki veriler için
sunucuyu çalıştırana başvurun. Hesaplar uygulamada değil, o sunucuda açılır ve
silinir.

Uygulama çocuklara yönelik değildir.

## İletişim

security@brf.sh ya da özel olmayan konular için bir
[kayıt](https://github.com/BRF-Tech/filex-mobile/issues). Bu sayfa değişirse
yukarıdaki tarih de değişir; eski sürümler açık kaynak geçmişindedir.
