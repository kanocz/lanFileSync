# lansync для Android: план реализации

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** APK, который синхронизирует папки телефона с сервером lansync по тем же правилам сети, что десктопные клиенты.

**Architecture:** Go-ядро собирается `gomobile bind` в AAR и работает в процессе приложения. Новый пакет `mobile` даёт четыре функции: `Check`, `Pick`, `Sync`, `Cancel`. Kotlin собирает состояние сети, вызывает `Sync` с экрана и из WorkManager, сводит события ядра в состояние экрана.

**Tech Stack:** Go 1.27, `golang.org/x/mobile` (gomobile, gobind), Kotlin, Jetpack Compose с Material 3, WorkManager, Gradle с Android Gradle Plugin.

**Spec:** `docs/superpowers/specs/2026-12-04-lansync-android-design.md`. Основной дизайн: `docs/superpowers/specs/2026-12-04-lansync-design.md`.

## Global Constraints

- Ветка `android`. В `main` ничего не вливается и не пушится без слова владельца.
- Каталог `test/` не читать и не трогать: в нём конфиг с настоящим ключом.
- Ни одного соединения, когда `Pick` вернул `""`. Проход не запускается без `Environment.isExternalStorageManager()`.
- Идентификатор приложения `com.github.kanocz.lansync`. `minSdk` 33, `targetSdk` и `compileSdk` 36. Только `arm64-v8a`.
- Библиотеки Kotlin: Compose (через BOM), Material 3, `activity-compose`, WorkManager. Для тестов JUnit 4 и `org.json:json`. Других нет.
- Версии на 2026-12-04: Gradle 9.9.3, AGP 9.5.3, Kotlin 2.5.0, Compose BOM 2026.12.00, WorkManager 2.12.0, `activity-compose` 1.13.0. Это новее знаний модели: перед первой сборкой свериться с документацией (context7 или developer.android.com), какая версия Gradle нужна этому AGP и как в нём подключается Kotlin и компилятор Compose. Если сочетание не собирается, взять ближайшее рабочее и записать решение в журнал.
- Android SDK лежит в `/opt/android` (`ANDROID_HOME`), JDK 21. Программы `gradle` в системе нет: обёртку создать из кэша `~/.gradle/wrapper/dists/gradle-8.14-all/*/gradle-8.14/bin/gradle`.
- Язык интерфейса, комментариев и сообщений коммитов английский. Весь текст по правилам `no-ai-slop`: без длинных тире, без усилителей, факты вместо оценок.
- Ponytail: минимальный код. Никаких ViewModel, DI, модулей и абстракций с одной реализацией. Осознанное упрощение с известным потолком помечается комментарием `ponytail:`.
- Формат событий ядра один на Mac и Android. Файл-образец `cmd/lansync/testdata/ui-events.jsonl` остаётся на месте, его читают тесты Go, Swift и Kotlin.

## Review Focus

1. Сеть сменилась во время прохода (Wi-Fi пропал, остались мобильные данные). Ожидается: проход прерван, новых соединений на адрес сервера нет. Тест: `SyncerRulesTest.cancelsWhenAddressChanges` (задача 4) и шаг эмулятора 7.6.
2. Доступ ко всем файлам отозван. Ожидается: `Sync` не вызван, на сервере ничего не удалено. Тест: шаг эмулятора 7.5.
3. Процесс убит посреди прохода. Ожидается: после запуска экран не показывает вечное «Syncing». Тест: `StatusTest.loadedStatusIsNeverSyncing` (задача 4).
4. Два повода одновременно (кнопка и фоновая задача). Ожидается: второй вызов тихо возвращается, состояние не становится ошибкой. Тесты: `TestSyncBusy` (задача 2), `SyncerRulesTest.busyIsNotAnError` (задача 4).
5. Android отдаёт имя Wi-Fi в кавычках или как `<unknown ssid>`; в имени могут быть кавычки и не-ASCII. Ожидается: в ядро уходит чистое имя или `""`, JSON остаётся корректным. Тест: `NetworkFactsTest` (задача 4).

---

### Task 1: Общий формат событий и проход по всем папкам в ядре

