# lansync macOS menu bar app Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `lansync.app` для строки меню macOS, которое держит клиент запущенным, показывает состояние и конфликты и сообщает ядру имя Wi-Fi.

**Architecture:** Go-ядро получает режим `-ui`: строки JSON в stdin (имя Wi-Fi, «синхронизировать сейчас») и в stdout (сеть, состояние папок, конфликты). Оболочка на SwiftUI запускает ядро дочерним процессом из своего бандла, читает его события в чистую модель состояния и рисует по ней меню. Формат строк закреплён одним файлом-образцом, который читают тесты обеих сторон.

**Tech Stack:** Go 1.27 (без новых зависимостей). Swift 6, SwiftPM, SwiftUI `MenuBarExtra`, AppKit, CoreWLAN, CoreLocation, ServiceManagement, UserNotifications, Swift Testing. Проверено на этой машине: Xcode 27.2, Swift 6.4.2, пакет с этими фреймворками собирается, `swift test` с `@testable import` исполняемой цели работает.

**Spec:** `docs/superpowers/specs/2026-12-04-lansync-macos-design.md` (этап), `docs/superpowers/specs/2026-12-04-lansync-design.md` (общий дизайн).

## Global Constraints

- Go: новых зависимостей нет. Swift: сторонних пакетов нет.
- Пакет SwiftPM в `macos/`, `swift-tools-version:6.0`, `platforms: [.macOS(.v14)]`, исполняемая цель `LansyncMenu`, тестовая `LansyncMenuTests`. Проекта Xcode нет.
- Бандл `lansync.app`, идентификатор `com.github.kanocz.lansync`, `LSUIElement`, без песочницы и без hardened runtime.
- В режиме `-ui` ядро пишет в stdout только строки протокола, лог идёт в stderr.
- До первой строки `ssid` ядро не открывает ни одного соединения. Закрытие stdin завершает ядро.
- Если ни одно правило сети не подошло, клиент не открывает ни одного соединения, в том числе по «Sync Now».
- Строки протокола: ровно те, что в таблицах спеки и в `cmd/lansync/testdata/ui-events.jsonl`.
- Пауза перезапуска ядра: 5, 10, 20, 40, 60, 60 секунд; сброс после `hello`.
- Конфиг `~/.config/lansync/client.json`, лог `~/Library/Logs/lansync.log` (обрезается при запуске, если больше 1 МиБ).
- Тексты меню, комментарии, README и сообщения коммитов на английском, по правилам скила no-ai-slop.
- Работа в ветке `macos-menubar`, коммит после каждой задачи. В `main` ничего не коммитится.
- Перед каждым коммитом: `go vet ./... && GOOS=linux go vet ./... && go test -race ./...`; начиная с задачи 4 ещё `swift build --package-path macos && swift test --package-path macos`.

## Review Focus

1. **Оболочка убита (`kill -9`) или упала.** Ожидание: ядро завершается само, а не продолжает синхронизацию со старым именем Wi-Fi. Тест `TestUIStopsOnEOF` в задаче 3, ручная проверка в задаче 7.
2. **Геолокация не разрешена или ещё не решена.** Ожидание: ядру уходит `""`, правило `wifi` не срабатывает, соединений нет, в меню строка с объяснением. Тест `TestUIRead` (пустое имя) в задаче 3, ручная проверка в задаче 7.
3. **Ядро не запускается или сразу выходит (нет конфига, сломан ключ).** Ожидание: перезапуск с растущей паузой, в меню «Sync process stopped», «Reload Config» запускает сразу. Тесты `backoffSequence` и `reportsExit` в задаче 5.
4. **Мусор или половина строки в канале в любую сторону.** Ожидание: строка пропускается, следующие читаются; символ UTF-8, разрезанный между двумя чтениями, собирается правильно. Тесты `TestUIRead` (задача 3), `rejectsGarbage` (задача 4), `lineBufferSplitsAnywhere` (задача 5).
5. **«Sync Now» вне разрешённой сети.** Ожидание: ни одного соединения. Тест `TestSyncNowWithoutNetwork` в задаче 2.

---

## Раскладка файлов

