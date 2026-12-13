# AGENTS.md

Guidance for contributors, human or AI, working on NestNAS.

## What this is

NestNAS turns any laptop into a private cloud: web file manager, previews and gallery, phone backup, per-user quotas, trash, share links, built-in WebDAV drive, optional at-rest encryption, HTTPS with its own CA, Tailscale remote access, versions and snapshots, smart photo search and people, a health monitor. **Goal: a non-technical person can install and use it with zero config files.** Single Go program, stdlib only (core), MIT licensed.

## Commands

```bash
make build     # ./nestnas
make test      # go vet + go test
make lint      # golangci-lint (.golangci.yml) for Linux, Windows and macOS
make smoke     # end-to-end tests (scripts/smoke.sh): runs a real server TWICE, plain and SMOKE_ENCRYPT=1
make dist      # cross-compile + SHA256SUMS
make desktop   # native window (needs libgtk-3-dev libwebkit2gtk-4.0-dev)
```

Run `make test && make smoke` before saying anything works. Both must pass. Also check cross-compiles, since Unix-only calls (e.g. `syscall.Stat_t`) silently break Windows and no test notices:

```bash
for t in windows/amd64 darwin/amd64 linux/arm64; do GOOS=${t%/*} GOARCH=${t#*/} go build -o /dev/null . && echo "$t ok"; done
(cd desktop && GOOS=windows go vet .)
```

On Windows, run the same tests natively in Git Bash: `go vet ./... && go test ./...`, then `go build -o nestnas.exe . && ./scripts/smoke.sh ./nestnas.exe` (and again with `SMOKE_ENCRYPT=1`). `smoke.sh` detects Git Bash and handles the differences (paths, Schannel curl, ACLs instead of mode bits). CI runs this on `windows-latest`.

## Layout

```
main.go                 command line entry point (it stays at the root for `go install`)
install.sh, install.ps1 one-line installers (their URLs are published; keep them at the root)
pkg/app                 public, stdlib-only API to embed the server (used by desktop/)
android/                Android app (WebView, QR pairing, pinned NestNAS CA); built in CI
desktop/                native window (separate Go module, Wails) and its .deb packaging
internal/
  cli/                  the commands: serve, service, user reset-password, restart after an update
  server/               HTTP API and dashboard hosting (one package, files grouped by prefix):
    server.go             Server struct, routes, middleware, JSON helpers
    auth.go               sessions, setup, login, /api/me, password
    users.go              user accounts and quotas (admin)
    system.go             addresses and the Connect & security tab data
    about.go              About NestNAS, check for and install updates
    static.go             fonts, icons, web-app manifest
    files*.go             file manager: list/upload/download, move, trash, versions,
                          snapshots, previews/thumbnails, phone backup
    dav.go                WebDAV network drive
    storage_*.go          the storage drive: identity and replug, moving it, drive picker,
                          free-space calls per OS
    encryption*.go        at-rest encryption: content I/O, lock/unlock API, on/off conversion
    photos_*.go           smart photo search models and index, people (faces)
    search.go             the Search tab (names, text, photos, people)
    movies*.go            Movies tab: library, subtitles, resume; converted playback with ffmpeg
    health.go             Health tab: speeds, drive, CPU, memory, battery, alerts
    network*.go           Network tab, Tailscale status
    devsetup.go           the certificate-only device-setup port
    trusted.go            trusted address: DuckDNS name + Let's Encrypt certificate
    qrcode.go             /api/qr: QR code images of this NAS's addresses
  update/               GitHub release check and verified self-update
  acme/                 Let's Encrypt client (dns-01), and acmetest/ a fake ACME server for tests
  duckdns/              DuckDNS API (address and check record for the trusted address)
  qr/                   QR code encoder (byte mode, level M, SVG output) for the Connect a phone card
  config/               users, quotas, share links; JSON file, atomic writes, mutex
  auth/                 password hashing; hand-written PBKDF2, HKDF, scrypt (RFC-vector tested)
  vault/                at-rest file encryption (format NNE1) and key management
  tlsutil/              private CA (name-constrained) and TLS 1.3 server config
  fsx/                  symlink-safe path jail (Resolve), DirSize, ValidName
  vision/               pure-Go CLIP and ONNX inference (photo search, faces)
  service/              autostart: systemd user unit / launchd / Task Scheduler
  web/                  index.html (the whole UI, one file), icons and fonts, embedded
scripts/                smoke.sh (end-to-end tests), make_icons.py (all logo files)
docs/GUIDE.md           the user guide (install per device, phones, WebDAV, drives, security, limits)
assets/brand/           logo source and generated logo files, social preview
assets/screenshots/     README screenshots
site/                   the website (nestnas.vercel.app): Next.js, static export, deployed by Vercel from main
.github/                CI and release workflows, issue/PR templates, CONTRIBUTING, CODE_OF_CONDUCT
```