**Files:**
- Create: `internal/client/wire.go`, `internal/client/wire_test.go`
- Modify: `internal/client/sync.go` (добавить `SyncAll`), `internal/client/e2e_test.go` (тест), `cmd/lansync/ui.go`, `cmd/lansync/ui_test.go`, `cmd/lansync/main.go` (убрать `syncOnce`), `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type client.WireEvent struct` с теми же полями и тегами JSON, что нынешний `uiEvent` в `cmd/lansync/ui.go`.
  - `func (e client.Event) Wire() client.WireEvent`
  - `func (e client.WireEvent) Line() []byte`: одна строка JSON с `\n` на конце, без экранирования HTML.
  - `func (c *client.Client) SyncAll(ctx context.Context, addr string) error`
  - `func config.Parse(data []byte) (*config.Config, error)`: то, что делает `Load` после чтения файла (запрет неизвестных полей, раскрытие `~/`). `Load` вызывает `Parse`.

- [ ] **Step 1: Failing tests**

`internal/client/wire_test.go`: `TestWireLines` строит те же восемь событий, что сейчас `TestUIEventLines`, плюс `WireEvent{Event: "hello", Folders: …}` первым и `WireEvent{Event: "ask-ssid"}` последним, склеивает `Line()` и сравнивает побайтно с `../../cmd/lansync/testdata/ui-events.jsonl`.

`internal/client/e2e_test.go`: `TestSyncAllReportsEachFolder`. Клиент с двумя папками: `docs` (существует на сервере) и `gone` (сервер такой папки не знает).

```go
err := c.SyncAll(ctx, w.addr)
// err != nil and names "gone"
// events, in order: syncing docs, synced docs, syncing gone, error gone (Path == "")
// the file written on the server is in the docs folder
```

`TestSyncAllStopsWhenCancelled`: контекст отменён до вызова; `errors.Is(err, context.Canceled)`, событий `error` нет.

`internal/config/config_test.go`: `TestParse`: `Parse([]byte(`{"device":"a","bogus":1}`))` возвращает ошибку; корректный JSON даёт тот же `Config`, что `Load` из файла.

- [ ] **Step 2: Run** `go test ./internal/client ./internal/config`. Expected: FAIL, `Wire`, `SyncAll`, `Parse` не определены.

- [ ] **Step 3: Implement**

`SyncAll` идёт по `c.cfg.Folders`: событие `syncing`, вызов `syncFolder`, затем `synced` со списком конфликтов либо `error` с `Err`. Ошибка папки не останавливает остальные; возвращается первая. Если `ctx` отменён, цикл прекращается без события `error` и возвращается `ctx.Err()`. В конце `defer c.hc.CloseIdleConnections()`: после разового прохода не остаётся открытых соединений.

`cmd/lansync/ui.go`: `uiEvent` удалить, `uiLink.write` принимает `client.WireEvent`. `cmd/lansync/main.go`: `-once` вызывает `c.SyncAll`. `TestUIEventLines` удалить: его заменяет `TestWireLines`.

- [ ] **Step 4: Run** `go vet ./... && GOOS=linux go vet ./... && go test -race -count=1 ./...`. Expected: всё `ok`.

- [ ] **Step 5: Commit** `Move event encoding into client and add SyncAll`

---

### Task 2: Пакет `mobile`

**Files:**
- Create: `mobile/mobile.go`, `mobile/mobile_test.go`

**Interfaces:**
- Consumes: `config.Parse`, `(*config.Config).ValidateClient`, `netcond.Pick`, `netcond.Snapshot`, `netcond.Iface`, `client.New`, `(*client.Client).SyncAll`, `client.Event.Wire`, `client.WireEvent.Line`.
- Produces (имена Go; `gobind` даст Java-методы `check`, `pick`, `sync`, `cancel` класса `Mobile`):

```go
// Listener receives one event per call, as a line of the -ui protocol
// without the trailing newline. Calls come from Go threads.
type Listener interface{ OnEvent(line string) }

func Check(config string) error
func Pick(config, network string) (string, error)
// Sync runs one pass over every folder and blocks until it ends. It
// returns false without doing anything when another pass is running.
func Sync(config, network string, l Listener) (bool, error)
func Cancel()
```

