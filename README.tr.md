# Meetdesk

[English](README.md) | **Türkçe**

Go ile yazılmış uzaktan erişim ve toplantı aracı (Windows ve macOS); eski adı RemoteDesk. Bilgisayarlar mümkünse **doğrudan** (WebRTC) bağlanır; ağ engeli varsa Cloudflare **quick tunnel** üzerinden. Hesap, domain ya da port açma gerekmez.

<p align="center"><img src="packaging/meetdesk.png" width="96" alt="Meetdesk"></p>

| Toplantı penceresi: çizim, işaret, sohbet | Toplantı sayfası: bağlı olanlar ve sohbet |
|---|---|
| ![İzleme penceresi](docs/screenshots/izleme.png) | ![Toplantı](docs/screenshots/toplanti.png) |
| **Bağlan:** ID ve şifre, uzak bilgisayara bağlanma | **Cihazlar:** takımlar ve gruplar |
| ![Bağlan](docs/screenshots/baglan.png) | ![Cihazlar](docs/screenshots/cihazlar.png) |

<p align="center">
  <img src="docs/screenshots/oyun-telefon.png" width="820" alt="Oyun modu: telefonda ekran üstü oyun kolu">
  <br><sub>Oyun modu: bilgisayardaki oyunu telefondan, ekran üstü kolla oynama (oyun sahnesi temsilidir)</sub>
</p>

<p align="center">
  <img src="docs/screenshots/panel.png" width="300" alt="Oturum paneli">
  &nbsp;&nbsp;
  <img src="docs/screenshots/telefon.png" width="260" alt="Telefondan bağlanma">
  <br><sub>Biri bağlanınca sağ altta açılan oturum paneli · Telefondan tarayıcıyla bağlanma</sub>
</p>

## Bağlantı nasıl kuruluyor?

Sunucu iki tarafı tanıştırır ve aradan çekilir. Görüntü, ses, klavye/fare, sohbet ve dosyalar sunucudan geçmez.

Her bağlantıda önce doğrudan WebRTC denenir. Tünel yalnızca WebRTC kurulamazsa açılır.

```mermaid
flowchart LR
    V["Bağlanan"] --> H["Buluşma sunucusu<br/>iki tarafı tanıştırır"]
    H --> Q{"Doğrudan WebRTC<br/>kuruldu mu?"}
    Q == "Evet" ==> D["<b>Doğrudan WebRTC</b><br/>arada sunucu yok"]
    Q -. "Hayır" .-> T["<b>Alternatif: Cloudflare tüneli</b><br/>yalnızca WebRTC kurulamazsa"]
    D ==> P["Bağlanılan bilgisayar"]
    T -.-> P
    classDef main fill:#1f883d,stroke:#1a7f37,color:#ffffff
    classDef alt fill:#eaeef2,stroke:#8c959f,color:#24292f,stroke-dasharray:5 4
    class D main
    class T alt
```

Adım adım:

```mermaid
sequenceDiagram
    autonumber
    participant V as Bağlanan<br/>(uygulama ya da tarayıcı)
    participant H as Buluşma sunucusu<br/>(Cloudflare Worker)
    participant P as Bağlanılan bilgisayar

    P->>H: Çevrimiçiyim (bağlantı açık kalır)
    V->>H: Bu ID'ye bağlanmak istiyorum (WebRTC teklifi)
    H->>P: Teklifi iletir
    P-->>H: WebRTC yanıtı
    H-->>V: Yanıtı iletir
    Note over H: Tanıştırma bitti, sunucu aradan çıkar

    alt Asıl yol: doğrudan WebRTC kuruldu
        V->>P: Şifre ya da bağlantı isteği
        P-->>V: Kabul
        V<<->>P: Görüntü, ses, kontrol, sohbet, dosya (WebRTC, uçtan uca şifreli)
    else Alternatif: yalnızca WebRTC kurulamazsa
        V->>H: Yedek yol gerekiyor
        H->>P: Tünel aç
        P-->>H: Geçici tünel adresi
        H-->>V: Tünel adresi
        Note over V,P: Şifre ve bütün trafik geçici Cloudflare tünelinden akar,<br/>buluşma sunucusundan yine geçmez
    end
```

İki taraf kendi dış adresini genel STUN sunucularından (Cloudflare, Google) öğrenir. TURN kullanılmaz.

| | Buluşma sunucusu |
|---|---|
| **Saklar** | Cihaz ID'si ile cihaz anahtarının özeti, kayıt tarihi; takım kullanıyorsan takım adı, davet kodu, üye ID'leri ve bilgisayar adları; çevrimiçiyken ağ adresinin tuzlanmış özeti (uzaktan uyandırma için: hangi cihazlar aynı ağda). Sabit şifren varsa ve uyandırma açıksa bu özet ve uyandırma anahtarının özeti çevrimdışıyken de kalır |
| **İletir, saklamaz** | Bağlantı teklifi ve yanıtı (içinde iki tarafın IP adresleri bulunur), tünel adresi |
| **Hiç görmez** | Görüntü, ses, klavye/fare, pano, sohbet, dosyalar, bağlantı şifresi |

