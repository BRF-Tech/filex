<!-- Translated from README.md as of a215738b1 (2026-12-28, after v0.75.2). The English README is the source: change it first, then carry the change here. -->

<div align="center">

<img src="docs/logo.png" alt="filex logosu" width="96">

# filex

**Web arayüzlü, tek bir Go ikili dosyasında kendi sunucunuzda çalışan dosya yöneticisi ve paylaşım aracı - Nextcloud, Dropbox ve Google Drive'a açık kaynaklı bir alternatif.**<br>
Yerel, S3, SFTP, WebDAV, FTP ve SMB depoları için web tabanlı dosya tarayıcısı: S3, SFTP, NFS ve WebDAV olarak sunulan özel bulut.<br>
SSO/LDAP, çok kiracılılık, şifreli klasörler, gömülebilir web bileşeni, masaüstü uygulaması, MCP sunucusu.

[![Canlı demoyu deneyin](https://img.shields.io/badge/Try_the_live_demo-f59e0b?style=for-the-badge)](https://demo.filex.sh)
[![Hızlı başlangıç](https://img.shields.io/badge/Quick_start-2f6ceb?style=for-the-badge)](#hızlı-başlangıç)
[![Belgeler](https://img.shields.io/badge/Documentation-374151?style=for-the-badge)](https://docs.filex.sh)

[![Release](https://img.shields.io/github/v/release/BRF-Tech/filex?color=2f6ceb)](https://github.com/BRF-Tech/filex/releases)
[![License: MIT](https://img.shields.io/github/license/BRF-Tech/filex?color=22c55e)](LICENSE)
[![BRF-Tech/filex MCP server](https://glama.ai/mcp/servers/BRF-Tech/filex/badges/score.svg)](https://glama.ai/mcp/servers/BRF-Tech/filex)

[English](README.md) · **Türkçe** · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [简体中文](README.zh-CN.md)

<sub>Bu sayfa, [İngilizce README](README.md) dosyasının çevirisidir; ikisi arasında fark olduğunda İngilizce metin geçerlidir. Bağlantı verdiği belgeler İngilizcedir.</sub>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://filex.sh/shots/explorer-grid-dark.8dddcb062978.png">
  <img src="https://filex.sh/shots/explorer-grid-light.098656cbc122.png" alt="filex gezgini - küçük resim ızgarası" width="900">
</picture>

</div>

<table>
<tr>
<td width="50%" valign="top">

**🗂️ Her depo, tek ağaç**

Zaten sahip olduklarınızı yan yana bağlayın; bir depoda kopyalayın ya da kesin, ötekinde yapıştırın. `rclone`, `restic`, WinSCP ya da FileZilla'yı aynı ağaca yöneltin.

[Depolama ve protokoller →](#depolama-ve-protokoller)

</td>
<td width="50%" valign="top">

**🔗 Paylaşın ve koruyun**

PIN'li, son kullanma tarihli ve indirme limitli bağlantılar. Çöp kutusu, sürüm geçmişi, önceki bir âna dönüş ve her yerde açılan uçtan uca şifreli klasörler.

[Paylaşım ve koruma →](#paylaşım-ve-koruma)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🔑 Sizin hesaplarınız, sizin rolleriniz**

OIDC, LDAP / Active Directory ya da sunucunun Windows ve Linux hesapları. Roller, gruplar, çok kiracılılık.

[Kişiler ve erişim →](#kişiler-ve-erişim)

</td>
<td width="50%" valign="top">

**💻 Canlı klasör eşitlemeli bir masaüstü uygulaması**

Windows, Linux ve macOS (Apple Silicon): iki taraftan birinde yapılan bir değişiklik yaklaşık bir saniyede karşıya geçer, sunucuya ulaşılamazken de çalışmaya devam edersiniz. Windows'ta bir depo Dosya Gezgini'nde görünebilir: her dosya listelenir, siz açınca iner.

[Masaüstü uygulaması ve CLI →](#masaüstü-uygulaması-ve-cli)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🧩 Ürününüze gömülür**

Aynı arayüz bir Vue 3 bileşeni, bir React bileşeni ve bir `<filex-explorer>` web bileşeni olarak gelir.

[Uygulamanıza gömün →](#uygulamanıza-gömün)

</td>
<td width="50%" valign="top">

**🤖 Uygulamalar ve yapay zekâ ajanları**

Yalıtılmış uygulamalar (e-İmza, Dönüştür, video oynatıcı, draw.io), bir ajanın kullanabileceği yerleşik bir MCP sunucusu ve gezginde tamamen yerel çalışabilen bir yapay zekâ asistanı.

[Uygulamalar →](#uygulamalar) · [Yapay zekâ ajanları / MCP →](#yapay-zekâ-ajanları--mcp)

</td>
</tr>
</table>

<p align="center"><a href="#neden-filex">Neden filex</a> · <a href="#nextcloud-dropbox-ya-da-google-drivedan-geliyorsanız">Başka bir araçtan geliyorsanız</a> · <a href="#compose-ya-da-helm-ile-kendi-sunucunuzda-çalıştırın">Kendi sunucunuzda</a> · <a href="#özellikler">Özellikler</a></p>

<br>

# Hızlı başlangıç

> [!TIP]
> **Kurmadan önce bakın:** [demo.filex.sh](https://demo.filex.sh) - `demo@demo.com` / `demo`
> ile oturum açın (yönetici rolü, deneme alanı her gece sıfırlanır).

Kendi kurulumunuzu, sunmak istediğiniz klasörden çalıştırın:

```bash
docker run -p 5212:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data -v "$PWD:/srv/files" \
  ghcr.io/brf-tech/filex:latest
```

http://localhost:5212/admin adresini açın - ilk çalıştırmada yönetici kimlik bilgileri ve
gömme talimatları konsola yazılır. Bu URL işletmecinindir; hesap açtığınız kişilerin adresi
ise **http://localhost:5212/drive**, yani çevresinde panel olmayan aynı dosya yöneticisidir.
Word, Excel ve PowerPoint için *Yönetim → Eklentiler → Uygulamalar* sayfasından
[Ofis düzenleyici uygulamasını](#uygulamalar) kurun: belgeleri tarayıcıda düzenler, başka
bir konteyner istemez.

<details>
<summary><b>Bu komut neyi bağlar, hangi kullanıcıyla çalışır</b></summary>

Bu komut **çalıştırdığınız klasörü** sunar - arayüzü açın, dosyalarınız zaten orada.
`/data`, filex'in kendi dizinidir (SQLite veritabanı, arama indeksi, küçük resim önbelleği),
bu yüzden dosya bıraktığınız klasör değil, adlandırılmış bir birimdir; ikisi bilerek ayrı
tutulur. `$PWD` yerine başka bir yer gösterin ya da sonradan yönetim panelinden başka depolar
ekleyin - birkaç üst düzey klasörü olan bir kova (bucket), klasör başına bir depo olarak
tek seferde bağlanabilir (*Depolar → Depo ekle → Birden çok klasörü tek seferde bağla*).

Varsayılan olarak konteyner **root** olarak çalışır, bu yüzden `/data` dizinine yazdıkları
root'a aittir; kendi kullanıcınızla çalıştırmak için `PUID`/`PGID` değişkenlerini ayarlayın
([docs/DOCKER.md](docs/DOCKER.md#which-user-the-container-runs-as)).

</details>

<details>
<summary><b>Docker yok mu? İkili dosyayı çalıştırın</b></summary>

Platformunuzun arşivini
[son sürümden](https://github.com/BRF-Tech/filex/releases/latest) indirin, açın ve ikili
dosyayı çalıştırın ([docs/INSTALLATION.md](docs/INSTALLATION.md#binary)):

```bash
# Download from https://github.com/BRF-Tech/filex/releases
./filex serve
```

```
═══════════════════════════════════════════════════════════════
  filex · self-hosted file manager
═══════════════════════════════════════════════════════════════
  Listening on:   http://0.0.0.0:5212
  Admin UI:       http://0.0.0.0:5212/admin
  Files UI:       http://0.0.0.0:5212/drive
  Embed JS:       http://0.0.0.0:5212/embed.js

  First run detected. Initial admin user created:
    Email:    admin@local
    Password: <printed once>
  Saved to:  ~/.filex/.first-run.txt (mode 0600, shown ONCE)
  Change at: /admin/dashboard?settings=1
═══════════════════════════════════════════════════════════════
```

</details>

Gerçek bir kurulum için Compose yığınları ve bir Helm chart'ı var:
[Compose ya da Helm ile kendi sunucunuzda çalıştırın](#compose-ya-da-helm-ile-kendi-sunucunuzda-çalıştırın).
İmaj [GitHub Packages](https://github.com/BRF-Tech/filex/pkgs/container/filex) üzerindedir.

<br>

# Neden filex

Kendi sunucunuzda çalışan dosya yöneticilerinin çoğu ya **fazla küçük** (yükleme
yapılabilen bir dizin listesi) ya da **fazla büyük** (dosya sekmesi için kurduğunuz koca
bir grup çalışması paketi). filex aradaki boşluğu hedefler. Aşağıdaki tur sekiz bölümden
oluşur; her bölümün ekran görüntüleri altında katlanmıştır. Her özelliğin sınırlarıyla ve
onu anlatan kılavuzla birlikte tam hâli [docs/FEATURES.md](docs/FEATURES.md) belgesindedir.

<br>

## Gezgin

**İnsanların zaten kullanmayı bildiği bir dosya yöneticisi.**

- **Ana sayfa · Dosyalarım · Benimle paylaşılanlar · Paylaştıklarım · Son kullanılanlar ·
  Yıldızlılar · Taslaklar · Çöp kutusu** içeren bir gezinti paneli; liste, ızgara ve galeri
  görünümleri; sekmeler, etiketler, klasör renkleri ve simgeleri ve bir ⌘K paleti.
  Sürüklediğiniz öğeyi bir klasörün üzerinde bekletin, klasör açılır; böylece tek bir
  sürükleme birkaç klasör derine iner. Chromium tabanlı bir tarayıcıda (Chrome, Edge) bir
  klasörü ya da seçimi masaüstünüze sürükleyin, tek bir ZIP olarak gelir.
- Adlarda ve dosyaların içindeki metinde arayın - isteğe bağlı OCR ile taranmış PDF'lerde
  de - ve [aramayı hesabınıza kaydedin](docs/SEARCH.md#saved-searches): her cihazda gezinti
  panelinde bekler, açtığınızda o anda eşleşenleri gösterir.
- Kimin açık olduğunu gösteren avatarlar ve dosya değişiklikleri WebSocket üzerinden canlı
  gelir; yerleşik düzenleyicide birkaç kişi [aynı metni aynı anda yazabilir](docs/E2E-OFFICE.md#texts).
- Ortalığı [kurallar](docs/RULES.md) toplar: bir dosya gelince ya da belirli zamanlarda etiketler,
  kopyalar, taşır, çöp kutusuna atar ya da size haber verir.
- Bir yükleme ya da iki depo arasındaki bir kopyalama ne hızla gittiğini ve ne kadar
  kaldığını söyler; depolar arasındaki bir kopyalama ya da taşıma işlem merkezinden
  duraklatılabilir, sürdürülebilir ya da yeniden denenebilir. Tarayıcının oynatamadığı bir
  video bunu söyler ve onu oynatan uygulamayı önerir.
- Kendi renklerinizle bir tema oluşturup varsayılan yapın: oturum açma sayfası ve herkese
  açık her bağlantı da onu kullanır; telefon da web uygulamasını kurulumunuzun adı ve
  logosuyla kurar.
- İngilizce ve Türkçe yerleşik gelir, diğer diller paket olarak kurulur; arayüz, sağdan
  sola okunan dillerde sağdan sola döner.

Gezginin tüm özellikleri ayrıntısıyla: [docs/FEATURES.md → The explorer](docs/FEATURES.md#the-explorer).

<p align="center"><img src="https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png" alt="filex kabuğu" width="860"></p>

<details>
<summary><b>Gezginin ekran görüntüleri</b> - kabuk, arama, gezinti, etiketler, klasör renkleri, çöp kutusu, çan, temalar, sembolik bağlar, ONLYOFFICE'te CSV</summary>

<table>
<tr>
<td width="50%" valign="top">

![filex kabuğu](https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png)

<sub>Kabuk - herkesin karşılaştığı düzen</sub>

</td>
<td width="50%" valign="top">

![Bir klasörde arama](https://filex.sh/shots/driveshell/driveshell-search-1440.46d7ebc14cf7.png)

<sub>Bu klasörde arama; `⌘K` / `Ctrl K` sorguyu palete devreder</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Gezinti paneli](https://filex.sh/shots/sidenav/sidenav-expanded-1440.bb13987c6fab.png)

<sub>Gezinti paneli - Ana sayfa, Benimle paylaşılanlar, Paylaştıklarım, Son kullanılanlar, Yıldızlılar, Çöp kutusu ve erişebildiğiniz depolar</sub>

</td>
<td width="50%" valign="top">

![Bir şeride daraltılmış](https://filex.sh/shots/sidenav/sidenav-rail-1440.9269e026d29a.png)

<sub>Simge şeridine daraltılmış</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Kişisel etiketler ve ekip etiketleri](https://filex.sh/shots/tags/tags-kinds-1440.60808c86b8b0.png)

<sub>Etiketler - kendi etiketleriniz ya da ekibinizinkiler; bir etiket, onu taşıyan her dosyayı hangi klasörde durursa dursun açar</sub>

</td>
<td width="50%" valign="top">

![Çöp kutusu görünümü](https://filex.sh/shots/sidenav/view-trash-1440.85502b44ac24.png)

<sub>Çöp kutusu - neyin silindiği, nereden geldiği ve gitmesine ne kadar kaldığı</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Kendi renkleri ve amblemleriyle klasörler](https://filex.sh/shots/folderlooks/looks-grid-1440.0a842037fa0b.png)

<sub>Klasör renkleri ve amblemleri - yalnız sizin ya da ekibin; filex saklar ve her görünümde aynı çizer ([Klasör görünümü](docs/thumbnails.md#for-the-person))</sub>

</td>
<td width="50%" valign="top">

![Bir klasörün rengini ve amblemini seçmek](https://filex.sh/shots/folderlooks/look-dialog-1440.126e64eb27c7.png)

<sub>…klasörün sağ tık menüsünden, `folders:look` iznini taşıyan bir uygulamayla ayarlanır</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Okunmamış rozetini taşıyan çan, açık hâlde](https://filex.sh/shots/signing/bell-badge-1440.930526e7a58d.png)

<sub>Çan - üzerinde okunmamışların sayısı, her satır yazdığı yere götürür</sub>

</td>
<td width="50%" valign="top">

![Gezginin üzerinde bildirimlerin tam listesi](https://filex.sh/shots/signing/notifications-list-1440.08b49b0974cb.png)

<sub>Tüm bildirimleriniz, gezginin içinde - yalnızca yöneticiler için değil, herkes için</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Tema düzenleyicisi](https://filex.sh/shots/appearance/theme-editor-1440.419f2214b784.png)

<sub>Görünüm - kendi renklerinizle bir tema oluşturun, siz yazdıkça önizlenir</sub>

</td>
<td width="50%" valign="top">

![İşletmecinin temasını taşıyan gezgin](https://filex.sh/shots/appearance/themed-explorer-1440.e393c1ca900b.png)

<sub>Varsayılan yapıldığında herkesin gezgini onu taşır…</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![İşletmecinin temasını taşıyan oturum açma sayfası](https://filex.sh/shots/appearance/themed-signin-1440.7f72dd2c2bf3.png)

<sub>…oturum açma sayfası da, henüz kimse oturum açmadan</sub>

</td>
<td width="50%" valign="top">

![Deponun dışına çıkan bir sembolik bağ, rozetli](https://filex.sh/shots/symlinks/symlink-badge-1440.0a5d59ef0b6a.png)

<sub>filex'in izlemeyeceği bir sembolik bağ bunu söyler - listede, ayrıntılarında da sözle</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Noktalı virgülle ayrılmış bir CSV, ONLYOFFICE'in hesap tablosunda açık](https://filex.sh/shots/csvoffice/csv-view-1440.0c715f301d3f.png)

<sub>Bir `.csv` dosyası, ONLYOFFICE bağlıysa onun hesap tablosunda açılır - önce görüntülenir, ayırıcı soran iletişim kutusu da çıkmaz: dosyanın kendi ayırıcısı iletilir ([CSV dosyaları](docs/ONLYOFFICE.md#csv-files))</sub>

</td>
<td width="50%" valign="top">

![CSV, ONLYOFFICE'in düzenleyicisinde, kaydedilince nelerin kaldığını söyleyen notla birlikte](https://filex.sh/shots/csvoffice/csv-edit-1440.f21057ebf5e3.png)

<sub>…ve CSV olarak kaydedilince nelerin kaldığını söyleyen düzenleyicisi; dosya aynı türden bir CSV olarak geri döner, kimsenin değiştirmediği hücreler de metnini korur - `007`, `007` kalır ([kimsenin değiştirmediği hücreler](docs/ONLYOFFICE.md#cells-nobody-changed-keep-their-text))</sub>

</td>
</tr>
</table>

</details>

<br>

## Depolama ve protokoller

**Her depo tek bir ağaçta, o ağaç da her şeyden erişilebilir.**

- Yerel diskleri, S3'ü, FTP'yi, SFTP'yi, WebDAV'ı ve SMB/NAS paylaşımlarını yan yana bağlayın;
  birinde kopyalayın ya da kesin, ötekinde yapıştırın. filex'le birlikte gelmeyen bir depo için
  yönetim panelinden ya da bir uygulama mağazasının bağlantısından bir eklenti kurun.
- filex'in haberi olmadan yazılan da görünür: yerel bir klasör canlı izlenir, yani NAS'ın
  paylaşımının ya da başka bir uygulamanın oraya yazdığı, bir sonraki taramada değil, klasörü
  açıldığında listelenir; disk başka bir makinedeyse orada [filex-watch](docs/FILEX-WATCH.md)
  çalışır ve değişen klasörleri saniyeler içinde bildirir.
- Aynı ağaca **S3**, **SFTP**, **FTPS**, **NFSv3** ve **WebDAV** olarak erişin: `rclone`,
  `restic`, `aws s3`, WinSCP ya da FileZilla'yı ona yöneltin. Aynı filex izinleri (kişi, grup
  ve klasör bazında), çöp kutusu, sürüm geçmişi ve kota web arayüzündeki gibi geçerlidir ve
  Excel ya da Word'ün orada dosyanın yerine koyarak kaydettiği bir belge geçmişini korur;
  diskteki POSIX izin bitleri ve ACL'ler filex kullanıcılarına eşlenmez. Tek bir klasörle
  sınırlanan bir API anahtarı bir istemciyi (bir yedekleme aracını, bir emülatörün kayıt
  eşitlemesini) bu protokollerin hepsinde o klasörde tutar; bir S3 anahtarı da kendine ait
  bir bucket bekleyen bir uygulama için o klasörü kendi adını taşıyan ayrı bir bucket olarak
  gösterebilir.
- `filex mount` uzak bir sunucuyu sıradan HTTPS üzerinden bağlar: Linux'ta ve macOS'ta bir
  klasör, Windows'ta bir sürücü harfi olarak; [kurulacak bir şey yoktur](docs/CLI.md#how-the-drive-is-attached).
  Dosya hep sunucudaki güncel sürümüyle açılır; orada birinin açık tuttuğu bir belge
  [onu kimin düzenlediğini](docs/CLI.md#who-is-editing-a-document) söyler ve kaydettiğinizde
  sunucuda başkasının daha yeni sürümü varsa [ikisi de kalır](docs/CLI.md#files-other-people-work-on),
  Word ve Excel'den kaydederken de. Uçtan uca şifreli bir klasör
  [orada parolasıyla açılır](docs/CLI.md#encrypted-folders-on-the-drive) ve yalnız sizin
  bilgisayarınızda çözülür. [Henüz sunucuya ulaşmamış olanı](docs/CLI.md#is-everything-on-the-server) her zaman
  görürsünüz; bir çökmenin yarıda bıraktığı da geri getirilebilir.

Depolama ve protokollerin tüm özellikleri ayrıntısıyla: [docs/FEATURES.md → Storage and protocols](docs/FEATURES.md#storage-and-protocols).

<p align="center"><img src="https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png" alt="Nasıl bağlanılır" width="860"></p>

<details>
<summary><b>Depolama ve protokollerin ekran görüntüleri</b> - bağlantı kılavuzları, API anahtarları, bir depolama eklentisi ve filex-watch</summary>

<table>
<tr>
<td width="50%" valign="top">

![Nasıl bağlanılır](https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png)

<sub>Bağlantılar - kılavuzlar, *sizin* kurulumunuzdan üretilir</sub>

</td>
<td width="50%" valign="top">

![API anahtarları](https://filex.sh/shots/sidenav/apikeys-minted-1440.5289785272ff.png)

<sub>API anahtarları - kendinizinkini oluşturun, gezginde ya da gömülü bir gezginde (bir kişinin oturumuyla ya da API anahtarıyla; tek bir ortak *uygulama* API anahtarıyla vekil sunucu üzerinden çalışan gömülü bir gezginde bu öğe yer almaz)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bağlantı kılavuzu](https://filex.sh/shots/connections-guide.c1e1ebac0b3f.png)

<sub>filex'e her şeyden erişmek - S3, SFTP, FTPS, NFS, WebDAV. Her komut *sizin* kurulumunuzdan üretilir</sub>

</td>
<td width="50%" valign="top">

![Eklentiler](https://filex.sh/shots/admin-plugins.5cbcbc39bd8c.png)

<sub>filex'le birlikte gelmeyen bir depo - **Eklentiler → Depolama eklentileri** sayfasında eklenti olarak kurulur, yapılandırma formunu kendisi tanımlar</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bir deponun sayfasındaki filex-watch kartı: yalnız bir kez gösterilen anahtar ve ajanı kuran komutlar](https://filex.sh/shots/filexwatch/filex-watch-key-1440.64f0c29c10da.png)

<sub>filex-watch - bir deponun diskinin sahibi olan makine için bir anahtar, yalnız bir kez gösterilir; ajanı Linux, Docker, Windows ya da macOS'a kuran komutlarla birlikte</sub>

</td>
<td width="50%" valign="top">

![Ajanı duyulmuş filex-watch kartı: sürümü, makinesi, klasörü ve son bildirimi](https://filex.sh/shots/filexwatch/filex-watch-1440.7e366ab5405b.png)

<sub>Ajan bildirmeye başlayınca aynı kart: her makinenin ajanının en son ne dediği ve ne zaman</sub>

</td>
</tr>
</table>

</details>

<br>

## Paylaşım ve koruma

**Sınırlayıp iptal edebileceğiniz bir bağlantıyla paylaşın. Yanlış bir silmeyi ya da yanlış bir üzerine yazmayı geri alın.**

- PIN'li, son kullanma tarihli, indirme limitli ve isterseniz ilk indirmede bildirim veren
  herkese açık bağlantılar, gelmesi gerekenler için dosya istekleri ve **yükleyiciler**:
  ShareX, curl ya da bir betik için, dosyaları tek bir klasöre bırakıp her birine bir
  bağlantıyla yanıt veren bir anahtar. **Paylaştıklarım**, oluşturduğunuz her bağlantıyı
  kopyalamanız ya da iptal etmeniz için listeler.
- Bir klasörü bir kişiyle ya da bir grupla paylaşın, klasör onların **Benimle
  paylaşılanlar** görünümünde belirir; ya da deponun **Erişim** bölümünden onlara deponun
  tamamını verin. İkisi de bütün protokollerde birden geçerlidir; klasör yeniden
  adlandırılınca, taşınınca ya da silinince erişim de onunla gider. Bunun için deponun
  **Öğe bazlı erişim denetimi (RBAC)** ayarı açık olmalıdır: yeni bir depo bu ayar açık
  olarak başlar, önceki bir sürümle oluşturulmuş bir depo ise ayarını korur.
- Silmeler geri alınabilir, yazmalar anlık kopya bırakır; ikisi de zaten bağladığınız deponun
  içinde durur. Çöp kutusunu kim boşaltırsa boşaltsın, silinen ya da üzerine yazılan hiçbir şey
  [30 gün](docs/TRASH-VERSIONING.md#the-protection-period) boyunca kalıcı olarak gitmez; bir yönetici
  bir klasörü ya da bütün bir depoyu [önceki bir âna döndürebilir](docs/ADMIN-PANEL.md#rewind).
- Her dosyanın, yazılırken kaydedilen bir [SHA-256](docs/UPLOADS.md#checksums) değeri vardır;
  bozuk gelen bir yükleme hiçbir şeyin yerini almadan reddedilir.
- Uçtan uca şifreli klasörler: kendi cihazınızda şifrelenir, sunucu hiçbir zaman bir anahtar
  almaz. Tarayıcıda, masaüstü uygulamasında ve Windows, macOS ve Linux'ta sürücü olarak
  açılır; orada birkaç kişi tek bir metni birlikte yazabilir. İzin verdiğiniz bir uygulama böyle bir dosyayı tarayıcınızda düzenler:
  tarayıcınız dosyayı uygulama için çözer ve kaydettiğini yeniden şifreler. Yazılan her
  dosyanın isteğe bağlı ClamAV taraması ve isteğe bağlı bir
  [diskte hasar gören dosya denetimi](docs/PROTECTION.md#damaged-file-check).

Paylaşım ve korumanın tüm özellikleri ayrıntısıyla: [docs/FEATURES.md → Sharing and protection](docs/FEATURES.md#sharing-and-protection).

<p align="center"><img src="https://filex.sh/shots/public-share.10cfbdafd520.png" alt="Herkese açık bir paylaşım bağlantısı, alıcısının gördüğü hâliyle" width="860"></p>

<details>
<summary><b>Paylaşım ve korumanın ekran görüntüleri</b> - Paylaş iletişim kutusu, alıcının gördüğü, Paylaştıklarım, kim şifreleyebilir, yükleyiciler, e-posta ve sayfa şablonları, dosya etkinliği kaydı</summary>

<table>
<tr>
<td width="50%" valign="top">

![Paylaşım iletişim kutusu](https://filex.sh/shots/share-modal.9ef8dfe4f3f5.png)

<sub>Paylaşım - PIN, son kullanma tarihi, indirme limiti, tek satırlık `curl`</sub>

</td>
<td width="50%" valign="top">

![Markdown görüntüleyici](https://filex.sh/shots/viewer-markdown.1789ecdcfbc5.png)

<sub>Markdown görüntüleyici</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Herkese açık bir paylaşım bağlantısı, alıcısının gördüğü hâliyle](https://filex.sh/shots/public-share.10cfbdafd520.png)

<sub>…ve karşı taraftaki kişinin açtığı şey. filex'in dışarıya dönük TEK bir ekranı vardır - paylaşılan bir dosya, bir klasör, bir dosya isteği, bir uygulamanın imzalama sayfası ve bunlardan herhangi birinin önündeki PIN, hepsi bu sayfadır, kurulumunuzun adıyla</sub>

</td>
<td width="50%" valign="top">

![Paylaştıklarım, bir satırın İşlemler menüsü açık](https://filex.sh/shots/signing/my-shares-1440.6f8676cbb555.png)

<sub>Paylaştıklarım - oluşturduğunuz bağlantılar ve birine iletmeniz gerektiğinde bunların PIN'leri</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Yönetim → Paylaşımlar, bir satırın İşlemler menüsü açık](https://filex.sh/shots/signing/admin-table-actions-1440.a22ecff8e208.png)

<sub>Her yönetim tablosu - satır başına sabitlenmiş tek bir **İşlemler** menüsü, gezgindeki ⋮ ile açılan menünün aynısı</sub>

</td>
<td width="50%" valign="top">

![Yönetim → Şifreleme: onay politikası ve bekleyen üç istek](https://filex.sh/shots/encryption/admin-encryption-1440.05d9aab27f49.png)

<sub>Kim şifreleyebilir - kapalı, yalnız yöneticiler, rolü izin veren herkes ya da yönetici onayıyla; bekleyen istekler, kimin neden istediğiyle birlikte ([kim şifreleyebilir](docs/E2E-ENCRYPTION.md#who-may-encrypt))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Şifreli klasör isteği, gerekçesiyle](https://filex.sh/shots/encryption/request-new-folder.e74894fba30f.png)

<sub>…ve isteyen kişinin tarafı: Yeni klasör iletişim kutusunun açtığı istek - bir yöneticiden, gerekçesiyle birlikte, tek bir yeni şifreli klasör</sub>

</td>
<td width="50%" valign="top">

![Bir yükleyicinin yalnız bir kez gösterilen anahtarı, ShareX ayarlarını indir düğmesi ve curl satırıyla](https://filex.sh/shots/uploaders/uploaders-key-dark-1440.7fa96222d424.png)

<sub>Yükleyiciler - ShareX, curl ya da bir betik için yalnız bir kez gösterilen bir anahtar: ShareX'in ayar dosyası sizin için hazırlanır, her yükleme de herkese açık ya da gizli bir bağlantı ve bir silme bağlantısıyla yanıtlanır ([docs/UPLOADERS.md](docs/UPLOADERS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Yönetim, Ayarlar, Şablonlar: paylaşım e-postasının kod düzenleyicideki kaynağı ve sunucunun oluşturduğu önizleme](https://filex.sh/shots/templates/templates-editor-dark-1440.2406b310bff8.png)

<sub>Şablonlar - filex'in gönderdiği her e-posta ve bir bağlantının açtığı her sayfa, canlı önizleme ve deneme e-postasıyla yeniden yazabileceğiniz HTML ve CSS'tir; bir kiracının yöneticisi kendi kiracısınınkileri yeniden yazar, düzenlenmiş bir şablon yalıtım alanında çalışır ve betik taşımaz ([docs/TEMPLATES.md](docs/TEMPLATES.md))</sub>

</td>
<td width="50%" valign="top">

![Yönetim → Dosya etkinliği: oluşturulan bir klasör; oluşturulan, yeniden adlandırılan, bir API anahtarıyla indirilen, WebDAV üzerinden yazılan ve çöp kutusuna taşınan dosyalar](https://filex.sh/shots/fileactivity/file-activity-1440.4f616063df39.png)

<sub>Dosya etkinliği - her protokolde oluşturulan, değiştirilen, taşınan, silinen ya da indirilen her dosya ve verilen ya da geri alınan her erişim için bir satır: kim, hangi anahtar ya da bağlantıyla ve nereden; süzülür, CSV olarak dışa aktarılır, bir kiracının yöneticisi de kendi kiracısının satırlarını okur ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md#file-activity))</sub>

</td>
</tr>
</table>

</details>

<br>

## Kişiler ve erişim

**İnsanların zaten sahip olduğu hesaplar ve her birine tek bir rol.**

- Yerel bir parola, OIDC, LDAP / Active Directory, kimlik doğrulayan bir vekil sunucu ya da
  filex'in çalıştığı makinedeki Windows veya Linux hesabıyla oturum açın. Yeni bir hesap,
  seçtiğiniz rol, gruplar, depo ve kotayla ya da kendine ait bir klasörle başlar; oturum açma
  sayfasındaki kayıt siz açana dek kapalıdır, açınca da sizin onayınızı ve bir e-posta
  doğrulamasını bekler.
- Herkesin tek bir rolü vardır - Yönetici, Kullanıcı, İzleyici ya da sizin tanımladığınız
  bir rol - ve roller adlandırılmış izinlerden oluşur. Gruplar, bir deponun tamamına kadar
  klasör erişimi ve bir rol taşır, dizininizin gruplarını izleyebilir; kişiye özel istisnalar
  rolün önüne geçer.
- Parola tahmin etmek yavaştır: yanlış parolalar web formunda, WebDAV'da, FTPS'te ve SFTP'de
  aynı şekilde hesap başına ve adres başına sayılır; oturum açmayı, bir bağlantının PIN'ini ve
  bir dosya isteğinin yüklemesini bir bot doğrulaması (Cloudflare Turnstile ya da reCAPTCHA)
  koruyabilir. Hesabınıza bir telefon, bir bilgisayar ya da bir uygulama bağlanınca size
  haber verilir; yeni bir e-posta adresi de ancak
  [sahibi onu doğruladıktan sonra](docs/SSO.md#changing-an-email-address) geçerli olur.
- Tasarımı gereği çok kiracılı, tek bir anahtarın ardında: her kiracının kendi oturum açma
  sağlayıcıları, kendi alan adı ve sertifikası ve bütün hesapları için ortak bir
  [depolama kotası](docs/QUOTAS.md) vardır. Kiracı ilk yöneticisini paneldeki kendi
  sayfasından alır ve kendini yönetir: liste verdiyseniz yalnızca
  [izin verdiğiniz e-posta alan adlarındaki](docs/TENANT-ADMIN.md#allowed-email-domains)
  kişileri ekler, kurduğunuz uygulamalara
  [kendi ayarlarını](docs/MULTI-TENANCY.md#apps-in-a-tenant) verir ya da birini kapatır.
  Anahtar kapalıyken hiçbir ekran bir kiracı göstermez.

Kişiler ve erişimle ilgili tüm özellikler ayrıntısıyla: [docs/FEATURES.md → People and access](docs/FEATURES.md#people-and-access).

<p align="center"><img src="https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png" alt="Yönetim → Roller: yerleşik roller ve iki özel rol" width="860"></p>

<details>
<summary><b>Kişiler ve erişimin ekran görüntüleri</b> - roller, gruplar, giriş güvenliği, kilitli bir hesap, bot koruması, yönetim paneli ve menüsü</summary>

<table>
<tr>
<td width="50%" valign="top">

![Yönetim → Roller: yerleşik roller ve iki özel rol](https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png)

<sub>Roller - Yönetici, Kullanıcı, İzleyici ve kendi rolleriniz: her birinin kimde olduğu, neye izin verdiği, klasöre göre nerede farklılaştığı, sınırları ([docs/PERMISSIONS.md](docs/PERMISSIONS.md))</sub>

</td>
<td width="50%" valign="top">

![Yönetim → Gruplar](https://filex.sh/shots/groups/groups-list-1440.8e0f1942b237.png)

<sub>Gruplar - klasör erişimi ve bir rolü olan adlandırılmış kişi kümeleri; üyeler elle eklenir ya da oturum açmanın taşıdığı gruplarla eşitlenir ([docs/GROUPS.md](docs/GROUPS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bir klasörü bir grupla paylaşmak](https://filex.sh/shots/groups/share-group-1440.31c2a81e1eeb.png)

<sub>Bir klasörü kişilerin yanında bir grupla paylaşmak - Sahip seviyesi tek tıkla verilmez, iletişim kutusunda istenir</sub>

</td>
<td width="50%" valign="top">

![Yönetim → Giriş güvenliği](https://filex.sh/shots/loginsecurity/login-security-1440.41a6ca41ee53.png)

<sub>Giriş güvenliği - giriş denemesi sınırı ve hiç sayılmayan izinli adresler; güvenilir vekil sunucular, kilitler ve oturum açma olayları aynı sayfada devam eder ([giriş denemesi sınırları](docs/CONFIGURATION.md#sign-in-attempt-limits))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Kilitli bir hesapta oturum açma formu](https://filex.sh/shots/loginsecurity/login-locked-1440.48bebf57190f.png)

<sub>…ve kilitli bir hesabın oturum açma formunun söylediği; düğmesinde kilidin kalan süresi geri sayar</sub>

</td>
<td width="50%" valign="top">

![Yönetim paneli](https://filex.sh/shots/admin-dashboard.931353a02c7c.png)

<sub>Yönetim paneli</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Yönetim → Bot koruması, karanlık temada](https://filex.sh/shots/botprotection/bot-protection-dark-1440.6c9826826cee.png)

<sub>Bot koruması - Cloudflare Turnstile ya da Google reCAPTCHA, anahtarları ve koruduğu formlar; sağlayıcıya ulaşılamazsa tarayıcı onun yerine kısa bir iş ispatı yapar ([docs/BOT-PROTECTION.md](docs/BOT-PROTECTION.md))</sub>

</td>
<td width="50%" valign="top">

![Düğmesinin üstünde bot doğrulamasıyla oturum açma formu](https://filex.sh/shots/botprotection/login-captcha-dark-1440.96975b6129b8.png)

<sub>…ve düğmesinin üstünde bot doğrulamasıyla oturum açma formu</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Demo açılış sayfası](https://filex.sh/shots/demo-landing.43f697a7238b.png)

<sub>Demo açılış sayfası</sub>

</td>
<td width="50%" valign="top">

![Yönetim menüsünün Ayarlar paneli, Yönetim → Ayarlar → Genel sayfasının üzerinde açık](https://filex.sh/shots/megamenu/settings-panel-1440.e2ff1c07905c.png)

<sub>Yönetim menüsü - bütün sayfalar dört panelde, **Dosyalar ve depolama**, **Kişiler**, **Ayarlar** (Genel, Güvenlik ve veri, Dosya işleme ve entegrasyonlar) ve **Bakım ve kayıtlar**, her sayfanın altında kısa bir satırla; telefonda aynı sayfalar bir çekmecede yer alır ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md))</sub>

</td>
</tr>
</table>

</details>

<br>

## Masaüstü uygulaması ve CLI

**Bilgisayarınızdaki klasörler sunucuyla canlı olarak eşitlenmiş kalır.**

- Bir Windows, Linux ve macOS (Apple Silicon) uygulaması: bir pencerede aynı gezgin, birden
  çok hesap ya da kiracı yan yana.
- Bir klasöre sağ tıklayın → **Bilgisayarda tut**; klasör iki yönde de, yaklaşık bir
  saniyede sunucuyla eşitlenmiş kalır. **Bu klasörü eşitle…** aynısını seçtiğiniz bir klasöre
  yapar, **Bu dosyayı eşitle…** ise bir ayar dosyası gibi tek bir dosyayı ait olduğu yerde
  eşitler. Gerisi pencerede yalnızca çevrimiçi kalır. Sunucuya ulaşılamadığında pencere
  [bu bilgisayarda tutulanları açar](docs/DESKTOP.md#without-the-server); orada
  dosya ekler, adını değiştirir, taşır ve silersiniz, hepsi sunucu dönünce gönderilir.
- Windows'ta **Files On-Demand** (istek üzerine dosyalar): bir depo Dosya Gezgini'nde görünür;
  her dosya listelenir, siz açana dek hiçbiri inmez. *Her zaman bu cihazda tut* ve *Yer aç*
  OneDrive'daki gibi çalışır ([nasıl](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)). Uygulama üç sistemde
  de sunucuyu [bir sürücü olarak](docs/DESKTOP.md#mounting-the-server-as-a-drive) bağlar ve neyin hâlâ
  yüklendiğini gösterir.
- Tarayıcınız üzerinden oturum açar, böylece SSO ve MFA web'deki gibi davranır; kendi
  diskinizdeki Office belgelerini sunucunuzun çalıştırdığı düzenleyicide açar, sunucularınızdan
  birindeki bir uygulamanın açtığı her türden dosyayı da.
- Dosya yöneticinizin sağ tık menüsündeki **filex'e gönder**, dosyaları ve klasörleri
  seçtiğiniz klasöre yükler ([yeri](docs/DESKTOP.md#send-to-filex-from-your-file-manager)).
- Ekransız makinelere aynı motor gelir: `filex sync` ve `filex client`.

Microsoft Store'dan (Windows 10/11) ya da Snap Store'dan (Ubuntu ve snapd bulunan diğer
Linux dağıtımları) **kurun**:

<p>
<a href="https://apps.microsoft.com/detail/9PKXDJLVZWXW"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/ms-store-light.svg"><img src="docs/badges/ms-store-dark.svg" alt="Microsoft Store'dan indirin" height="52"></picture></a>&nbsp;&nbsp;&nbsp;
<a href="https://snapcraft.io/filex-app"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/snap-store-white.svg"><img src="docs/badges/snap-store-black.svg" alt="Snap Store'dan edinin" height="52"></picture></a>
</p>

ya da bir paket yöneticisiyle:

```bash
brew install brf-tech/filex/filex-app       # macOS 13+ (Apple Silicon), Homebrew tap BRF-Tech/homebrew-filex
sudo snap install filex-app                 # the same snap as the badge above
winget install BRFTech.filex-app            # Windows 10/11, x64 and arm64: the installer from the release
```

**Android** - [Android için filex](https://github.com/BRF-Tech/filex-mobile) (beta): sunucunuz telefonunuzda; parmak izi kilidi, çevrimdışı dosyalar ve "Share to filex". Obtainium ile ya da APK'yla kurulur. 0.2.0-beta.2'den sonraki sürümler, filex'inizin gösterdiği kodu okutarak oturum açabilir (*Kullanıcı ayarları → Cihazlar*).

<details>
<summary><b>Kurulum ve CLI hakkında daha fazlası</b> - Store derlemesi, winget, sürüm indirmeleri, Linux, arm64, istemci komutları</summary>

Store derlemesi (*filex File Manager*), kod imzalı tek Windows kopyasıdır - onu Microsoft
imzalar - ve Store onu güncel tutar. `winget install BRFTech.filex-app` ise sürümdeki
Windows kurulum programını kurar; o da sonra kendini günceller. Kurulum programı, taşınabilir `.exe`, AppImage, `.deb`, `.rpm` ve `.dmg`
[son sürüme](https://github.com/BRF-Tech/filex/releases/latest) eklidir - henüz kod imzalı
değil; Windows kurulum programında bir SmartScreen uyarısı bekleyin. Ayrıntılar:
[docs/DESKTOP.md](docs/DESKTOP.md). Yalnızca CLI: `brew install brf-tech/filex/filex`,
Windows'ta ise `winget install BRFTech.filex` ([docs/CLI.md](docs/CLI.md)).

Linux'ta `.deb` ve `.rpm` paketleri hiçbir şey gerektirmez; Ubuntu 23.10 ve sonrasında
AppImage tek seferlik bir AppArmor profili ister
([AppImage on recent Ubuntu](docs/DESKTOP.md#appimage-on-recent-ubuntu)), Snap ise snap'in
katı kısıtlaması içinde çalışır
([The snap and the sandbox](docs/DESKTOP.md#the-snap-and-the-sandbox)). Her sürüm arm64 için
de derlenir: sunucu, imajlar ve Linux'ta, Windows on Arm'da ve Apple Silicon'da masaüstü
uygulaması ([docs/INSTALLATION.md → ARM (arm64)](docs/INSTALLATION.md#arm-arm64)).
Uygulamanın yaptığı her şey: [docs/FEATURES.md → Desktop app, phone and CLI](docs/FEATURES.md#desktop-app-phone-and-cli).

Aynı ikili dosya ayrıca sunucular, betikler ve ekransız makineler için bir istemcidir:

```bash
filex client login --url https://files.example.com
filex client upload build/report.pdf docs://ci-artifacts/
filex client mv docs://ci-artifacts/report.pdf archive://2026/   # across storages, waits for the job
filex client run convert convert docs://data/table.csv --param target=xlsx

filex sync add ~/Documents/work docs://work   # the engine the desktop app uses
filex sync run --watch 30s
```

Bkz. [docs/CLI.md](docs/CLI.md) ve [docs/SYNC.md](docs/SYNC.md). Kendinden imzalı sertifikası
olan bir sunucu için `filex client login --insecure-skip-tls-verify` bu tercihi yalnız o adres
için saklar; masaüstü uygulamasında aynısı oturum açarken **Gelişmiş** altındadır. Güvenli
değildir; daha iyi yol sertifikaya güvenmektir
([A server with a self-signed certificate](docs/CLI.md#a-server-with-a-self-signed-certificate)).
HTTPS'i hiç olmayan bir sunucu, `localhost` dışında, yalnız sizin yazdığınız özel bir IPv4
adresinde (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` ya da Tailscale'in kullandığı
paylaşımlı `100.64.0.0/10`) ve ancak uyarıyı okuyup onayladıktan sonra kabul edilir: düz HTTP
ne dosyalarınızı ne de oturum açmanızı şifreler
([docs/DESKTOP.md → Signing in](docs/DESKTOP.md#signing-in)).

</details>

<br>

## Uygulamanıza gömün

**Kendi ürününüzün içinde gerçek bir dosya yöneticisi.**

Aynı arayüz bir Vue 3 bileşeni, bir React bileşeni ve çatıdan bağımsız bir
`<filex-explorer>` web bileşeni olarak gelir ve kendi filex sunucunuza dayanır.
Sınırlandırılmış bir API anahtarı onu kiracıya özel bir klasöre kilitler; bunu bileşen
değil, arka uç uygular. Web bileşeni iki satırdır:

```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>
<filex-explorer api-base="http://localhost:5212" sidenav connections ui-profile="simple"></filex-explorer>
```

<p align="center"><img src="https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png" alt="Gömülü web bileşeni" width="860"></p>

<details>
<summary><b>Vue 3 ve React</b> - öteki iki sarmalayıcı ve ayrıntıların nerede olduğu</summary>

### Vue 3
```bash
pnpm add @brftech/filex-core
```
```vue
<script setup>
import { FileExplorer } from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
</script>
<template>
  <FileExplorer :config="{ apiBase: 'http://localhost:5212', auth: { kind: 'bearer', token: '…' } }" />
</template>
```

### React
```bash
pnpm add @brftech/filex-react
```
```jsx
import { FileManager } from '@brftech/filex-react';
<FileManager config={{ apiBase: 'http://localhost:5212' }} onError={(e) => console.error(e)} />
```

Stiller, paketleyiciler, `sidenav` / `connections` / `ui-profile` öznitelikleri,
[sayfasını dolduran](docs/INTEGRATION.md#size-and-frame) ve ona açık mı koyu mu olduğunu
bildiren bir gezgin, gömülü gezginin konuştuğu dil (ziyaretçisinin dili, kendi Dil ayarıyla),
çok kiracılı barındıran uygulamalar için sınırlandırılmış API anahtarları, başka bir
kökenden gelen oturum çerezi, bir uygulamadan yazdırma, sayfanızın çerçevesi içinde tek
oturum açma, bir uygulamanızın **İzin ver** ile kişinin kendi anahtarını bağlaması ve bir
kabuğun kendi indirmeleri, paylaşım menüsü, yüklemeleri ve Geri düğmesi
([Android uygulamasının kullandığı kancalar](docs/INTEGRATION.md#4i-a-shell-around-the-explorer-download-share-and-back)):
[docs/INTEGRATION.md](docs/INTEGRATION.md); özeti
[docs/FEATURES.md → Embedding](docs/FEATURES.md#embedding) içinde. ⚠ Paketleri ve sunucuyu
aynı sürümde tutun ([docs/API.md](docs/API.md)).

<table>
<tr>
<td width="50%" valign="top">

![Benimle paylaşılanlar](https://filex.sh/shots/sidenav/view-shared-1440.701985f25b9e.png)

<sub>Benimle paylaşılanlar - başkalarının size yetki verdiği klasörler, bağlama talimatı yok</sub>

</td>
<td width="50%" valign="top">

![Gömülü web bileşeni](https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png)

<sub>Başka bir ürünün sayfasına gömülü</sub>

</td>
</tr>
</table>

</details>

<br>

## Uygulamalar

**Dosyalarla yapılacak yeni işler, tam olarak onayladığınız izinlerle.**

Bir uygulama, filex'in içinde bir yalıtım alanında çalışan bir WebAssembly modülü,
yalıtılmış bir çerçevede kendi arayüzü ya da ikisi birdendir. Onu bir mağaza
bağlantısından ya da GitHub adresinden kurarsınız, istediği her izni okursunuz ve hiçbir
şey kendini güncellemez. filex'inizin kişileri güvenilen bir mağazaya **Uygulama mağazası**
ekranında göz atıp sizden bir uygulama ya da depolama eklentisi isteyebilir. Örnek mağaza
[filex Apps](https://apps.filex.sh) da açık kaynaklıdır ([BRF-Tech/filex-apps](https://github.com/BRF-Tech/filex-apps)):
isteyen kendi mağazasını işletebilir. Yedi uygulama herkese açık repo olarak gelir:

| Uygulama | Ne ekler |
|---|---|
| [e-İmza](https://github.com/BRF-Tech/filex-sign) | Bir PDF'i imzalayın ya da başkalarından imzalamalarını isteyin: bu filex kurulumundaki kişiler filex'in içinde imzalar, diğer herkes varsayılan olarak PIN arkasında duran özel bir bağlantıyla |
| [Dönüştür](https://github.com/BRF-Tech/filex-convert) | Herhangi bir dosyada ya da seçimde **Dönüştür…**: görseller, video, ses, belgeler, e-kitaplar, arşivler, veri, altyazılar ve yazı tipleri |
| [Ofis düzenleyici](https://github.com/BRF-Tech/filex-office-editor) | Word, Excel ve PowerPoint belgeleri ONLYOFFICE düzenleyicisinde, tarayıcıda ve Document Server olmadan; filex 0.56 için yapılan 0.2.0 ve 0.3.0 sürümleri şifreli klasörleri ve aynı anda birkaç kişiyle düzenlemeyi ekler; filex 0.57 için yapılan 0.4.0 bir Document Server'ın açtığı her türü (`.doc`, `.xls`, `.ppt`, `.csv`...) açar ve filex'in sunucuda ofis küçük resimleri ve dönüşümleri için çalıştırdığı bir ofis motoru getirir ([docs/OFFICE-EDITOR.md](docs/OFFICE-EDITOR.md), [docs/ONLYOFFICE.md](docs/ONLYOFFICE.md#the-office-engine-without-a-document-server)) |
| [filextext](https://github.com/BRF-Tech/filextext-app) | Tek bir `.fxtxt` dosyasında uçtan uca şifreli bir metin çalışma alanı |
| [draw.io](https://github.com/BRF-Tech/filex-drawio) | `.drawio` ve `.dio` dosyalarında draw.io diyagram düzenleyicisi |
| [Video oynatıcı](https://github.com/BRF-Tech/filex-video) | Videoları oynatır, tarayıcının oynatamadıklarını da (bir kameranın 4:2:2 10-bit HEVC kayıtları, ProRes, MXF, AVCHD, AVI, WMV): olduğu gibi ya da siz izlerken sunucunun ffmpeg'iyle dönüştürülerek, varsa ekran kartında ([GPU kurulumu](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| [Klasör renkleri](https://github.com/BRF-Tech/filex-folder-colors) | Bir ya da birkaç klasörde **Klasör rengi…**: bir renk ve bir simge (filex'in simgelerinden biri ya da kendi SVG'niz), yalnız sizin için ya da klasörü gören herkes için; görünümü filex saklar ve her görünümde aynı çizer |

İzin verdiğiniz bir uygulama bir dosyayı başkalarıyla **birlikte** düzenleyebilir - filex
kişilerin değişikliklerini okumadan tek bir sıraya koyup aktarır, yalnız okuyabilen kişi de
canlı izler - ve **şifreli bir klasördeki** bir dosyayı açabilir; tarayıcınız dosyayı
uygulama için çözer ve kaydedilmeden önce yeniden şifreler.

Bir uygulama, açıldığı videoyu **akış** olarak oynatabilir: olduğu gibi ya da oynarken
sunucunun ffmpeg'iyle dönüştürülerek. İzin verdiğiniz yerde uygulamanın görüntüleyicisi,
paylaşılan bir dosyayı doğrudan **paylaşım bağlantısının sayfasında**, bağlantıya sahip olan
herkes için açar; bağlantının bütün kuralları geçerli kalır
([docs/APP-PLUGINS.md → A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063),
[uygulama yazarları için](docs/APP-PLUGINS-API.md#streaming-media-mediastream-063)).

Bir uygulama çalışmadan önce bir kez kurulmayı da isteyebilir - kendi soruları, yanıt
verdiği adresler, kimin kullanabileceği - filex'in veritabanının yanında kendine ait küçük bir
veri deposu tutabilir ve kendine ait herkese açık adreslere yanıt verebilir. **Bağlantı
kısaltıcı** rolünü taşıyan bir uygulama bağlantıları kısaltır: paylaşım penceresinde, dosya
isteklerinde, Paylaştıklarım'da ve bir yükleyicinin her yüklemesinde **Kısa bağlantı al**,
uygulama izin veriyorsa kendi seçtiğiniz bir kodla
([docs/APP-PLUGINS.md → Short links](docs/APP-PLUGINS.md#short-links),
[uygulama yazarları için](docs/APP-PLUGINS-API.md#public-routes-060)).

Dil paketi de bir uygulamadır: İspanyolca, Almanca ve Fransızca örnek olarak gelir.

Birkaç dakikada bir uygulama kurun: [docs/APP-PLUGINS.md → Install one](docs/APP-PLUGINS.md#install-one). Uygulamaların tüm özellikleri ayrıntısıyla: [docs/FEATURES.md → Apps](docs/FEATURES.md#apps).

<p align="center"><img src="https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png" alt="Kutuları belgeye yerleştirme" width="860"></p>

<details>
<summary><b>Uygulamaların ekran görüntüleri</b> - baştan sona bir imza isteği, bir uygulama kurmak, dönüştürücü, kendi arayüzü olan bir uygulama, birlikte düzenleme, bir uygulamada şifreli klasördeki bir dosya, bir dil paketi, Varsayılan uygulamalar, mağazadan kurmak, bir uygulamanın kurulum sihirbazı, kısa bağlantılar</summary>

Dana, aynı filex kurulumundaki bir iş arkadaşından ve kurulumun dışındaki bir iş ortağından
bir sözleşmeyi imzalamalarını ister. Uygulama [e-İmza](https://github.com/BRF-Tech/filex-sign);
her ekranı filex çizer, iş ortağının aldığı bağlantı da sıradan bir paylaşımdır.

<table>
<tr>
<td width="50%" valign="top">

![Bir imza isteğinin kutularını tanımlama](https://filex.sh/shots/signing/sign-define-1440.63ea72b13724.png)

<sub>Kutuları tanımlayın - her birine ad verin ve kimin olduğunu söyleyin; belge sonra gelir</sub>

</td>
<td width="50%" valign="top">

![Kutuları belgeye yerleştirme](https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png)

<sub>Kutuları yerleştirin - bir kutu seçin, sayfada gideceği yere dokunun</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Dış imzacının PIN ekranı](https://filex.sh/shots/signing/sign-outside-pin-1440.79823cf0f827.png)

<sub>İş ortağının bağlantısı - filex'in herkese açık tek ekranı, kurulumunuzun adıyla, PIN arkasında</sub>

</td>
<td width="50%" valign="top">

![Kutularını dolduran dış imzacı](https://filex.sh/shots/signing/sign-outside-fill-1440.ab00273c647a.png)

<sub>…ve açtığı şey: yalnızca kendi kutuları - burada, isteği gönderenin seçtiği yazı tipiyle yazılmış bir ad (öteki iki yol çizmek ve yüklemek)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Belge kilitli, İmzalar paneli açık](https://filex.sh/shots/signing/sign-status-1440.311048b75a03.png)

<sub>Belge imzadayken - herkes için dondurulmuş, kimin imzaladığı ayrıntılarında</sub>

</td>
<td width="50%" valign="top">

![Kurulum sihirbazının izin incelemesi](https://filex.sh/shots/apps/apps-install-review-1440.ede02e8b845f.png)

<sub>Uygulama kurulurken - istediği her izin, sade bir dille, hiçbir şey çalışmadan önce</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Kurulu bir uygulamanın ayrıntıları](https://filex.sh/shots/apps/apps-detail-1440.a774b7cc60dd.png)

<sub>Kurulu bir uygulama - nereden geldiği, parmak izi ve sahip olduğu her izin, sade bir dille (ayarları ve işlemleri sayfanın daha aşağısında gelir)</sub>

</td>
<td width="50%" valign="top">

![Dönüştürücünün sihirbazı](https://filex.sh/shots/apps/convert-wizard-1440.231ada006fd6.png)

<sub>Dönüştürücü, bir başka uygulama - her hedef kendi kategorisinin altında, üç adım</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Kendi arayüzü olan bir uygulamanın kurulum incelemesi](https://filex.sh/shots/apps/app-interface-review-1440.970f87ce958a.png)

<sub>Kendi arayüzünü getiren bir uygulama - inceleme, paketin parmak izini, paketin dışındaki her adresi (canlı olanı bir izindir, sarı renkte) ve bir tarayıcının söz veremeyeceği şeyi gösterir</sub>

</td>
<td width="50%" valign="top">

![Bir uygulamanın kendi arayüzü, bir dosyanın görüntüleyicisi olarak açık](https://filex.sh/shots/apps/app-interface-viewer-1440.519b23618156.png)

<sub>…ve o arayüz, filex'in önizlemesinin duracağı yerde, kendi dosya türü için açılmış. Dosyayı filex üzerinden, yalıtılmış bir çerçevede okur ve kaydeder (bu görüntüler için yazılmış küçük bir örnek uygulama)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bir belgede iki kişi: biri düzenliyor, öbürü izliyor](https://filex.sh/shots/officeapp/coedit-watcher-1280.904b31e20f36.png)

<sub>Birlikte düzenleme - Dana yazar; yalnız okuyabilen Sam her değişikliğin ve Dana'nın imlecinin filex üzerinden geldiğini izler ([Birlikte düzenleme](docs/APP-PLUGINS-API.md#editing-together-coedit-056); bu görüntüler için yazılmış bir örnek uygulama)</sub>

</td>
<td width="50%" valign="top">

![Şifreli bir klasördeki bir dosya bir uygulamada açık, tarayıcının çözdüğü haliyle](https://filex.sh/shots/e2eapp/app-encrypted-folder-1280.68d1b5691059.png)

<sub>Uçtan uca şifreli bir klasördeki bir dosya, izin verdiğiniz bir uygulamada - dosyayı uygulama için tarayıcınız çözer, kaydedileni yeniden şifreler; sunucuda yine yalnız şifreli veri durur (aynı örnek uygulama; [Bir uygulamada düzenleme](docs/E2E-ENCRYPTION.md#editing-in-an-app))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Uygulamalar listesi, uygulamaların arasında bir dil paketi](https://filex.sh/shots/langpack/apps-list-1440.f0f81d66c181.png)

<sub>Kurulumdaki her uygulama ve aralarında bir **dil paketi** - çalışan hiçbir şeyi olmayan bir manifest; bu filex kurulumunun ne kadarını çevirdiğini söyler, paket gidince dili de gider</sub>

</td>
<td width="50%" valign="top">

![Eklentiler → Varsayılan uygulamalar](https://filex.sh/shots/defaultapps/default-apps-1440.e2d12479bc23.png)

<sub>Varsayılan uygulamalar - filex dışında bir şeyin işlediği her dosya türü: onu kimin açtığı ve küçük resmini kimin çizdiği, sizin belirlediğiniz sırayla ([Varsayılan uygulamalar](docs/APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![En yeni dosyalarıyla çizilmiş klasörler](https://filex.sh/shots/thumbnails/folders-grid-1440.72da5981bb84.png)

<sub>Klasör önizlemeleri - her klasör, içine en son gelen üç dosyayla çizilir; SVG'leri filex'in yerleşik motoru çizer ([docs/thumbnails.md](docs/thumbnails.md#folder-previews))</sub>

</td>
<td width="50%" valign="top">

![Bir mağazanın bağlantısıyla açılan kurulum incelemesi](https://filex.sh/shots/store/store-review-1440.711d77a0ed6c.png)

<sub>Mağazadan kurmak - aynı inceleme, *… mağazasından* diye işaretli; ücretli uygulamanın lisans anahtarı yalnızca ilk karakterleriyle görünür ([Mağazadan kurmak](docs/APP-PLUGINS.md#installing-from-a-store))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bir mağazadan gelen ilk bağlantı: güvenilsin mi?](https://filex.sh/shots/store/store-trust-1440.ab4b9e896eff.png)

<sub>Bir mağazadan gelen ilk bağlantı - adresi ve anahtarlarının parmak izleri, güvenmeden önce karşılaştırmanız için ([Güvenilen mağazalar](docs/APP-PLUGINS.md#trusted-stores))</sub>

</td>
<td width="50%" valign="top">

![Bekletilen ücretli bir uygulama, bir yönetim sayfasındaki şerit](https://filex.sh/shots/store/store-license-held-1440.feb1dcaa0495.png)

<sub>Mağazanın iptal ettiği bir lisans - uygulama bekletilir, *Lisanssız* görünür, hiçbir şey kaldırılmaz ve her yönetim sayfasında bir şerit durur ([Ücretli uygulamalar](docs/APP-PLUGINS.md#paid-apps))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Bir uygulamayı ayarlamak: yanıt verdiği adresler, biri bu filex'in kendi adresinin altında, biri de kendine ait bir alan adı](https://filex.sh/shots/shortlinks/setup-addresses-1440.39c565a62d2a.png)

<sub>Bir uygulamayı ayarlamak - kendine ait adreslere yanıt veren bir uygulama, sihirbazı bitmeden hiçbir şey çalıştırmaz: kendi soruları, nerede yanıt verdiği, kimin kullanabileceği ([Bir uygulamayı ayarlamak](docs/APP-PLUGINS.md#setting-an-app-up))</sub>

</td>
<td width="50%" valign="top">

![Kısa bağlantı al sonrasında paylaşım penceresi: kısa adres önde, tam bağlantı bir kopyalama uzakta](https://filex.sh/shots/shortlinks/share-short-dark-1440.677b087da655.png)

<sub>Kısa bağlantılar - bağlantı kısaltıcı rolünü taşıyan bir uygulama paylaşım penceresine, dosya isteklerine, Paylaştıklarım'a ve yükleyicilere **Kısa bağlantı al** düğmesini koyar ([Kısa bağlantılar](docs/APP-PLUGINS.md#short-links))</sub>

</td>
</tr>
</table>

</details>

<br>

## Yapay zekâ ajanları / MCP

**Bir ajan, ona verdiğiniz klasörde çalışır, başka hiçbir yerde değil.**

- `/api/ai/mcp` adresinde yerleşik bir **MCP sunucusu** ve `/api/ai` adresinde, bir
  OpenAPI 3.1 dosyasıyla tanımlanan bir REST yüzeyi. Yalnız bir adres alan bir istemci
  **OAuth** ile bağlanır: kişi tarayıcıda filex'e girer (arkasında hangi kimlik sağlayıcı
  olursa olsun) ve istemcinin neler yapabileceğini onaylar; çok kiracılı kurulumda her
  kiracının adresi kendi yayıncısıdır.
- Bir API anahtarı izinlerini eylem bazında taşır ve tek bir klasöre sınırlandırılabilir;
  verdiği hiçbir şey anahtarın kendisinden geniş olamaz.
- Büyük bir dosya bir **yükleme bileti** üzerinden gider: kısa ömürlü, tek kullanımlık bir
  URL; böylece baytları hiçbir zaman modelin bağlamından geçmez.
- **Gezginde bir yapay zekâ asistanı**; bir yönetici kurana dek kapalıdır: Anthropic, OpenAI
  ya da OpenAI uyumlu herhangi bir sunucu, ya da ağınızdan hiçbir şey çıkmasın diye yerel bir
  Ollama. Soran kişi olarak, aynı MCP araçlarıyla çalışır; bir değişiklik **Geri al** taşır,
  herkese açık bir bağlantı ya da erişim değişikliği bir **onay kartında** bekler, şifreli
  klasörler hiçbir zaman bir modele ulaşmaz ve gönderdiği her dosya içeriği denetim
  kaydındadır ([docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md)).
- **Anlama göre arama ve önerilen etiketler**; bir yönetici her birini açana dek kapalıdır:
  "ne kadar borcum var" faturayı bulur, bir dosyanın etiketleri de önerilir, kendiliğinden
  yazılmaz. Yerel bir Ollama, OpenAI ya da OpenAI uyumlu herhangi bir sunucu üzerinden; ayar
  sayfası neyin hangi adrese gönderildiğini söyler, kişiler yalnız açabildiklerini bulur ve
  şifreli klasörler hiçbir zaman gönderilmez ([docs/AI-SEARCH.md](docs/AI-SEARCH.md)).

```bash
# OAuth: the client opens a browser for the sign-in
claude mcp add filex --transport http https://files.example.com/api/ai/mcp

# an API key
claude mcp add filex --transport http https://files.example.com/api/ai/mcp \
  --header "Authorization: Bearer <api-token>"
```

Bir ajanın neler yapabildiği, bir anahtarın asla veremeyecekleri, şifreli klasörler ve
yükleme biletleri: [docs/FEATURES.md → AI agents and MCP](docs/FEATURES.md#ai-agents-and-mcp);
başvuru belgesi [docs/MCP.md](docs/MCP.md)
([Connecting with OAuth](docs/MCP.md#connecting-with-oauth-browser-sign-in)), asistanınki ise
[docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md).

<br>

# Nextcloud, Dropbox ya da Google Drive'dan geliyorsanız

filex bir dosya yöneticisidir, bir grup çalışması paketi değil. Bu, gelmiş olabileceğiniz
dört şeyin yanında şu anlama gelir (aralarında File Browser da var):

| Geldiğiniz yer | filex ile |
|---|---|
| **Nextcloud**<br>Kendi sunucunuzda çalıştırdığınız ya da bir sağlayıcıdan aldığınız bir iş birliği platformu: dosyalar, çevrelerinde de takvim, kişiler, e-posta, sohbet, görüntülü görüşme ve çevrimiçi bir ofis. Bir web sunucusunun arkasında, veritabanıyla çalışan bir PHP uygulaması. | Yalnızca dosyalar kısmı.<br>İçinde SQLite olan tek bir Go ikili dosyası (isterseniz PostgreSQL ya da MySQL).<br>Canlı klasör eşitlemeli bir masaüstü uygulaması, paylaşım bağlantıları, SSO ve LDAP.<br>Ofis belgeleri, tek başınıza ya da birlikte, ofis düzenleyici uygulamasında ya da bağladığınız ONLYOFFICE'te.<br>Herkes kendi dosyalarını Yeni menüsünden getirir ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).<br>Takvim, kişiler, e-posta, sohbet ya da görüntülü görüşme yok. |
| **Dropbox**, **Google Drive**<br>Barındırılan hizmetler: dosyalarınız sağlayıcının sunucularında, onun kotası ve koşulları altında durur. | Kendi sunucunuz ve zaten sahip olduğunuz depo: bir disk, bir NAS paylaşımı, bir S3 kovası.<br>Gündelik işler yerli yerinde: bir web arayüzü, PIN'li ve son kullanma tarihli paylaşım bağlantıları, dosya istekleri, çöp kutusu ve sürüm geçmişi.<br>Seçtiğiniz klasörleri çevrimdışıyken de eşitlenmiş tutan bir masaüstü uygulaması.<br>Dosyalarınızı getirmek için adım adım rehberler ([Move to filex](docs/MIGRATE.md)). |
| **File Browser**<br>Gösterdiğiniz tek bir dizinin üzerine bir web arayüzü koyan tek bir ikili dosya: kullanıcı hesapları (her birinin kendi kapsamı ve izin anahtarları), yol başına izin ve engelleme kuralları, parolalı ve son kullanma tarihli paylaşım bağlantıları. Reposu arşivlenmiştir ve [README](https://github.com/filebrowser/filebrowser) dosyası artık yeni sürüm, hata düzeltmesi ya da güvenlik düzeltmesi çıkmayacağını söyler. | Aynı tek komutla başlangıç.<br>Yan yana birkaç depo.<br>Klasör bazlı erişimin üzerinde roller ve gruplar; yerleşik OIDC çoklu oturum açma ve LDAP.<br>Çöp kutusu ve sürümler, tam metin arama.<br>S3, SFTP, FTPS, NFSv3 ve WebDAV olarak erişilebilen aynı ağaç. |

**filex'te olmayanlar**, hangisinden gelirseniz gelin:

- **iOS uygulaması.** iPhone ve iPad'de filex web uygulamasıdır; kendini bir uygulama
  gibi kurulmaya sunar ([On a phone or a tablet](docs/DESKTOP.md#on-a-phone-or-a-tablet-the-web-app)),
  ama dosyaları göstermek için bağlantı ister; o kapalıyken bildirimler, cihaz için
  açtığınızda Web Push olarak gelir. Android'in kendi uygulaması var, beta olarak: [Android için filex](https://github.com/BRF-Tech/filex-mobile).
- **Finder'da yer tutucu dosyalar.** macOS'ta (ve Linux'ta) masaüstü uygulaması bilgisayarda
  tuttuğunuz klasörleri kopyalar, gerisi kendi penceresinde çevrimiçi kalır
  ([docs/DESKTOP.md](docs/DESKTOP.md#keeping-folders-on-this-computer)); Windows'taki Dosya
  Gezgini'nde yer tutucular vardır ([Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)).
- **İkili dosyaya gömülü bir ofis düzenleyicisi.** Ofis belgeleri, kurduğunuz ofis
  düzenleyicisi uygulamasında
  ([`filex-office-editor`](https://github.com/BRF-Tech/filex-office-editor), tarayıcıda
  çalışan ONLYOFFICE düzenleyicisi, Document Server gerekmez) tek başınıza ya da birlikte
  düzenlenir, ya da bağladığınız bir ONLYOFFICE Document Server'da;
  ikisi de yoksa salt okunur bir önizlemede açılır ([docs/ONLYOFFICE.md](docs/ONLYOFFICE.md)).

<details>
<summary><b>Taşınırken</b> - yanınızda gelenler ve gelmeyenler</summary>

- Dosyalar zaten filex'in bağlayabileceği bir yerdeyse - bir diskte ya da NAS paylaşımında
  bir klasör, bir S3 kovasında bir önek, bir SFTP, FTP ya da WebDAV sunucusu - taşınmak bir
  göç değil, bir bağlamadır. filex dosyaları kendisi saklamaz: bir depoyu o klasöre
  yöneltin, dosyalar olduğu gibi oradadır.
- Bir Nextcloud hesabındaki dosyaları, sahibi olan kişi Yeni menüsünden kopyalayarak getirir
  ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).
- Google Drive, Dropbox, OneDrive ya da SharePoint'teki dosyalar rclone ile ya da hizmetin
  kendi indirmesiyle kopyalanır: filex bu hesaplara kendisi bağlanmaz. Rehberler adım adım
  anlatır, sonunda denetim de vardır (İngilizce: [Move to filex](docs/MIGRATE.md),
  [Google Drive](docs/IMPORT-GOOGLE-DRIVE.md), [Dropbox](docs/IMPORT-DROPBOX.md),
  [OneDrive](docs/IMPORT-ONEDRIVE.md)).
- Yalnızca dosyalar taşınır: eski sistemin tuttuğu bağlantılar, izinler ve sürüm geçmişi
  içe aktarılmaz.
- filex'in ekledikleri - çöp kutusu, sürüm geçmişi, taslaklar - deponun kökündeki gizli
  klasörlerde durur; uçtan uca şifrelediğiniz bir klasör de o andan itibaren şifreli veri
  tutar ([docs/STORAGE.md](docs/STORAGE.md), [docs/TRASH-VERSIONING.md](docs/TRASH-VERSIONING.md)).

</details>

<br>

# Compose ya da Helm ile kendi sunucunuzda çalıştırın

Yukarıdaki `docker run` komutu filex'i denemek için yeter. Gerçek bir kurulum için hazır
yığınlar [`deploy/`](deploy/) dizinindedir:

- **[`deploy/compose/`](deploy/compose/)** - Docker Compose:
  - **minimal** - filex + SQLite + yerel disk (tek servis, sıfır bağımlılık).
  - **full** - filex + PostgreSQL + Redis + Caddy (otomatik HTTPS), ayrıca açılıp
    kapatılabilen ek bileşenler: **Drawio**, bir **S3 sunucusu** (Versity S3 Gateway) ve
    isteğe bağlı bir **ONLYOFFICE Document Server**, filex'in sınandığı sürüme sabitlenmiş
    olarak. Her birini `.env` dosyasındaki bir Compose profiliyle açıp kapatın. Office
    belgeleri bunların hiçbirini istemez ([Ofis düzenleyici uygulaması](#uygulamalar) onları
    tarayıcıda düzenler, motoru da sunucuda küçük resimlerini çizer ve onları dönüştürür);
    dönüştürme bir yan konteyner değil, [Dönüştür uygulamasıdır](#uygulamalar).
- **[`deploy/helm/filex/`](deploy/helm/filex/)** - Kubernetes için bir Helm chart'ı
  (Deployment + PVC + isteğe bağlı Ingress); her sürümle yayımlanır:
  `helm repo add brf-tech https://helm.brf.sh`, ardından `helm install filex brf-tech/filex`
  (ya da `oci://ghcr.io/brf-tech/charts/filex`). Yukarıdaki her ek bileşen, `values.yaml`
  dosyasında bir `enabled` anahtarıdır - PostgreSQL / Redis / bir S3 sunucusunu birlikte
  kurun ya da dışarıdaki bir ONLYOFFICE Document Server / Drawio'yu bağlayın. Her OIDC, LDAP
  ve başlık vekili ayarının kendi anahtarı vardır
  ([chart'ta oturum açma ayarları](docs/INSTALLATION.md#sign-in-settings-in-the-chart)); bir
  `gpu` bloğu da düğümün ekran kartını video uygulamalarının dönüştürmelerine verir
  ([docs/INSTALLATION.md → GPU with Kubernetes](docs/INSTALLATION.md#gpu-with-kubernetes-helm)).

Her kurulum türü için adım adım talimatlar
[docs/INSTALLATION.md](docs/INSTALLATION.md) belgesindedir. Bir sonraki sürümün
getireceklerini denemek için, GitHub'daki tam test matrisinden geçen her değişikliğin gecelik
bir derlemesi vardır: `ghcr.io/brf-tech/filex:nightly`, [filex.sh/nightly](https://filex.sh/nightly/)
adresindeki masaüstü uygulaması ve Snap Store'un `edge` kanalı. Gecelik derlemeler
desteklenmez ve sakladığınız veriler için değildir
([docs/INSTALLATION.md → Nightly builds](docs/INSTALLATION.md#nightly-builds)).

filex kendi alan adının kökünde ya da paylaştığı bir alan adının alt yolunda
(`https://example.com/filex/`) çalışır: tek bir ayar, `FILEX_BASE_PATH`, ve yolun tamamını
ileten bir vekil sunucu - Caddy, nginx ve Helm örnekleri
[docs/DEPLOYMENT.md → Serving filex under a sub-path](docs/DEPLOYMENT.md#serving-filex-under-a-sub-path)
bölümünde.

Çalışmaya başlayınca **Yönetim → Bakım ve kayıtlar → Sistem tanılama** ya da sunucudaki
[`filex doctor`](docs/CLI.md#filex-doctor---check-a-local-installation) hazırlama diskini,
bekleyen veritabanı göçlerini, yapılandırmayı ezen ayarları, uygulama hatalarını, güncelleme
akışını ve yazılabilir her depoyu denetler (küçücük bir nesne yazılır, geri okunur ve silinir;
yani bir denetim geride hiçbir şey bırakmaz).

<br>

# Belgeler

Kılavuzlar [docs.filex.sh](https://docs.filex.sh) adresinde bir site olarak yayımlanır;
[belgelerin tam dizini](docs/README.md) de her sayfayı listeler.

[Kurulum](docs/INSTALLATION.md), [Yapılandırma](docs/CONFIGURATION.md),
[masaüstü uygulaması](docs/DESKTOP.md), [protokoller](docs/PROTOCOLS.md),
[uygulamalar](docs/APP-PLUGINS.md) ve [ONLYOFFICE](docs/ONLYOFFICE.md) ile başlayın; video
uygulamalarının dönüştürmeleri için bir ekran kartı
[GPU kurulumu (videolar için)](docs/INSTALLATION.md#gpu-installation-for-videos) bölümündedir.
[Özellikler](docs/FEATURES.md) her özelliğe, sınırları ve kılavuzuyla birlikte bir madde
ayırır; [SSS](docs/FAQ.md) de paylaşım bağlantılarını Cloudflare Access arkasında açık tutmak
gibi sorulan soruları yanıtlar. Dosyalarınız şimdi başka bir yerdeyse
[Move to filex](docs/MIGRATE.md) ile başlayın.

<br>

# Özellikler

| Alan | Neler sunar |
|---|---|
| **Gezgin** | Yönetim uygulamasında, masaüstü uygulamasında ve her gömülü gezginde tek düzen: gezinti paneli, liste, ızgara ve galeri görünümleri, sekmeler, kişisel ve ekip etiketleri, bir uygulamanın koyduğu klasör renkleri ve simgeleri (sizin ya da ekibin), sürüklenen bir öğe üzerlerinde beklerken açılan klasörler, ⌘K komut paleti, yeniden atanabilen klavye kısayolları, tek kuralla yeniden adlandırılıp tek Geri al ile geri alınan çok sayıda öğe, **+ Yeni** menüsünden yeni belgeler, ne hızla gittiğini ve ne kadar kaldığını söyleyen yüklemeler, depolar arasında duraklatabileceğiniz, sürdürebileceğiniz ya da yeniden deneyebileceğiniz kopyalamalar ve taşımalar, tek bir ZIP olarak dışarı sürüklenen klasör ya da seçim ve işletmecinin oluşturduğu temalar ([Entegrasyon](docs/INTEGRATION.md), [Temalar](docs/INTEGRATION.md#themes), [Klasör renkleri](docs/thumbnails.md#design-notes-066-folder-appearance), [Yüklemeler](docs/UPLOADS.md), [Sürüklerken açılan klasörler](docs/UPLOADS.md#folders-that-open-under-a-drag), [Aktarım denetimleri](docs/BACKEND.md#transfer-controls)) |
| **Depolama** | Yan yana bağlanan yerel diskler, S3, FTP, SFTP, WebDAV ve SMB/NAS, aralarında kopyalama ve taşıma, geri kalan her şey için de yönetim panelinden ya da bir uygulama mağazasından kurulan bir eklenti; filex'in ağ üzerinden eriştiği bir diskin sahibi olan makinede küçük bir ajan, filex-watch, orada yapılan değişiklikler hemen görünsün diye; herkesin kendi Nextcloud dosyalarını getirdiği bir içe aktarma, bir de Google Drive, Dropbox, OneDrive ve başka yerler için rehberler ([Depolama](docs/STORAGE.md), [Depolama eklentileri](docs/PLUGINS.md), [filex-watch](docs/FILEX-WATCH.md), [Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md), [Move to filex](docs/MIGRATE.md)) |
| **Kurallar** | Bir klasöre dosya gelince ya da belirli zamanlarda: etiketleyin, kopyalayın, taşıyın, çöp kutusuna atın ya da haber alın; kaydetmeden önce önizlemesi vardır. Bir kural sahibinin yetkisiyle çalışır, silen bir kural yönetici onayı bekler, yöneticiler herkesin kurallarını görür ve kapatabilir ([Kurallar](docs/RULES.md)) |
| **Tarayıcı olmadan** | S3, SFTP, FTPS, NFSv3 ve WebDAV olarak sunulan aynı ağaç - orada yapılan bir taşıma ya da silme, bir depo taramasının yanında web arayüzündeki kadar güvenlidir - ayrıca HTTPS üzerinden `filex mount`: Windows, macOS ve Linux'ta hiçbir şey kurmadan bir sürücü; şifreli klasörleri açar ve neyin henüz sunucuda olmadığını söyler ([Protokoller](docs/PROTOCOLS.md), [Sürücü](docs/CLI.md#filex-mount---the-server-as-a-folder)) |
| **Oturum açma** | OIDC, LDAP / Active Directory, Windows ve Linux hesapları, giriş denemesi sınırları ve oturum açma ile herkese açık formlarda bot doğrulaması - Turnstile ya da reCAPTCHA, sağlayıcıya ulaşılamazsa yerel iş ispatı; ancak sahibi doğruladıktan sonra geçerli olan bir e-posta adresi ve hesabına bir cihaz ya da uygulama bağlandığında kişiye giden bir bildirim ([SSO](docs/SSO.md), [LDAP](docs/LDAP.md), [İşletim sistemi hesapları](docs/OS-LOGIN.md), [Bot koruması](docs/BOT-PROTECTION.md), [E-posta adresini değiştirmek](docs/SSO.md#changing-an-email-address)) |
| **Kişiler ve erişim** | Roller ve kişiye özel izinler, gruplar, klasör bazlı erişim, yeni bir hesabın neyle başladığı (rolü, erişimi ve depolama kotası; herkes için ya da rol başına), açık kayıt ve yerleşik çok kiracılılık: kiracı başına depolama kotası, kotayı neyin doldurduğunu ve hangi yüklemelerin açık olduğunu gösteren bir sayfa, kişilerinin panelden eklenmesi ve taşınması, bir uygulamanın kiracı başına ayarları ve anahtarı ([İzinler](docs/PERMISSIONS.md), [Gruplar](docs/GROUPS.md), [Yeni hesaplar](docs/RBAC.md#what-a-new-account-starts-with), [Kotalar](docs/QUOTAS.md#the-quota-a-new-account-starts-with), [Kotayı ne dolduruyor](docs/QUOTAS.md#what-fills-a-quota-and-the-open-uploads), [Çok kiracılılık](docs/MULTI-TENANCY.md), [Bir kiracının kişileri](docs/TENANT-ADMIN.md#a-tenants-people), [Bir kiracıda uygulamalar](docs/MULTI-TENANCY.md#apps-in-a-tenant)) |
| **Paylaşım** | PIN'li, son kullanma tarihli ve indirme limitli herkese açık bağlantılar, dosya istekleri ve e-postayla paylaşım davetleri ([Paylaşım](docs/SHARING.md)); yükleyip bağlantı alan ekran görüntüsü araçları ve betikler ([Yükleyiciler](docs/UPLOADERS.md)); bir uygulama üzerinden kısa bağlantılar ([Kısa bağlantılar](docs/APP-PLUGINS.md#short-links)); her e-posta ve herkese açık sayfa düzenlenebilir bir şablon ([Şablonlar](docs/TEMPLATES.md)) |
| **Koruma** | Çöp kutusu ve sürüm geçmişi, hiçbir şeyin kalıcı olarak gitmediği 30 günlük bir koruma süresi, önceki bir âna döndürülen bir klasör ya da depo, her dosya için bir SHA-256 ve bozuk gelince reddedilen yüklemeler, isteğe bağlı ClamAV taraması, diskte hasar gören dosyalar için isteğe bağlı bir arka plan denetimi, uçtan uca şifreli klasörler, ikinci bir depoya replikasyon (depoda zaten bulunanların ilk kopyasıyla birlikte), bir denetim kaydı ve bir dosya etkinliği kaydı - her protokolde her dosya işlemi ve indirme, kim ve nereden bilgisiyle, süzülür ve CSV olarak dışa aktarılır ([Çöp kutusu ve sürümleme](docs/TRASH-VERSIONING.md), [Koruma süresi](docs/TRASH-VERSIONING.md#the-protection-period), [Geçmişe dön](docs/ADMIN-PANEL.md#rewind), [Sağlama toplamları](docs/UPLOADS.md#checksums), [Koruma](docs/PROTECTION.md), [Hasarlı dosya denetimi](docs/PROTECTION.md#damaged-file-check), [Uçtan uca şifreleme](docs/E2E-ENCRYPTION.md), [Replikasyon](docs/REPLICATION.md), [Denetim kaydı](docs/BACKEND.md#admin-audit-log), [Dosya etkinliği](docs/ADMIN-PANEL.md#file-activity)) |
| **Görüntüleyiciler ve düzenleyiciler** | Görseller, video, ses, PDF, Markdown, kod (Monaco), ofis düzenleyici uygulamasında ya da ONLYOFFICE üzerinden Office belgeleri, draw.io diyagramları, çizilen ve metin olarak düzenlenen Mermaid diyagramları, 3B modeller ve ZIP, 7z, TAR arşivleri; tarayıcının oynatamadığı bir video bunu söyler ve onu sunucuda dönüştüren video oynatıcı uygulamasında açılır; görüntüleyicilerin ihtiyaç duyduğu hiçbir şey bir CDN'den gelmez ([ONLYOFFICE](docs/ONLYOFFICE.md), [Arşivler](docs/ARCHIVES.md), [GPU kurulumu](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| **Arama ve küçük resimler** | İzinlere uyan tam metin arama, hesabınıza kaydedilen aramalar, taranmış PDF'ler için isteğe bağlı OCR; görseller, video, PDF, klasörler ve Office belgeleri için küçük resimler - Office belgelerinin küçük resmini sunucuda ofis düzenleyici uygulamasının motoru ya da bağlı bir ONLYOFFICE çizer ([Arama](docs/SEARCH.md), [Kayıtlı aramalar](docs/SEARCH.md#saved-searches), [OCR](docs/SEARCH.md#scanned-pdf-indexing), [Küçük resimler](docs/thumbnails.md)) |
| **Gerçek zamanlı** | WebSocket üzerinden kimin açık olduğu ve canlı dosya güncellemeleri; birinin WebDAV ya da `filex mount` ile açık tuttuğu bir belgede kim olduğunu söyleyen bir işaret; ve birlikte düzenleme: bir metin, yerleşik düzenleyicide ya da `filex coedit` ile kendi düzenleyicinizde, şifreli klasörlerde de; bir uygulamanın açtığı her dosya, filex'in aktarıcısı üzerinden ([Gerçek zamanlılık](docs/REALTIME.md), [Kim düzenliyor](docs/CLI.md#who-is-editing-a-document), [Metinler](docs/E2E-OFFICE.md#texts), [Uygulamada birlikte düzenleme](docs/APP-PLUGINS-API.md#editing-together-coedit-056)) |
| **İstemciler** | Klasörleri ve tek tek dosyaları eşitleyen, sunucuya ulaşılamazken bilgisayarda tutulanları açan ve değiştiren, sunucuyu sürücü olarak bağlayan, dosya yöneticisinin **filex'e gönder** komutundan dosya alan ve Windows'ta Files On-Demand'i Dosya Gezgini'ne getiren bir masaüstü uygulaması; telefonun kurulumunuzun adı ve logosuyla kurduğu, satırları Paylaş, Taşı ve Sil için yana kayan bir web uygulaması; bir CLI, Vue / React / web bileşeni olarak gömme, bir REST API ve bir MCP sunucusu ([Masaüstü](docs/DESKTOP.md), [Sunucu yokken](docs/DESKTOP.md#without-the-server), [Eşitleme](docs/SYNC.md), [Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows), [CLI](docs/CLI.md), [Entegrasyon](docs/INTEGRATION.md), [MCP](docs/MCP.md)) |
| **AI arama** | Anlama göre arama ve önerilen etiketler, varsayılan olarak kapalı; yerel bir Ollama, OpenAI ya da OpenAI uyumlu bir sunucu üzerinden; dizin filex'in kendi veritabanındadır, kurulacak bir vektör eklentisi yoktur ([AI arama](docs/AI-SEARCH.md)) |
| **AI asistanı** | Gezginde, siz kurana dek kapalı bir asistan; Anthropic, OpenAI ya da OpenAI uyumlu bir sunucuyla ya da yerel bir Ollama'yla; soran kişi olarak çalışır, değişikliklerde Geri al vardır, geri alınamayan için onay kartı çıkar ve şifreli bir klasörü hiçbir zaman bir modele göndermez ([AI asistanı](docs/AI-ASSISTANT.md)) |
| **Uygulamalar ve diller** | filex üzerinden yazdıran, bir dosyayı filex'in aktarıcısıyla birlikte düzenleyen ve şifreli bir klasördeki dosyayı yalnız siz izin verdiğinizde, tarayıcınızda çözülmüş olarak açan yalıtılmış uygulamalar (e-İmza, Dönüştür, Ofis düzenleyici, filextext, draw.io, Video oynatıcı, Klasör renkleri); oynarken sunucuda dönüştürülen bir videonun akışı, izin verdiğiniz yerde paylaşılan bir dosyanın kendi bağlantı sayfasında açılması ve filex'in onlar için açtığı kameranızla fotoğraf çekme; bir sihirbazda bir kez ayarlanan, kendi verisi ve herkese açık adresleri olan uygulamalar; web, masaüstü uygulaması ve telefon uygulaması için dil paketleri ve sağdan sola yerleşim ([Uygulamalar](docs/APP-PLUGINS.md), [Bir uygulamayı ayarlamak](docs/APP-PLUGINS.md#setting-an-app-up), [Paylaşım bağlantısında görüntüleyici](docs/APP-PLUGINS.md#a-viewer-on-share-links-063), [Bir uygulamada düzenleme](docs/E2E-ENCRYPTION.md#editing-in-an-app), [Sağdan sola diller](docs/RTL.md)) |
| **İşletme** | Tek bir ikili dosya ya da tek bir konteyner; SQLite, PostgreSQL ya da MySQL; her sayfa, ayar ve kayıt için tek bir araması olan yönetim paneli; webhook'lar, uygulama içi çan ve telefonlara ve tarayıcılara Web Push, isteğe bağlı bir özetle; bir kullanım ve maliyet görünümü (bugün Backblaze B2); güncelleme denetimleri ve izin verdiğinizde kendini kuran yama sürümleri; yönetim panelinde ya da `filex doctor` ile bir tanılama raporu ([Veritabanları](docs/DATABASES.md), [Yönetim paneli](docs/ADMIN-PANEL.md), [Bildirimler](docs/NOTIFICATIONS.md), [Kullanım](docs/USAGE.md), [Güncellemeler](docs/UPDATES.md), [Tanılama](docs/CLI.md#filex-doctor---check-a-local-installation)) |

Her özellik kendi maddesiyle - nasıl davrandığı, sınırları ve onu anlatan sayfa:
[docs/FEATURES.md](docs/FEATURES.md).

<br>

# Mimari

Bkz. [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

<details>
<summary><b>Parçalara bir bakışta</b> - sürücüler, protokoller ve paketler tek bir şemada</summary>

```
┌─────────────────────────────────────────────────────────────┐
│  filex (Go binary; image ~62 MB slim / ~241 MB full)        │
├─────────────────────────────────────────────────────────────┤
│  HTTP API (chi)  │  Admin UI (Vue 3, embedded)              │
│  Auth Drivers:   │  local · oidc · ldap · proxy-header      │
│                  │  pam · windows (OS accounts)             │
│  Sign-in guard:  │  attempt limits · IP allow-list · realms │
│  Storage Drivers:│  local · s3 · ftp · sftp · webdav · smb  │
│  Served as:      │  s3 · sftp · ftps · nfs · webdav         │
│  DB Drivers:     │  sqlite (default) · mysql · postgres     │
│  Queue Drivers:  │  follows the DB · redis                  │
│  Realtime:       │  WebSocket presence + live updates       │
│  RBAC:           │  roles + groups + grants + share invites │
│  AI / MCP:       │  /api/ai REST + native MCP server        │
│  Sync Worker:    │  etag / size+mtime diff + tombstone      │
│  Replica Layer:  │  primary→replica + rules + reconcile     │
│  Protection:     │  trash + versions + ClamAV (bin/clamd)   │
│  E2E folders:    │  encrypted on the device (server blind)  │
│  Co-editing:     │  sealed relay for apps · watchers        │
│  Notifications:  │  webhook + in-app bell + read/unread     │
│  Search:         │  Bleve (full-text, embedded)             │
│  Thumbnails:     │  image · svg · video · pdf · office      │
│                  │  heic · text · zip · folders · apps      │
│  Plug & Play:    │  OnlyOffice · Drawio · Mermaid           │
│  Apps (wasm):    │  sandboxed · e-Signature · Convert       │
│  Languages:      │  en · tr + language packs · RTL layout   │
│  Appearance:     │  operator themes · instance default      │
└─────────────────────────────────────────────────────────────┘
                          ▲
                          │ HTTP API
       ┌──────────────────┼──────────────────┐
       │                  │                  │
   @brftech/         @brftech/          @brftech/
   filex-core        filex             filex-react
   (Vue 3 SFC)       (Web Component)   (React adapter)
       │                  │                  │
       ▼                  ▼                  ▼
   Vue 3 apps       Any framework      React apps
                    (vanilla, Angular,
                    Svelte, Solid, …)

   Same API, no server plugins:  desktop app (Electron, Windows/Linux/macOS)
                                 CLI client (filex client · filex sync)
```

</details>

<br>

# filex nasıl geliştiriliyor

filex'in tek bir geliştiricisi var ve onu yapay zekâ kodlama ajanlarıyla (Claude Code)
geliştiriyor. filex'in ne olduğuna ve nasıl çalıştığına geliştirici karar veriyor: mimari,
veri ve güvenlik modeli, her özelliğin davranışı. Kodun çoğunu ajanlar bu yönlendirmenin
içinde, geliştiricinin bildiği dillerde yazıyor. Geliştirme deposundaki commit'lerin
yaklaşık %85'inde `Co-Authored-By: Claude` satırı var; yani gizli bir şey yok.

Yapay zekâ destekli, ama gözden geçirilmemiş üretilmiş kod değil:

- Her değişiklik birleşmeden önce test zincirinden geçer: Go testleri (yarış dedektörü
  altında da), yaklaşık 810 Vitest dosyası, Chromium, Firefox ve WebKit'te yaklaşık 200
  Playwright senaryosu, Cypress ve SQLite, PostgreSQL ile MySQL üzerinde veritabanı
  testleri. Her sürüm, GitHub'ın tam test matrisi ve yayın akışının deneme koşusu aynı
  commit üzerinde geçtikten sonra etiketlenir.
- Giriş, yetki, paylaşım ve şifrelemeye dokunan değişiklikler ek inceleme turlarından geçer;
  kırmızı bir test gevşetilmez, düzeltilir.
- Güvenlik bildirimleri açıkta ele alınır: [SECURITY.md](SECURITY.md) ve yayımlanmış
  güvenlik duyuruları. Henüz bağımsız bir denetim yapılmadı.
- Almanca, İspanyolca, Fransızca ve Çince README'ler ile Almanca, İspanyolca ve Fransızca
  dil paketleri makine çevirisidir; henüz ana dili konuşan biri gözden geçirmedi.

# Katkı

[![CI](https://img.shields.io/github/actions/workflow/status/BRF-Tech/filex/ci.yml?branch=main&label=ci)](https://github.com/BRF-Tech/filex/actions)

Issue ve pull request'lerinizi bekliyoruz; büyükçe bir pull request'ten önce ne yapmak
üzere olduğunuzu anlatan bir issue açın. [docs/CONTRIBUTING.md](docs/CONTRIBUTING.md) iş
akışını, bir değişikliğin geçmesi gereken testleri ve belge kurallarını anlatır; proje
[Contributor Covenant](CODE_OF_CONDUCT.md) kurallarına uyar. Bir güvenlik sorunu,
[SECURITY.md](SECURITY.md) dosyasında anlatıldığı gibi gizlice bildirilir. Her sürümde
nelerin değiştiği [CHANGELOG.md](CHANGELOG.md) dosyasındadır. Her gün İstanbul saatiyle
10:00'da, `main` o anda yeni bir şey içeriyorsa içerdiklerinden bir sürüm çıkarılır;
bu kesimden sonra birleştirilen bir pull request ertesi günün sürümüyle gelir
([Sürüm süreci](docs/CONTRIBUTING.md#release-process)).

<details>
<summary><b>Geliştirme</b> - kaynaktan derleme ve neyin nerede durduğu</summary>

Go 1.26 ya da daha yenisi, Node.js 20+ ve pnpm 9+ gerekir
([Kaynaktan derleme](docs/INSTALLATION.md#build-from-source)).

```bash
git clone https://github.com/BRF-Tech/filex.git
cd filex
pnpm install
pnpm run build:all    # builds packages, web, then Go binary
./bin/filex serve
```

Alt dizinler:
- `backend/` - Go HTTP servisi (cmd/filex, internal/*, db/queries, db/migrations)
- `packages/core` - `@brftech/filex-core` (Vue 3 SFC, asıl kaynak)
- `packages/webcomponent` - `@brftech/filex` (Web Component sarmalayıcısı)
- `packages/react` - `@brftech/filex-react` (@lit/react üzerinden React adaptörü)
- `web/` - Vue 3 yönetim arayüzü (`go:embed` ile Go ikili dosyasına gömülür)
- `desktop/` - Electron uygulaması (paketlenmiş ana süreç, tepsiden eşitleme,
  otomatik güncelleme)
- `demo/` - Her çatı için bağımsız HTML demoları
- `e2e/` - Playwright test takımları (web, gömülü gezginler, paketlenmiş masaüstü
  uygulaması) + `shots/`: yukarıdaki ekran görüntülerini almak için `pnpm shots`
  komutunun çalıştırdığı betikler (görüntüler depoda tutulmaz, filex.sh'ta yayımlanır)
- `docker/` - Dockerfile'lar + compose
- `deploy/` - hazır Compose yığınları + Helm chart'ı (bkz. [`deploy/`](deploy/))
- `docs/` - Markdown belgeleri
- `docs-site/` - [docs.filex.sh](https://docs.filex.sh) adresinde yayımlanan VitePress sitesi

</details>

<br>

# Lisans

MIT - bkz. [LICENSE](LICENSE).

[`docs/badges/`](docs/badges/) içindeki mağaza rozetleri mağazaların kendi görselleridir;
değiştirilmeden kullanılmıştır ve bu lisansın kapsamında değildir: Microsoft ve
Microsoft Store rozeti, Microsoft şirketler grubunun ticari markalarıdır; Snap Store rozeti
© Canonical Ltd.; [CC BY-ND 2.0 UK](https://creativecommons.org/licenses/by-nd/2.0/uk/) ile
lisanslanmıştır.

Nextcloud, Dropbox, Google Drive, File Browser ve ONLYOFFICE başka tarafların ürünlerinin
adlarıdır ve burada yalnızca onları tanımlamak için kullanılmıştır. filex bunların hiçbiriyle
bağlantılı değildir, hiçbiri tarafından desteklenmez ya da onaylanmaz.