Формат `network`: `{"ssid":"HomeNet","ifaces":[{"name":"wlan0","tunnel":false,"addrs":["192.168.1.23"]}]}`. `tunnel` переходит в `netcond.Iface.PointToPoint`. Адрес, который не разбирается `netip.ParseAddr`, пропускается.

- [ ] **Step 1: Failing tests** в `mobile/mobile_test.go`. Помощник `startServer(t)` поднимает `server.New` за `httptest` с `tlskey.ServerConfig`, считает принятые TCP-соединения и позволяет задержать обработчик (по образцу `world` в `internal/client/e2e_test.go`). Помощник `cfgJSON(addr, rules, folders)`.

| Тест | Проверка |
|---|---|
| `TestCheck` | ключ `"abc"`: ошибка содержит `key`; неизвестное поле: ошибка; корректный конфиг: `nil` |
| `TestPick` | правило `wifi: Home`: сеть с `ssid: Home` даёт адрес, с `ssid: Cafe` даёт `""`; правило `vpn: 10.8.0.0/24`: адрес `10.8.0.5` с `tunnel: false` даёт `""`, с `tunnel: true` даёт адрес; адрес `fe80::1%wlan0` не ломает разбор |
| `TestSyncRoundTrip` | файл с сервера появился в папке клиента; `ran == true`, `err == nil`; строки событий: `{"event":"network","server":"<addr>"}`, `{"event":"syncing","folder":"docs"}`, `{"event":"synced","folder":"docs"}` |
| `TestSyncNoMatchingNetwork` | правило `wifi: Home`, сеть `ssid: Cafe`, путь папки не существует: `ran == true`, `err == nil`, события ровно `{"event":"network"}`, сервер принял 0 соединений |
| `TestSyncBusy` | первый проход держится в обработчике сервера; второй `Sync` возвращает `false, nil` за время меньше 1 с и не шлёт событий |
| `TestCancel` | проход держится в обработчике; `Cancel()`; `Sync` возвращается за время меньше 2 с с ошибкой `context.Canceled`; следующий `Sync` проходит |
| `TestSyncReportsFolderError` | две папки, одной нет на сервере: `err != nil`, для второй есть `synced` |
| `TestSyncBadConfig` | некорректный конфиг: ошибка, событий нет, соединений нет |

- [ ] **Step 2: Run** `go test ./mobile`. Expected: FAIL, пакет пуст.

- [ ] **Step 3: Implement.** Занятость через `sync.Mutex.TryLock`; `context.CancelFunc` идущего прохода хранится под отдельным мьютексом, `Cancel` вызывает его. Порядок в `Sync`: разбор и проверка конфига, разбор сети, `TryLock`, событие `network`, при пустом адресе возврат, `client.New`, `SyncAll`. Лог: `slog` в stderr текстом.

- [ ] **Step 4: Run** `go vet ./... && go test -race -count=1 ./...`. Expected: всё `ok`.

- [ ] **Step 5: Commit** `Add the mobile package for gomobile`

---

### Task 3: Каркас проекта Android и сборка

**Files:**
- Create: `android/settings.gradle.kts`, `android/build.gradle.kts`, `android/gradle.properties`, `android/gradle/wrapper/*`, `android/gradlew`, `android/app/build.gradle.kts`, `android/app/src/main/AndroidManifest.xml`, `android/app/src/main/res/xml/data_extraction_rules.xml`, `android/app/src/main/java/com/github/kanocz/lansync/MainActivity.kt`, `android/build.sh`
- Modify: `go.mod`, `go.sum`, `.gitignore`

**Interfaces:**
- Produces: `android/build.sh [debug|release]` (по умолчанию `release`) пишет APK в `android/app/build/outputs/apk/<вариант>/`. AAR ядра: `android/app/libs/lansync.aar`, Java-пакет `com.github.kanocz.lansync.core`, классы `com.github.kanocz.lansync.core.mobile.Mobile` и `…mobile.Listener`.

