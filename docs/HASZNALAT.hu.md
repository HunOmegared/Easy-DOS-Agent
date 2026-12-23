# Easy DOS Agent – magyar használati útmutató

Az Easy DOS Agent (EDA) segítségével egy mesterséges intelligencia (például a
Claude) hálózaton keresztül használni tud egy igazi MS-DOS-os gépet: látja a
képernyőt, gépel a billentyűzetén, fájlokat másol rá és róla, újraindítja.
A DOS-os gépen pedig két Shift billentyű lenyomásával előhozhatsz egy
chatablakot, és onnan is beszélgethetsz vele.

Nem kell hozzá API-kulcs és semmilyen extra hardver: elég a gépben lévő
hálózati kártya, egy ingyenes packet driver, és az AI-program, amit amúgy is
használsz (például a Claude Desktop).

Ez az útmutató a 0.4-es verzióhoz készült.

## Hogyan működik?

- A DOS-os gépen egy kis rezidens program fut (**`EDA.COM`**, kb. 15 KB a memóriában). Ez
  közvetlenül a hálózati kártya packet driverén keresztül kommunikál.
- A modern PC-n egy kis program fut (**`edahost.exe`**). Ez kapcsolja össze a
  DOS-os gépet az AI-programmal (MCP-n keresztül), és parancssorból is
  használható.
- A kettő ugyanazon a helyi hálózaton beszélget egymással (UDP 6510-es port).

## Mi kell hozzá?

**A DOS-os oldalon:**

- Egy DOS-os gép hálózati kártyával (8088-tól felfelé bármi), vagy egy
  emulátor, például a 86Box. A fájlkezeléshez DOS 3.10 vagy újabb kell.
- A hálózati kártya **packet drivere**. Általában a kártya
  meghajtólemezén van, vagy a Crynwr gyűjteményben. Néhány példa:
  - NE2000 és klónjai: `NE2000.COM`
  - Realtek RTL8139 (PCI): `RTSPKT.COM`
  - Realtek RTL8019 (ISA, NE2000-kompatibilis): `NE2000.COM`; előtte a
    `RSET8019.EXE` programmal állítsd be vagy nézd meg az I/O-címét és az
    IRQ-ját.