New server code goes in the file whose prefix matches its area; start a new prefixed file rather than growing `server.go`.

## Brand and theme

- **Theme:** black and arctic blue by default, with a matching light palette (Settings → Appearance: Auto / Light / Dark). Tokens live in `:root` in `internal/web/index.html` (`--bg:#05080c`, `--accent:#6dc8ff`); the landing page (`site/`) uses the same palette. Don't hard-code colours; use the tokens.
- **Logo:** a round "nest" of white rings around a server stack, on a dark tile. The source is `assets/brand/logo.png` (the full logo with the word, cropped and centered). Every other logo file (`assets/brand/logo-mark.png`, `assets/brand/icon-1024.png`, `internal/web/{icon,icon-512,mark}.png` and `favicon.svg`, `desktop/icon.png`, `site/{apple-touch-icon,logo-mark}.png` and `favicon.svg`) is generated by `python3 scripts/make_icons.py` (needs Pillow and numpy); regenerate rather than editing them by hand. The dashboard shows the mark as `/mark.png` (the `NEST` constant).
- Copy is plain and factual: no playful wording, no emoji. There is no iCloud (or any cloud-provider) integration; don't mention one in the UI or docs.

## Hard constraints

- **Go 1.27** (`go.mod` says 1.27.5; CI and releases build with that version). Keep it on a supported Go release (the newest two get security fixes): releases ship Go's own TLS and HTTP code, so an old toolchain means unpatched downloads.
- **Stdlib only in the root module.** Zero dependencies is a feature (tiny audit surface, trivial builds). The native desktop app lives in its own module `desktop/` (Wails v2.17, WebKitGTK 4.0 on Linux) and imports the core only through the public `pkg/app` package; `internal/` stays private. Never add Wails or other dependencies to the root `go.mod`.
- **No separate frontend build.** The dashboard UI stays vanilla JS in `internal/web/index.html`. No npm, no bundler. (npm is used only by the website in `site/` and by the browser checks in `tests/ui/`, which are test tooling and ship nothing.)
- **Beginner-first.** Any new feature must be usable from the web UI. Error messages are plain English, not Go errors.
- Cross-platform: `GOOS=windows`/`darwin` must still compile (use build tags like `storage_disk_unix.go`/`storage_disk_windows.go`). Building macOS arm64 can fail on very old local Go toolchains; rely on CI for that target.

## Security invariants (do not weaken)