- [ ] **Step 1: Закрепить gomobile в `go.mod`.** `go get -tool golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind`. Expected: в `go.mod` блок `tool` с двумя строками; `go build ./... && go test ./...` проходят.

- [ ] **Step 2: `android/build.sh`.** Шаги скрипта: `go build -o android/build/bin/ golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind`; с этим каталогом в начале `PATH` выполнить `gomobile bind -target=android/arm64 -androidapi 33 -javapkg com.github.kanocz.lansync.core -o android/app/libs/lansync.aar ./mobile`; затем `./gradlew assembleRelease` или `assembleDebug`. `set -eu`, пути от каталога скрипта.

- [ ] **Step 3: Проект Gradle.** Один модуль `app`. `release`: `isMinifyEnabled = false`, `signingConfig = signingConfigs.getByName("debug")`. `ndk.abiFilters += "arm64-v8a"`. Зависимость `implementation(files("libs/lansync.aar"))`. Манифест: `android:allowBackup="false"`, `android:dataExtractionRules` с исключением всего из `cloud-backup` и `device-transfer`, разрешения `INTERNET`, `ACCESS_NETWORK_STATE`, `ACCESS_WIFI_STATE`, `ACCESS_FINE_LOCATION`, `ACCESS_COARSE_LOCATION`, `ACCESS_BACKGROUND_LOCATION`, `MANAGE_EXTERNAL_STORAGE`, `POST_NOTIFICATIONS`, `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`. `MainActivity` показывает в Compose текст, который вернул вызов ядра: `Mobile.pick("{}", "{}")` бросает исключение, его сообщение выводится на экран. Так каркас доказывает, что библиотека загружается.

- [ ] **Step 4: `.gitignore`**: `/android/build/`, `/android/app/build/`, `/android/app/libs/`, `/android/.gradle/`, `/android/local.properties`.

- [ ] **Step 5: Run** `android/build.sh`. Expected: код возврата 0; `unzip -l android/app/build/outputs/apk/release/*.apk` показывает `lib/arm64-v8a/libgojni.so` и не показывает других каталогов `lib/*`; `$ANDROID_HOME/build-tools/36.1.0/aapt2 dump badging <apk>` показывает `package: name='com.github.kanocz.lansync'`, `minSdkVersion:'33'`, `targetSdkVersion:'36'` и не содержит `application-debuggable`.

- [ ] **Step 6: Commit** `Add the Android project and its build script`

---

### Task 4: Модель на Kotlin без Android

Чистый Kotlin, тесты на JVM (`./gradlew testDebugUnitTest` из `android/`). Рабочий каталог тестов `android/app`, файл-образец читается как `../../cmd/lansync/testdata/ui-events.jsonl`.

**Files:**
- Create в `android/app/src/main/java/com/github/kanocz/lansync/`: `Wire.kt`, `Status.kt`, `ConfigForm.kt`, `NetworkFacts.kt`, `SyncerRules.kt`
- Create в `android/app/src/test/java/com/github/kanocz/lansync/`: `WireTest.kt`, `StatusTest.kt`, `ConfigFormTest.kt`, `NetworkFactsTest.kt`, `SyncerRulesTest.kt`

**Interfaces:**
- Produces:

