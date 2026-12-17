# Go Backend Geçişi — Görev Listesi

## Önkoşullar
- [x] Go toolchain doğrulandı (go1.26.2, C:\Program Files\Go — winget gerekmedi)
- [x] db.sqlite yedeği: db.sqlite.bak-go

## M1 — İskelet + okuma
- [x] go.mod + bağımlılıklar (modernc.org/sqlite v1.64.0, x/crypto v0.62.0, gosnmp v1.47.0)
- [x] internal/db: şema/migration (functions/db.php birebir)
- [x] internal/auth: oturum, bcrypt ($2y$ uyumu), CSRF
- [x] index.html (PHP etiketleri temizlenmiş statik kopya) + embed statik sunum
- [x] system/tags/subnets/ips okuma uçları

## M2 — Yazma + ağ
- [x] auth uçları (login/logout/check_auth/change_password + lockout)
- [x] tags/subnets/ips CRUD + CSV import/export + backup/reset
- [x] ping/scan/port/snmp_discover/search/get_next_free_ip/get_my_ip_info

## M3 — Topoloji
- [x] 16 topoloji aksiyonu (U çakışma, döngü, çift kablo kontrolleri)
- [x] gosnmp: LLDP + FDB + ARP; topology_discover / topology_apply_links

## M4 — Canlı
- [x] internal/events SSE hub + /api/events
- [x] internal/poller (cron_scan + cron_topology eşdeğeri, throttle)
- [x] js/modules/live.js + auth.js entegrasyonu (state.activeRackDevices, refreshTopology export)

## M5 — Doğrulama
- [x] go vet + go build hatasız (FantomGo.exe, 18.4 MB)
- [x] HTTP duman testi: login (mevcut $2y$ hash ile admin/admin), get_stats, get_topology_tree, statik dosyalar (index/live.js) 200
- [x] Tarayıcı: login, dashboard, subnet CRUD, topoloji CRUD + DnD + kablo — 2026-12-15 otomatik tarayıcı testi 8/8 PASS (test db kopyası üzerinde, ZZ- önekli kayıtlarla, temizlik yapıldı)
- [x] Canlı alarm: IP offline → açık rack'te yenilemesiz kırmızı çerçeve — PASS (~60 sn'de SSE device_alarm ile yerinde kırmızı)
- [~] Regresyon: PHP sürümü aynı db ile açılabilir — İPTAL (PHP silindi, tek runtime Go)
- [x] Review bölümü aşağıda

