# Meetdesk

**English** | [Türkçe](README.tr.md)

A remote access and meeting tool written in Go for Windows and macOS, formerly called RemoteDesk. Computers connect **directly** (WebRTC) whenever possible, and through a Cloudflare **quick tunnel** when the network gets in the way. No account, domain or port forwarding needed.

> The app's interface is currently in Turkish. This page gives the Turkish label in italics where you need to find it on screen.

<p align="center"><img src="packaging/meetdesk.png" width="96" alt="Meetdesk"></p>

| Meeting window: drawing, pointing, chat | Meeting page: connected people and chat |
|---|---|
| ![Viewer window](docs/screenshots/izleme.png) | ![Meeting](docs/screenshots/toplanti.png) |
| **Connect:** ID and password, connecting to a remote computer | **Devices:** teams and groups |
| ![Connect](docs/screenshots/baglan.png) | ![Devices](docs/screenshots/cihazlar.png) |

<p align="center">
  <img src="docs/screenshots/oyun-telefon.png" width="820" alt="Game mode: on-screen gamepad on a phone">
  <br><sub>Game mode: playing a game on the computer from a phone with the on-screen gamepad (the game scene is illustrative)</sub>
</p>

<p align="center">
  <img src="docs/screenshots/panel.png" width="300" alt="Session panel">
  &nbsp;&nbsp;
  <img src="docs/screenshots/telefon.png" width="260" alt="Connecting from a phone">
  <br><sub>The session panel that opens at the bottom right when someone connects · Connecting from a phone browser</sub>
</p>

## How does the connection work?

The server introduces the two sides and steps out of the way. Video, audio, keyboard/mouse, chat and files never pass through it.

Every connection tries direct WebRTC first. The tunnel is opened only if WebRTC cannot be established.

```mermaid
flowchart LR
    V["Viewer"] --> H["Rendezvous server<br/>introduces the two sides"]
    H --> Q{"Direct WebRTC<br/>established?"}
    Q == "Yes" ==> D["<b>Direct WebRTC</b><br/>no server in between"]
    Q -. "No" .-> T["<b>Alternative: Cloudflare tunnel</b><br/>only if WebRTC fails"]
    D ==> P["Host computer"]
    T -.-> P
    classDef main fill:#1f883d,stroke:#1a7f37,color:#ffffff
    classDef alt fill:#eaeef2,stroke:#8c959f,color:#24292f,stroke-dasharray:5 4
    class D main
    class T alt
```

Step by step:

```mermaid
sequenceDiagram
    autonumber
    participant V as Viewer<br/>(app or browser)
    participant H as Rendezvous server<br/>(Cloudflare Worker)
    participant P as Host computer

    P->>H: I'm online (connection stays open)
    V->>H: I want to reach this ID (WebRTC offer)
    H->>P: Forwards the offer
    P-->>H: WebRTC answer
    H-->>V: Forwards the answer
    Note over H: Introduction done, the server steps out

    alt Main path: direct WebRTC established
        V->>P: Password or connection request
        P-->>V: Accepted
        V<<->>P: Video, audio, control, chat, files (WebRTC, end-to-end encrypted)
    else Alternative: only if WebRTC fails
        V->>H: I need the fallback path
        H->>P: Open a tunnel
        P-->>H: Temporary tunnel address
        H-->>V: Tunnel address
        Note over V,P: The password and all traffic use a temporary Cloudflare tunnel,<br/>still not the rendezvous server
    end
```

Both sides learn their public address from public STUN servers (Cloudflare, Google). TURN is not used.