```kotlin
// Wire.kt
data class CoreEvent(val event: String, val folder: String?, val path: String?,
                     val error: String?, val server: String?, val conflicts: List<String>)
fun decodeEvent(line: String): CoreEvent?            // null for anything that is not an event object

// Status.kt
enum class FolderState { IDLE, SYNCING, OK, FAILED }
data class FolderStatus(val name: String, val state: FolderState = FolderState.IDLE,
                        val error: String? = null, val lastSync: Long? = null,   // epoch millis
                        val conflicts: List<String> = emptyList(), val skipped: List<String> = emptyList())
data class Status(val server: String? = null, val problem: String? = null,
                  val folders: List<FolderStatus> = emptyList()) {
    fun withFolders(names: List<String>): Status     // keeps known folders, adds new, drops removed
    fun apply(e: CoreEvent, now: Long): Status
    fun toJson(): String
    companion object { fun fromJson(s: String): Status }   // SYNCING becomes IDLE; bad input gives Status()
}
enum class Summary { NOT_CONFIGURED, NO_ACCESS, OFFLINE, ERROR, SYNCING, OK }
fun summary(s: Status, configured: Boolean, fileAccess: Boolean): Summary
fun headline(s: Status, sum: Summary): String

// ConfigForm.kt
enum class RuleKind { WIFI, VPN, SUBNET, ALWAYS }
data class RuleRow(val kind: RuleKind, val value: String, val addr: String)
data class FolderRow(val name: String, val path: String)
data class ConfigForm(val device: String = "", val key: String = "",
                      val rules: List<RuleRow> = emptyList(), val folders: List<FolderRow> = emptyList()) {
    fun toJson(): String                              // client.json; every field trimmed
    val hasWifiRule: Boolean
    companion object { fun fromJson(s: String): ConfigForm }
}
fun treeDocumentIdToPath(documentId: String): String?

// NetworkFacts.kt
data class Iface(val name: String, val tunnel: Boolean, val addrs: List<String>)
fun cleanSsid(raw: String?): String
fun networkJson(ssid: String, ifaces: List<Iface>): String
fun describeNetwork(ssid: String, ifaces: List<Iface>): String   // the "Network:" line

// SyncerRules.kt
fun shouldCancel(addrAtStart: String, addrNow: String): Boolean
enum class Outcome { DONE, BUSY, FAILED }
fun outcome(ran: Boolean, error: String?): Outcome
```

Поведение `Status.apply` повторяет `macos/Sources/LansyncMenu/Status.swift`: `network` ставит `server` и возвращает папки не в состоянии `OK` в `IDLE`; `syncing` чистит `skipped`; `synced` ставит `OK`, `lastSync`, `conflicts`; `error` с `path` добавляет в `skipped`, без `path` ставит `FAILED`; `conflict` добавляет копию один раз. Приоритет `summary`: `NOT_CONFIGURED`, `NO_ACCESS`, `OFFLINE` (`server == null`), `ERROR` (есть `FAILED`, `skipped` или `problem`), `SYNCING`, `OK`.

- [ ] **Step 1: Failing tests.** Обязательные проверки:

| Тест | Проверка |
|---|---|
| `WireTest.fixtureDecodes` | все 10 строк образца разбираются; у шестой `conflicts == ["db/passwords.conflict-mac-20261204-153000.kdbx"]`; у восьмой `path == "отчёт 1.txt"` |
| `WireTest.garbageIsNull` | `"not json"`, `""`, `"[]"`, `"{}"` дают `null` |
| `StatusTest.syncedSetsTimeAndConflicts` | после `syncing`, `synced` с конфликтом: `OK`, `lastSync == now`, один конфликт |
| `StatusTest.networkWithoutServerIsOffline` | `summary == OFFLINE`, `headline == "No matching network"` |
| `StatusTest.folderErrorIsError` | `error` без `path`: `FAILED`, `summary == ERROR` |
| `StatusTest.skippedFileKeepsFolderGoing` | `error` с `path`, затем `synced`: `OK`, `skipped` из одного файла, `summary == ERROR` |
| `StatusTest.loadedStatusIsNeverSyncing` | `fromJson(toJson())` состояния с `SYNCING` даёт `IDLE`; `fromJson("garbage") == Status()` |
| `StatusTest.withFoldersKeepsHistory` | папка, оставшаяся в списке, сохраняет `lastSync`; убранная исчезает |
| `StatusTest.headlines` | `OK` с сервером: `"Synced · 192.168.1.10:7443"`; `NOT_CONFIGURED`: `"Not configured"`; `NO_ACCESS`: `"No file access"` |
| `ConfigFormTest.roundTrip` | `fromJson(toJson())` возвращает ту же форму для всех четырёх видов правил; `ALWAYS` даёт объект только с `addr` |
| `ConfigFormTest.keyIsTrimmed` | ключ `"  abc=\n"` уходит как `"abc="` |
| `ConfigFormTest.quotesSurvive` | SSID `My "Home" сеть` проходит `toJson` и `fromJson` без изменений |
| `ConfigFormTest.treePaths` | `"primary:Sync/keepass"` даёт `/storage/emulated/0/Sync/keepass`; `"primary:"` даёт `/storage/emulated/0`; `"1A2B-3C4D:db"` даёт `/storage/1A2B-3C4D/db`; `"garbage"` даёт `null` |
| `NetworkFactsTest.cleanSsid` | `"\"HomeNet\""` даёт `HomeNet`; `"<unknown ssid>"`, `null`, `""` дают `""`; `"\"a\"b\""` даёт `a"b` |
| `NetworkFactsTest.json` | `networkJson("My \"Home\"", …)` разбирается обратно в то же имя и те же адреса |
| `SyncerRulesTest.cancelsWhenAddressChanges` | `shouldCancel("a:1", "")` и `shouldCancel("a:1", "b:1")` истинны; `shouldCancel("a:1", "a:1")` ложно |
| `SyncerRulesTest.busyIsNotAnError` | `outcome(false, null) == BUSY`; `outcome(true, null) == DONE`; `outcome(true, "x") == FAILED` |

