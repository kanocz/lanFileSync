# lanFileSync

`lansync` keeps folders identical on several machines inside a LAN or VPN.
It was written to keep one KeePassXC database current on five or six devices.
Nothing in it is specific to KeePassXC: it syncs any folder of ordinary
files, such as notes, documents or configs.

There is no size limit, but the design favours folders that are not too
large. A changed file is sent whole, an interrupted transfer starts over,
every pass lists the whole folder on both sides, and each device keeps up to
10 old versions of every file it replaces.

One Linux machine runs the server and is always on. Every other device is a
client that talks only to that server, and only while it is on a network you
have named in its config. Nothing is discovered, relayed or exposed publicly.

Status: the server and the client run on Linux and macOS from the terminal or
under systemd, Linux desktops have a tray icon, macOS has a menu bar app, and
Android has an app that is installed from an APK you build yourself.

## How it works

- The server's folder on disk is the head version. Clients read and write it
  over HTTP inside TLS 1.3.
- A client remembers, per file, the hash both sides last agreed on. It uploads
  with `If-Match: <that hash>`, so a write based on an outdated version is
  refused instead of overwriting a newer one.
- Incoming files are written to `.lansync/tmp/` and renamed into place.
  KeePassXC never sees a partial file.
- The file replaced or deleted is kept in `.lansync/versions/`, 10 versions
  per file, on every device.
- File changes arrive as inotify (Linux) or FSEvents (macOS) events. An idle
  client or server uses 0.0% CPU.

## Build

Go 1.27 or newer. macOS also needs the Xcode command line tools (cgo).

```sh
go build ./cmd/lansync                              # for this machine
GOOS=linux GOARCH=amd64 go build ./cmd/lansync      # Linux binary, built anywhere
```

## Server

Generate the shared key once. Every device gets the same key. The config
files hold it in clear text, so keep them readable by their owner only
(`chmod 600`).

```sh
lansync keygen
```

Start from the example and edit it; `install -m 600` keeps the key
unreadable to other users:

```sh
sudo install -D -m 600 -o <service user> dist/examples/server.json /etc/lansync/server.json
```

`/etc/lansync/server.json`:

```json
{
  "device": "server",
  "key": "<output of lansync keygen>",
  "listen": ["192.168.1.10:7443", "10.8.0.1:7443"],
  "folders": [
    {"name": "keepass", "path": "/srv/sync/keepass"},
    {"name": "docs",    "path": "/srv/sync/docs"}
  ]
}
```

`listen` has no default. Each entry is a literal address of this machine;
`0.0.0.0` and `::` are rejected. An address that is not up yet, such as a
WireGuard interface, is retried every 10 seconds.

Mark the folders, once per folder:

```sh
lansync server -c /etc/lansync/server.json -init
```

Run it as the user the service will run as: `.lansync/` is created with mode
700. It writes `.lansync/id` into each folder. The server refuses to serve a
folder without it. If the disk is not mounted, the marker is missing and
clients change nothing, instead of reading the empty directory as "every file
was deleted". The folder itself must exist before `-init`.

Run it:

```sh
sudo install lansync /usr/local/bin/
sudo install -m 644 dist/systemd/lansync-server.service /etc/systemd/system/
sudoedit /etc/systemd/system/lansync-server.service    # set User=
sudo systemctl enable --now lansync-server
```

## Client

```sh
mkdir -p ~/.config/lansync
install -m 600 dist/examples/client.json ~/.config/lansync/client.json
```

`~/.config/lansync/client.json`:

```json
{
  "device": "laptop",
  "key": "<the same key>",
  "servers": [
    {"wifi": "HomeNet",          "addr": "192.168.1.10:7443"},
    {"vpn": "10.8.0.0/24",       "addr": "10.8.0.1:7443"},
    {"subnet": "192.168.1.0/24", "addr": "192.168.1.10:7443"},
    {"addr": "192.168.1.10:7443"}
  ],
  "folders": [
    {"name": "keepass", "path": "~/Sync/keepass"}
  ]
}
```

`device` appears in the names of conflict copies. Use letters, digits, `_`
and `-`. Folder names must match the server's; paths are per device.

On Linux:

```sh
install -D lansync ~/.local/bin/lansync
install -D -m 644 dist/systemd/lansync-client.service ~/.config/systemd/user/lansync-client.service
systemctl --user enable --now lansync-client
```