| | Rendezvous server |
|---|---|
| **Stores** | The device ID with a hash of the device key, and the registration date; if you use teams, the team name, invite code, member IDs and computer names; while online, a salted hash of the network address (for remote wake: which devices share a network). If you have a fixed password and remote wake is on, that hash and a hash of the wake key are also kept while offline |
| **Forwards, does not store** | The connection offer and answer (which contain both sides' IP addresses), the tunnel address |
| **Never sees** | Video, audio, keyboard/mouse, clipboard, chat, files, the connection password |

- **On a direct connection** traffic is encrypted by WebRTC between the two devices; no server in between sees the content.
- **On the fallback path** traffic is encrypted with TLS but crosses Cloudflare's network, where it is decrypted and re-encrypted, so it is not end-to-end encrypted. Meetdesk does not record anything on this path either. The viewer's status line shows which path is in use.
- **In a meeting with several people** everyone connects to the host computer, which distributes the chat, voice and shared files.

## Usage

Open `Meetdesk.exe` (`Meetdesk.app` on macOS). The main window shows this computer's **ID** and a one-time **password**.

- **Connecting:** Enter the other side's ID. If you know the password, you connect right away. If you leave the password empty, the other side gets a **connection request** and you connect once they approve it.
- **Unattended access:** Settings > Security > Fixed passwords (*Ayarlar > Güvenlik > Sabit şifreler*). Up to 10 named passwords (e.g. "Me", "Friend"), each with its own permissions; deleting one leaves the others working. Anyone with one of them connects without waiting for approval, and the connection history shows which password was used. The password itself is not stored, only its PBKDF2 hash.
- **Permissions by sign-in type:** Settings > Security > Passwords and permissions (*Ayarlar > Güvenlik > Şifreler ve yetkiler*) sets them separately for the changing password, people without a password (approved requests and meetings) and each fixed password (*Yetkileri düzenle*): mouse and keyboard, clipboard, sending files, downloading files without asking, drawing, lock screen and administrator prompts, hidden programs. Deleting a fixed password also removes the extra rights of anyone connected with it. The changing password can be turned off with the switch on its row; then people get in only with a fixed password or your approval.
- **Browser access** (optional, Settings > Access, *Ayarlar > Erişim*): The connection address can be opened in a browser on a phone or another computer. It asks for the password; on phones, touch control and the phone keyboard work. The browser also connects directly (WebRTC) like the app, usually within a second, and falls back to the tunnel on the same page if that fails. If the device is offline or browser access is off, you are told immediately.

## Features

### Connection
- **Permanent ID** (when a rendezvous server is configured): a 9-digit number or a name you choose (e.g. `office-pc`). The list shows saved devices, favourites and who is online.
- **Direct connection:**
  - Video, keyboard/mouse and audio flow directly between the two computers over WebRTC.
  - Only the handshake (one offer, one answer) passes through the rendezvous server.
  - If it cannot be established, the tunnel (WebSocket) is used.
  - The viewer's status line shows which one is in use (*Doğrudan* = direct, *Tünel* = tunnel).
- **Comes back on its own:** If you move from Wi-Fi to mobile data or the network drops for a moment, the last picture stays on screen and the connection is retried for 2 minutes. No password or approval is asked again; chat, permissions and the virtual gamepad (40 s) are kept. This uses a random, one-time key handed out when the session starts (kept in memory only). Someone who was disconnected by the host, or who left, cannot come back this way.
- **Stays awake:** While someone is connected the computer does not go to sleep on its own and its display stays on; the viewing phone's screen does not dim either (if the browser supports it).
- **Multiple connections:** Each device opens in its own window and you can switch between them. You can **connect to a whole group or team at once**.

### Teams and groups
- **Team:** Devices > Create team (*Cihazlar > Takım oluştur*). A computer that knows the invite code joins the team. Members see each other's devices and which ones are on. Connecting still requires the password or approval. The owner can remove members, renew the code and delete the team.
- **Group:** In your own device list you can give each device a group name (e.g. "Office", "Home"). The list is split into groups.

### Meetings and presenting
- **Several people at once:**
  - More than one person can connect to the same computer at the same time (10 by default, 30 at most; set in Settings).
  - For people watching the same monitor, the screen is captured and encoded once (a single ffmpeg) and sent to everyone. Someone on a slow connection does not slow the others down: they skip frames and continue from the next key frame.
  - Each person gets a colour.
  - The Meeting page lists who is connected; keyboard/mouse permission can be turned off per person, and each person can be removed individually.
- **Chat:**
  - Everyone connected and the person at the computer share one chat.
  - People who join later see the history.
- **Drawing and pointing on the screen:**
  - Pen, laser, 5 colours, undo, clear all.
  - With the **Point** tool (*İşaret et*), a circle in that person's colour (solid edge, translucent fill) quickly flashes where they tap and disappears.
  - Strokes and marks are visible to everyone and on the host computer's screen.
  - On Windows the overlay on the host computer is excluded from screen capture, so it does not appear twice in the video. The laser (neon) stroke also glows there and fades out.
  - **By permission:** By default, people who connect cannot draw or point. The *Çiz* (Draw) button asks for permission; the person at the computer allows it or turns on the *Çizim* (Drawing) switch on that person's row. To allow everyone from the start, use the permissions section in Settings.
- **Presenting:**
  - "Everyone watches my monitor": when the presenter switches monitors, everyone's view switches too.
  - "Show my screen to everyone": opens your own computer to the meeting. Participants connect with a one-time meeting key, without approval and with view-only permission. The key becomes invalid when sharing ends.
  - The person at the computer can ask a connected person to show their screen.
- **Privacy mode:**
  - The host computer's screen goes dark; people connected keep seeing it and working.
  - The person at the computer turns it off with Ctrl+Alt+Shift+P.
- **Hide from viewers** (Windows):
  - Selected windows are covered with a dark striped area in the video sent to viewers; the person at the computer sees them normally. For example, while browsing WhatsApp during a meeting.
  - You can hide a whole program, a single window (e.g. "WhatsApp Web" open in Chrome) or every window with a given word in its title.
  - The program's menus and pop-ups are hidden too. If another window is on top, that part appears normally.
  - Only the hidden window is covered; the rest of the screen is untouched. Minimise/maximise animations of the hidden window are turned off (it changes instantly), and the taskbar preview and Alt+Tab show its icon instead of its content. Everything returns to normal when hiding is removed.
  - Meeting > Tools > Hide window (*Toplantı > Araçlar > Pencere gizle*) or the matching list in Settings. The list is permanent.
  - Exception for sign-ins you trust (e.g. the fixed password): Settings > Security > Passwords and permissions > Edit permissions > Hidden programs. Those people see and use these programs; Meetdesk's own windows stay covered.
- **File transfer:**
  - Both ways, with drag and drop. A file you pick appears in the other side's list; its content is sent only when they press **Download** (*İndir*). A file nobody asked for is never written to disk (checked on the receiving side, also for people connecting with an older version).
  - People who join later also see the files this computer has shared; a file can be removed from the list.
  - Downloads are saved to the Downloads/Meetdesk folder.
  - To send files to a computer nobody is sitting at, use Settings > **Download incoming files without asking** (*Gelen dosyaları sormadan indir*, off by default). Receiving files can also be turned off completely.
  - Files pasted with Ctrl+V in the viewer skip the list and are pasted directly; this requires keyboard/mouse permission.
- **Voice call:**
  - Over WebRTC; asks for microphone permission.
  - In a meeting the host computer mixes everyone's audio, so everyone hears everyone.
- **Session panel:** On Windows a small panel opens at the bottom right when someone connects. It has People, Chat and Tools tabs, with the unread message count on the tab. Click the icon next to the clock to open and close it.
  - If a message, file, drawing request or connection request arrives while the panel is closed, a blue dot appears on the icon and a short notification is shown. The dot goes away when the panel opens.
- **Meetdesk's own windows are protected** (Windows): The main window and the session panel appear blacked out to viewers (ID, password, fixed password and settings are not visible). The remote person's clicks and keys do not reach these windows, so they cannot operate the app remotely.

### Video
- **Screen capture:**
  - **DXGI Desktop Duplication** on Windows; people watching the same monitor share one copy. Falls back to GDI if unavailable.
  - `CGDisplayStream` on macOS.
- **H.264 (ffmpeg):**
  - Encoders are tried in order: NVENC → Quick Sync → AMF → x264 → Media Foundation; on macOS VideoToolbox → x264.
  - Adaptive bitrate from 1.5 to 20 Mbps (up to 30 Mbps in game mode), adjusted to the connection.
  - The viewer decodes with WebCodecs; JPEG tiles are used when that is not supported.
- **Clipboard:** Copied text and images go both ways. In the app this happens on its own. In a browser Ctrl+V works; on a phone there are two buttons under Menu > Meeting (*Menü > Toplantı*): "put my clipboard there" and "get their clipboard" (browsers only allow clipboard access on a tap).
- **Connection history:** Settings > History (*Ayarlar > Geçmiş*) shows who connected to this computer, when, for how long and how, plus wrong password attempts. It is kept only on this computer (`history.json`) and can be cleared at any time.
- **Remote wake:** A sleeping computer can be woken with the "Wake" button (*Uyandır*) in the device list or on the browser page.
  - You must have connected once with the fixed password while it was on; permission to wake is only given then, and is lost when a fixed password is added, changed or deleted.
  - Another computer running Meetdesk must be on the same network as the sleeping one: it sends the signal (Wake-on-LAN). If you are on the same network, the app sends it itself.
  - Wake on LAN must be enabled in the computer's BIOS and network card settings. It can be turned off under Settings > Security (*Ayarlar > Güvenlik*).
- **Multiple monitors, full screen** (in full screen Win/Alt+Tab also go to the other side).

### Phone and tablet
- **Touch control:**
  - Tap = click, double tap = double click, long press (or two-finger tap) = right click, one-finger drag = drag and drop.
  - Two-finger swipe = scroll wheel (sideways too), pinch = zoom.
  - While zoomed in, a two-finger swipe moves around the picture; once it reaches the edge, the remote page scrolls.
- **Phone keyboard:**
  - Opens with the button at the bottom right; types all characters, including Turkish ones.
  - With a Windows host, it opens by itself on Android when you tap a text field.
  - iPhone only allows opening the keyboard at the moment of a touch, so the button is used there.
- **Install as an app (full screen):**
  - Browsers on iPhone cannot go full screen. A Meetdesk icon added in Safari with Share → "Add to Home Screen" opens full screen without browser bars.
  - On Android, the install button in the menu (*Uygulama olarak yükle*) opens the install prompt. On iPhone the same button shows the steps.
- **Aspect ratio:** If the phone's screen is longer than the remote one, you can choose Fit, Fill (crops the edges) or Stretch to deal with the black bars: use the button at the top centre of the gamepad or *Ekran oranı* in the menu. The choice is remembered.
- **Long press and zoom:** A long press does not open the browser's own menu or select text; the right click goes to the remote computer. On iOS the page itself does not zoom when you tap a text box or pinch (zooming the picture is the app's own gesture).