- [ ] **Step 2: Run** `cd android && ./gradlew testDebugUnitTest`. Expected: FAIL на компиляции, типов нет.
- [ ] **Step 3: Implement.** JSON через `org.json` (в Android встроен; для тестов `testImplementation("org.json:json:…")`).
- [ ] **Step 4: Run** `cd android && ./gradlew testDebugUnitTest`. Expected: `BUILD SUCCESSFUL`, все тесты прошли.
- [ ] **Step 5: Commit** `Add the Kotlin model: events, status, config form, network facts`

---

### Task 5: Проход, фоновые задачи, уведомления

Код этой задачи вызывает системные службы Android и проверяется на эмуляторе в задаче 7. Логика, которую можно проверить на JVM, уже вынесена в задачу 4; если по ходу появляется новая ветка без системных вызовов, она выносится в `SyncerRules.kt` с тестом.

**Files:**
- Create в `android/app/src/main/java/com/github/kanocz/lansync/`: `Net.kt`, `Syncer.kt`, `SyncWorker.kt`, `NetworkReceiver.kt`
- Modify: `android/app/src/main/AndroidManifest.xml` (приёмник), `android/app/build.gradle.kts` (WorkManager)

**Interfaces:**
- Consumes: всё из задачи 4; `Mobile.pick`, `Mobile.sync`, `Mobile.cancel`, `Listener` из AAR.
- Produces:

```kotlin
// Net.kt
object Net {
    fun ssid(ctx: Context): String                        // cleanSsid of what WifiManager returns
    fun ifaces(ctx: Context): List<Iface>
    fun has(ctx: Context, transport: Int): Boolean        // TRANSPORT_WIFI or TRANSPORT_VPN
    fun watch(ctx: Context, onChange: () -> Unit): AutoCloseable
}

// Syncer.kt
object Syncer {
    val status: StateFlow<Status>                         // loaded from filesDir/status.json on first use
    fun configFile(ctx: Context): File                    // noBackupFilesDir/client.json
    fun readConfig(ctx: Context): String?                 // null when the file is missing
    suspend fun run(ctx: Context): Outcome                // one pass, whoever asked
    fun schedule(ctx: Context)                            // periodic work, KEEP
    fun enqueueOnce(ctx: Context, delaySeconds: Long)     // unique one-time work, KEEP
    fun arm(ctx: Context)                                 // network events for absent transports
}
```

Порядок в `Syncer.run`:

1. Нет конфига: вернуть `DONE`, состояние не трогать.
2. `!Environment.isExternalStorageManager()`: записать `problem = "No file access"`, вернуть `FAILED`. `Mobile.sync` не вызывается.
3. Собрать сеть, `Mobile.pick`. Запомнить адрес.
4. `Net.watch`: при каждом изменении заново собрать сеть и вызвать `Mobile.pick`; при `shouldCancel` вызвать `Mobile.cancel()`.
5. `Mobile.sync` на `Dispatchers.IO`. Слушатель: `decodeEvent`, `Status.apply`, запись `status.json`, для `conflict` уведомление в канале `conflicts`; нажатие открывает `MainActivity`.
6. Отмена корутины вызывает `Mobile.cancel()`.
7. В `finally`: закрыть наблюдение, `arm`.