That service has no user interface. On a desktop use the tray icon instead,
and on macOS the menu bar app; both are described below.

`lansync client -c <config> -once` runs a single pass and exits.

### Network rules

The first rule that matches decides which address is used. If none matches,
the client opens no connection at all.

| Rule | Matches when |
|---|---|
| `wifi` | the connected Wi-Fi network has this name |
| `vpn` | a tunnel interface (WireGuard, for example) holds an address in this subnet |
| `subnet` | any interface holds an address in this subnet |
| only `addr` | always |

`vpn` ignores Wi-Fi and Ethernet interfaces, so a foreign network that uses
the same subnet as your VPN does not match. `subnet` has no such protection;
it is meant for a wired machine at home. The rule with only `addr` is for a
machine that never leaves the LAN.

`wifi` on Linux asks the kernel for the name (nl80211), so it needs no other
program and works with NetworkManager, wpa_supplicant and iwd alike. The name
counts once the access point has accepted the password. With two Wi-Fi
adapters on different networks, lansync sees only one of the names.

macOS gives the network name only to an app bundle with the Location
permission. The menu bar app has it; `lansync client` started from a terminal
on a Mac does not, and `wifi` rules never match there.

To see what the client sees:

```sh
lansync client -c ~/.config/lansync/client.json -check
```

It prints the Wi-Fi name, the interfaces with their addresses, and the server
the rules select. On a Mac the name is always empty in this output.

## Linux tray icon

`lansync tray` is the client with an icon and a menu. It is part of the same
binary, needs no GTK or Qt, and reads the same
`~/.config/lansync/client.json` (`-c <config>` names another file).

```sh
systemctl --user disable --now lansync-client    # if the service is set up
install -D lansync ~/.local/bin/lansync
install -D -m 644 dist/desktop/lansync.desktop ~/.local/share/applications/lansync.desktop
```

After that "lansync" is in the applications menu. The entry runs
`lansync tray`, so `~/.local/bin` has to be in the session's `PATH`;
otherwise write the full path into the `Exec=` line.

The panel has to support StatusNotifierItem. KDE Plasma and the XFCE panel do.
GNOME needs the AppIndicator extension (`gnome-shell-extension-appindicator`).
Where nothing shows the icon, sync runs all the same and the log says so.

| Icon | Meaning |
|---|---|
| green, check mark | every folder is in sync |
| blue, two arrows | a pass is running |
| orange, exclamation mark | a pass failed or skipped files; the menu names them |
| grey, bar | no network rule matches; nothing is contacted |
| red, cross | sync is stopped, for example by an error in the config |

On KDE Plasma the icon is a ring with the same sign in the colour of the
panel's text, like the other tray icons, and follows a change of the colour
scheme. An icon theme that does not let Plasma recolour its icons gets the
ring in the colours above. The files are in `~/.local/state/lansync/icons`.
Other desktops always show the coloured icon.

The menu lists each folder with the time of its last pass and the conflict
copies (a click opens the directory). Its actions:

- "Sync Now" runs a pass at once. Outside an allowed network it does nothing.
- "Open Config" opens the config, and creates it from the example if it is
  missing.
- "Reload Config" reads the config again. Use it after every edit.
- "Open Log" opens `~/.local/state/lansync/lansync.log`. The file is emptied
  at launch once it exceeds 1 MiB.
- "Launch at Login" writes or removes `~/.config/autostart/lansync.desktop`.

If the service is left running next to the tray icon, the two take turns on
each folder and no data is lost, but "Quit" then stops only one of them.

## macOS menu bar app

Build it on the Mac that will run it. Go and the Xcode command line tools
are needed; there is no Xcode project.

```sh
macos/build.sh
cp -R macos/build/lansync.app /Applications/
open /Applications/lansync.app
```

The script signs the bundle with the first "Apple Development" certificate
in the keychain, or the one named in `CODESIGN_IDENTITY`. With a
certificate macOS remembers the permissions across rebuilds. Without one
the signature is ad hoc and macOS asks again after each build.

The app reads the same `~/.config/lansync/client.json`. If the file is
missing, "Open Config" creates it from the example. A `lansync client`
running in a terminal for the same folders is not needed any more; if both
run, they take turns on each folder.