| Путь | Ответственность |
|---|---|
| `internal/client/sync.go`, `run.go`, `decide.go` | Новые события, список конфликтных копий, `SyncNow` |
| `cmd/lansync/ui.go` | Режим `-ui`: чтение stdin, запись событий, подмена имени Wi-Fi в снимке сети |
| `cmd/lansync/testdata/ui-events.jsonl` | Образец всех строк ядро → оболочка; читается тестами Go и Swift |
| `macos/Package.swift` | Пакет SwiftPM |
| `macos/Sources/LansyncMenu/Protocol.swift` | Разбор событий ядра, строки для stdin |
| `macos/Sources/LansyncMenu/Status.swift` | Чистая модель состояния и сводка для иконки |
| `macos/Sources/LansyncMenu/Core.swift` | Дочерний процесс, разбиение на строки, пауза перезапуска, лог |
| `macos/Sources/LansyncMenu/Wifi.swift` | Имя Wi-Fi, слежение за сменой, геолокация |
| `macos/Sources/LansyncMenu/App.swift` | `MenuBarExtra`, связка частей, уведомления, автозапуск, конфиг |
| `macos/Info.plist`, `macos/build.sh` | Бандл и подпись |

---

### Task 1: События состояния в клиенте

**Files:**
- Modify: `internal/client/sync.go`, `internal/client/run.go`, `internal/client/decide.go`
- Test: `internal/client/decide_test.go`, `internal/client/run_test.go`, `internal/client/e2e_test.go`

**Interfaces:**
- Consumes: существующие `Event`, `Client.notify`, `pass.run`, `keepSynced`, `Run`.
- Produces:
  ```go
  type Event struct {
      Kind      string   // "network", "syncing", "synced", "error", "conflict"
      Folder    string
      Path      string   // conflict: the copy that was kept; error: the file, "" for the whole folder
      Err       error
      Server    string   // network: the address in use, "" when no rule matches
      Conflicts []string // synced: conflict copies present in the folder, sorted
  }
  func IsConflictName(rel string) bool
  func (c *Client) syncFolder(ctx context.Context, addr string, f config.Folder) (seq uint64, conflicts []string, err error)
  ```
  `SyncFolder` сохраняет сигнатуру и вызывает `syncFolder`.

- [ ] **Step 1: Тесты (падают)**

  `TestIsConflictName` в `decide_test.go`, таблица:

  | Имя | Ожидание |
  |---|---|
  | `ConflictName("db/passwords.kdbx", "mac", t)` | true |
  | `ConflictName(".profile", "my-laptop_2", t)` | true |
  | `ConflictName("notes", "mac", t)` | true |
  | `"passwords.kdbx"` | false |
  | `"notes.conflict.txt"` | false |
  | `"a.conflict-mac-2026.txt"` | false |

  `TestSyncedListsConflicts` в `e2e_test.go`: два клиента расходятся, как в `TestConflict`; у проигравшего `p.c.syncFolder` возвращает `conflicts` из одного имени, равного `Path` события `conflict`. Повторный вызов без изменений возвращает тот же список.

  `TestRunReportsState` в `run_test.go`: `startRun` в сети `home`; события по порядку `network{Server: addr}`, `syncing{docs}`, `synced{docs}` с пустым `Conflicts`. После `r.network(netcond.Snapshot{})` приходит `network{Server: ""}`.

- [ ] **Step 2: Запуск**

  Run: `go test ./internal/client -run 'IsConflictName|SyncedListsConflicts|RunReportsState'`
  Expected: FAIL, не компилируется (`IsConflictName`, `syncFolder`, `Server` не определены).

- [ ] **Step 3: Реализация**

  - `IsConflictName`: регулярное выражение по хвосту имени, обратное к `ConflictName`: `.conflict-` + имя устройства (`[A-Za-z0-9_-]+`) + `-ГГГГММДД-ЧЧММСС` + необязательное расширение.
  - `pass` запоминает имена из своего сканирования, прошедшие `IsConflictName`, отсортированные. `syncFolder` возвращает список последнего раунда. Раунд с конфликтом уже ставит `again`, поэтому новая копия попадает в следующее сканирование.
  - `Run` шлёт `network` после каждого выбора адреса. `keepSynced` шлёт `syncing` перед проходом и `synced` после удачного.

- [ ] **Step 4: Запуск**

  Run: `go vet ./... && GOOS=linux go vet ./... && go test -race ./...`
  Expected: всё `ok`.

- [ ] **Step 5: Commit** `Report network and folder state as client events`

---

### Task 2: Проход по требованию

**Files:**
- Modify: `internal/client/sync.go` (поля `Client`), `internal/client/run.go`
- Test: `internal/client/run_test.go`