`SyncWorker` (`CoroutineWorker`): `Syncer.run`; `FAILED` у разовой задачи даёт `Result.retry()`, у периодической `Result.success()`. `NetworkReceiver` вызывает `enqueueOnce(ctx, 5)`: пауза в 5 секунд обходит окно, в котором Android снимает только что сработавшую регистрацию, и даёт сети получить адрес. `arm` регистрирует `registerNetworkCallback(request, PendingIntent)` отдельно для Wi-Fi и для VPN (у запроса VPN снят `NET_CAPABILITY_NOT_VPN`), только для вида сети, которого сейчас нет. Периодическая задача: 15 минут, без условий.

- [ ] **Step 1: Implement** по интерфейсам выше.
- [ ] **Step 2: Run** `cd android && ./gradlew testDebugUnitTest assembleDebug`. Expected: `BUILD SUCCESSFUL`, без предупреждений компилятора Kotlin в собственном коде, кроме `deprecation` на `WifiManager.connectionInfo`, если выбран этот способ.
- [ ] **Step 3: Commit** `Add the sync runner, background work and conflict notifications`

---

### Task 6: Экран

**Files:**
- Create: `android/app/src/main/java/com/github/kanocz/lansync/Screen.kt`, `android/app/src/main/res/values/strings.xml` (имя приложения), значок приложения (векторный, на усмотрение)
- Modify: `android/app/src/main/java/com/github/kanocz/lansync/MainActivity.kt`

**Interfaces:**
- Consumes: `Syncer`, `Net`, `ConfigForm`, `Status`, `summary`, `headline`, `describeNetwork`, `treeDocumentIdToPath`, `Mobile.check`.

Состав экрана по разделу «Экран» дизайна, сверху вниз: заголовок состояния и строка «Network», папки с временем, «Sync now», конфликты, форма, «Save», строка разрешений. Тема: `dynamicLightColorScheme` и `dynamicDarkColorScheme` по системной теме.

Поведение:

- `onStart`: `Syncer.schedule`, запуск прохода в корутине, привязанной к экрану. `onStop`: отмена этой корутины и `Syncer.enqueueOnce(ctx, 0)`, если проход шёл.
- «Sync now» запускает тот же проход. Пока идёт проход, кнопка неактивна.
- Поле ключа: `PasswordVisualTransformation`, кнопка показа, кнопка вставки из буфера обмена.
- «Browse»: `ActivityResultContracts.OpenDocumentTree`, `DocumentsContract.getTreeDocumentId`, `treeDocumentIdToPath`; при `null` поле не меняется.
- «Save»: `Mobile.check(form.toJson())`. Исключение: его сообщение под кнопкой, файл не пишется. Успех: запись во временный файл и `renameTo` на `client.json`, `Status.withFolders`, запуск прохода.
- Строка разрешений, каждый пункт с состоянием и кнопкой:
  - All files access: `Environment.isExternalStorageManager()`, `ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION`.
  - Location: показывается, только когда `form.hasWifiRule`. Выдано, когда есть и `ACCESS_FINE_LOCATION`, и `ACCESS_BACKGROUND_LOCATION`. Сначала запрос точной, затем фоновой.
  - Notifications: `POST_NOTIFICATIONS`, запрос при первом запуске.
  - Battery: `PowerManager.isIgnoringBatteryOptimizations`, `ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`.
  - Pause if unused: `PackageManager.isAutoRevokeWhitelisted`, переход на страницу приложения в настройках.
- Состояние разрешений перечитывается в `onResume`.

- [ ] **Step 1: Implement.**
- [ ] **Step 2: Run** `cd android && ./gradlew testDebugUnitTest assembleDebug`. Expected: `BUILD SUCCESSFUL`.
- [ ] **Step 3: Commit** `Add the screen: status, config form, permissions`

---

### Task 7: Проверка на эмуляторе, README

**Files:**
- Modify: `README.md` (строка статуса, раздел «Android app», раздел Tests), `docs/superpowers/specs/2026-12-04-lansync-android-design.md` (если проверка что-то опровергла)