### Game mode
A friend can connect from a browser (phone or computer) and play the games on this computer with a gamepad. The game sees that person's gamepad as a real Xbox 360 controller.

<p align="center"><img src="docs/screenshots/oyun.png" width="640" alt="Game page: driver status, connected gamepads, game mode"></p>

- **Setup (once, Windows):**
  - Install the [ViGEmBus](https://github.com/nefarius/ViGEmBus/releases/latest) driver (free, open source). The **Game** page (*Oyun*) in the left menu shows whether it is installed; if not, the download button opens the official page.
  - No need to restart the app.
- **Game page:** Driver status, connected people currently using a gamepad, a short "how to play" and the game mode switch.
- **Game mode switch:**
  - Video is tuned for games: 60 fps, lowest latency, one key frame per second, no B-frames.
  - Video is scaled down to 720p: phones decode 60 fps easily and the picture is sharper at the same bitrate.
  - Latency-first flow control: frames do not queue up on the way. When latency rises 30 ms above its lowest value the bitrate drops, so the result of a click does not show up late. The bitrate does not go below 2.5 Mbps.
  - A stream summary is written to the log every 10 seconds (frames sent/skipped, latency, bitrate).
  - **Video channel (RTP):** Used on every direct connection, also with game mode off (normal desktop, full resolution), so nothing has to be switched on an unstable connection. On a direct connection the video uses WebRTC's video channel instead of the data channel. On a data channel a single lost packet holds up every frame behind it (freezes on mobile data); on the video channel the browser asks for the lost packet again by itself (NACK), and requests a key frame if it cannot be recovered. Every displayed frame is acknowledged, which is how latency is measured. In a mobile network simulation (3% loss, 80 ms) this gave 50 fps instead of 7. On a tunnel connection the video goes over the WebSocket.
  - The bitrate starts at 10 Mbps with an upper limit of 30 Mbps (normally 20 Mbps). It drops by itself if the connection cannot keep up.
  - The encoder is not restarted for a viewer who falls behind; they continue from the key frame that comes every second (each restart used to mean a short freeze).
- **Playing from a phone:**
  - The gamepad button at the bottom right opens the on-screen gamepad. The layout is similar to GeForce NOW: LT/LB and RB/RT in the top corners, D-pad and left stick on the left, ABXY and right stick on the right, L3/R3 in the bottom corners, Back / hide gamepad / Start at the top centre.
  - Multi-touch is supported: two sticks and several buttons can be used at the same time. While the gamepad is open, touching the screen does not move the mouse.
  - Holding the phone sideways is more comfortable.
  - **Swiping instead of the right stick:** In the menu, *Oyun kolu → Sağ çubuk* (Gamepad → Right stick). Swiping on the right half of the screen turns the camera; sensitivity is set with a slider from 1 to 100 (exponential: roughly doubles every 17 steps).
    - **Swipe (mouse):** The swipe is sent as relative mouse movement (mouse look in PC games); finger movement maps one-to-one to the camera and is not limited by the game's stick speed. With a Windows host.
    - **Swipe (stick):** Finger speed is converted into how far the right stick is pushed: the camera stops when the finger stops and turns back immediately when you reverse. After a flick the turn continues briefly (about 0.2 s at most), and touching again stops it at once. The turning speed is limited by the game's own stick sensitivity. Only for games played with a gamepad.
- **Audio:** On a direct connection (even with game mode off), the sound playing on the computer (a copy of the Windows audio output, WASAPI) is encoded to Opus and sent over the WebRTC audio channel; it also keeps playing on the computer. Packets are sent with RED (each packet also carries a copy of the previous two, so packets lost on mobile data are recovered; browsers without RED get plain Opus). Audio is a separate stream, so the browser does not disturb it by trying to sync it to the video. To test a bad network, use a `-tags netsim` build with `RD_NETSIM="loss=0.02,jitter=30,stall=200,every=4000"`. Everyone connected shares a single capture and a single encoder. It can be turned off in the viewer's menu with *Bilgisayarın sesi* (nothing is sent while it is off). It is not sent to a viewer during a voice call (the call's voices play on the computer, which would cause an echo). Phone browsers start audio after the first touch. Not available on macOS yet.
- **Your own layout:** Menu > Game > Gamepad layout (*Menü > Oyun > Kol düzeni*) lets you drag, resize and hide the buttons. A separate layout can be saved per game (kept on that device).
- **Rumble:** The game's rumble is passed on to the plugged-in controller; with the on-screen gamepad an Android phone vibrates itself (iPhone browsers do not allow it). Can be turned off under Settings > Game rumble (*Ayarlar > Oyun titreşimi*).
- **Physical gamepad:** An Xbox or PlayStation controller plugged into the computer running the browser (the browser's "standard" layout) is read automatically. It is detected when you press a button.
- **Rules:**
  - Each person gets their own virtual gamepad, 4 people at most.
  - Only people with keyboard/mouse permission can use a gamepad; view-only people cannot.
  - If the connection drops for 2.5 seconds, the page goes to the background or the gamepad is closed, no button stays pressed. The virtual gamepad is removed when the session ends.
- **The DLL inside the exe:**
  - To talk to the driver, the open-source `ViGEmClient.dll` (MIT, [nefarius/ViGEmClient](https://github.com/nefarius/ViGEmClient)) is carried inside the exe.
  - It is not harmful: it only plugs in, updates and removes the virtual gamepad.
  - It is not extracted at startup. It is written to the data folder (`%LOCALAPPDATA%\RemoteDesk\ViGEmClient-<hash>.dll`) and loaded from there only when a gamepad is first used.
  - The Game page shows its full path and SHA-256 hash.
  - The DLL is built from source with MinGW (`bash scripts/build-vigem.sh`); the licence text is in `internal/input/vigem/LICENSE.txt`.
- **macOS:** No virtual gamepad (the person connecting is told it is not supported). Game mode's video settings do work.

### Other
- **Language:** Turkish and English.
  - The app follows the system language; change it under Settings > General > Language (*Dil*).
  - The viewer page opens in the browser's language; it can be changed in the viewer's settings menu.
  - Names, chat messages and file names are never translated by the interface.
- **Chat auto-translate:** Turn on *Otomatik çevir* (Auto-translate) in the chat once; every incoming message is then translated into your language, and the choice is remembered. Each message has a "Show original" link.
  - The browser's built-in translator (Chrome/Edge, on device, unlimited) is used first; otherwise Google Translate without a key.
  - Optional: a Google Cloud Translation API key under *Çeviri ayarı* (Translation settings) uses the official API; the key stays in the app and is never sent to viewers.
  - Off by default: while on, message text is sent to the browser's translator or to Google.
- **Notification area icon** (Windows):
  - When the main window is closed, the app keeps accepting connections in the background.
  - Right-click the icon for the menu.
- **Start with the computer:** Starts in the background when you sign in.
- **Blocked clicks:** If a connected person's click was not applied (the main user is using the mouse, or they only have view permission), a fading ring appears at that spot.
- **Simultaneous use** (experimental): The connected person works with their own ghost cursor and the main user's cursor does not move. When it is off, control passes to the main user as soon as they touch the mouse, and the remote person's cursor is shown with their name.
- **Administrator:** On Windows, restarting as administrator (*Yönetici olarak yeniden başlat*) lets windows running as administrator be controlled too.
- **Lock screen and administrator prompts (UAC)** (experimental, Windows, off by default): a small Windows service, installed from Settings > Security (*Ayarlar > Güvenlik*), makes these screens visible and usable remotely. Without it the viewer sees a warning.
  - Who can see and use them is chosen in Settings > Security > Passwords and permissions (*Ayarlar > Güvenlik > Şifreler ve yetkiler*); by default only people connected with the **fixed password**. Others do not see these screens, and it is never given to people without a password.
  - The service runs as SYSTEM. Its file lives in `Program Files\Meetdesk`, and it listens on a pipe open only to the user who installed it and closed to the network. It does nothing on the normal desktop.
  - **Risk:** a malicious program running under your account on that computer could also use the service to approve administrator prompts for itself. Do not install it if you do not need it; it can be removed from the same place.
- **Updates:** GitHub releases are checked and installed with one click (verified with SHA-256).

## With or without a server

If `HubServer` in `config.go` is set, the app uses the **rendezvous server**: permanent ID, device list, teams and the direct connection handshake. If it is empty the app runs **without a server**: the ID is the tunnel address and changes on every start.

The server address is not kept in the repo; it is added at build time with `-ldflags "-X main.HubServer=..."`. It is taken from the `RD_HUB_SERVER` environment variable first, then from the `.hubserver` file in the project root (not in git).

To set up your own server (Cloudflare Workers, the free tier is enough):

```bash
cd server && npx wrangler deploy     # put the resulting address in the .hubserver file
```

No video, keyboard/mouse input or password passes through the server. It knows who is online, forwards the handshake, and keeps device registrations and team lists. Online status is not polled; the server announces changes, which saves request quota.

### Command line options (`Meetdesk-console.exe`)

| Option | Description |
|---|---|
| `-headless` | Opens no window; prints the ID and password to the console |
| `-autoaccept` | Accepts requests without a password without asking for approval (needed in headless mode) |
| `-password X` | Fixed password |
| `-notunnel` | Opens no tunnel, only `127.0.0.1:port` (local testing) |
| `-server URL` | Rendezvous server (empty: no server) |
| `-concurrent` | Start with simultaneous use turned on |

## Architecture

For the connection diagram see [How does the connection work?](#how-does-the-connection-work). The local interface (127.0.0.1, protected by a cookie key) is **never** exposed to the tunnel.

| Package | Contents |
|---|---|
| `internal/host` | Sessions (`Conn`, independent of the connection type), password and approval, multi-person sessions, drawing, flow control, WebRTC |
| `internal/capture` | DXGI / GDI / CGDisplayStream capture, covering hidden windows |
| `internal/input` | `SendInput` / CGEvent; keyboard by scancode, phone text as Unicode; ViGEmBus virtual Xbox 360 controller |
| `internal/desktop` | Name tag and drawing overlay (transparent, click-through windows), WebView |
| `internal/hub` | Rendezvous server client (one permanent connection, team operations) |
| `internal/app` | State, settings, local API, device list, updates |
| `server/` | Rendezvous server (Cloudflare Worker) |
| `web/` | Embedded interface: main window and viewer window; `i18n.js` + `i18n-en.js` translate it (Turkish text is the key) |

## Known limits

- Ctrl+Alt+Del cannot be sent. After a restart you cannot connect before the first Windows sign-in (Meetdesk starts at sign-in).
- The clipboard carries text, images (up to 16 MB) and files; formatted text (bold, tables) arrives as plain text.
- On a macOS host there is a menu bar icon (closing the window keeps it running, Cmd+Q quits), the bottom-right session panel, drawing on screen, the pointing circle, the blocked-click ripple, the phone keyboard for text fields and mouse look in games. macOS does not keep the drawing overlay out of screen capture, so viewers also see the strokes in the video on top of their own drawing. For the same reason privacy mode and hiding from viewers are not available on macOS. There is no virtual gamepad either: a virtual HID device on macOS needs a special entitlement from Apple.
- Hiding from viewers works by window area: Windows' own notifications (e.g. a WhatsApp message notification) are not hidden. In a browser, the "title contains" rule covers the whole window while that tab is open.
- Direct connections are set up with STUN; on difficult networks such as symmetric NAT the tunnel is used (no TURN).

## Building

```powershell
./build.ps1                      # development builds -> dist/
bash scripts/build-release.sh    # release packages -> dist/release/
```

The release script signs the macOS `.app` packages with a Developer ID using `rcodesign`, submits them to Apple for notarisation and staples the approval. The keys live outside the repo, in `~/.agentic-signing/apple`. For a quick local test use `MAC_SIGN=1`: it signs ad hoc and skips notarisation. The version number comes from `appVersion` in `main.go`. The icon is generated with `go run ./cmd/mkicon` (macOS `.icns`, Windows `.ico`, `web/icon.png` for the interface). The icon and version information embedded in the Windows exe are written to `rsrc_windows_amd64.syso` by `bash scripts/winres.sh` (requires MinGW `windres`); the release script runs this itself.

## License

[MIT + Commons Clause](LICENSE). You may use, modify and share it for free (keep the copyright and license notice). **You may not sell it:** you cannot charge for the program, a modified version, or a product or service (including hosting and support) whose value comes substantially from it. The text in `LICENSE` is what applies. Bundled third-party components are distributed under their own licenses.