**Interfaces:**
- Consumes: `keepSynced`, `sleep`.
- Produces: `func (c *Client) SyncNow()`: будит все папки, которые сейчас ждут (событие, long-poll или пауза после ошибки). Вне разрешённой сети не делает ничего.

- [ ] **Step 1: Тесты (падают)**

  - `TestSyncNow`: клиент в покое, журнал запросов очищен; после `SyncNow()` появляется `GET /v1/index`.
  - `TestSyncNowDuringBackoff`: сервер без маркера (`newWorld(t, false)`), `retryMin = time.Hour` на время теста. После первого неудачного прохода ровно один запрос индекса; после `SyncNow()` второй.
    `startRun` сам вызывает `fastTimings`, а `Run` читает `retryMin` из своей горутины, поэтому значение надо выставить до запуска `Run` (параметр `startRun` или отдельная функция запуска), иначе детектор гонок сработает.
  - `TestSyncNowWithoutNetwork`: снимок сети без `Home`; `SyncNow()`; через 200 мс журнал запросов сервера пуст.

- [ ] **Step 2: Запуск**

  Run: `go test ./internal/client -run SyncNow`
  Expected: FAIL, `SyncNow` не определён.

- [ ] **Step 3: Реализация**

  Широковещательный канал под мьютексом: `SyncNow` закрывает текущий и ставит новый, как `wake` на сервере. `keepSynced` берёт канал до прохода и ждёт его в обоих ожиданиях: основном и паузе после ошибки.

- [ ] **Step 4: Запуск**

  Run: `go vet ./... && GOOS=linux go vet ./... && go test -race ./...`
  Expected: всё `ok`.

- [ ] **Step 5: Commit** `Add Client.SyncNow`

---

### Task 3: Режим `-ui`

**Files:**
- Create: `cmd/lansync/ui.go`, `cmd/lansync/ui_test.go`, `cmd/lansync/testdata/ui-events.jsonl`
- Modify: `cmd/lansync/main.go` (флаг, строка `usage`), `internal/netcond/ssid_darwin.go` (комментарий)

**Interfaces:**
- Consumes: `client.Event`, `client.New`, `(*Client).Run`, `(*Client).SyncNow`, `client.RunDeps`, `netcond.Probe`, `netcond.Events`, `watch.Watch`.
- Produces:
  ```go
  type uiLink struct{ /* mutex, writer, current ssid, net chan struct{} (cap 1) */ }
  func newUILink(out io.Writer) *uiLink
  func (u *uiLink) hello(folders []config.Folder)
  func (u *uiLink) emit(e client.Event)
  func (u *uiLink) probe() netcond.Snapshot // netcond.Probe() with the SSID the shell sent
  // read handles stdin until EOF. onSSID runs after every ssid line.
  func (u *uiLink) read(in io.Reader, log *slog.Logger, onSSID func(), syncNow func())
  func runUI(ctx context.Context, cfg *config.Config, log *slog.Logger, in io.Reader, out io.Writer) error
  ```
  Флаг: `lansync client -c <config> -ui`. Вместе с `-once` или `-check` даёт ошибку `-ui cannot be combined with -once or -check`.

  Файл-образец, строка в строку (порядок полей: `event`, `folder`, `path`, `error`, `server`, `conflicts`, `folders`; пустые поля опускаются; HTML не экранируется):

  ```
  {"event":"hello","folders":[{"name":"keepass","path":"/Users/me/Sync/keepass"},{"name":"docs","path":"/Users/me/Мои документы"}]}
  {"event":"network","server":"192.168.1.10:7443"}
  {"event":"network"}
  {"event":"syncing","folder":"keepass"}
  {"event":"synced","folder":"keepass"}
  {"event":"synced","folder":"keepass","conflicts":["db/passwords.conflict-mac-20261204-153000.kdbx"]}
  {"event":"error","folder":"keepass","error":"folder \"keepass\": connection refused"}
  {"event":"error","folder":"docs","path":"отчёт 1.txt","error":"this name cannot be synced"}
  {"event":"conflict","folder":"keepass","path":"db/passwords.conflict-mac-20261204-153000.kdbx"}
  ```