Эмулятор: отдельное виртуальное устройство `lansync-test` из образа в `/opt/android/system-images/android-36/`, создаётся `avdmanager`, запускается с `-no-window`. Чужое устройство `flutter_emulator` не трогать. Сервер: `lansync server` на Mac во временном каталоге scratchpad, `listen: ["127.0.0.1:7443"]`, ключ из `lansync keygen`; с эмулятора он виден как `10.0.2.2:7443`. Сборка для эмулятора `debug`: конфиг кладётся через `adb shell run-as com.github.kanocz.lansync`. Папка клиента `/storage/emulated/0/Sync/t`.

- [ ] **Step 7.1:** установка, выдача доступа (`appops set com.github.kanocz.lansync MANAGE_EXTERNAL_STORAGE allow`, `pm grant` для геолокации и уведомлений), конфиг с правилом `{"addr":"10.0.2.2:7443"}`, запуск приложения. Expected: файл с сервера лежит в `/storage/emulated/0/Sync/t` с тем же содержимым; в `adb logcat -s GoLog` нет ошибок.
- [ ] **Step 7.2:** файл, созданный на эмуляторе через `adb shell`, после запуска приложения есть на сервере.
- [ ] **Step 7.3:** файл изменён на сервере. Expected: после прохода на эмуляторе новое содержимое, прежняя версия в `.lansync/versions/`, время файла равно серверному.
- [ ] **Step 7.4:** правило `{"wifi":"NotThisNetwork","addr":"10.0.2.2:7443"}`. Expected: за проход сервер не принял ни одного соединения (по логу сервера), на экране «No matching network».
- [ ] **Step 7.5:** `appops set … MANAGE_EXTERNAL_STORAGE deny`, запуск приложения. Expected: сервер не получил запросов, файлы на сервере на месте, на экране «No file access».
- [ ] **Step 7.6:** правило `{"wifi":"AndroidWifi","addr":"10.0.2.2:7443"}` с выданной точной и фоновой геолокацией. Приложение свёрнуто, периодическая задача запущена принудительно через `adb shell cmd jobscheduler run`. Expected: сервер получил запрос, то есть имя Wi-Fi читается в фоне. Затем `adb shell svc wifi disable` во время прохода с большим файлом (100 МиБ). Expected: проход прерван, в логе сервера нет новых соединений после отключения.
- [ ] **Step 7.7:** форма: ввести конфиг через экран (`adb shell input`), «Save», перезапуск приложения. Expected: поля заполнены сохранёнными значениями; при ключе `abc` под кнопкой текст ошибки с `key`.
- [ ] **Step 7.8:** снимок экрана `adb exec-out screencap -p` в светлой и тёмной теме, посмотреть глазами: ничего не обрезано, строки разрешений читаются.
- [ ] **Step 7.9:** README. Раздел «Android app»: сборка (`android/build.sh`, нужны Android SDK с NDK и JDK), установка через `adb install`, разрешения и зачем каждое, когда запускается проход, что показывает строка «Network», ограничения из дизайна (15 минут и батарея, Doze, 10 минут в фоне, основная сеть Android, подпись ключом этой машины). В Tests: `go test ./mobile` входит в общий прогон, `cd android && ./gradlew testDebugUnitTest`.
- [ ] **Step 7.10: Run** `go vet ./... && GOOS=linux go vet ./... && go test -race -count=1 ./... && swift test --package-path macos && (cd android && ./gradlew testDebugUnitTest) && android/build.sh`. Expected: всё зелёное, APK `release` собран.
- [ ] **Step 7.11: Commit** `Document the Android app`

Шаг, который не удалось выполнить на эмуляторе, записывается в журнал с причиной и уходит владельцу в список ручных проверок.

## Ручные проверки владельца (после плана)

Разрешения на настоящем телефоне; правило `wifi` дома и уход из дома; VPN; круг с KeePassDX в обе стороны; конфликт с уведомлением; фоновый проход при закрытом приложении, с исключением из оптимизации батареи и без него; поведение после перезагрузки телефона.