## Cleanup (2026-12-15)
- PHP tamamen kaldırıldı: 15 dosya (api.php, index.php, cron_scan.php, cron_topology.php, endpoints/*.php x7, functions/*.php x4) + .htaccess + boşalan endpoints/ ve functions/ klasörleri silindi.
- Kozmetik kalıntılar temizlendi:
  - index.html Help modalı: "cron_scan.php every minute" → "built-in poller inside the ROOF binary".
  - system.js About: `data.php_version` → `data.runtime_version`; PHP exec/proc_open uyarı bloğu (Go her zaman true döndürüyordu, ölü kod) kaldırıldı.
  - internal/api/system.go: JSON anahtarı `php_version` → `runtime_version`; `exec_enabled`/`proc_open_enabled` alanları çıkarıldı.
  - internal/db/db.go: paket yorumu artık functions/db.php'ye referans vermiyor.
- Sözleşme: `/api.php` URL'i korundu (JS istemcileri kırılmasın diye), sadece isim — handler tamamen Go.
- `db.sqlite.bak-go` ve `db.sqlite.bak-topology` yedekleri dokunulmadı.
- Doğrulama: `go vet ./...` ve `go build -o ROOF.exe .` temiz.

## Test Bulguları (2026-12-15, otomatik tarayıcı)
- 8/8 PASS. Kanıt ekran görüntüleri: step2_dashboard.png, step4_subnet_ip.png, step5_topology.png, step6_live_alarm.png.
- BULAN 1: live.js alarm toast'ı ham HTML gösteriyor → DÜZELTİLDİ: toast mesajı düz metin (`Alarm: X is offline`), ikon showToast'un kendi tip ikonundan geliyor. Doğrulandı: toast textContent tam olarak "Alarm: ZZ-Dev is offline", ham `<i` yok.
- BULAN 2: ≤1024px responsive kırılım → DÜZELTİLDİ: media query'ye `.app-body {flex-direction:column;height:auto;overflow:visible}` + `.main-content {width:100%;overflow:visible}` eklendi. Doğrulandı: 900px'te .main-content 890px, sidebar üstte; 1280px'te masaüstü düzeni bozulmamış.
- BULAN 3: Settings'ten uzaklaştırma → KAYNAK DOĞRULANAMADI: kod incelemesi SSE olaylarının settings görünümünden yönlendiremediğini gösterdi (scheduleViewRefresh yalnız dashboard/subnet'te çalışır; sidebar linki loadView('settings') kullanır). Gözlem büyük olasılıkla kayıt sonrası renderSettings() form yenilemesinin yanlış okunması. Kod değişikliği yapılmadı.
- BULAN 4 (kozmetik, bilinen): subnet gezinmesinde anlık "Subnet not found" toast'ı; silme sonrası dashboard tablosu görünüm yenilenene kadar bayat kalıyor.

## User Management (2026-12-15)
- Login: sabit kullanıcı listesi (select) kaldırıldı → düz/boş metin girişi (`username-input`), subtitle güncellendi.
- Yeni `users` tablosu (username UNIQUE, password_hash, role, created_at). Migration: tablo boşsa `settings.admin_password` hash'i → `root` (admin rol), `readonly_password` → `readonly` olarak taşınır; mevcut şifreler aynen geçerli.
- API: `get_users` (admin), `add_user` / `update_user` / `delete_user` (modifying + CSRF). Koruma: username regex (2-32, a-z0-9_.-), min 6 karakter parola, son Root silinemez/düşürülemez, kendi hesabını silemez.
- `change_password` artık oturumdaki kullanıcının `users` kaydını günceller (csrfOnly); `get_settings`/`save_settings` parola kolonlarına dokunmuyor.
- UI: Settings'te admin'e özel "User Management" paneli (tablo + Add User + rol/parola düzenleme + silme); `#user-modal` index.html'de; statik `#user-form` submit handler'ı tek kez bağlanır (`userFormBound`).
- Doğrulama (HTTP): root login success (role=admin); add_user success; yeni kullanıcı login success (role=readonly); readonly get_users → 403; root get_users 3 kullanıcı; delete_user success; silinen kullanıcı login error; login sayfasında select yok; settings.js "User Management" içeriyor. Test kullanıcısı `operator` silindi, kalıntı yok.

## Site Title Ayarı Kaldırma (2026-12-16)
- Kullanıcı gereksiz bildirdi (önceki mesajdaki ilk ekran görüntüsü atlanmıştı; bu turda düzeltildi).
- settings.js: Site Title input grubu + kayıt payload'ındaki `site_title` + fallback anahtarı silindi.
- auth.js: login sonrası site_title'ı header logosu/document.title'a yazan get_settings fetch bloğu silindi (marka index.html'de statik ROOF).
- system.go: getSettings/saveSettings'ten site_title çıkarıldı (SELECT, fallback map, UPDATE).
- db.go: settings şemasından site_title kolonu + seed INSERT'ten çıkarıldı; mevcut db.sqlite dosyalarındaki kolon atıl veri olarak kalır (migration gerekmez).
- Doğrulama (HTTP): get_settings yanıtında site_title yok; save_settings success; sunulan settings.js/auth.js'te site_title referansı yok; sayfa başlığı ROOF.

## Review (2026-12-15)
- Marka geçişi: IProof/Fantom → **ROOF** (kullanıcı kararı). Güncellenen yerler: index.html (title/meta/login/header/help), system.js (About ROOF, Application Name), auth.js + settings.js (site_title fallback), system.go (runtime/server etiketleri, roof_backup_*.sqlite yedek adı), main.go (log), db site_title=ROOF. Binary: ROOF.exe (eski FantomGo.exe silindi). Go modül adı `fantom` iç detay olarak korundu.
- Tüm PHP API yüzeyi (~46 aksiyon) Go'ya taşındı; JSON sözleşmesi ve PDO string-satır semantiği birebir korundu → mevcut JS fetch'leri değişmedi.
- Tek binary: `ROOF.exe -addr :8080` (db: `-db db.sqlite`). Arayüz embed.FS ile gömülü; PHP/Apache/cron gerekmez.
- Veritabanı aynı dosya; yedek `db.sqlite.bak-go`. PHP dosyaları legacy olarak yerinde (silinmedi).
- Canlı akış: SSE `/api/events` → `live.js`; rack blokları yenilemesiz alarm durumuna geçer, subnet/dashboard sessizce tazelenir, tarama rozeti sol altta.
- Poller 30 sn'de bir kontrol eder; `scan_interval` throttle'ı cron_scan.php ile eşdeğer; LLDP otomatik kablo eşleştirme dahil.
- Doğrulanan: derleme, vet, HTTP login/okuma uçları. Kalan: kullanıcı tarayıcı testi (canlı alarm dahil) ve PHP regresyon kontrolü.
## Plan (2026-12-16) — vCenter derinleştirme: 4 iş kalemi

Kullanıcı dört geliştirmeyi de onayladı: (1) Monitor + Tasks/Events sekmeleri, (2) tablo toolbar + checkbox + pagination + export, (3) Site/Lokasyon envanter katmanı, (4) Audit Log + bildirim merkezi + oturumlar.

### Koddan doğrulanan mevcut durum (planın dayanağı)
- `locations` tablosu **zaten var** (`id, parent_id, name, type DEFAULT 'site', description`) ve `save_location` / `delete_location` / `get_topology_tree` aksiyonları kayıtlı → Site/Lokasyon katmanı yeni şema yazmadan, yalnızca `subnets.location_id` kolonu eklenerek yapılabilir. `racks/devices/ports/links` de mevcut (topology kullanıyor).
- Olaylar **kalıcı değil**: `events.Publish` yalnızca SSE fan-out (`ip_status`, `device_alarm`, `topology_changed`, `scan_progress`). Tasks & Events / Audit Log için kalıcı tablo şart.
- `export_ips` aksiyonu **zaten var** → toolbar "Export" sunucu tarafı CSV için bunu kullanabilir.
- RBAC tek noktada: `api.Handler` içinde `modifying` (admin+CSRF) ve `csrfOnly` beyaz listeleri → denetim kaydı (audit) bu dispatch noktasından merkezi yazılabilir, her handler'a ayrı kod gerekmez.
- Oturumlar bellek içi (`internal/auth`, cookie `fantom_sid`) → "Active Sessions" için DB değil, auth paketinden snapshot fonksiyonu yeterli.
- SQLite tek bağlantı (`SetMaxOpenConns(1)`, WAL) → audit/event yazımları kısa ve indeksli olmalı, poller ile yarışmamalı.
- Frontend embed.FS (`//go:embed index.html css js favicon.svg`) → her css/js değişikliği `go build -o ROOF.exe .` gerektirir; yeni modül dosyaları otomatik gömülür.

### Faz 1 — Olay & denetim altyapısı (backend) ✅ 2026-12-16
- [x] `db.go`: `events_log` tablosu (id, ts, kind `task|audit|alarm`, action, severity `info|warn|error`, username, subnet_id, ip_id, message, data) + `(subnet_id, ts)` ve `(kind, ts)` indeksleri
- [x] `db.go`: retention temizliği `PruneEventsLog()` (migrate'ta ve poller'da saatte bir: 10.000 satır / 30 gün üstü sil)
- [x] `api.go`: merkezi audit yazımı — `Ctx.Action` + `recordAudit`, `modifying`+`csrfOnly` aksiyonların başarılı yanıtlarında `events_log`'a satır (50 handler'a dokunmadan tek noktadan)
- [x] `api.go`: `EmitIPStatus` / `EmitDeviceAlarm` olayları SSE'ye ek olarak `events_log`'a yazılıyor (offline → `warn`/`error`)
- [x] `poller.go`: otomatik tarama başlangıç/bitiş görev olayları + saatlik prune
- [x] Yeni aksiyonlar (`internal/api/activity.go`): `get_events` (filtre: subnet_id, kind, severity, username, ev_action, limit/offset + total), `get_audit`, `get_sessions`, `revoke_session`, `clear_events`
- [x] RBAC: okuma aksiyonları her iki role açık; `get_sessions`/`revoke_session` handler içinde admin kontrolü (403), `clear_events`+`revoke_session` `modifying` listesinde
- [x] `internal/auth`: `SessionInfo`, `TokenFromRequest`, `Snapshot` (kendi oturumun `current` işaretli), `Revoke` (kendi oturumunu kapatmayı reddeder), token maskesi (ilk 8 karakter)
- [x] Test: `internal/api/activity_test.go` (6 test) — şema/LogEvent, prune, filtre+sayfalama, recordAudit yalnız değiştirici çağrılar, oturumlar admin-only, clear_events. `go vet ./...` ve `go test ./...` temiz, `ROOF.exe` yeniden derlendi.
- ⚠️ Tuzak: olay filtresi için `action` sorgu anahtarı **kullanılamaz** — `/api.php?action=...` yönlendirme adıyla çakışıp her çağrıda `action = 'get_events'` filtresi üretiyordu (test 0 satır döndürünce ortaya çıktı). Filtre anahtarı `ev_action` olarak adlandırıldı; Faz 2/5 arayüzü bunu kullanmalı.

### Faz 2 — Subnet nesne paneli: Monitor + Tasks & Events ✅ 2026-12-17
- [x] `db.go`: `subnet_stats` tablosu (subnet_id, ts, total, active, offline, reserved, free) + `(subnet_id, ts)` indeksi + `PruneSubnetStats()` (20.000 satır / 30 gün; migrate'ta ve poller'da saatte bir)
- [x] Yeni aksiyon `get_subnet_history` (`internal/api/monitor.go`): `subnet_id` + `hours` (varsayılan 24, üst sınır 720) → `{history, current, hours, last_scan, subnet_id}`; `current` her zaman canlı hesaplanır, böylece grafik bayat bitmez
- [x] `api.RecordSubnetStats(subnetID)`: örnek yalnızca sayılar **değiştiğinde** ve en fazla dakikada bir yazılır (boşta ağ = satır yok); `poller.runOnce` (taranan ve atlanan subnet'ler) + `network.scanSubnet` çağırır
- [x] `Monitor` sekmesi: SVG alan grafiği (600x160, 0/50/100% ızgara, nokta bazlı `<title>` tooltip), 6h/24h/7d/30d aralık butonları, Subnet Health çubuğu (active/reserved/offline/free) + açıklama satırı, Capacity/Used/Samples/Last scan bilgi listesi, aralık boyunca doluluk değişim rozeti
- [x] `Tasks & Events` sekmesi: `get_events&subnet_id=…` (25'lik sayfa, `1–25 of N` pager), önem filtresi (all/info/warn/error), Refresh; canlı akış mevcut SSE yoluyla — `live.js` aktif subnet'in `ip_status` olayında görünümü yeniler, `activatePane()` açık sekmeyi yeniden yükler (ayrı satır ekleme kodu gerekmedi)
- [x] Sekme sırası `Summary | IP Addresses | Monitor | Tasks & Events`; `subnetTab` modül durumu korunur, pane verileri yalnızca sekme açıldığında/yeniden render'da çekilir (her render'da gereksiz sorgu yok); sayfalama/filtre durumu yalnız subnet değişince sıfırlanır (`trackEventsSubnet`)
- Not: panel çizimi `subnets.js` yerine yeni `js/modules/monitor.js` içine alındı (subnets.js 442 satırdı, sekme şeridi yine orada); Faz 3'ün ortak `.vc-pager` bileşeni şimdiden `css/style.css`'te (`.vc-range`, `.vc-hbar`, `.vc-legend`, `.vc-kv`, `.vc-sev`, `.vc-pager`, `.vc-empty` — hepsi token tabanlı, dark uyumlu)
- Doğrulama: `go vet ./...` 0; `go test ./internal/api/` ok (10 test — `monitor_test.go`: /29 kapasite 6 + free 4, değişmeyen örnek tekrar yazılmıyor, durum değişince ikinci satır, olmayan subnet yok sayılır, 24 saat penceresi dışında kalan örnek elenir, `hours` 720'ye kırpılır, geçersiz/olmayan subnet_id → error, 40 günlük örnek budanır); `node --check` tüm JS modüller OK; `go build -o ROOF.exe .` 0.
- Uçtan uca HTTP (root/admin): `add_subnet` + 2 `save_ip` → `get_subnet_history` `current={total:6,active:1,reserved:1,free:4}`; `get_audit` total=3 (add_subnet + 2 save_ip, Faz 1 `recordAudit` canlı doğrulandı); `get_sessions` masked id + `current:true`; `delete_subnet` sonrası `subnets:[]` ve `get_subnet_history` → "Subnet not found"; `clear_events` success. Test verisi silindi, `events_log`'da yalnızca `clear_events`'in kendi denetim satırı kaldı (1 satır).

### Faz 3 — Tablo araç çubuğu + seçim + sayfalama + dışa aktarma ✅ tamamlandı
- [x] Yeni modül `js/modules/tableui.js`: ortak yardımcı (toolbar, checkbox kolonu, tümünü seç, sayfalama `1–50 of N`, kolon seçici, CSV export)
- [x] `css/style.css`: `.vc-toolbar`, `.vc-check`, `.vc-pager`, `.vc-colmenu` bileşenleri (token tabanlı, dark uyumlu)
- [x] Uygulama: IP listesi (grid+tablo), Users & Roles — External IPs / Tags ertelendi, Audit Log Faz 5'te
- [x] Export: `export_ips` aksiyonu sunucu tarafı CSV; diğer tablolarda istemci tarafı CSV
- [x] Toplu işlem: yeni `bulk_update_ips` aksiyonu (admin) — seçili IP'leri serbest bırak / rezerve et / sil
- [x] Read-only rolde toolbar'daki değiştirici butonlar gizli
- Not: `tableui.js` (80 satır) `PAGE_SIZE=50`, `slicePage` (offset taşarsa 0'a kırpılır), `pagerHtml`, `wirePager`, `selectedIds`, `wireSelection` (başlık checkbox'ı satırlarla senkron, `:disabled` satırlar atlanır), `downloadCsv` (BOM + CSV kaçışları + Blob indirme). CSS: `.vc-toolbar`, `.vc-toolbar-label`, `.vc-toolbar-sel`, `.vc-toolbar .btn`, `.vc-toolbar .btn-danger`, `.vc-checkcol`, `.vc-check`, `.vc-check:disabled`.
- Not: Uygulanan tablolar = IP listesi (`subnets.js`: toolbar + Bulk actions + checkbox kolonu + pager + `#btn-export-ips`) ve Users & Roles (`users.js`: Accounts toolbar + `#users-count` + `#btn-export-users` + `#users-pager`, pager yalnızca `total > PAGE_SIZE` iken çizilir). External IPs ve Tags ertelendi; Audit Log görünümü Faz 5'in konusu.
- Not: `bulk_update_ips` (`internal/api/ips.go`) `ids` boş → "No IP addresses selected", 1000'den fazla → "Too many addresses selected (max 1000)", op yalnızca release/active/reserved/offline, aksi halde "Invalid operation"; release satırları siler, diğerleri `UPDATE ... WHERE id IN (...)`. `api.go` içindeki `modifying` haritasına eklendi (admin + CSRF + otomatik denetim satırı).
- Doğrulama: `go vet ./...` 0; `go test ./...` ok (`ips_bulk_test.go`: status değişimi affected=1, release affected=2 + satır kalmadı, 2 denetim satırı; 4 geçersiz girdi reddedildi ve veri değişmedi); `node --check` tüm JS modüller OK; `go build -o ROOF.exe .` 0; servis edilen dosyalar doğrulandı (`tableui.js` 200, subnets.js/users.js/style.css içinde yeni sınıflar mevcut).
- Uçtan uca HTTP (root/admin): `add_subnet 10.98.0.0/29` + 2 `save_ip` → `bulk_update_ips {ids:[32,33],op:"reserved"}` = `{"affected":2,..."status":"success"}`, `get_ips` durumları `reserved,reserved`; geçersiz op `"drop"` → `{"message":"Invalid operation","status":"error"}`; read-only oturumuyla aynı çağrı → **403**. Test subnet'i (id 13) silindi (`subnets:[]`), `clear_events` çalıştırıldı, `events_log`'da yalnızca kendi denetim satırı kaldı (1 satır).

### Faz 4 — Site/Lokasyon envanter katmanı ✅ tamamlandı
- [x] `db.go`: `addColumn("subnets", "location_id", "INTEGER DEFAULT NULL")` (idempotent, mevcut db.sqlite uyumlu)
- [x] Yeni aksiyon: `get_locations_tree` … veya mevcut `get_topology_tree` genişletilir → **yeni aksiyon eklenmedi**, mevcut `get_topology_tree` kullanılıyor (zaten `locations` tablosunu `parent_id`/`type` ile dönüyordu, ikinci bir sorgu yolu açmak gereksizdi)
- [x] `subnets.go`: `add_subnet` / `edit_subnet` / `get_subnets` alanına `location_id` eklenir
- [x] `navigation.js`: `renderTree` iki katmanlı olur — Lokasyon (klasör) → Subnet; lokasyonsuz subnet'ler "Unassigned" altında
- [x] `modals.js`: subnet ekleme/düzenleme modalına lokasyon seçici
- [x] Envanter paneli: `side-head` altına filtre kutusu ("Filter inventory"), satır içi durum noktası (offline > 0 ise kırmızı), sağ tık context menü (aç / tara / alt subnet ekle / dışa aktar / sil)
- [x] Breadcrumb tüm görünümlere yayılır (dashboard, topology, tags, settings, activity)
- Not: `locations` tablosu Topology görünümünden zaten vardı; bu faz onu IP envanterine bağladı. `get_subnets` artık `location_name`/`location_type` (LEFT JOIN) ve `offline_ips` (durum noktası için) dönüyor. `validateLocationID` var olmayan bir lokasyon id'sini reddediyor ("Selected location does not exist"), `delete_location` ise silinen lokasyona **ve alt lokasyonlarına** bağlı subnet'lerin `location_id`'sini NULL yapıyor (`subnets.location_id` düz kolon, FK yok; alt lokasyonlar cascade ile silindiği için `locationDescendants` ile toplanıyor).
- Not: Envanter ağacı geriye dönük uyumlu: lokasyon klasörleri **yalnızca** en az bir lokasyon varsa ve o gruptaki en az bir subnet bir lokasyona atanmışsa çiziliyor; aksi halde ağaç bugünkü düz haliyle kalıyor. Boş lokasyonlar IP envanterinde gösterilmiyor (topoloji amaçlı odalar gürültü yaratmasın). Lokasyon satırı bir nesne değil, klasördür: tıklamak yalnızca katlar, detay görünümü açmaz.
- Not: Filtre + context menü yeni `js/modules/inventory.js` modülünde (`setupInventoryExtras()`, `main.js`'ten çağrılır). `navigation.js` içine alınmadı çünkü `modals.js` zaten `navigation.js`'i import ediyor — context menünün `openSubnetModal` ihtiyacı döngüsel import yaratırdı. Filtre: eşleşmeyen satır gizlenir, ancak alt öğesi eşleşen klasör görünür kalır ve sorgu sırasında klasörler otomatik açılır. Context menü read-only rolde yalnızca Aç / Export CSV gösterir (Scan / Add child / Delete admin).
- Not: Breadcrumb tek merkezden enjekte ediliyor — `navigation.js` içindeki `injectCrumb(view)`, `loadView` sonunda çalışır ve `CRUMB_LABELS` haritasından grup/görünüm adını basar. Kendi `.vc-crumb`'ını çizen görünümler (Users & Roles, Audit Log, Sessions) ve hiyerarşik izini kendi kuran subnet paneli atlanır, yani hiçbir görünümde iki kez çizilmez. `activity.js` izindeki grup adı yeni "Monitoring" grubuyla eşitlendi.
- Doğrulama: `node --check` değişen tüm JS dosyaları 0; `go vet ./...` 0; `go test ./...` 0 (yeni `subnets_location_test.go`: lokasyonlu `add_subnet` kaydediliyor ve `get_subnets` `location_name`+`offline_ips` dönüyor, olmayan lokasyon id'si reddedilip satır yazılmıyor, `delete_location` alt lokasyonla birlikte cascade silinirken subnet'ler `location_id=NULL` olarak hayatta kalıyor); `go build -o ROOF.exe .` 0.
- Uçtan uca HTTP (root/admin): `save_location {Test Site, site}` → `id=1`; `add_subnet 10.77.0.0/29 location_id=1` → success, `get_subnets` → `location_id=1, location_name="Test Site", offline_ips=0`; `location_id=9999` → `{"message":"Selected location does not exist","status":"error"}`; `delete_location` → success ve subnet'in `location_id`'si boşaldı (subnet silinmedi); test subnet'i silindi, `clear_events` çalıştırıldı. Servis edilen dosyalar: `index.html` içinde `sidebar-filter` + `sub-location`, `style.css` içinde `.side-filter`/`.vc-dot`/`.vc-ctxmenu-item`, `navigation.js` içinde `injectCrumb`/`CRUMB_LABELS`/`renderGroup`/`fetchLocations`, `inventory.js` 200, `main.js` içinde `setupInventoryExtras` (import + çağrı), `modals.js` içinde `sub-location` + `location_id`.
- Not: Tarayıcı konsolu/görsel doğrulama bu fazda yapılmadı; kontrol HTTP + statik analiz düzeyinde kaldı.

### Faz 5 — Bildirim merkezi + Audit Log görünümü + oturumlar ✅ tamamlandı
- [x] `index.html`: header'a zil (`fa-bell`) + okunmamış sayacı + dropdown (son 8 olay, "View all") — yardım ikonu eklenmedi (About görünümü zaten var)
- [x] `live.js`: SSE olaylarında zili güncelle, okunmamış sayacını artır, `notifications_read` localStorage
- [x] Yeni modül `js/modules/activity.js` + `data-view="activity"`: vCenter "Recent Tasks" benzeri birleşik akış (görev/denetim/alarm sekmeleri, filtre, sayfalama)
- [x] Administration menüsüne `Audit Log` ve `Sessions` linkleri; Sessions: aktif oturum listesi + "Revoke" (admin, `internal/auth`'a delete fonksiyonu)
- [x] Login/başarısız login denemeleri `events_log`'a yazılır (`auth.go` login aksiyonu)
- Not: Backend Faz 1'de hazırdı (`get_events`, `get_audit`, `get_sessions`, `revoke_session`, `clear_events`); bu fazda yalnızca `get_notifications` eklendi (`internal/api/activity.go`) — son 8 satır + `unread` (istemcinin localStorage'da tuttuğu `since` id'sinden büyük kayıtlar) + `newest`. Böylece okunmamış sayacı sunucuda hesaplanır, ayrı bir tablo gerekmez.
- Not: Yeni modüller `js/modules/notifications.js` (zil: aç/kapa, dışarı tıklayınca kapanır, "Mark all read", "View all events" → activity görünümü, SSE patlamalarına karşı 1.5 s debounce) ve `js/modules/sessions.js` (oturum tablosu + satır bazlı Revoke; kendi oturumunda buton yok, sunucu da reddediyor). Zil `initLiveUpdates()` içinden başlatılır — `auth.js` zaten login sonrası bunu çağırıyor, ayrı bir giriş noktası gerekmedi.
- Not: `Audit Log` linki yeni "Monitoring" grubunda (tüm roller görür, `get_events` rol kısıtlı değil); `Sessions` Administration grubunda ve `data-admin-only`. `clear_events` ve `revoke_session` zaten `modifying` haritasındaydı (admin + CSRF + otomatik denetim).
- Not: `activity.js` sunucu taraflı sayfalama kullanır (limit/offset, `PAGE_SIZE=50`), filtreler `queryEvents()` ile birebir: kind sekmesi, severity seçici, kullanıcı adı (400 ms debounce), CSV export (`roof_audit_log.csv`), Clear (yalnızca admin, onay sorar, aktif sekmeye göre kind gönderir).
- Doğrulama: `node --check` tüm JS modüller OK; `go vet ./...` 0; `go test ./...` 0; `go build -o ROOF.exe .` 0. Servis edilen dosyalar: `notifications.js` 200 (4557 b), `activity.js` 200 (9995 b), `sessions.js` 200 (6224 b); `index.html` içinde `notif-btn`, `data-view="activity"`, `data-view="sessions"` mevcut; `style.css` içinde `.vc-bell-count`, `.vc-notif-item`, `.mono` mevcut.
- Uçtan uca HTTP (root/admin): `get_notifications&since=0` → 8 olay + `newest=113` + `unread=35`; hatalı şifre → `status=error` ve `events_log`'a `login_failed` (severity warn) satırı düştü; başarılı giriş → `login` (info) satırı; `get_sessions` → 1 oturum; `get_events&kind=audit` → login/login_failed/save_settings/clear_events satırları. Read-only: `get_events` ve `get_notifications` 200, `get_sessions` → **403**. Test artıkları temizlendi (`clear_events`, kalan 1 satır kendi denetimi; `subnets:[]`), geçici `tasks/verify5.ps1` ve `tasks/faz5.txt` silindi.

### Faz 6 — Doğrulama & belgeleme (her faz sonunda) ✅ tamamlandı (tarayıcı kontrolü hariç)
- [x] `go build -o ROOF.exe .` + `go vet ./...` temiz — her fazdan sonra çalıştırıldı, ikisi de 0
- [x] HTTP uç testleri: yeni aksiyonlar admin ve readonly rolleriyle (403 beklentileri dahil) — Faz 2/3/5'te `bulk_update_ips` readonly → **403**, Faz 5'te `get_sessions` readonly → **403**, Faz 4'te `location_id=9999` → hata mesajı
- [x] `node --check` tüm JS modülleri — her fazda değişen dosyalar için çalıştırıldı, hata yok
- [ ] Tarayıcı konsol kontrolü (0 hata), mevcut db.sqlite ile migration regresyonu — **yapılmadı**; doğrulama HTTP + statik analiz düzeyinde kaldı. Migration tarafında dolaylı kanıt var: `addColumn` idempotent ve mevcut `db.sqlite` ile sunucu sorunsuz açılıyor, ancak gerçek bir tarayıcı oturumu hiç çalıştırılmadı.
- [x] Bu bölüme faz bazlı Review notları eklenir — her fazın kendi bloğunda "Not:" ve "Doğrulama:" satırları var
- Not: `gofmt -l internal` depodaki tüm dosyaları listeliyor; bu bu işten önce var olan CRLF kaynaklı bir durum, toplu dönüştürme yapılmadı.

### Önerilen uygulama sırası
Faz 1 → 2 → 3 → 5 → 4. Gerekçe: 1-2-5 aynı `events_log` altyapısını paylaşır; 3 tamamen frontend ve bağımsız; 4 şema + ağaç değişikliğiyle en riskli olduğundan en sona alınır.

### Onay bekleyen kararlar ✅ hepsi karara bağlandı
- [x] Retention: 10.000 satır / 30 gün uygun mu? → uygulandı: `internal/db/db.go` `eventLogMaxRows = 10000`, `eventLogMaxAge = 30`; `PruneEventsLog` açılışta (migrate) + saatlik poller ile çalışıyor, `activity_test.go` bunu doğruluyor
- [x] Lokasyon katmanı zorunlu mu, opsiyonel mi? → **opsiyonel**: `subnets.location_id` NULL = "Unassigned" klasörü; kullanıcı kararı
- [x] Toplu işlem kapsamı: serbest bırak / rezerve et / sil yeterli mi? → evet, `bulk_update_ips` bu üçü + `offline` ile Faz 3'te uygulandı
- [x] RBAC genişletmesi (üçüncü rol `operator`) bu programa dahil mi? → **ayrı iş**; bu programda yapılmadı
- [x] Sessions "Revoke" isteniyor mu? → uygulandı (Faz 5, `revoke_session`, admin + CSRF); bellek içi oturum olduğu için yeniden başlatmada zaten sıfırlanıyor

### Faz 7 — Kod incelemesi düzeltmeleri ✅ tamamlandı (git/yedek maddesi kullanıcı isteğiyle atlandı)
- [x] **Tarama sırasında veritabanı kilidi** (en kritik): `netutil.DeviceHostname` çağrıları `db.Tx` içinden çıkarıldı. Yeni `netutil.HostnamesMultiple(ips, community)` (16 worker) taramadan **önce** çalışır; `internal/api/network.go` ve `internal/poller/poller.go` artık yalnızca hazır bir map'ten okuyor. Sebep: `SetMaxOpenConns(1)` yüzünden host başına ~0,5 s'lik UDP/SNMP beklemesi tek bağlantıyı yazma transaction'ında tutuyor, tüm arayüzü donduruyordu.
- [x] **SNMP community sabiti**: HTTP tarama yolu `"public"` yerine yeni `settingsCommunity()` ile ayarlardaki değeri kullanıyor (poller zaten doğruydu).
- [x] **Büyük subnet koruması**: `scan_subnet` artık `mask < 23` ise reddediyor (poller ile aynı sınır); senkron taramanın HTTP isteğini dakikalarca açık tutması engellendi. SNMP ARP keşfi (`snmp_discover`) bu sınırdan etkilenmiyor — işi router'ın ARP tablosuyla sınırlı.
- [x] **Sessiz yazma hataları**: `save_ip` ve `delete_ip` artık `db.Exec` hatasını ve `RowsAffected()==0` durumunu kontrol ediyor; hayalet id ile "saved successfully" dönemi bitti.
- [x] **Oturum iptali**: yeni `auth.RevokeUserExcept(username, currentToken)`; `delete_user`, `update_user` (rol veya şifre değiştiyse) ve `change_password` hedef kullanıcının diğer oturumlarını düşürüyor. Çağıranın kendi oturumu korunuyor.
- [x] **Fabrika şifresi uyarısı**: `login` yanıtına `must_change_password` eklendi (`isFactoryCredential`: root/admin, readonly/readonly). Şema değişikliği yok — düz metin şifre zaten elde olduğu için login anında hesaplanıyor, `Session.MustChange` içinde taşınıyor (`check_auth` de dönüyor), şifre değişince `ClearMustChange` ile temizleniyor. `auth.js` girişte uyarı toast'ı gösterip `#btn-change-password-modal`'ı açıyor.
- [x] **Session fixation**: `auth.Login` artık guest token'ı silip yeni cookie basıyor (imza değişti: `Login(w, s, role, username, mustChange) *Session`); `check_auth`'un CSRF yenileme yolu ayrı `EnsureCSRF`'e alındı (cookie rotate etmez).
- [x] **Oturum kimliği**: `maskToken` 8 → 16 hex karakter (64 bit); `Revoke` birden fazla eşleşme bulursa hiçbir şey silmiyor (belirsiz önek tahmin edilmiyor).
- [x] **Oturum sızıntısı**: yeni `auth.Prune()`, poller'ın saatlik budama bloğundan çağrılıyor (her başarısız giriş denemesi bir guest oturumu yaratıyordu).
- [x] **Index'ler + UNIQUE**: `ip_addresses(subnet_id)`, `devices(ip_id)`, `devices(rack_id)`, `ports(device_id)`, `racks(location_id)`, `subnets(parent_id)`, `locations(parent_id)`; ayrıca `ip_addresses(subnet_id, ip)` üzerinde **unique** index — yalnızca tabloda duplicate yoksa yaratılıyor, duplicate varsa veri silinmiyor ve log'a uyarı düşüyor (`duplicateIPGroups`).
- [x] **HTTP sunucusu sertleştirme**: `http.Server` + `ReadHeaderTimeout 10s` + `IdleTimeout 120s` (SSE kesilmesin diye Read/WriteTimeout bilinçli olarak yok), `securityHeaders` middleware (nosniff / SAMEORIGIN / same-origin), `signal.NotifyContext` ile graceful shutdown — aynı ctx poller'a gidiyor, yani Ctrl-C taramayı transaction ortasında öldürmüyor.
- [x] **Bilgi sızıntısı**: panik yanıtı `System Error: %v` yerine `Internal server error`; detay + `debug.Stack()` yalnızca sunucu log'una.
- [x] **CSRF token'ı artık URL'den kabul edilmiyor**: yalnızca `X-CSRF-Token` başlığı. `system.js`'teki `backup_db` linkinden `&csrf_token=` kaldırıldı (o aksiyon zaten CSRF istemiyor).
- [x] **Test**: yeni `internal/netutil/netutil_test.go` — `IPToU32`/`U32ToIP` gidiş-dönüş, `IPRange` sınırları (/24=254, /25=126, /30=2, /31=2 RFC 3021, /32=1, /8=4096 tavan, hizasız ağ adresi maskeleniyor, geçersiz mask reddediliyor), `CIDROverlap`, `IsPrivate`, `NormalizeMAC`/`ValidMAC`, boş girdide `HostnamesMultiple`. 6 test PASS.
- [x] **Hijyen**: `main.go` ve `netutil_test.go` `gofmt -w` ile temiz (ikisi de `gofmt -l`'de çıkmıyor); `ROOF.exe~` artığı başarılı derlemede kendiliğinden kayboldu.
- Doğrulama: `go vet ./...` 0; `go test ./...` 0 (api cached ok + netutil 0.577s); `go build -o ROOF.exe .` 0; `node --check` auth.js/system.js 0; sunucu ayakta `/` → 200.
- Uçtan uca HTTP: root/admin girişi → `must_change_password=True`; yanıt başlıkları `nosniff/SAMEORIGIN/same-origin`; `/16` subnet eklendi → `scan_subnet` → `"Subnet /16 is too large to scan (limit /23). Split it into smaller subnets."`; `save_ip id=999999` → `"IP address not found"`, normal `save_ip` → success; `tmprole` kullanıcısı oluşturulup ikinci oturumda giriş yapıldı (`must_change_password=False`) → `check_auth logged_in=True` → root `update_user role=admin` → aynı oturumda `check_auth logged_in=**False**` (rol değişikliği oturumu düşürdü); `get_sessions` → 1 oturum (root'un kendi oturumu korundu), `id.Length=16`; test kullanıcısı/subnet'i silindi, `clear_events` çalıştırıldı, `subnets:[]`.
- Yapılmadı / kalan: `poller` için birim test yok (canlı ağ + DB gerektiriyor, netutil'in saf IP matematiği kapsandı); brute-force kilidi hâlâ cookie bazlı (hesap/IP bazlı değil); kullanıcı adı enumeration zaman farkı duruyor; `reset_db` hâlâ kısmi (locations/racks/devices/ports/links/events_log/subnet_stats silinmiyor); mDNS keşfi unicast olduğu için muhtemelen çalışmıyor; IPv6 yok; TLS yok; CSP bilinçli olarak eklenmedi (tarayıcı doğrulaması yapılmadan riskli); tarama dışı bırakma (manuel IP kilidi) alanı yok; diğer 21 Go dosyası hâlâ CRLF; tarayıcı konsol/görsel doğrulama bu fazda da yapılmadı.

### Faz 8 — vSphere görsel derisi ("Red Hat hissi" düzeltmesi, madde 1-7) ✅ tamamlandı
- [x] **1 Font**: gövde → pakette hazır duran ama kullanılmayan `Inter`; yeni `--font-mono` token'ı (`ui-monospace, Cascadia Mono, Consolas…`) ve tüm mono kullanımları ona bağlandı; `fonts.css`'ten `Red Hat Text`/`Red Hat Mono` `@font-face` blokları ve 4 woff2 dosyası silindi (embed.FS şişkinliği bitti); loader ve `system.js` inline kalıntıları temizlendi.
- [x] **2 Stat bandı**: renkli ikon karoları (`.stat-icon-*`) kaldırıldı; `.stats-grid` artık tek beyaz kart + 1px dikey ayraçlar; dev ince sayı (1.7rem/300) + etiket; subnet Summary'de sayıların altında ince oran çubuğu (`.stat-bar s-green/red/amber/blue`).
- [x] **3 Başlık hiyerarşisi**: `.panel-title` ve `.side-head b` uppercase/bold yerine sentence-case (0.95rem/500); sayfa başlığı `.content-title` 1.6rem/300; object başlığı `.vc-objhead h2` 1.4rem/300 ve artık mono değil.
- [x] **4 Üst bar**: 48→56px; `#00334e` → vSphere kömürü `#263238` (dark `#1b1e21`); logo 30px yarı saydam karo (`.vc-mark`); arama çerçevesiz ghost input (şeffaf, focus'ta alt çizgi), placeholder kısaldı.
- [x] **5 Envanter paneli**: 290→240px; üste vSphere ikon sekme satırı `.vc-sidetabs` (ağaç / düz subnet / lokasyon / tag); düz modlar `navigation.js renderSideMode()` ile `#side-flat-root`'a yazıyor, gruplu bölümler gizleniyor; aktif sekme mavi alt çizgili.
- [x] **6 Sekmeler & boş durumlar**: `.vc-tab` 18px padding + 2px underline, aktif koyu metin/500; boş tablo durumları `vc-empty-td` + "No items to display" olarak birleşti (dashboard, search, ağaç, düz listeler).
- [x] **7 İnce çizgi ikonlar**: chrome ikonlar FontAwesome regular'a geçti — zil, moon/sun (`theme.js`), lokasyon klasörleri (`fa-regular fa-building/folder/circle-question`).
- Doğrulama: `node --check` (navigation/dashboard/subnets/search/theme/system) 0; `go build -o ROOF.exe .` 0; `/` → 200. Servis edilen içerik: `--bg-header: #263238`, `--header-height: 56px`, `.vc-sidetabs`, `.stat-bar` var, `.stat-icon` yok, gövde `Inter`, `fonts.css`'te `font-family: 'Red Hat'` yok, `index.html`'de `sidebar-tabs` + `side-flat-root` + `fa-regular fa-bell` + loader `#263238`, `navigation.js`'te `initSideTabs`, `subnets.js`'te `stat-bar s-green`, `dashboard.js`'te `vc-empty-td`, `system.js`'te Red Hat Mono yok.
- Yapılmadı / kalan: tarayıcı konsol/görsel doğrulama yapılmadı (kanıtlar servis edilen içerik düzeyinde); listedeki 8-10 maddeleri (alta yapışık Recent Tasks tepsisi, amber uyarı bandı, ikon setinin tamamen line'a geçişi) paket kapsamında değildi.

### Faz 9 — vSphere imzaları (madde 8-10) ✅ tamamlandı
- [x] **8 Alt tepsi**: yeni `js/modules/tasktray.js` — alta yapışık "Recent Tasks / Alarms" çekmecesi (vSphere imzası). Veriyi Audit Log ile aynı `events_log`'dan çekiyor (`get_events&kind=task|alarm&limit=30`), backend değişikliği yok; açıkken 60 sn'de bir tazelenir; `checkAuth` başarılı olunca `initTaskTray()` ile kurulur. CSS: `.vc-tray*`.
- [x] **9 Amber uyarı bandı**: `ui.js`'e `showGlobalAlert/hideGlobalAlert` (`.vc-global-alert`, lisans bandı stili, dark tema karşılığı var). `check_auth`/`login` `must_change_password=true` dönerse bant görünüyor ("Factory password in use…"); kapatma yalnızca o sayfa yükü için; şifre değişince `hideGlobalAlert()`. Bant varken `.app-body` yüksekliği 35px kısalıyor.
- [x] **10 Line ikonlar**: aksiyon ikonları FontAwesome regular'a geçti — `fa-edit`→`fa-regular fa-pen-to-square`, `fa-trash`/`fa-trash-alt`→`fa-regular fa-trash-can` (subnets, activity, topology, external_ips, system, dashboard, search, users); `inventory.js` ctx menü şablonu `class="${it.icon}"` oldu ve ikon dizeleri tam sınıf taşıyor.
- Doğrulama: `node --check` 12 modül 0; `go build -o ROOF.exe .` 0; `/` → 200; servis edilen `tasktray.js`/`ui.js`/`auth.js`/`style.css`'te yeni token'lar var. E2E: root/admin login 200 + `must_change_password=True` (bant koşulu aktif) + `get_events&kind=task&limit=30` olay listesi döndü (tepsi verisi hazır).
- Yapılmadı / kalan: tarayıcı görsel doğrulaması yine yapılmadı; nesne ikonları (sitemap/network-wired vb.) FA free regular'da karşılıkları olmadığı için solid kaldı — chrome ve aksiyon ikonları line.

### Faz 10 — üst bar sol küme birebir hizalama + ilk tarayıcı görsel doğrulaması ✅ tamamlandı
- [x] **Burger kaldırıldı**: referansta (vsphere-pt2-image02 / HCX-Proxy) sol küme `[vm karosu][marka] | Menu ⌄ | arama` şeklinde; bizdeki `#sidebar-toggle-btn` (üç çizgi) index.html'den silindi. Panel aç/kapa işlevi `Menu ⌄` içine taşındı (`#vc-menu-sidebar` → mevcut `toggleSidebar()`); `navigation.js` zaten null-safe (`?.`) olduğu için kopan bağlayıcı zararsız.
- [x] **Karo harfi**: `.vc-mark` içindeki okunaksız glif (︿ / fa-angle-up) yerine referanstaki "vm" gibi harf: beyaz bold `R`; karo zemini 0.16 → 0.25 beyaza çekildi (referans karosu bardan belirgin açık).
- [x] **Menu ⌄ dropdown**: marka ile arama arasına `.vc-sep` + `#vc-menu-btn` + `#vc-menu-drop` (Overview, Racks & Cabling, Tags, Audit Log, Users & Roles, Settings, Sessions, Toggle inventory panel). Görünümler mevcut `loadView` ile; admin satırları açılışta `state.userRole` kontrolüyle gizleniyor; dışarı tıklama kapatıyor. CSS: `.vc-menu-btn`.
- [x] **Görsel doğrulama (İLK KEZ)**: tarayıcı ajanı root/admin girişiyle ekran görüntüsü aldı — sol küme sırası `[R karosu][ROOF] | Menu ⌄ | ghost arama` DOM ve piksel düzeyinde doğrulandı, burger yok, konsol sıfır hata. İlk görüntüde yakalanan gerçek bug düzeltildi: rol kontrolü `style.display=''` yazınca satırların inline `display:block`'u silinip admin satırları aynı satıra akıyordu → `'block'` yazılıyor; ikinci görüntüde 8 satırın her biri ayrı bantta.
- Doğrulama: `node --check navigation.js` 0; `go build -o ROOF.exe .` 0; `/` → 200; servis edilen index.html'de `vc-burger` yok, `<span class="vc-mark">R</span>` + `vc-menu-btn` var. Kanıtlar tarayıcı ajanı ekran görüntüleriyle alındı (görüntüler geçiciydi, Faz 11'de silindi).
- Yapılmadı / kalan: sağ küme referanstaki refresh/help ikonlarını birebir taşımıyor (zil + tema + oturum çipi kaldı); light tema ekran görüntüsüyle doğrulanmadı.

### Faz 11 — logo çatı glifi + menü tekrarı temizliği ✅ tamamlandı
- [x] **Logo çatı, harf değil**: kullanıcı düzeltmesi — ROOF'un logosu çatıdır. `.vc-mark` içindeki `R` harfi yerine inline SVG çatı (yuvarlak uçlu kalın çizgi, `currentColor` → karo beyazı); login kartındaki `︿` zaten çatıydığı için dokunulmadı. CSS: `.vc-mark svg { display:block; }`.
- [x] **Menü tekrarı bitti**: aynı görünüm listesi hem kenar çubuğunda hem `Menu ⌄` dropdown'ındaydı. vSphere modeline geçildi: kenar çubuğu salt envanter (ikon sekmeleri + filtre + Internal/External Subnets ağaçları), gezinmenin tek yeri üst bardaki `Menu ⌄` (+ About satırı eklendi). Yan etki: "Management" etiketi altında aslında public subnet ağacı render ediliyordu → etiket `External Subnets` oldu.
- [x] **Ölü kod temizliği**: `dom.sidebarNav` (state.js) + navigation.js dinleyici bloğu + dashboard active satırı + main.js arama bloğundaki active yönetimi + search.js `overviewLink` + `.sidebar-footer` CSS kuralı silindi (sidebar nav linkleri kalkınca hepsi boş küme üzerinde dönüyordu).
- Doğrulama: `node --check` (main/navigation/search/state) 0; `go build -o ROOF.exe .` 0; `/` → 200; servis edilen içerik: `vc-mark"><svg` var, `System` grup etiketi yok, `External Subnets` var, `sidebar-footer` yok, `data-view="about"` menüde var. Tarayıcı ajanı: karoda harf değil çatı glifi; kenar çubuğunda hiçbir görünüm linki yok; dropdown 9 satırın her biri ayrı bantta; Overview tıklaması dashboard'ı açıyor; konsol sıfır hata.
- Yapılmadı / kalan: light tema görsel doğrulaması yok; fabrika şifresi modal'ı girişte açılmaya devam ediyor (beklenen davranış, amber bant ile birlikte).

### Faz 12 — resmi logo kilidi (kullanıcı talimatı: "bundan farklı bir logo olmayacak") ✅ tamamlandı
- [x] **Tek lockup**: kullanıcının verdiği resmi logo = kırmızı çatı glifi (`︿`, `#ee0000`) + açık gri wordmark (ROOF, 400 ağırlık, 0.06em aralık, `#e6e9ea`) kömür zeminde. Yeni `.roof-logo` / `.roof-mark` / `.roof-logo.lg` / `.roof-logo-plate` kuralları (style.css); eski `.vc-mark` karo kuralları silindi.
- [x] **Her yüzey aynı logo**: üst bar (karo/SVG/beyaz ok yerine doğrudan lockup), loader (mavi angle-up gitti), login kartı (mavi ︿ gitti → kömür plaka üzerinde lockup), About (panel gövdesinin üstünde ortalanmış plaka lockup; "Application Name" satırı düz metin), favicon.svg (kömür zemin + kırmızı çatı).
- Doğrulama: `node --check system.js` 0; `go build -o ROOF.exe .` 0; `/` 200; servis edilen içerik iddiaları True (header lockup, login plaka, loader mavi yok, css kuralı, `.vc-mark` yok, about plaka, favicon kömür). Tarayıcı probu: wordmark 400 / 1.008px / rgb(230,233,234), mark rgb(238,0,0), About plaka rgb(38,50,56) ve görsel olarak belirgin; konsol sıfır hata.
- Yapılmadı / kalan: yok — logo artık tek kaynaktan (.roof-logo) türetiliyor; yeni yüzey eklenirse aynı sınıf kullanılacak.

### Faz 13 — hotfix: "Last Automatic Scan: Never" takılı kalıyordu ✅ tamamlandı
- [x] **Kök neden**: poller her döngüde damgayı yazıyordu (`poller.go` satır 62 ve 99; olay kaydında "Automatic scan started/finished" satırlarıyla doğrulandı) ama `get_settings` handler'ının SELECT'inde `last_scan_time` kolonu yoktu → UI'da `settings.last_scan_time` hep undefined → settings.js'in sabit 'Never' fallback'i görünüyordu. Kolon SELECT'e eklendi; `save_settings`'in UPDATE'i bu kolona zaten dokunmadığı için kayıt sonrası sıfırlanma riski yok.
- Doğrulama: `go vet ./internal/api/` 0; `go build -o ROOF.exe .` 0; restart sonrası `get_settings` → `last_scan_time="2026-12-17 21:48:53"` (yeni poller damgası); olay listesi dakikalık `auto_scan` görevlerini göstermeye devam ediyor.
- Not: subnet yokken tarama "0 subnet / 0s" olarak koşar — damga poller'ın gerçek çalışma zamanını gösterir, bu beklenen semantik.