- [ ] **Step 1: Тесты (падают)**

  - `TestUIEventLines`: `hello` и восемь `emit` с соответствующими `client.Event` дают в буфере ровно содержимое файла-образца, байт в байт.
  - `TestUIRead`: вход `{"ssid":"Home"}`, `not json`, `{"sync":true}`, `{"ssid":""}`, по строке. `onSSID` вызван дважды, при первом вызове `probe().SSID == "Home"`, в конце `""`; `syncNow` вызван один раз; в канале `net` есть сигнал; `read` возвращается на EOF.
  - `TestUIWaitsForSSID`: конфиг с безусловным правилом на локальный TCP-слушатель, stdin из `io.Pipe`. 300 мс без строки `ssid`: `Accept` не сработал. После `{"ssid":""}`: `Accept` срабатывает в пределах 2 с. В выводе первой строкой `hello`.
  - `TestUIStopsOnEOF`: конфиг с единственным правилом `wifi: "Nowhere"`; после строки `ssid` писатель закрывается; `runUI` возвращается в пределах 2 с, слушатель не получил соединений.

- [ ] **Step 2: Запуск**

  Run: `go test ./cmd/lansync`
  Expected: FAIL, не компилируется.

- [ ] **Step 3: Реализация**

  - `read`: `bufio.Scanner` по строкам и `json.Unmarshal` каждой; неразобранная строка идёт в лог и пропускается.
  - `runUI`: проверенный конфиг → `hello` → клиент с `emit` вместо `notify` → горутина `read`, которая на EOF отменяет контекст → ожидание первого `ssid` → `Run` с `probe` и каналом, сливающим `netcond.Events` и `net`.
  - Комментарий в `ssid_darwin.go`: имя приходит от оболочки в режиме `-ui`; в остальных режимах на macOS оно пустое.

- [ ] **Step 4: Запуск**

  Run: `go vet ./... && GOOS=linux go vet ./... && go test -race ./...`
  Expected: всё `ok`.

- [ ] **Step 5: Проверка руками**

  Run: `go build -o "$SCRATCH/lansync" ./cmd/lansync && printf '{"ssid":""}\n' | "$SCRATCH/lansync" client -c "$SCRATCH/wifi-only.json" -ui; echo "exit=$?"`, где `$SCRATCH` это scratchpad сессии, а `wifi-only.json` конфиг с одним правилом `wifi` и существующей папкой.
  Expected: две строки, `hello` с папками конфига и `{"event":"network"}`, затем `exit=0`.

- [ ] **Step 6: Commit** `Add the -ui mode for the menu bar app`

---

### Task 4: Пакет Swift, протокол и модель состояния

**Files:**
- Create: `macos/Package.swift`, `macos/Sources/LansyncMenu/Protocol.swift`, `macos/Sources/LansyncMenu/Status.swift`, `macos/Sources/LansyncMenu/App.swift` (заглушка с `@main` и пунктом Quit)
- Test: `macos/Tests/LansyncMenuTests/ProtocolTests.swift`, `macos/Tests/LansyncMenuTests/StatusTests.swift`
- Modify: `.gitignore` (`/macos/.build/`, `/macos/build/`)

**Interfaces:**
- Consumes: `cmd/lansync/testdata/ui-events.jsonl` (путь от `#filePath`).
- Produces:
  ```swift
  struct FolderInfo: Decodable, Equatable { var name: String; var path: String }
  struct CoreEvent: Decodable, Equatable {
      var event: String
      var folder: String?; var path: String?; var error: String?
      var server: String?; var conflicts: [String]?; var folders: [FolderInfo]?
  }
  func decodeEvent(_ line: String) -> CoreEvent?   // nil unless a JSON object with "event"
  func ssidLine(_ ssid: String) -> String          // {"ssid":"…"} + "\n"
  let syncLine: String                             // {"sync":true} + "\n"

  enum FolderState: Equatable { case idle, syncing, ok, failed(String) }
  struct FolderStatus: Equatable {
      var name: String; var path: String
      var state: FolderState; var lastSync: Date?
      var conflicts: [String]; var skipped: [String: String] // path → reason
  }
  enum Summary: Equatable { case stopped, offline, error, syncing, ok }
  struct Status: Equatable {
      var coreRunning: Bool; var server: String?; var folders: [FolderStatus]
      mutating func apply(_ e: CoreEvent, now: Date)
      mutating func coreStopped()
      var summary: Summary
  }
  ```

  Правила `apply`:

  | Событие | Действие |
  |---|---|
  | `hello` | `coreRunning = true`, `server = nil`, папки заменяются списком из события в состоянии `idle` |
  | `network` | `server` из события (нет поля или `""` → `nil`); папки в `syncing` и `failed` → `idle` |
  | `syncing` | папка → `syncing`, `skipped` очищается |
  | `synced` | папка → `ok`, `lastSync = now`, `conflicts` заменяется списком события (нет поля → пусто) |
  | `error` с `path` | `skipped[path] = error` |
  | `error` без `path` | папка → `failed(error)` |
  | `conflict` | путь добавляется в `conflicts`, если его там нет |
  | неизвестная папка или событие | ничего |

  `summary` по первому совпавшему: `!coreRunning` → `stopped`; `server == nil` → `offline`; есть папка `failed` или с непустым `skipped` → `error`; есть `syncing` → `syncing`; иначе `ok`.