On first launch macOS asks for three permissions:

- Location, which is how macOS guards the Wi-Fi name. lansync reads the
  name and nothing else. Without it `wifi` rules do not match and the menu
  says so; `vpn`, `subnet` and unconditional rules still work.
- Local Network (macOS 15 and later), which an app needs before it may
  connect to an address in the LAN. Without it connections to a server in
  the LAN fail.
- Notifications, used for conflicts.

The icon shows one of five states:

| Icon | Meaning |
|---|---|
| check mark | every folder is in sync |
| two arrows | a pass is running |
| warning triangle | a pass failed or skipped files; the menu names them |
| crossed-out Wi-Fi | no network rule matches; nothing is contacted |
| octagon with a cross | the sync process is not running; see the log |

The menu lists each folder with the time of its last pass, the conflict
copies (a click shows the file in Finder), and these actions:

- "Sync Now" runs a pass at once. Outside an allowed network it does nothing.
- "Reload Config" restarts the sync process. The config is read once at
  start, so use it after every edit.
- "Open Log" opens `~/Library/Logs/lansync.log`. The file is emptied at
  launch once it exceeds 1 MiB.
- "Launch at Login" needs the app to be in `/Applications`.

If the config is broken the sync process exits, and the app starts it again
after 5 seconds, then 10, up to 60. "Reload Config" starts it immediately.

## Android app

The app needs Android 13 or newer on an arm64 device. Building it needs Go,
a JDK (17 or newer) and an Android SDK in `$ANDROID_HOME` with an NDK and
platform 37.2 (`sdkmanager "platforms;android-37.2"`).

```sh
android/build.sh
adb install -r android/app/build/outputs/apk/release/app-release.apk
```

The script builds the Go core into a library with gomobile, at the version
`go.mod` pins, and then the APK. The APK is signed with the debug key of the
machine that built it (`~/.android/debug.keystore`). An update installs over
the old version only when it was built on the same machine. Otherwise the
app has to be uninstalled first, and its config goes with it.

Open the app and fill in the form: device name, key, server rules and
folders. "Paste key" takes the key from the clipboard. In a `wifi` or `vpn`
rule, "Use current" fills in the Wi-Fi the phone is on or the VPN that is
up. Android gives other apps no name for a VPN, so a `vpn` rule holds its
address with the prefix length of the tunnel interface; with WireGuard that
is usually the phone's own address as a `/32`. A folder path is a
plain path in shared storage, such as `/storage/emulated/0/Sync/keepass`;
"Browse" picks one. "Save" has the core check the config and shows what is
wrong with it. The config is kept in the app's private storage and is left
out of Android backups and device transfer.

Open the database in KeePassDX from that same folder.

The app asks for these permissions; each has a line at the bottom of the
screen that shows its state:

| Permission | Why |
|---|---|
| All files access | The folders are in shared storage. Without it no pass starts. |
| Location, precise and "all the time" | Android gives the Wi-Fi name only with it, and in the background only with "all the time". Location also has to be switched on. Asked for only when the config has a `wifi` rule. |
| Notifications | Conflicts. |
| Unrestricted battery use | Optional. Without it Android allows an app that is rarely opened a few background passes a day. |
| "Pause app activity if unused" switched off | Otherwise Android stops the app and resets its permissions after a few months without opening it. |

A pass runs:

- when the app is opened, and on "Sync now";
- when Wi-Fi or a VPN comes up, if an earlier pass ran while it was down
  (Android reports such an event once, so each pass asks again for the
  networks that are absent at that moment);
- every 15 minutes.

Each pass syncs every folder once and closes its connections. There is no
permanent connection, no file watcher and no ongoing notification. When no
rule matches the network, a pass contacts nothing and reads no folder. When
the network changes during a pass so that the rules no longer select the
same server, the pass stops.

The "Network" line under the status shows what the rules are checked
against: the Wi-Fi name as Android reports it, and the addresses of each
network. It follows the network while the screen is open. It does what
`lansync client -check` does on a desktop.

Limits of the Android app:

- An edit made on the phone reaches the server with the next pass, not at
  once. If you leave the network before that pass and change the same file
  on another device, you get a conflict copy. Opening the app runs a pass
  immediately.