- Az **mTCP** programcsomag (ingyenes: <https://www.brutman.com/mTCP/>). Ebből
  csak a `DHCP.EXE` kell, hogy a gép IP-címet kapjon. mTCP nélkül is megy, de
  akkor a címet kézzel kell megadni.

**A PC oldalon:**

- Egy Windowsos gép ugyanazon a hálózaton, rajta az `edahost.exe`. A kész
  fájlokat a GitHubon, a **Releases** oldalon találod.
- Egy AI-program, ami ismeri az MCP-t, például a **Claude Desktop**.
  Parancssorból AI nélkül is használható.

## Telepítés lépésről lépésre

### 1. A DOS-os gépen

1. Másold az `EDA.COM`-ot és a `CHAT.COM`-ot a `C:\EDA` mappába.
2. Hozz létre egy kis mTCP-beállítófájlt, például `C:\MTCP\MTCP.CFG` néven,
   ezzel a két sorral:

   ```
   PACKETINT 0x60
   HOSTNAME RETRO486
   ```

   A `HOSTNAME` a gép neve, amin a PC-n látni fogod (legfeljebb 15
   karakter). Válassz neki valami egyedit.
3. Írd az `AUTOEXEC.BAT` végére ezeket a sorokat, hogy újraindítás után is
   magától elinduljon:

   ```
   SET MTCPCFG=C:\MTCP\MTCP.CFG
   C:\DRIVERS\NE2000.COM 0x60 3 0x300
   C:\MTCP\DHCP.EXE
   C:\EDA\EDA.COM
   ```

   A packet driveres sor a kártyádtól függ (a fájl helye, és az I/O-cím és
   az IRQ). A `0x60` mindenhol ugyanaz legyen.
4. Indítsd újra a gépet. Ha minden rendben, az EDA ezt írja ki:

   ```
   Listening on 192.168.x.y UDP port 6510, name RETRO486
   ```

**Ha magyar billentyűzetet használsz (KEYB):** az `EDA`-t a `KEYB` **után**
töltsd be, különben a chatablakban amerikai lesz a kiosztás.

### 2. A PC-n

1. Másold az `edahost.exe`-t például a `C:\EDA` mappába.
2. Nyiss ott egy parancssort, és írd be:

   ```
   edahost list
   ```

3. Ha a Windows rákérdez, hogy a program használhatja-e a hálózatot,
   engedélyezd **magánhálózaton**.
4. A listában meg kell jelennie a DOS-os gépnek, a nevével és a címével.

**Víruskereső:** egyes víruskeresők (például az Avast) megvizsgálják vagy
megállítják az `edahost.exe`-t, mert új és nincs digitálisan aláírva. Ilyenkor
vedd fel kivételnek. A program forráskódja nyilvános ebben a repóban.

### 3. A Claude Desktopban

1. Nyisd meg a `claude_desktop_config.json` fájlt. A Claude Desktopban:
   **Settings → Desktop app → Extensions**, ott a **Local MCP servers**
   résznél az **Edit config** gomb.

   Másik út: nyomd meg a **Windows + R** billentyűket, írd be, hogy
   `notepad %APPDATA%\Claude\claude_desktop_config.json`, és nyomj Entert.
   (Ha a Jegyzettömb azt kérdezi, létrehozza-e a fájlt, mondj igent.)
2. Írd bele ezt (ha már van benne más is, az `"easy-dos-agent"` részt tedd a
   többi mellé az `mcpServers` alá):

   ```json
   {
     "mcpServers": {
       "easy-dos-agent": {
         "command": "C:\\EDA\\edahost.exe",
         "args": ["mcp"]
       }
     }
   }
   ```

   Figyelj a **dupla visszaperjelekre** (`\\`) és a vesszőkre: ha a fájlban
   hiba van, a program nem indítja el az EDA-t.
3. Mentsd el, és **lépj ki teljesen** a Claude Desktopból, a tálcán lévő
   ikonnal is. Aztán indítsd újra.
4. Ellenőrzés: **Settings → Desktop app → Extensions** alatt, a **Local MCP
   servers** listában ott kell lennie az `easy-dos-agent`-nek, zöld
   **Running** felirattal. Ha nem fut, a **View logs** gomb megmutatja, miért.
5. Kérdezd meg: *„Mi van a DOS-os gép képernyőjén?”*

Más AI-programok (Claude Code, Cursor, VS Code, LM Studio stb.) is tudnak
ilyen „stdio” MCP-szervert indítani. A beállítás náluk is hasonló: a
`C:\EDA\edahost.exe` programot kell megadni `mcp` paraméterrel.

## Használat

### Az AI megkérése a PC-n

Egyszerűen írd le, mit szeretnél, például:

- *„Nézd meg, mi van a DOS-os gép képernyőjén.”*
- *„Listázd ki a C:\GAMES mappát.”*
- *„Másold fel a gépre ezt a drivert, és tedd be az AUTOEXEC.BAT-ba.”*
- *„Indítsd újra a DOS-os gépet.”*
- *„Futtasd le a MEM /C parancsot, és mondd meg, mennyi a szabad memória.”*
- *„Csinálj képet a képernyőről.”* (grafikus módban is: játékok, telepítők)
- *„Kattints a Norton Commanderben a README fájlra, és nézd meg F3-mal.”*

**Egér:** az AI úgy mozgatja az egeret és úgy kattint, mintha egy PS/2 egér
lenne a gépen. Ehhez AT vagy újabb gép kell PS/2 egérporttal, és futnia kell
egy egérmeghajtónak (például CTMOUSE) vagy egy olyan programnak, amelyik maga
kezeli az egeret. Egyes játékok (például a Settlers II SVGA-ban) saját
mutatót rajzolnak, és nem a meghajtó pozícióját használják; ezeknél az AI
előbb a bal felső sarokba tolja a mutatót, és onnan lépked apró lépésekkel.

A képek a PC-n is megmaradnak: `%AppData%\EasyDOSAgent\screenshots\<gépnév>\`.
Az Amstrad Integrán így készült kép a futó Pirates! Goldról (SVGA 640×480)
és az Aladdinról (13h-s mód):

<p align="center">
  <img src="images/pirates-gold-title.png" width="400" alt="Pirates! Gold címkép">
  <img src="images/aladdin-game.png" width="400" alt="Aladdin játék közben">
</p>

Mielőtt az AI módosít vagy töröl egy fájlt a DOS-os gépen, az `edahost`
**elmenti a régi változatot a PC-re**, ide:
`%AppData%\EasyDOSAgent\backups\<gépnév>\<dátum_idő>\`.
A megírt fájlokat vissza is olvassa és összehasonlítja. Rendszerfájlok
(CONFIG.SYS, AUTOEXEC.BAT) módosítása, törlés és újraindítás előtt az AI-nak
rá kell kérdeznie.

### Chat a DOS-os gépről

1. A PC-n kérd meg az AI-t: *„Figyeld a DOS-os gépet.”*
2. A DOS-os gépen nyomd le **egyszerre a két Shift billentyűt**. Megnyílik
   egy kék chatablak az éppen futó program fölött (például a Norton
   Commander vagy az EDIT fölött is).
3. Írd be az üzenetet, és nyomj Entert. A válasz az ablakban jelenik meg.
4. **Esc** bezárja az ablakot, és pontosan visszaáll az eredeti képernyő.
5. A figyelés leállításához írd be a chatablakba: `vége` (vagy `stop`).

Az ablak alján látszik, hogy az AI **éppen figyel-e** („AI is listening”)
vagy nem („AI is not listening”). Ha nem figyel, kérd meg újra a PC-n.

Amit érdemes tudni:

- Egy üzenet legfeljebb 200 karakter lehet.
- Az ablak csak **80×25-ös szöveges módban** nyílik meg. Grafikus módban
  (játékok) és 43/50 soros módban nem.
- Egyszerre csak **egy** AI-beszélgetés figyeljen: az üzenet ahhoz megy,
  amelyik előbb kérdez.
- Ugyanez parancssorból: a `CHAT` program.

### Parancssor a PC-n (AI nélkül)

```
edahost list                         a DOS-os gépek a hálózaton
edahost info                         az EDA és a DOS verziója
edahost screen                       a képernyő szövege
edahost run "dir /w"                 parancs futtatása, a kimenetét kiírja
edahost shot kep.png                 kép a grafikus képernyőről (VGA)
edahost shot saved kep.png           a PrtSc-vel elmentett kép (EDA /SHOT)
edahost type "dir /w{ENTER}"         gépelés a DOS-os billentyűzeten
edahost mouse click 136 192          egér oda, és kattintás
edahost mouse state                  hol van az egérmutató
edahost ls C:\                       egy mappa tartalma
edahost cat C:\CONFIG.SYS            egy fájl kiírása
edahost put SB16.ZIP C:\SB16.ZIP     fájl másolása a DOS-os gépre
edahost get C:\AUTOEXEC.BAT a.bat    fájl másolása a DOS-os gépről
edahost rm C:\REGI.TXT               törlés (előtte mentés a PC-re)
edahost mkdir C:\GAMES               mappa létrehozása
edahost reboot                       újraindítás, megvárja az EDA-t
edahost -agent RETRO486 screen       gép kiválasztása név vagy IP alapján
edahost term COM3:9600               terminál egy soros konzolon (EDA nélkül)
```

Különleges billentyűk gépeléskor: `{ENTER} {ESC} {TAB} {BS} {UP} {DOWN}
{LEFT} {RIGHT} {HOME} {END} {PGUP} {PGDN} {INS} {DEL} {F1}..{F12} {CTRL+C}
{ALT+F} {SHIFT+TAB}`, kapcsos zárójel: `{{` és `}}`.

## Az EDA parancssori kapcsolói (DOS)

```
EDA                    betöltés (a beállításokat az mTCP fájlból veszi)
EDA /U                 eltávolítás a memóriából
EDA /IP:192.168.1.50   IP-cím kézzel (mTCP nélkül)
EDA /NAME:RETRO486     a gép neve (legfeljebb 15 karakter)
EDA /PORT:6510         UDP-port
EDA /INT:60            a packet driver megszakítása (magától is megtalálja)
EDA /HOST:192.168.0.10 "hazatelefonálás" NAT mögül (lásd lent)
EDA /KBD:BIOS          gépelés csak a BIOS pufferén át
EDA /SHOT              képmentő billentyű (PrtSc), 640 KB XMS-sel
EDA /SHOT:1024         ugyanez több memóriával (1024x768, 256 szín)
```

**Képmentő billentyű (PrtSc):** ha valami csak egy pillanatra látszik (egy
játékban, egy hibaüzenetben), `EDA /SHOT`-tal betöltve a **PrtSc** azonnal
elmenti a képernyőt az XMS-memóriába, és egy rövid sípolással jelez.
Kell hozzá a HIMEM.SYS; az EDA 640 KB XMS-t foglal le magának (ennyivel
kevesebb jut a játéknak), 1024x768-as 256 színű képhez `/SHOT:1024` kell.
Utána kérd meg az AI-t, hogy mutassa a „PrtSc-vel mentett képet”, vagy:
`edahost shot saved kep.png`. Szöveges képernyő szövegként jön vissza. A
következő PrtSc felülírja. A PrtSc ilyenkor nem nyomtat, és azokban a
játékokban nem működik, amelyek a billentyűzetet maguk kezelik, és nem
adják tovább a BIOS-nak.

**Frissítés:** `EDA /U`, utána `EDA` az új fájllal. A 0.2-től ez bármelyik
verzióval működik. Egy 0.2 előtti tesztváltozatot egyszer még a saját
`EDA.COM`-jával kell eltávolítani.

**Más hálózati programok:** az EDA megosztja a packet drivert, így mellette
is működnek az mTCP-s programok (Easy Commander, FTP, PING stb.). Az EDA-t
töltsd be előbb, utánuk a többit.

## Hálókártya nélkül: a teljes EDA soros kábelen (SLIP)

Hálókártya nélküli DOS-os gépen is futhat az EDA, null-modem kábelen át: a
soros portra az EtherSLIP packet driver (`ETHERSL.COM`, a Crynwr-gyűjteményből,
pl. a FreeDOS `crynwr.zip`-jéből) kerül, az mTCP fix címet kap, és erre jön az
EDA. A host a PC soros portján beszéli a SLIP-et. Így minden `dos_*` eszköz
működik, csak lassabban (9600 bauddal kb. 800 bájt másodpercenként).

A DOS-os gépen (COM1, 3F8h, IRQ 4, 115200 baud):

```
ETHERSL 0x61 4 0x3f8 115200
SET MTCPCFG=C:\MTCP\SLIP.CFG     (PACKETINT 0x61, IPADDR 192.168.99.2,
EDA                                NETMASK 255.255.255.0, GATEWAY 192.168.99.1)
```

A PC-n kérd meg az AI-t: *„Nyiss SLIP-et a COM3-on 115200 bauddal.”*, vagy
indítsd a hostot `-slip COM3:115200` kapcsolóval (az MCP-beállításban:
`"args": ["-slip", "COM3:115200", "mcp"]`). 86Box-ban named pipe-on
(`pipe:86box_com1`) 9600 bauddal kipróbálva: képernyő, parancsok, egy 19 KB-os
fájl bájtra pontosan kb. 24 másodperc alatt.

## Gépek EDA nélkül: a terminál-ügynök

Az AI olyan gépet is tud kezelni, amin nem fut EDA, csak egy **soros
konzolja** van: gépel rajta, és elolvassa, amit a gép visszaír, mintha egy
ember ülne a terminál előtt. Jó hálókártya nélküli gépekhez, nem DOS-os
gépekhez is: DOS-os PC `CTTY COM1`-gyel, miniszámítógépek (a Centurion
emulátorán kipróbálva: program betöltése a diagnosztikai monitoron át,
visszaolvasás, indítás), régi Unix-gépek.

Kösd össze a PC soros portját (vagy egy USB–soros átalakítót) a gép
konzolportjával (ha kell, null-modem kábellel), és kérd az AI-t, például:
*„Nyisd meg a COM3-at 9600 bauddal, és nézd meg, mit ír a gép.”* A beállítás
megadása: `COM3:9600` (alapból 8N1), `COM1:19200:7E1`, `COM4:9600:rtscts`,
telnetes konzolhoz `tcp:gép:port`, Windowsos named pipe-hoz `pipe:NÉV`
(így egy 86Box-os gép soros portja is kipróbálható: a portot „Named Pipe”
(szerver) eszközre kell állítani, a DOS-ban pedig `MODE COM1:9600,N,8,1` és `CTTY COM1`; a DOS puffer nélkül
olvassa a portot, ezért lassabb gépelés kell, kb. 20 ms karakterenként). Minden, ami a vonalon jön, naplóba
is kerül: `%AppData%\EasyDOSAgent\consoles\`.

AI nélkül: `edahost term COM3:9600` egy egyszerű terminál (kilépés: `~.`).

**Példa: egy Centurion miniszámítógép** (vagy bármely gép, aminek a
konzolján monitorprogram fut). A Centurionra semmit nem kell telepíteni: a
konzolportját kösd a PC-re, és mondd meg az AI-nak, mivel beszél, például:
*„Nyisd meg a COM3-at a konzol sebességével; ez egy Centurion a
diagnosztikai monitorral, itt a monitor leírása: mutasd a memóriát 0100-tól.”*
Az AI begépeli a monitor parancsait, elolvassa a válaszokat, és egy kis
programot bájtonként be is tud vinni és el is tud indítani, ahogy a
Centurion emulátorán kipróbáltuk. Hosszabb listát a `term_send_file`
gépel be soronként, mindig megvárva a promptot.

Az AI itt csak azt látja, amit a gép a vonalra kiír: képernyőmemóriát,
fájlokat nem, hacsak a gép saját programjai meg nem mutatják őket. Egy
ritka, kevéssé ismert gépnél adj neki kézikönyveket, és lemezre írás előtt
kérdeznie kell.

## 86Box és más NAT mögötti gépek

A 86Box SLiRP hálózatában a DOS-os gép egy virtuális router mögött van
(10.0.2.x címet kap), ezért a PC nem éri el közvetlenül. Ilyenkor az EDA
„hazatelefonál”: 10.0.2.x címnél ezt magától teszi (a PC itt mindig
10.0.2.2), tehát elég egy sima `EDA`. Más NAT mögött add meg a PC címét:
`EDA /HOST:192.168.0.10`.

## Hibaelhárítás

- **Az `edahost list` nem talál semmit:** nézd meg, hogy az EDA kiírta-e a
  `Listening on` sort; engedélyezd az `edahost`-ot a Windows tűzfalában
  (magánhálózat); a két gép ugyanazon a hálózaton legyen.
- **`No packet driver found`:** előbb a packet drivert kell betölteni,
  ugyanazzal a megszakítással, ami a `PACKETINT` sorban van (általában
  `0x60`).
- **A gép neve furcsa, például `_ASSIGNED`:** 0.2 előtti EDA.COM-ot
  használsz, frissítsd.
- **A Claude Desktop nem mutatja az eszközöket:** nézd meg a **Settings →
  Desktop app → Extensions → Local MCP servers** résznél, fut-e az
  `easy-dos-agent` („Running”); ha nem, a **View logs** megmutatja a hibát.
  Ellenőrizd a JSON-fájlt (vesszők, dupla visszaperjelek, az `edahost.exe`
  helye), és indítsd újra a programot teljesen, a tálcáról is kilépve.
- **A víruskereső megállítja az `edahost.exe`-t:** vedd fel kivételnek.
- **Nem nyílik meg a chatablak:** csak 80×25-ös szöveges módban működik, és
  néhány játék vagy demó teljesen elveszi a billentyűzetet.
- **Egy játék indulása után pár másodpercig nem válaszol a gép:** a DOS
  extenderes játékok (DOS4GW, X32 stb.) induláskor védett módba kapcsolnak,
  ilyenkor az EDA szándékosan 10 másodpercig csendben marad. Kérd újra.
- **Lefagy a gép egy játék indításakor:** frissítsd az `EDA.COM`-ot és az
  `edahost`-ot is legalább 0.3-ra. Ha így is előfordul, jelezd az Issues
  oldalon (melyik játék, milyen hálózati kártya és packet driver).
- **Az `EDA /U` régi tesztváltozatot jelez:** egyszer távolítsd el azzal az
  `EDA.COM`-mal, amivel betöltötted.

## Visszajelzés

Hibát vagy ötletet a GitHubon, az **Issues** oldalon lehet jelezni:
<https://github.com/HunOmegared/Easy-DOS-Agent/issues>