- [ ] **Step 1: Тесты (падают)**

  `ProtocolTests`:
  - `decodesFixture`: каждая строка образца разбирается; у первой две папки и путь второй `/Users/me/Мои документы`; у третьей `server == nil`; у шестой один элемент в `conflicts`; у восьмой `path == "отчёт 1.txt"`.
  - `rejectsGarbage`: `""`, `"not json"`, `"{}"`, `"[1]"` дают `nil`.
  - `ssidLineEscapes`: строка для `Cafe "Free"` разбирается `JSONSerialization` обратно в то же имя и кончается на `\n`.

  `StatusTests`, по одному тесту на строку таблицы `apply` плюс:
  - `summaryOrder`: `hello` → `offline`; `network` с адресом → `ok`; `syncing` → `syncing`; `synced` → `ok` и `lastSync == now`; `error` с `path`, затем `synced` → `error`; следующий `syncing` снимает её; `coreStopped()` → `stopped`.
  - `networkLossClearsProgress`: папка в `syncing`, `network` без адреса → папка `idle`, сводка `offline`.

- [ ] **Step 2: Запуск**

  Run: `swift test --package-path macos`
  Expected: FAIL, не компилируется.

- [ ] **Step 3: Реализация** по интерфейсам и таблице выше.

- [ ] **Step 4: Запуск**

  Run: `swift build --package-path macos && swift test --package-path macos && go test -race ./...`
  Expected: сборка без ошибок и предупреждений, все тесты прошли.

- [ ] **Step 5: Commit** `Add the Swift package with protocol and status model`

---

### Task 5: Дочерний процесс

**Files:**
- Create: `macos/Sources/LansyncMenu/Core.swift`
- Test: `macos/Tests/LansyncMenuTests/CoreTests.swift`

**Interfaces:**
- Consumes: ничего из предыдущих задач.
- Produces:
  ```swift
  struct LineBuffer { mutating func feed(_ data: Data) -> [String] } // complete lines, without "\n"
  struct Backoff { mutating func next() -> TimeInterval; mutating func reset() } // 5, 10, 20, 40, 60, 60, …
  func prepareLog(_ url: URL, limit: Int) throws -> FileHandle // creates the file, truncates it when over limit, opens for append

  @MainActor final class Core {
      init(executable: URL, arguments: [String], log: FileHandle,
           onLine: @escaping @MainActor (String) -> Void,
           onExit: @escaping @MainActor (Int32) -> Void)
      var isRunning: Bool { get }
      func start() throws          // stdout → onLine, stderr → log
      func send(_ line: String)    // ignored when not running
      func stop()                  // closes stdin; terminates the process if it is still alive after 2 s
  }
  ```

- [ ] **Step 1: Тесты (падают)**

  - `lineBufferSplitsAnywhere`: `feed("ab")` → `[]`; `feed("c\nde\n")` → `["abc", "de"]`; байты `"я\n"`, поданные по одному, дают `["я"]`.
  - `backoffSequence`: шесть вызовов `next()` дают 5, 10, 20, 40, 60, 60; после `reset()` снова 5.
  - `prepareLogTruncates`: файл из 20 байт при `limit: 10` становится пустым; файл из 5 байт сохраняет содержимое, запись дописывается в конец.
  - `echoesLines`: `Core` на `/bin/cat`; после `send("a\nb\n")` в `onLine` приходят `a` и `b` в пределах 2 с.
  - `reportsExit`: `Core` на `/usr/bin/false`; `onExit(1)` в пределах 2 с, `isRunning == false`.
  - `stopClosesStdin`: `Core` на `/bin/cat`; после `stop()` приходит `onExit(0)` в пределах 2 с.
  - `sendAfterExitIsIgnored`: `send` после выхода процесса не роняет тест (запись в закрытый канал не должна дать SIGPIPE).

