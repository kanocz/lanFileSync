# lanFileSync

`lansync` keeps folders identical on several machines inside a LAN or VPN.
It was written to keep one KeePassXC database current on five or six devices.

One Linux machine runs the server and is always on. Every other device is a
client that talks only to that server, and only while it is on a network you
have named in its config. Nothing is discovered, relayed or exposed publicly.

Status: the server and the client run on Linux and macOS from the terminal or
under systemd. The macOS menu bar app and the Android app are not built yet.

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

On macOS, until the menu bar app exists, run `lansync client -c <config>` in a
terminal or from a LaunchAgent.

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
installed. `wifi` on macOS does not match yet: macOS gives the network name
only to an app bundle with the Location permission, which the menu bar app
will provide. Use `vpn`, `subnet` or the unconditional rule on a Mac until
then.

To see what the client sees:

```sh
lansync client -c ~/.config/lansync/client.json -check
```

It prints the Wi-Fi name, the interfaces with their addresses, and the server
the rules select.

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
installed. It is always written to the log.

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

The Linux file watcher and network events cannot run on macOS. To test them,
build the test binaries and run them on a Linux machine:

```sh
GOOS=linux GOARCH=amd64 go test -c -o watch.test ./internal/watch
GOOS=linux GOARCH=amd64 go test -c -o netcond.test ./internal/netcond
```