- While the phone lies idle with the screen off (Doze), Android postpones
  background work, even with unrestricted battery use.
- A background pass has 10 minutes. A file that takes longer to transfer
  goes through only with the app open.
- The connection follows Android's default network. If the home Wi-Fi has
  no internet access and mobile data is on, the default network is the
  mobile one: a `wifi` rule matches, but the connection leaves through the
  carrier and fails. A VPN that takes all traffic carries a connection
  made under a `wifi` rule as well.
- The app targets API 36. Android 17 closes the local network to apps that
  target API 37 until they hold `ACCESS_LOCAL_NETWORK`; raising the target
  means asking for that permission.

## KeePassXC settings

In Settings → General → File Management:

- Leave "Use alternative saving method" off. The default save writes a
  temporary file and renames it over the database, which is what lansync
  expects.
- Leave "Automatically reload the database when modified externally" on.
- Turn "Automatically save non-data changes when locking database" off. With
  it on, KeePassXC rewrites the file on lock even when only a group was
  expanded. On a device that has not received the latest version yet, that
  produces a diverging version with no real edit in it.

With these settings an incoming version is picked up by an open, unlocked
KeePassXC without a dialog. If you have unsaved edits at that moment,
KeePassXC offers to merge.

## Conflicts

A conflict happens when two devices change the same file while at least one
of them has no connection to the server. The version already on the server
keeps the name. The other one is kept next to it:

```
passwords.kdbx
passwords.conflict-laptop-20261204-153000.kdbx
```

Nothing is lost and nothing is merged automatically, because lansync never
has the master password. To resolve it, open `passwords.kdbx` in KeePassXC,
choose Database → Merge From Database, pick the conflict copy, then delete
the copy. The copy and its deletion sync like any other file, so this can be
done on any device. KeePassDX has the same function under "Merge from …".

On Linux a conflict also raises a desktop notification when `notify-send` is
installed. The macOS and Android apps post a system notification and list
the copy. It is always written to the log.

## Moving from Syncthing

Syncthing can stay on devices that lansync does not cover yet.

- One device syncs one folder with one tool. The server is the exception: it
  may run both, and a file written by Syncthing there is treated as a local
  edit on the server.
- On every device still running Syncthing for the folder, add `.lansync` to
  `.stignore`.
- When a device moves to lansync, remove the folder from Syncthing on it.

The first lansync pass over a folder that already has files deletes and
overwrites nothing. Files identical to the server's are accepted as they are.
A file that differs becomes a conflict copy.

lansync ignores `.stfolder`, `.stversions`, `.stignore` and `.syncthing.*`.

## What is not synced

`.lansync/`, `.DS_Store`, `~$*`, `.~lock.*`, `*.tmp`, `*.part`, `.*.swp`,
symlinks, empty directories, permissions.

## Limits

- Files are sent whole. An interrupted transfer starts over.
- Two names that differ only by case (`A.txt`, `a.txt`) cannot both exist on
  macOS or Android, so every client skips the second one with a warning,
  Linux clients included.
- Between the last check of a local file and the rename that replaces it
  there is a window of microseconds. A save landing exactly there, from
  KeePassXC or anything else, ends up in `.lansync/versions/` instead of
  under the file's name.
- Symlinks inside a folder are not followed. Replacing a synced directory
  with a symlink to it reads as "its files were deleted", and that deletion
  is synced. The folder path itself may be a symlink.
- A directory that still has files blocks a file of the same name arriving
  from the other side, and the reverse. The path is reported and skipped;
  the rest of the folder syncs.
- Deleting the conflict copy is manual.

## Tests

```sh
go test -race ./...
```

The menu bar app has its own tests:

```sh
swift test --package-path macos
```

The Android app's model has JVM tests. They need the core library, so run
`android/build.sh` once first:

```sh
cd android && ./gradlew testDebugUnitTest
```

The Linux file watcher, network events and the tray icon cannot run on macOS.
The tray test needs `dbus-daemon` and is skipped without it. To test them,
build the test binaries and run them on a Linux machine:

```sh
GOOS=linux GOARCH=amd64 go test -c -o watch.test ./internal/watch
GOOS=linux GOARCH=amd64 go test -c -o netcond.test ./internal/netcond
GOOS=linux GOARCH=amd64 go test -c -o tray.test ./internal/tray
```