- [ ] **Step 2: Запуск**

  Run: `swift test --package-path macos --filter CoreTests`
  Expected: FAIL, не компилируется.

- [ ] **Step 3: Реализация**

  `Process` с тремя каналами. Чтение stdout через `readabilityHandler`, строки через `LineBuffer`, доставка на главный актор. Запись в stdin через `FileHandle.write(contentsOf:)` с перехватом ошибки.

- [ ] **Step 4: Запуск**

  Run: `swift build --package-path macos && swift test --package-path macos`
  Expected: все тесты прошли, предупреждений о конкурентности нет.

- [ ] **Step 5: Commit** `Add the child process supervisor`

---

### Task 6: Имя Wi-Fi и меню

**Files:**
- Create: `macos/Sources/LansyncMenu/Wifi.swift`
- Modify: `macos/Sources/LansyncMenu/App.swift`
- Test: `macos/Tests/LansyncMenuTests/MenuTests.swift`

**Interfaces:**
- Consumes: `Status`, `Summary`, `FolderStatus`, `decodeEvent`, `ssidLine`, `syncLine`, `Core`, `Backoff`, `prepareLog`.
- Produces:
  ```swift
  @MainActor final class Wifi: NSObject, CWEventDelegate, CLLocationManagerDelegate {
      var onChange: (String) -> Void = { _ in } // current name, "" when unknown
      var denied: Bool { get }                  // location refused or restricted
      func start()                              // asks for location, starts monitoring, reports the name once
      func current() -> String
  }
  func headline(_ s: Status) -> String
  func symbol(_ s: Summary) -> String           // SF Symbol name
  func timeText(_ d: Date?) -> String           // "HH:mm:ss" local, "never" for nil

  @MainActor final class AppModel: ObservableObject {
      @Published private(set) var status: Status
      @Published private(set) var locationDenied: Bool
      @Published var launchAtLogin: Bool        // SMAppService.mainApp
      func start()
      func syncNow(); func openConfig(); func reloadConfig(); func openLog()
      func show(folder: FolderStatus, conflict: String) // reveals the copy in Finder
      func quit()
  }
  ```

  Тексты `headline`:

  | Сводка | Текст |
  |---|---|
  | `stopped` | `Sync process stopped` |
  | `offline` | `No matching network` |
  | `error` | `Error · <server>` |
  | `syncing` | `Syncing… · <server>` |
  | `ok` | `Synced · <server>` |

  Меню сверху вниз: `headline`; при `locationDenied` строка `Wi-Fi name unavailable: allow Location` с кнопкой, открывающей `x-apple.systempreferences:com.apple.preference.security?Privacy_LocationServices`; по строке на папку (`имя`, `timeText`, для `failed` и `skipped` текст причины); раздел `Conflicts (N)` с кнопкой на каждую копию; `Sync Now`; `Open Config`; `Reload Config`; `Open Log`; переключатель `Launch at Login`; `Quit`.

  Поведение `AppModel`:
  - `start`: лог через `prepareLog` (1 МиБ), запрос разрешения на уведомления, `Wifi.start`, запуск ядра `Bundle.main.url(forAuxiliaryExecutable: "lansync")` с аргументами `client -c <конфиг> -ui`, сразу после запуска `ssidLine(wifi.current())`.
  - Строка ядра → `decodeEvent` → `status.apply`; `hello` сбрасывает `Backoff`; `conflict` даёт уведомление `lansync: conflict` с телом `<folder>/<path>`.
  - Выход ядра → `status.coreStopped()`, перезапуск через `Backoff.next()`. `reloadConfig` и `syncNow` при остановленном ядре запускают его сразу.
  - Смена имени Wi-Fi или статуса геолокации → `ssidLine` в ядро.
  - `openConfig`: если файла нет, каталог с правами 700 и копия `client.json` из ресурсов бандла с правами 600.
  - `quit`: `core.stop()`, затем `NSApp.terminate`.

- [ ] **Step 1: Тесты (падают)**

  `MenuTests`: `headline` для пяти сводок по таблице; `symbol` даёт пять разных непустых имён; `timeText(nil) == "never"`.

- [ ] **Step 2: Запуск**

  Run: `swift test --package-path macos --filter MenuTests`
  Expected: FAIL, не компилируется.