1. **Every user-supplied path goes through `fsx.Resolve(root, rel)`**, and each user is rooted at `<storage>/users/<name>`. It defends against `..` and symlinks. Never `filepath.Join` user input directly. Single names (upload filename, rename target) must pass `fsx.ValidName`.
2. **Passwords** only via `auth.Hash`/`auth.Verify`; compare in constant time. Login is rate-limited per IP; unknown users burn equal hash time.
3. **CSRF:** all non-GET requests have their `Origin` checked against `Host` in `Server.Handler`, and cookies are `HttpOnly; SameSite=Strict` (+ `Secure` over TLS). New mutating endpoints must be POST/PUT (never GET) and go through the same mux.
4. **Authorization:** wrap handlers in `s.authed` or `s.adminOnly`. Users may only touch their own folder and their own shares. The last admin cannot be deleted.
5. Downloads and share links use `Content-Disposition: attachment`. There is no public website hosting (it was removed: it served user files without a login).
6. **Quota** is enforced at upload using a fresh disk scan plus a `LimitReader`; the free-disk check keeps a reserve.
7. **Never bind plain HTTP to a non-loopback address** (see Encryption below). Don't suggest port-forwarding NestNAS to the internet.

## Encryption and TLS (`internal/vault`, `internal/tlsutil`, `internal/server/encryption*.go`)

- **All file-content I/O must go through `s.openContent` / `s.newContentWriter` / `s.plainSize`** (never `os.Open` + `ServeContent`, never `io.Copy` straight into the temp file). Sizes shown to users are plaintext sizes. When adding an endpoint that reads or writes content, add it to `smoke.sh` and run **both modes**.
- **Encryption is a switch** (`encryption_convert.go`, `/api/vault/convert`): turning it on/off converts existing files in the background (temp file + rename, skips files that changed meanwhile, resumable). Both forms are always readable because every file is recognised by its own header (`vault.IsEncrypted`), so `plainSize(path, fi)` sniffs per file. While decrypting, `newContentWriter` writes plain (`Converting()=="decrypt"`). Turning it on enables auto-unlock by default so the app opens files without prompting. Don't assume "encrypted() means every file has a header".
- Vault format "NNE1": per-file key = HKDF(master, fileSalt); nonce = chunk counter; AAD = header + last-chunk flag. Never reuse a (key, nonce); never write chunk data without the AAD. The master key lives only in memory (`vault.Lock()` zeroes it) and in the passphrase/recovery wraps in `<storage>/.nestnas-vault`. The auto-unlock key file `<home>/vault-auto.key` exists only if the owner opted in.
- `lockExempt()` (encryption_api.go) lists API paths allowed while locked; everything touching content returns 423. WebDAV and share links check `locked()` too.
- KDFs are hand-written in `internal/auth/kdf.go` and verified against RFC vectors and OpenSSL; don't change them without re-running those tests.
- `app.Start` serves plain HTTP **only on 127.0.0.1** (behind `localOnly`, which rejects non-local Host headers), HTTPS (TLS 1.3 only) on the LAN port, and a **device-setup** listener (plain HTTP, default 8081) that serves **only** public CA material (`/`, `/NestNAS.mobileconfig`, `/ca.crt`, `/ca.cer`). Never add another route to `SetupHandler`; it must never reach the API, files, WebDAV or the CA private key (guarded by tests). It exists because iOS won't install a profile fetched over an untrusted HTTPS connection.
- The local CA is name-constrained to private ranges; keep `ca.key` mode 0600 and never serve it.

## Versions and snapshots (`files_versions.go`, `files_snapshots.go`)

- NestNAS keeps three hidden folders in each user's folder: `.trash`, `.versions`, `.snapshots`. `internalName()`/`inTrash()` block them from every path API (case-insensitively, because exFAT/NTFS are case-insensitive); list, zip, DAV listing, snapshot walks and the encryption converter all treat them as internal. When you add code that walks a user folder, skip them.
- **Files are never modified in place** (write a temp file, then rename). Versions and snapshots rely on that: a stored copy of a file instance stays an exact image. Call `s.saveVersion(root, abs)` right before replacing a file and its `undo()` if the replacement fails.
- Snapshot manifests are JSON in `.snapshots/m/`, stored copies in `.snapshots/objects/` (hard link if the drive allows it, else a copy; the user's drive is exFAT, so don't assume links). Unchanged files (same size and mtime) reuse the previous snapshot's copy. Restores never delete; a file that exists now is saved as a version first. Both count toward the quota.