- **Doğrudan bağlantıda** trafik iki cihaz arasında WebRTC ile şifrelidir; arada içeriği gören bir sunucu yoktur.
- **Yedek yolda** trafik TLS ile şifrelidir, ama Cloudflare'in ağından geçer ve şifre Cloudflare'de çözülüp yeniden kurulur; yani uçtan uca şifreli değildir. Meetdesk bu yolda da bir şey kaydetmez. Kullanılan yol izleme penceresinin durum satırında yazar.
- **Çok kişili toplantıda** herkes bağlanılan bilgisayara bağlanır; sohbeti, sesi ve paylaşılan dosyaları o bilgisayar dağıtır.

## Kullanım

`Meetdesk.exe`yi (macOS'ta `Meetdesk.app`) aç. Ana pencerede bu bilgisayarın **ID**'si ve tek kullanımlık **şifresi** görünür.

- **Bağlanmak:** Karşı tarafın ID'sini gir. Şifreyi biliyorsan doğrudan bağlanırsın. Şifre alanını boş bırakırsan karşı tarafa bir **bağlantı isteği** gider; onaylarsa bağlanırsın.
- **Gözetimsiz erişim:** Ayarlar > Güvenlik > Sabit şifreler. En çok 10 adlandırılmış şifre (ör. "Ben", "Arkadaş"); her birinin yetkileri ayrıdır, biri silinince diğerleri çalışmaya devam eder. Bu şifrelerle gelen kişi onay beklemeden bağlanır; bağlantı geçmişinde hangi şifreyle girdiği yazar. Şifrelerin kendisi saklanmaz, yalnızca PBKDF2 özetleri tutulur.
- **Giriş türüne göre izinler:** Ayarlar > Güvenlik > Şifreler ve yetkiler'de değişken şifre, şifresiz (onayla ya da toplantıyla) gelenler ve her sabit şifre için ayrı ayrı ("Yetkileri düzenle"): fare ve klavye, pano, dosya gönderme, dosyaları sormadan indirme, çizim, kilit ekranı ve yönetici onayı, gizlenen programlar. Bir sabit şifre silinince onunla bağlı olanın ayrıcalığı da düşer. Değişken şifre aynı satırdaki anahtarla kapatılabilir; kapalıyken yalnızca sabit şifreyle ya da onayla girilir.
- **Tarayıcıdan erişim** (isteğe bağlı, Ayarlar > Erişim): Bağlantı adresi telefon ya da başka bir bilgisayarın tarayıcısında açılabilir. Şifre sorulur; telefonda dokunmatik kontrol ve telefon klavyesi çalışır. Tarayıcı da uygulama gibi doğrudan (WebRTC) bağlanır, genelde bir saniye içinde; olmazsa aynı sayfada tünele geçer. Cihaz kapalıysa ya da tarayıcıdan erişim kapalıysa bu hemen söylenir.

## Özellikler

### Bağlantı
- **Kalıcı ID** (buluşma sunucusu ayarlıysa): 9 haneli numara ya da seçtiğin bir ad (ör. `ofis-pc`). Kayıtlı cihazlar, favoriler ve kimin çevrimiçi olduğu listede görünür.
- **Doğrudan bağlantı:**
  - Görüntü, klavye/fare ve ses WebRTC veri kanallarıyla iki bilgisayar arasında doğrudan akar.
  - Buluşma sunucusundan yalnızca el sıkışma (bir teklif, bir yanıt) geçer.
  - Kurulamazsa tünel (WebSocket) kullanılır.
  - İzleme penceresinin durum satırında hangisinin kullanıldığı yazar ("Doğrudan" / "Tünel").
- **Kopunca kendiliğinden döner:** Wi-Fi'dan mobil veriye geçiş ya da kısa bir kesintide son görüntü ekranda kalır, bağlantı 2 dakika boyunca yeniden denenir. Şifre ya da onay yeniden sorulmaz; sohbet, izinler ve sanal oyun kolu (40 sn) korunur. Bunun için oturum başında rastgele, tek kullanımlık bir anahtar verilir (yalnızca bellekte durur). Bağlantısı kesilen ya da ayrılan kişi bu yolla dönemez.
- **Bağlıyken uyumaz:** Biri bağlıyken bilgisayar kendiliğinden uykuya geçmez ve ekranı kapanmaz; izleyen telefonun ekranı da kararmaz (tarayıcı destekliyorsa).
- **Birden fazla bağlantı:** Her cihaz ayrı bir pencerede açılır, aralarında geçiş yapılabilir. Bir gruba ya da takıma **toplu bağlanılabilir**.

### Takımlar ve gruplar
- **Takım:** Cihazlar > Takım oluştur. Davet kodunu bilen bilgisayar takıma katılır. Takımdakiler birbirinin cihazlarını ve hangisinin açık olduğunu görür. Bağlanmak için yine şifre ya da onay gerekir. Takımın sahibi üye çıkarabilir, kodu yenileyebilir, takımı silebilir.
- **Grup:** Kendi cihaz listende her cihaza bir grup adı verebilirsin (ör. "Ofis", "Ev"). Liste gruplara ayrılır.

### Toplantı ve sunum
- **Çok kişili bağlantı:**
  - Aynı bilgisayara birden fazla kişi aynı anda bağlanabilir (varsayılan 10, en fazla 30; Ayarlar'dan seçilir).
  - Aynı monitörü izleyenler için ekran bir kez yakalanıp bir kez sıkıştırılır (tek ffmpeg), görüntü herkese dağıtılır. Bağlantısı yavaş olan kişi diğerlerini yavaşlatmaz: o kişi kare atlayıp bir sonraki anahtar kareden devam eder.
  - Her kişiye bir renk atanır.
  - Toplantı sayfasında bağlı olanlar listelenir; fare/klavye izni kişi başına kapatılabilir, her kişi ayrı ayrı çıkarılabilir.
- **Sohbet:**
  - Bağlı herkes ve bilgisayarın başındaki kişi ortak sohbet eder.
  - Sonradan katılan kişi geçmişi görür.
- **Ekrana çizim ve işaret etme:**
  - Kalem, lazer, 5 renk, geri al, hepsini sil.
  - **İşaret et** aracıyla dokunulan yerde, o kişinin renginde bir daire (kenarı tam renk, içi yarı saydam) hızlıca yanıp söner ve kaybolur.
  - Çizgiler ve işaretler herkeste ve bağlanılan bilgisayarın ekranında görünür.
  - Windows'ta bağlanılan bilgisayardaki katman ekran yakalamaya girmez, yani görüntüde iki kez çıkmaz. Lazer (neon) çizgi orada da parlar ve sönerek kaybolur.
  - **İzinle:** Bağlananlar varsayılan olarak çizemez ve işaret edemez. "Çiz" düğmesi izin ister; bilgisayarın başındaki kişi "İzin ver" der ya da kişinin satırındaki **Çizim** anahtarını açar. Herkese baştan izin vermek için Ayarlar > Bağlananların izinleri.
- **Sunum:**
  - "Herkes benim monitörümü izlesin": sunan kişi monitör değiştirince herkesin görüntüsü de değişir.
  - "Ekranımı herkese göster": kendi bilgisayarını toplantıya açarsın. Toplantıdakiler tek kullanımlık bir toplantı anahtarıyla, onaysız ve yalnızca izleme izniyle bağlanır. Paylaşım bitince anahtar geçersiz olur.
  - Bilgisayarın başındaki kişi bağlı birinden ekranını göstermesini isteyebilir.
- **Gizlilik modu:**
  - Bağlanılan bilgisayarın ekranı kararır; bağlananlar görmeye ve çalışmaya devam eder.
  - Bilgisayarın başındaki kişi Ctrl+Alt+Shift+P ile kapatır.
- **Bağlananlardan gizle** (Windows):
  - Seçilen pencereler bağlananlara giden görüntüde çizgili koyu bir alanla karartılır; bilgisayarın başındaki kişi normal görür. Ör. toplantı sırasında WhatsApp'ta gezinirken.
  - Bir programın tümü, tek bir pencere (ör. Chrome'da açılan "WhatsApp Web") ya da başlığında bir kelime geçen bütün pencereler gizlenebilir.
  - Programın menüleri ve açılır pencereleri de gizlenir. Üstüne başka bir pencere gelirse o kısım normal görünür.
  - Yalnızca gizlenen pencere karartılır, ekranın geri kalanına dokunulmaz. Gizlenen pencerenin küçültme/büyütme animasyonları kapatılır (anında küçülür/açılır), görev çubuğu önizlemesinde ve Alt+Tab'da içeriği yerine simgesi görünür; gizleme kalkınca hepsi eski hâline döner.
  - Toplantı > Araçlar > Pencere gizle ya da Ayarlar > Bağlananlardan gizlenenler. Liste kalıcıdır.
  - Güvendiğin girişler (ör. sabit şifre) için istisna: Ayarlar > Güvenlik > Şifreler ve yetkiler > Yetkileri düzenle > Gizlenen programlar. O kişiler bu programları görür ve kullanır; Meetdesk'in kendi pencereleri yine kapalıdır.
- **Dosya aktarımı:**
  - İki yönlü, sürükle-bırakla. Seçilen dosya karşının listesine düşer; içeriği ancak karşı taraf **İndir**'e basınca gider. İstenmemiş dosya diske yazılmaz (alan tarafta denetlenir, eski sürümle bağlanan için de geçerlidir).
  - Bu bilgisayarın paylaştığı dosyaları sonradan bağlananlar da listede görür; istenen dosya listeden kaldırılabilir.
  - İndirilenler, İndirilenler/Meetdesk klasörüne kaydedilir.
  - Bilgisayarın başında kimse yokken dosya atabilmek için Ayarlar > **Gelen dosyaları sormadan indir** (varsayılan kapalı). Dosya alma tamamen de kapatılabilir.
  - İzleme penceresinde Ctrl+V ile yapıştırılan dosyalar listeye düşmez, doğrudan yapıştırılır; fare/klavye izni ister.
- **Sesli görüşme:**
  - WebRTC ile, mikrofon izni ister.
  - Toplantıda bağlanılan bilgisayar herkesin sesini birleştirir, herkes herkesi duyar.
- **Oturum paneli:** Windows'ta biri bağlanınca ekranın sağ altında küçük bir panel açılır. Kişiler, Sohbet ve Araçlar sekmeleri vardır; okunmamış mesaj sayısı sekmede görünür. Saatin yanındaki simgeye tıklayınca açılır ve kapanır.
  - Panel kapalıyken mesaj, dosya, çizim isteği ya da bağlantı isteği gelirse simgede mavi bir nokta belirir ve kısa bir bildirim çıkar. Panel açılınca nokta kalkar.
- **Meetdesk'in kendi pencereleri korunur** (Windows): Ana pencere ve oturum paneli bağlananlara karartılmış görünür (ID, şifre, sabit şifre, ayarlar görünmez). Uzaktaki kişinin tıklamaları ve tuşları bu pencerelere ulaşmaz; uygulamayı uzaktan yönetemez.

### Görüntü
- **Ekran yakalama:**
  - Windows'ta **DXGI Desktop Duplication**; aynı monitörü izleyenler tek kopyalamayı paylaşır. Kullanılamazsa GDI'a düşülür.
  - macOS'ta `CGDisplayStream`.
- **H.264 (ffmpeg):**
  - Donanım kodlayıcı sırayla denenir: NVENC → Quick Sync → AMF → x264 → Media Foundation; macOS'ta VideoToolbox → x264.
  - Uyarlamalı bit hızı: 1,5–20 Mbps arası (oyun modunda 30 Mbps'ye kadar), bağlantıya göre ayarlanır.
  - İzleyici WebCodecs ile çözer; desteklenmiyorsa JPEG karolar kullanılır.
- **Pano:** Kopyalanan metin ve resim iki tarafa da geçer. Uygulamada kendiliğinden olur. Tarayıcıda Ctrl+V çalışır; telefonda Menü > Toplantı altında "Panomu karşıya koy" ve "Karşının panosunu al" düğmeleri vardır (tarayıcı panoya yalnızca dokununca izin verir).
- **Bağlantı geçmişi:** Ayarlar > Geçmiş'te bu bilgisayara kimin, ne zaman, ne kadar süre ve nasıl bağlandığı, hatalı şifre denemeleri görünür. Yalnızca bu bilgisayarda (`history.json`) durur, istediğinde temizlenir.
- **Uzaktan uyandırma:** Uyuyan bilgisayar, cihaz listesindeki ya da tarayıcı sayfasındaki "Uyandır" düğmesiyle açılabilir.
  - Önce bilgisayar açıkken bir kez sabit şifreyle bağlanmış olman gerekir; uyandırma yetkisi yalnızca o zaman verilir; bir sabit şifre eklenince, değişince ya da silinince düşer.
  - Uyuyan bilgisayarla aynı ağda Meetdesk'i açık duran başka bir bilgisayar olmalı: sinyali (Wake-on-LAN) o gönderir. Sen de aynı ağdaysan uygulama sinyali kendisi yollar.
  - Bilgisayarın BIOS'unda ve ağ kartı ayarında Wake on LAN açık olmalı. Ayarlar > Güvenlik altından kapatılabilir.
- **Çoklu monitör, tam ekran** (tam ekranda Win/Alt+Tab da karşıya gider).

### Telefon ve tablet
- **Dokunmatik kontrol:**
  - Dokun = tık, iki kez hızlı dokun = çift tık, basılı tut (ya da iki parmakla dokun) = sağ tık, tek parmakla sürükle = sürükle-bırak.
  - İki parmakla kaydır = tekerlek (yana da), sıkıştır = yakınlaştır.
  - Yakınlaştırılmışken iki parmakla kaydırmak görüntüyü gezdirir; kenara gelince karşıdaki sayfa kayar.
- **Telefon klavyesi:**
  - Sağ alttaki düğmeyle açılır; Türkçe karakterler dahil yazar.
  - Windows'ta bir yazı alanına dokununca Android'de kendiliğinden açılır.
  - iPhone klavyeyi yalnızca dokunuş anında açtırdığı için orada düğme kullanılır.
- **Uygulama olarak yükle (tam ekran):**
  - iPhone'da tarayıcı tam ekran yapamaz. Safari'de Paylaş → "Ana Ekrana Ekle" ile eklenen Meetdesk simgesi, tarayıcı çubukları olmadan tam ekran açılır.
  - Android'de menüdeki "Uygulama olarak yükle" düğmesi yükleme penceresini açar. iPhone'da aynı düğme adımları gösterir.
- **Ekran oranı:** Telefonun ekranı karşı ekrandan uzunsa kenarlarda kalan siyah boşluklar için Sığdır / Doldur (kenarı kırpar) / Uzat seçenekleri var: oyun kolunun üst ortasındaki düğme ya da menüdeki "Ekran oranı". Seçim hatırlanır.
- **Basılı tutma ve yakınlaştırma:** Basılı tutunca tarayıcının kendi menüsü ya da metin seçimi açılmaz; sağ tık karşı bilgisayara gider. iOS'ta yazı kutusuna dokununca ya da sıkıştırınca sayfanın kendisi büyümez (görüntüdeki yakınlaştırma uygulamanın kendi hareketidir).

### Oyun modu
Arkadaşın tarayıcıdan (telefon ya da bilgisayar) bağlanıp bu bilgisayardaki oyunları oyun koluyla oynayabilir. Oyun, bağlanan kişinin kolunu gerçek bir Xbox 360 kolu olarak görür.

<p align="center"><img src="docs/screenshots/oyun.png" width="640" alt="Oyun sayfası: sürücü durumu, bağlı kollar, oyun modu"></p>

- **Kurulum (bir kez, Windows):**
  - [ViGEmBus](https://github.com/nefarius/ViGEmBus/releases/latest) sürücüsünü kur (ücretsiz, açık kaynak). Sol menüdeki **Oyun** sayfasında sürücünün kurulu olup olmadığı görünür; kurulu değilse "İndir" düğmesi resmi sayfayı açar.
  - Uygulamayı yeniden başlatmak gerekmez.
- **Oyun sayfası:** Sürücü durumu, o an kol kullanan bağlı kişiler, kısa bir "nasıl oynanır" ve oyun modu anahtarı burada.
- **Oyun modu anahtarı:**
  - Görüntü oyuna göre ayarlanır: 60 fps, en düşük gecikme, saniyede bir anahtar kare, B-frame yok.
  - Görüntü 720p'ye küçültülür: telefon 60 fps'i rahat çözer, aynı bit hızında görüntü daha net.
  - Gecikme öncelikli akış kontrolü: kareler yolda kuyruğa girmez; gecikme en düşük değerin 30 ms üstüne çıkınca bit hızı düşer (tıklamanın sonucu ekranda geç görünmesin). Bit hızı 2,5 Mbps'nin altına inmez.
  - 10 sn'de bir günlüğe akış özeti yazılır (gönderilen/atlanan kare, gecikme, bit hızı).
  - **Video kanalı (RTP):** Oyun modu kapalıyken de (normal masaüstü, tam çözünürlük) her doğrudan bağlantıda kullanılır; kararsız bağlantıda ayrıca geçiş gerekmez. Doğrudan bağlantıda görüntü veri kanalı yerine WebRTC'nin video kanalından gider. Veri kanalında tek bir kayıp paket arkasındaki bütün kareleri bekletir (mobil veride donma); video kanalında tarayıcı kayıp paketi kendisi yeniden ister (NACK), kurtarılamazsa anahtar kare ister. Gösterilen her kare onaylanır, gecikme buradan ölçülür. Mobil ağ benzetiminde (%3 kayıp, 80 ms) 7 fps yerine 50 fps. Tünel bağlantısında görüntü WebSocket üzerinden gider.
  - Bit hızı 10 Mbps'den başlar, üst sınırı 30 Mbps (normalde 20 Mbps). Bağlantı kaldırmazsa kendiliğinden düşer.
  - Geride kalan izleyici için kodlayıcı yeniden başlatılmaz; saniyede bir gelen anahtar kareden devam eder (yeniden başlatma her seferinde kısa bir donma demekti).
- **Telefondan oynamak:**
  - Sağ alttaki kol düğmesiyle ekran üstü kol açılır. Düzeni GeForce NOW'a benzer: üst köşelerde LT/LB ve RB/RT, solda yön tuşları ve sol çubuk, sağda ABXY ve sağ çubuk, alt köşelerde L3/R3, üst ortada Back / kolu gizle / Start.
  - Çoklu dokunma desteklenir: iki çubuk ve birkaç düğme aynı anda kullanılabilir. Kol açıkken ekrana dokunmak fareyi oynatmaz.
  - Telefonu yatay tutmak daha rahattır.
  - **Sağ çubuk yerine parmakla kaydırma:** Menüde Oyun kolu → Sağ çubuk. Ekranın sağ yarısında parmağı kaydırınca kamera döner; hassasiyet 1-100 arası kaydırma çubuğuyla ayarlanır (üstel: her 17 adımda yaklaşık iki katı).
    - **Parmakla kaydır (fare):** Kaydırma göreli fare hareketi olarak gider (PC oyunlarında fareyle bakma); parmak hareketi birebir kameraya geçer, oyunun çubuk hız sınırına takılmaz. Windows'ta.
    - **Parmakla kaydır (çubuk):** Parmağın hızı sağ çubuğun itilme miktarına çevrilir: parmak durunca kamera durur, ters yöne çekince hemen döner. Fırlatıp bırakınca dönüş kısa bir süre (en çok 0,2 sn kadar) sürer; yeniden dokununca hemen durur. Dönüş hızının üst sınırı oyunun kendi çubuk hassasiyetidir. Yalnızca kolla oynanan oyunlar için.
- **Ses:** Doğrudan bağlantıda (oyun modu açık olmasa da) bilgisayarda çalan ses (Windows ses çıkışının kopyası, WASAPI) Opus'a kodlanıp WebRTC ses kanalıyla gider; bilgisayarda da duyulmaya devam eder. Paketler RED ile gider (her paket önceki ikisinin kopyasını da taşır; mobil veride kaybolan paketler kopyadan geri gelir, RED desteklemeyen tarayıcıya düz Opus). Ses ayrı bir akıştır, tarayıcı onu görüntüye eşlemeye çalışıp bozmaz. Kötü ağ denemesi için `-tags netsim` derlemesi ve `RD_NETSIM="loss=0.02,jitter=30,stall=200,every=4000"`. Bağlı herkese tek yakalama ve tek kodlayıcı paylaştırılır. İzleyicide menüde "Bilgisayarın sesi" ile kapatılabilir (kapalıyken hiç gönderilmez). Sesli görüşme sürerken o izleyiciye gelmez (görüşmedeki sesler bilgisayarda çaldığından yankı olurdu). Telefon tarayıcıları sesi ilk dokunuştan sonra başlatır. macOS'ta henüz yok.
- **Kendi düzenin:** Menü > Oyun > Kol düzeni ile düğmeleri sürükleyip taşıyabilir, büyütüp küçültebilir, gizleyebilirsin. Her oyun için ayrı düzen kaydedilir (o cihazda durur).
- **Titreşim:** Oyunun titreşimi takılı kola iletilir; ekran üstü kolda Android telefonun kendisi titrer (iPhone tarayıcısı buna izin vermez). Ayarlar > Oyun titreşimi ile kapatılır.
- **Gerçek kol:** Tarayıcının bağlı olduğu bilgisayara takılı Xbox ya da PlayStation kolu (tarayıcının "standard" düzeni) kendiliğinden okunur. Bir düğmeye basınca algılanır.
- **Kurallar:**
  - Her bağlanan kişiye ayrı bir sanal kol takılır, en fazla 4 kişi.
  - Kolu yalnızca fare/klavye izni olanlar kullanabilir; yalnızca izleme izni olanlar kullanamaz.
  - Bağlantı 2,5 sn kesilirse, sayfa arka plana geçerse ya da kol kapatılırsa basılı tuş kalmaz. Oturum bitince sanal kol çıkarılır.
- **Exe'nin içindeki DLL:**
  - Sürücüyle konuşmak için açık kaynaklı `ViGEmClient.dll` (MIT, [nefarius/ViGEmClient](https://github.com/nefarius/ViGEmClient)) exe'nin içinde taşınır.
  - Zararlı bir şey değildir: yalnızca sanal kolu takar, günceller ve çıkarır.
  - Uygulama açılırken çıkarılmaz. Yalnızca kol ilk kullanıldığında veri klasörüne yazılır (`%LOCALAPPDATA%\RemoteDesk\ViGEmClient-<özet>.dll`) ve oradan yüklenir.
  - Tam yolu ve SHA-256 özeti Oyun sayfasında görünür.
  - DLL kaynaktan MinGW ile derlenir (`bash scripts/build-vigem.sh`); lisans metni `internal/input/vigem/LICENSE.txt` dosyasındadır.
- **macOS:** Sanal kol yok (bağlanan kişiye "desteklenmiyor" bildirilir). Oyun modunun görüntü ayarları çalışır.

### Diğer
- **Dil:** Türkçe ve İngilizce.
  - Uygulama sistemin diliyle açılır; Ayarlar > Genel > Dil'den değiştirilir.
  - İzleme sayfası tarayıcının diliyle açılır; izleme ekranındaki ayar menüsünden değiştirilir.
  - Adlar, sohbet mesajları ve dosya adları arayüz çevirisine girmez.
- **Sohbette otomatik çeviri:** Sohbetteki *Otomatik çevir* anahtarını bir kez açınca gelen her mesaj senin diline çevrilir; tercih hatırlanır. Her mesajın altında "Orijinali göster" bağlantısı olur.
  - Önce tarayıcının kendi çeviricisi kullanılır (Chrome/Edge, cihazda, sınırsız); yoksa anahtarsız Google Çeviri.
  - İsteğe bağlı: *Çeviri ayarı*'ndan Google Cloud Translation API anahtarı girilirse resmi API kullanılır; anahtar uygulamada kalır, bağlananlara gitmez.
  - Varsayılan kapalı: açıkken mesaj metni tarayıcının çeviricisine ya da Google'a gider.
- **Bildirim alanı simgesi** (Windows):
  - Ana pencere kapanınca uygulama arka planda bağlantı almaya devam eder.
  - Simgeye sağ tıklayınca menü açılır.
- **Bilgisayar açılınca başlat:** Oturum açınca arka planda başlar.
- **Engellenen tıklama:** Bağlanan kişinin tıklaması uygulanmadıysa (ana kullanıcı fareyi kullanıyor ya da yalnızca izleme izni var) o noktada sönen bir halka görünür.
- **Aynı anda kullanım** (deneysel): Bağlanan kişi kendi hayalet imleciyle çalışır, ana kullanıcının imleci oynamaz. Kapalıyken ana kullanıcı fareye dokununca kontrol ona geçer ve uzaktaki kişinin imleci adıyla gösterilir.
- **Yönetici:** Windows'ta "Yönetici olarak yeniden başlat" ile yönetici olarak çalışan pencereler de kontrol edilebilir.
- **Kilit ekranı ve yönetici onayı (UAC)** (deneysel, Windows, varsayılan kapalı): Ayarlar > Güvenlik altından kurulan küçük bir Windows servisiyle bu ekranlar da uzaktan görülür ve kullanılır. Servis yoksa izleyiciye uyarı gösterilir.
  - Kimin göreceği ve kullanacağı Ayarlar > Güvenlik > Şifreler ve yetkiler'den seçilir; başlangıçta yalnızca **sabit şifreyle** bağlananlar. Yetkisi olmayan bu ekranları görmez, şifresiz gelene hiç verilmez.
  - Servis SYSTEM olarak çalışır; dosyası `Program Files\Meetdesk` altındadır, yalnızca kuran kullanıcıya açık ve ağa kapalı bir boru dinler. Normal masaüstünde hiçbir şey yapmaz.
  - **Riski:** o bilgisayarda senin hesabınla çalışan zararlı bir program da servisi kullanıp kendine yönetici onayı verebilir. Gerekmiyorsa kurma; aynı yerden kaldırılır.
- **Güncelleme:** GitHub sürümleri denetlenir, tek tıkla kurulur (SHA-256 doğrulamalı).

## Sunuculu / sunucusuz mod

`config.go` içindeki `HubServer` doluysa uygulama **buluşma sunucusunu** kullanır: kalıcı ID, cihaz listesi, takımlar, doğrudan bağlantı el sıkışması. Boşsa **sunucusuz** çalışır: ID tünel adresidir ve her açılışta değişir.

Sunucu adresi repoda tutulmaz; derlemede `-ldflags "-X main.HubServer=..."` ile eklenir. Kaynak sırası: önce `RD_HUB_SERVER` ortam değişkeni, sonra proje kökündeki `.hubserver` dosyası (git'e girmez).

Kendi sunucunu kurmak için (Cloudflare Workers, ücretsiz katman yeterli):

```bash
cd server && npx wrangler deploy     # çıkan adresi .hubserver dosyasına yaz
```

Sunucudan görüntü, klavye/fare ya da şifre geçmez. Sunucu kimin çevrimiçi olduğunu bilir, el sıkışmayı iletir, cihaz kayıtlarını ve takım listelerini tutar. Çevrimiçi bilgisi sorgulanmaz; değişince sunucu bildirir. Böylece istek kotası korunur.

### Komut satırı seçenekleri (`Meetdesk-console.exe`)

| Seçenek | Açıklama |
|---|---|
| `-headless` | Pencere açmaz, ID ve şifreyi konsola yazar |
| `-autoaccept` | Şifresiz istekleri onay sormadan kabul eder (headless modda gerekli) |
| `-password X` | Sabit şifre |
| `-notunnel` | Tünel açmaz, sadece `127.0.0.1:port` (yerel test) |
| `-server URL` | Buluşma sunucusu (boş: sunucusuz mod) |
| `-concurrent` | Aynı anda kullanımı açık başlat |

## Mimari

Bağlantı şeması için [Bağlantı nasıl kuruluyor?](#bağlantı-nasıl-kuruluyor) bölümüne bak. Yerel arayüz (127.0.0.1, çerez anahtarlı) tünele **asla** açılmaz.

| Paket | İçerik |
|---|---|
| `internal/host` | Oturumlar (bağlantı türünden bağımsız `Conn`), şifre ve onay, çok kişili oturum, çizim, akış kontrolü, WebRTC |
| `internal/capture` | DXGI / GDI / CGDisplayStream yakalama, gizlenen pencerelerin karartılması |
| `internal/input` | `SendInput` / CGEvent; klavye scancode ile, telefon metni Unicode olarak; ViGEmBus sanal Xbox 360 kolu |
| `internal/desktop` | Ad etiketi ve çizim katmanı (saydam, tıklamayı geçiren pencereler), WebView |
| `internal/hub` | Buluşma sunucusu istemcisi (tek kalıcı bağlantı, takım işlemleri) |
| `internal/app` | Durum, ayarlar, yerel API, cihaz listesi, güncelleme |
| `server/` | Buluşma sunucusu (Cloudflare Worker) |
| `web/` | Gömülü arayüz: ana pencere ve izleme penceresi; `i18n.js` + `i18n-en.js` çevirir (anahtar Türkçe metindir) |

## Bilinen sınırlar

- Ctrl+Alt+Del gönderilemez. Yeniden başlatma sonrası ilk Windows girişinden önce bağlanılamaz (Meetdesk oturum açılınca başlar).
- Pano metin, resim (en çok 16 MB) ve dosya taşır; biçimli metin (kalın, tablo) düz metin olarak geçer.
- macOS'ta menü çubuğu simgesi (pencere kapanınca arka planda çalışır, Cmd+Q tamamen çıkar), sağ alt oturum paneli, ekrana çizim, işaret dairesi, engellenen tıklama halkası, yazı alanında telefon klavyesi ve oyunlarda fareyle bakma var. macOS çizim katmanını ekran yakalamadan dışarıda bırakmadığı için izleyiciler çizgiyi kendi çizimlerinin üstünde görüntüde de görür. Aynı nedenle gizlilik modu ve bağlananlardan gizleme macOS'ta yok (yerelde gizlenen şey izleyicide de gizlenirdi). Sanal oyun kolu da yok: macOS'ta sanal HID aygıtı Apple'ın özel izni gerektirir.
- Bağlananlardan gizleme pencere alanına göre çalışır: Windows'un kendi bildirimleri (ör. WhatsApp mesaj bildirimi) gizlenmez. Tarayıcıda "başlığında şu geçen" kuralı o sekme açıkken bütün pencereyi karartır.
- Doğrudan bağlantı STUN ile kurulur; simetrik NAT gibi zor ağlarda tünel kullanılır (TURN yok).

## Derleme

```powershell
./build.ps1                      # geliştirme derlemeleri -> dist/
bash scripts/build-release.sh    # sürüm paketleri -> dist/release/
```

Sürüm betiği, macOS `.app` paketlerini `rcodesign` ile Developer ID'yle imzalar, Apple noterliğine gönderir ve onayı staple eder. Anahtarlar repo dışında, `~/.agentic-signing/apple` klasöründe durur. Hızlı yerel deneme için `MAC_SIGN=1` kullan: ad-hoc imza atılır, noterlik yapılmaz. Sürüm numarası `main.go` içindeki `appVersion`'dan alınır. İkon `go run ./cmd/mkicon` ile üretilir (macOS `.icns`, Windows `.ico`, arayüz için `web/icon.png`). Windows exe'ye gömülen ikon ve sürüm bilgisi `bash scripts/winres.sh` ile `rsrc_windows_amd64.syso` dosyasına yazılır (MinGW `windres` gerekir); sürüm betiği bunu kendisi çalıştırır.

## Lisans

[MIT + Commons Clause](LICENSE). Ücretsiz kullanabilir, değiştirebilir ve paylaşabilirsin (telif ve lisans notu kalmak şartıyla). **Satamazsın:** programı, değiştirilmiş hâlini ya da değerini esas olarak ondan alan bir ürün veya hizmeti (barındırma ve destek dahil) para karşılığı sunamazsın. Bağlayıcı olan `LICENSE` dosyasındaki İngilizce metindir. Birlikte gelen üçüncü taraf bileşenler kendi lisanslarıyla dağıtılır.