- [ ] **Step 3: Реализация.** Перед кодом свериться с заголовками SDK этой машины для `CWWiFiClient`, `CLLocationManager` и `SMAppService`: поведение на macOS 27 могло измениться относительно известного.

- [ ] **Step 4: Запуск**

  Run: `swift build --package-path macos && swift test --package-path macos`
  Expected: все тесты прошли, предупреждений нет.

  Остальное в этой задаче (CoreWLAN, меню, уведомления, автозапуск) юнит-тестами не покрывается и проверяется в задаче 7 на собранном бандле.

- [ ] **Step 5: Commit** `Add the menu, Wi-Fi name and app wiring`

---

### Task 7: Бандл, README, проверка

**Files:**
- Create: `macos/Info.plist`, `macos/build.sh`
- Modify: `README.md`

**Interfaces:**
- Consumes: всё предыдущее; `dist/examples/client.json`.
- Produces: `macos/build/lansync.app`:
  ```
  Contents/Info.plist
  Contents/MacOS/LansyncMenu      Swift, CFBundleExecutable
  Contents/MacOS/lansync          Go core
  Contents/Resources/client.json  example config
  ```
  `Info.plist`: `CFBundleIdentifier com.github.kanocz.lansync`, `CFBundleName lansync`, `CFBundlePackageType APPL`, `CFBundleShortVersionString 0.1`, `LSUIElement true`, `LSMinimumSystemVersion 14.0`, `NSLocationUsageDescription` и `NSLocationWhenInUseUsageDescription` с текстом `lansync reads the Wi-Fi network name to decide whether it may contact your server. It does not use your location.`

  `build.sh`: `swift build -c release`, `go build` ядра, сборка каталога, подпись сначала ядра, затем бандла. Идентичность: переменная `CODESIGN_IDENTITY`, иначе первая `Apple Development` из `security find-identity -v -p codesigning`, иначе `-` (ad-hoc). Без `--options runtime`.

- [ ] **Step 1: Сборка**

  Run: `macos/build.sh && codesign --verify --deep --strict macos/build/lansync.app && plutil -lint macos/build/lansync.app/Contents/Info.plist`
  Expected: `OK` от `plutil`, `codesign` молчит, код возврата 0.

- [ ] **Step 2: Ядро из бандла**

  Run: `printf '{"ssid":""}\n' | macos/build/lansync.app/Contents/MacOS/lansync client -c <конфиг с одним правилом wifi> -ui; echo "exit=$?"`
  Expected: `hello`, `{"event":"network"}`, `exit=0`.

- [ ] **Step 3: Ядро не переживает оболочку**

  Запустить бандл (`open macos/build/lansync.app`) с рабочим конфигом, дождаться процесса `lansync`, выполнить `kill -9` процесса `LansyncMenu`.
  Expected: через 2 с `pgrep -x lansync` ничего не находит.

- [ ] **Step 4: README**

  Раздел про Mac: сборка (`macos/build.sh`, копирование в `/Applications`), первый запуск и два запроса (геолокация, уведомления), пункты меню, расположение лога, «Reload Config» после правки конфига. Убрать фразы «until the menu bar app exists» и «`wifi` on macOS does not match yet»; в строке Status оставить непостроенным только Android. Уточнить: из терминала на Mac имя Wi-Fi по-прежнему недоступно.

- [ ] **Step 5: Запуск всего**

  Run: `go vet ./... && GOOS=linux go vet ./... && go test -race ./... && swift test --package-path macos`
  Expected: всё зелёное.

- [ ] **Step 6: Commit** `Add the app bundle build and macOS docs`

- [ ] **Step 7: Ручные проверки владельца** (не блокируют коммит, результат идёт в отчёт)

  1. Первый запуск спрашивает геолокацию и уведомления; после согласия правило `wifi` срабатывает, в заголовке адрес сервера.
  2. Wi-Fi выключен: в пределах 2 с «No matching network», в логе нет попыток соединения.
  3. Правка файла на другом устройстве: время папки в меню обновляется.
  4. Конфликт: уведомление, пункт в «Conflicts», клик открывает Finder на копии; после удаления копии пункт исчезает.
  5. Сломанный ключ в конфиге: «Sync process stopped»; после исправления и «Reload Config» синхронизация идёт.
  6. «Launch at Login» включён, приложение в `/Applications`: после выхода и входа в систему иконка на месте.
  7. Пересборка и повторный запуск: геолокацию заново не спрашивает.