## Health monitor (`health.go`)

- `Server.Handler` wraps every request with byte counters (`countReader` for uploads, `countWriter` for downloads; `/api/monitor` itself is excluded). `countWriter` must keep `ReadFrom` and `Flush`, or large downloads lose the fast path and zip streaming breaks. A 1-second sampler keeps 120 samples of speeds, drive I/O and CPU.
- Everything is read from `/proc` and `/sys` on Linux, and from system calls on Windows (`health_windows.go`, behind the `os*` hooks in `health_other.go`); no dependencies, and failures degrade to "not available". Windows disks are named `pdN` (`smartctl` reads `/dev/pdN`). Drive temperature comes from the kernel's hwmon if the drive offers it, otherwise from `smartctl -j` if installed. Never claim a reading you don't have; most USB drives report neither.
- `healthAlerts` holds the warning thresholds (drive full, hot, read-only, SMART failing, CPU hot, low battery); add a test in `health_test.go` when you change them.

## Unplugged drive: sign-in must still work

`storageExempt()` (encryption_api.go) lists the calls that work while the storage drive is missing (`/api/me`, `/api/system`, `/api/monitor`, `/api/vault`, `/api/password`); everything else returns 503. `me` answers with `storage_ok:false` instead of failing, and the dashboard shows a "drive not connected" screen for storage tabs while Settings, Connect & security, Network and Health keep working. Never make `/api/me` depend on the drive again: that made the dashboard fail to load after sign-in. `driveInfo` must report nothing for a missing drive (its path would otherwise map to the laptop's own disk).

## Smart search and people (`internal/vision`, `photos_models.go`, `photos_index.go`, `photos_people.go`, `search.go`)

- `internal/vision` is a pure-Go inference engine, no dependencies: a CLIP model from a Hugging Face `safetensors` file (`clip.go`, tokenizer from `tokenizer.json`), and a small ONNX interpreter (`onnx.go`) that runs YuNet (detector) and SFace (recogniser). Both were verified against independent references (numpy for CLIP, onnxruntime and OpenCV for the face models); keep `NN_*` env tests working when you change numerics, and don't "optimise" the math without re-checking them.
- **Memory budget:** indexing peaks near 480 MB with both models loaded (it was about 1 GB). That comes from three things you must keep: tensors are converted in 1 MiB pieces while loading (no second full-size buffer), the word-embedding table is read row by row from the file instead of held in memory, and `Net.Run` frees each activation after its last use (`last` map). The indexer also lowers the GC percent while it runs and calls `debug.FreeOSMemory()` afterwards and when the idle model is unloaded. Don't hold every layer's output alive, and don't load whole tables you only index into.
- Models are downloaded on opt-in into `<home>/models/<id>/`, pinned by SHA-256 and revision in `photos_models.go`. Never add a model without a pinned checksum, and keep licences permissive (MIT/Apache).
- The indexer (`smartLoop`) decodes each photo once and feeds CLIP and the face pipeline. Results live in `<user>/.search/<model>/seg-*.bin` and `<user>/.search/faces/` (+ `people.json`), written through `newContentWriter` so encryption applies. `.search` is an internal folder (hidden from every path API). Face keys are `size-mtime-index`, so renaming or moving a photo keeps its people.
- Photo search thresholds are per model (`Floor`/`Loose` in `clipModels`): similarity scales differ between models. Re-tune them when adding one.
- A person can have at most one face per photo (two faces in one photo are two people): `assignNew` enforces it and also repairs older groupings when the index loads. Keep that rule if you change the grouping.
- Face grouping is greedy (`assignNew`, similarity to a person's average, `assignSim`); user edits (names, merge, "not this person", hide) are authoritative and stored in `people.json`.
- The smoke tests for these need the models and sample photos locally (`SMOKE_SMART`/`SMOKE_PHOTOS`, `SMOKE_FACES`/`SMOKE_FACE_PHOTOS`); without them those sections are skipped.

## Moving files and the storage location (`files_move.go`, `storage_move.go`)

- `/api/move` renames inside one user's folder: never overwrite (a taken name gets " (2)"), refuse moving a folder into itself, and carry share links (`MoveSharePaths`) and file versions (`moveVersionHistory`) along.
- Changing the storage location copies **only NestNAS's own entries** (`users`, `.nestnas-id`, `.nestnas-vault`), never other files in the same folder, keeps hard links where the drive allows (`fileKey`), verifies file count and bytes, then switches the config. While it runs `isMoving()` makes `storageOK()` false (without the relocation scan) and file API calls answer 503 with `storageMovingMsg`; uploads are counted in `activeWrites` and the move waits for them. The old copy is deleted only when asked, and only those entries.
- Removed on purpose (don't bring back without a real need and tests): one-click Docker apps (untested, and Vaultwarden needs HTTPS) and public `/sites/` hosting.

## Network tab (`network.go`)

- Admin only (`/api/network`, POST `/api/network/scan`); works while the drive is unplugged or the vault is locked. Shows the main interface (the one with the default route), the Wi-Fi name when the OS reports it (`iwgetid`/`nmcli`, `networksetup`, `netsh`), the router, and devices from the OS neighbour table (`/proc/net/arp`, else `arp -a`).
- "Using NestNAS" comes from `noteClient`, called in `authed` and after a WebDAV login: address -> user and device kind from the User-Agent, kept 24 hours in memory only.
- A scan makes one short TCP attempt per address of this computer's own **private** subnet (capped to 1024 addresses, else the /24 around it), 64 at a time, at most every 10 s. It never scans public ranges or anything beyond the local subnet; keep it that way. Names are reverse DNS from the router (cached 10 min). No MAC vendor database: don't guess what a device is.
- Hotel, college and guest Wi-Fi often isolate clients; then only the router answers and the tab says so.

## Trusted address (`trusted.go`, `internal/acme`, `internal/duckdns`)

- Optional, admin only: the owner gives a free DuckDNS name (e.g. `myhome.duckdns.org`) and their DuckDNS token. NestNAS points the name at this computer's **private** LAN address (clearing any IPv6 address), then gets a Let's Encrypt certificate with dns-01 (DuckDNS has one TXT record per name). deSEC was tried first, but it stopped registering free `dedyn.io` names. `internal/acme` is a stdlib-only RFC 8555 client; `internal/acme/acmetest` is a fake ACME server that checks every signature, used by the tests.
- The certificate is served only when the client asks for that name (SNI, via `tlsutil.Manager.Override`); IP addresses keep the NestNAS CA certificate. `deviceURLs` lists the trusted address first, so the QR code uses it.
- Files live in `<home>/trusted/` (`settings.json` with the token and `key.pem` are 0600). The token is never returned by any API. Turning it off deletes the token and certificate.
- Nothing is contacted until the owner turns it on; afterwards only when the LAN address changes or the certificate reaches two thirds of its life. Failures back off 30 minutes (6 hours for a refused token). Overrides for tests: `NESTNAS_ACME_DIR`, `NESTNAS_DUCKDNS_API`.

## Android app (`android/`)

- A small native app (Java, no AndroidX, one dependency: Google's QR scanner in Play services) that shows the dashboard in a WebView. Its own Gradle project; CI builds it (`android.yml`), and the release workflow signs it with the `ANDROID_KEYSTORE_B64` / `ANDROID_KEYSTORE_PASSWORD` secrets and attaches `NestNAS-android.apk`. Keep the signing key: a different key means users must uninstall to update.
- Pairing: the dashboard's "Android app" QR code is `nestnas://connect?u=<address>&fp=<CA SHA-256>`. The app fetches `/ca.crt`, checks its fingerprint against `fp` (or asks the user to compare it), and stores it. `onReceivedSslError` proceeds only for a leaf signed by that CA, valid now, with the host in its SANs; downloads use the same trust.
- The app adds `NestNASApp/1` to the User-Agent. The dashboard uses it to download several selected items one by one, because a WebView can't save a form POST (`/api/zipmany`) as a download.
- Not tested on real phones by CI; say so when reporting.

## Updates (`internal/update`, `about.go`, `restart_*.go`)

- Nothing contacts GitHub on its own: only an admin pressing **Check for updates** (cached 10 min). Keep it that way; don't add background checks or telemetry.
- Install downloads this OS/arch's release file (`update.AssetName`, must match the names in the Makefile's `dist`) and `SHA256SUMS`, refuses on any mismatch, writes a temp file next to the program and renames it into place (Windows: the running .exe is renamed to `.old` first). Then `main` closes the listeners and `restartSelf` re-execs (same PID on Unix, so systemd/launchd keep tracking it).
- Only the CLI binary offers install (`EnableSelfUpdate` from `main.go`); the desktop app and development builds (version not `vX.Y.Z`) only link to the release. Sessions are in memory, so everyone signs in again; encrypted storage locks unless auto-unlock is on (the UI warns).
- Renaming a release file breaks updates for older versions: keep the names stable.

## Dashboard tabs

Tabs have addresses (`#files`, `#connect`, `#account`…), so reload and back/forward work; `#security` still opens Connect & security. The look is deliberately plain: one typeface (Geist), no serif or italic display type, no grain or glow effects.

## Storage drive safety

`storageOK()` (storage_drive.go) checks `<storage>/users` exists **freshly on every request** and that `<storage>/.nestnas-id` matches `config.StorageID` (marker read cached 2s). If not, `tryRelocate` scans `placesFn()` drives for `<mount>/<StorageSub>/.nestnas-id` and updates the storage path, so a drive replugged at a different mount point resumes by itself. `authed`, WebDAV and share links return 503 when storage is missing. **Never use `MkdirAll` on a path that includes the storage root** (`userRoot` and `mkdirChain` use per-component `os.Mkdir`), or a just-unplugged drive's empty mount point would be silently recreated on the internal disk. Tests: `storage_test.go` and the "drive gone / back / wrong drive" smoke checks. Drive discovery for the setup picker is `storage_places.go`.

## Movies (`movies.go`, `movies_stream.go`)

- ffmpeg and ffprobe are **optional** (looked up on each use; `NESTNAS_FFMPEG=off` disables). Everything but conversion must work without them.
- Every ffmpeg call goes through `s.ffCommand`: the input format is forced from the extension and `-protocol_whitelist` is set, so a playlist disguised as a video is never followed. Encrypted files are served to it from a loopback listener whose secret goes in the environment, never on the command line.
- Converted video is fragmented MP4 cut into 6 s parts and kept in memory only. One ffmpeg per viewer, at most `maxStreams`, held back when it runs ahead, stopped when idle, on lock and on player close.
- The player uses Media Source wherever the browser has it and native HLS only where it doesn't (iPhone). Safari 27's native player on a Mac/iPad user agent asked for the first part forever; iPhone playback is untested.
- A video's length comes from its picture and sound tracks, not the container, which a late subtitle can stretch. The player waits forever for parts past the picture.
- A part asked of a stream that was replaced answers 409; the player asks again unless it was closed.

## Features worth knowing before you touch them

- **WebDAV** (`dav.go`): in-house, HTTP Basic with the NestNAS login (successful logins cached 5 min; cleared on password change / user delete). All paths go through `davPath` (`fsx.Resolve` + the `.trash` block); DELETE and overwrite-by-MOVE/COPY go to the trash; PUT/COPY enforce quota. Keep the `dav:` smoke checks green. A real client check: `gio mount davs://user@host:8443/dav/` (needs the CA trusted).
- **Trash** (`files_trash.go`): deleting moves to `<user>/.trash/<id>/{item,meta.json}`. `.trash` is unreachable through normal path APIs (`inTrash` in `resolve`), hidden from listings, excluded from zips, and counts toward quota until emptied.
- **Previews** (`files_preview.go`): `/api/view` serves inline **only** extensions in `viewTypes` (fixed content type, `no-store`, CSP `sandbox` except PDF). **Never add `.html/.htm/.svg/.xml/.js`** (they can run script as the logged-in user; `TestViewAllowlist` guards this). `/api/thumb` decodes JPEG/PNG/GIF only, refuses > 80 megapixels, applies EXIF rotation, and keeps thumbnails in a memory-only LRU (never on disk, since storage may be encrypted).
- **Backup** (`files_backup.go`): `/api/upload?backup=1` creates folders with `mkdirChain`, sets mtime from `mtime=`, skips identical (same size) files, and saves a different file with the same name as `name (2).ext` instead of overwriting. `/api/backup/check` returns which of ≤4000 `{path,size}` entries are missing. iOS Safari can't upload in the background; automatic phone backup would need a native app or Shortcuts.
- **Phones:** iOS **Files cannot do WebDAV** (only SMB), so never tell users to "Connect to Server" with an https:// address. The web app is installable ("Add to Home Screen": manifest and icon in `static.go`, meta tags in index.html).

## Conventions and gotchas

- **JSON:** return empty slices as `[]` (initialise with `[]T{}`), never nil, or the UI gets `null` and crashes (this has bitten twice).
- **UI:** all dynamic text goes through `esc()`; no `innerHTML` with unescaped data. State-changing buttons are wrapped in `guard()` to surface errors as toasts.
- **Config changes** go through `config.Store` methods (they lock and save atomically); never mutate the struct directly.
- **Long operations** (indexing, storage moves, thumbnails) must not block unrelated requests; thumbnails are limited to 3 concurrent.
- If you run NestNAS as a service pointing at the binary in your checkout, don't delete or overwrite that binary carelessly: rebuild (`go build -o nestnas .`) and run `./nestnas service install` (it restarts the service). A restart locks encrypted storage again.
- Avoid `pkill -f <name>` in agent shell commands: the pattern can match your own shell. Kill by PID.
- Format with `gofmt`; `go vet ./...` must be clean.

## Testing notes

- Unit tests: `auth` (RFC PBKDF2/HKDF/scrypt vectors, OpenSSL cross-check), `vault` (round trip, tamper detection, keys), `tlsutil` (real handshake, name constraints), `fsx` (path jail incl. symlinks), `service` (generated unit/plist/task text), `server` (storage drive, previews, backup, CA profile, device setup).
- `scripts/smoke.sh <binary>` is the integration test (needs `curl`, `python3`, `openssl`). Add a check for any new endpoint, especially authorization, quota and encryption behaviour.
- **Windows:** the unit tests and both smoke modes pass on Windows 11 (and in CI). File handles: Windows refuses to rename a file onto or from one that is still open, so close files before `os.Rename` (this broke the encryption switch on Windows once).
- **Desktop app on Windows:** a plain `go build` embeds no manifest or icon, so `desktop/window_windows.go` declares DPI awareness and sets the window icon at startup, and `menubar_windows.go` paints the menu bar dark (`theme_linux.go` does the same through GTK). The `.exe` file itself still has the generic icon.
- **Not covered by automated tests (needs real devices):** systemd/launchd/Task Scheduler registration, Tailscale, and iPhone/Mac/Windows clients (including File Explorer's WebDAV). Say so explicitly when reporting; don't claim they work.
- Installing a real system service, or touching system config, while testing is out of bounds for agents: write unit tests or ask the user to run it.

## Definition of done

`gofmt` clean, `go vet` clean, `make lint` passes, `make test` and `make smoke` pass (both modes), cross-compiles pass, README (short: pitch, features, install, FAQ) or docs/GUIDE.md (details) updated if user-visible behaviour changed, and the final report states what was and was not verified.
