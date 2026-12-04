# lanFileSync

`lansync` keeps folders identical on several machines inside a LAN or VPN.
It was written to keep one KeePassXC database current on five or six devices.

One Linux machine runs the server and is always on. Every other device is a
client that talks only to that server, and only while it is on a network you
have named in its config. Nothing is discovered, relayed or exposed publicly.

Status: the server and the client run on Linux and macOS from the terminal or
under systemd, and macOS has a menu bar app. The Android app is not built yet.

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

On macOS use the menu bar app, described below.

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

`wifi` on Linux reads the name with `iw dev`, so the `iw` package must be
installed. macOS gives the network name only to an app bundle with the
Location permission. The menu bar app has it; `lansync client` started from
a terminal on a Mac does not, and `wifi` rules never match there.

To see what the client sees:

```sh
lansync client -c ~/.config/lansync/client.json -check
```

It prints the Wi-Fi name, the interfaces with their addresses, and the server
the rules select. On a Mac the name is always empty in this output.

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
missing, "Open Config" creates it from the example. Stop a
`lansync client` running in a terminal for the same folders before starting
the app: two clients on one folder share one state file.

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
installed. The macOS app posts a system notification and lists the copy in
its menu. It is always written to the log.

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

The Linux file watcher and network events cannot run on macOS. To test them,
build the test binaries and run them on a Linux machine:

```sh
GOOS=linux GOARCH=amd64 go test -c -o watch.test ./internal/watch
GOOS=linux GOARCH=amd64 go test -c -o netcond.test ./internal/netcond
```
