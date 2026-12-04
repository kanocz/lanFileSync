# lansync core (Go, Linux + macOS CLI) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** бинарь `lansync` с режимами сервера и клиента, который синхронизирует папки между Linux и macOS из терминала и под systemd.

**Architecture:** звезда. Сервер отдаёт файлы своей папки по HTTP поверх TLS 1.3 и принимает запись только с `If-Match`. Клиент хранит хэш последней согласованной версии каждого файла и решает по тройке (локальный, база, серверный). События файловой системы и сети только будят этот цикл.

**Tech Stack:** Go 1.27, стандартная библиотека (`net/http`, `crypto/tls`, `crypto/hkdf`, `log/slog`), `github.com/fsnotify/fsnotify` (inotify), `github.com/fsnotify/fsevents` (FSEvents, cgo), `golang.org/x/sys/unix` (netlink, routing socket).

**Spec:** `docs/superpowers/specs/2026-12-04-lansync-design.md`. План покрывает этапы 1 и 2 из раздела «Порядок работ». Приложение для строки меню macOS и Android получают отдельные планы после этого: они строятся поверх готовых `client.SyncFolder` и `client.Run`.

## Global Constraints

- Модуль `github.com/kanocz/lanFileSync`, бинарь `lansync`, Go 1.27.
- Зависимости только три, перечисленные в Tech Stack. Любая другая требует согласования.
- Только TLS 1.3. Хэш везде SHA-256, hex в нижнем регистре. «Файла нет» в коде представлено пустой строкой хэша.
- Сервер слушает только адреса из `listen`. Пустой хост, `0.0.0.0` и `::` отклоняются при проверке конфига.
- Если ни одно правило сети не подошло, клиент не открывает ни одного соединения.
- `.lansync/` не синхронизируется и не вызывает событий наблюдателя.
- Входящий файл встаёт на место только через rename из `.lansync/tmp/` той же папки. Основное имя не исчезает ни на мгновение.
- Перед заменой и удалением прежняя версия попадает в `.lansync/versions/`, хранятся последние 10 на файл.
- Тишина после события 500 мс. Страховочное сканирование раз в 10 минут.
- Имя конфликтной копии: `<имя>.conflict-<устройство>-<ГГГГММДД-ЧЧММСС>.<расширение>`, время локальное.
- Список игнорирования: `.lansync/`, `.DS_Store`, `~$*`, `.~lock.*`, `*.tmp`, `*.part`, `.*.swp`, `.stfolder`, `.stversions/`, `.stignore`, `.syncthing.*`.
- Комментарии в коде, README и сообщения коммитов на английском, по правилам скила no-ai-slop.
- Работа идёт в ветке `core`, коммит после каждой задачи. В `main` ничего не коммитится.
- Перед каждым коммитом: `go vet ./... && GOOS=linux go vet ./... && go test ./...` без ошибок.

## Review Focus

Спека об этих входах молчит, а пользователь на них наткнётся:

1. **Папка клиента недоступна или файл не читается.** Пропуск такого файла выглядел бы как удаление и стёр бы его на сервере. Ожидание: проход прерывается с ошибкой, на сервер не уходит ни одного `DELETE`. Тесты в задачах 3 и 8.
2. **Путь в запросе выводит за пределы папки** (`../`, абсолютный, `.lansync/…`). Ожидание: `400`, диск не тронут. Тест в задаче 5.
3. **Имена с кириллицей, пробелами, `#`, `%`, `?` и файл нулевой длины.** Ожидание: доходят без искажений. Тесты в задачах 5 и 8.
4. **Отправка оборвана или тело не совпало с заявленным хэшем.** Ожидание: файл на сервере прежний, в `.lansync/tmp/` пусто. Тест в задаче 6.
5. **Сервер недоступен или перезапущен.** Ожидание: клиент повторяет с растущей паузой, а не в цикле; после перезапуска сервера long-poll не зависает на старом `seq`. Тесты в задачах 6 и 12.

---

## Раскладка файлов

| Путь | Ответственность |
|---|---|
| `cmd/lansync/main.go` | Подкоманды `keygen`, `server`, `client`; связывает пакеты |
| `internal/config/` | Чтение и проверка JSON-конфига |
| `internal/tlskey/` | Ключ → `tls.Config` сервера и клиента |
| `internal/tree/scan.go` | Сканирование, кэш хэшей, игнорирование, проверка путей |
| `internal/tree/replace.go` | Атомарная замена, удаление, версии, временные файлы |
| `internal/proto/` | Типы и заголовки, общие для сервера и клиента |
| `internal/server/` | HTTP-обработчики, индекс папки, `seq`, long-poll, маркер |
| `internal/client/decide.go` | Таблица решений, имя конфликтной копии |
| `internal/client/state.go` | `.lansync/state.json` |
| `internal/client/sync.go` | Один проход синхронизации папки |
| `internal/client/run.go` | Постоянный цикл десктопного клиента |
| `internal/watch/` | События файловой системы (`_linux`, `_darwin`), debounce |
| `internal/netcond/` | Правила сети, снимок интерфейсов, SSID, события смены сети |
| `dist/systemd/` | Юниты сервера и клиента |

---

### Task 1: Каркас, конфиг, keygen

**Files:**
- Create: `go.mod`, `.gitignore`, `internal/config/config.go`, `cmd/lansync/main.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  ```go
  type Config struct {
      Device  string   `json:"device"`
      Key     string   `json:"key"`     // base64 (StdEncoding), 32 bytes
      Listen  []string `json:"listen"`  // server
      Servers []Rule   `json:"servers"` // client
      Folders []Folder `json:"folders"`
  }
  type Rule struct{ Wifi, VPN, Subnet, Addr string } // json: wifi, vpn, subnet, addr
  type Folder struct{ Name, Path string }            // json: name, path
  func Load(path string) (*Config, error) // DisallowUnknownFields; раскрывает ведущий "~/" в Path
  func (c *Config) KeyBytes() ([]byte, error)
  func (c *Config) ValidateServer() error
  func (c *Config) ValidateClient() error
  ```

- [ ] **Step 1:** `git switch -c core`, `go mod init github.com/kanocz/lanFileSync`, в `.gitignore` строка `/lansync`. Закоммитить вместе с `docs/superpowers/`: `git commit -m "Add design and core plan"`.

- [ ] **Step 2: Написать падающие тесты**

  `TestLoadExpandsHome`: путь `~/Sync/kp` превращается в `<HOME>/Sync/kp`. `TestLoadUnknownField`: поле `"lisen"` даёт ошибку.

  `TestValidateServer`, таблица (базовый конфиг корректен, меняется одно поле):

  | Изменение | Результат |
  |---|---|
  | без изменений, `listen: ["192.168.1.10:7443"]` | ok |
  | `listen: []` | ошибка |
  | `listen: [":7443"]`, `["0.0.0.0:7443"]`, `["[::]:7443"]`, `["myhost:7443"]` | ошибка |
  | ключ из 16 байт; ключ не base64 | ошибка |
  | две папки с именем `kp` | ошибка |
  | имя папки `a/b`; пустое имя | ошибка |
  | относительный `path` | ошибка |
  | `folders: []` | ошибка |

  `TestValidateClient`, таблица:

  | Изменение | Результат |
  |---|---|
  | правила `{wifi,addr}`, `{vpn:"10.8.0.0/24",addr}`, `{subnet:"192.168.1.0/24",addr}`, `{addr}` | ok |
  | `device: "mac book"`; `device: ""` | ошибка (допустимо `[A-Za-z0-9_-]+`) |
  | правило без `addr`; `addr` без порта | ошибка |
  | правило с `wifi` и `vpn` сразу | ошибка |
  | `vpn: "10.8.0.0"` | ошибка |
  | `servers: []` | ошибка |

- [ ] **Step 3:** `go test ./internal/config/` падает на отсутствии типов.
- [ ] **Step 4:** Реализовать `config.go` по интерфейсу выше.
- [ ] **Step 5:** `go test ./internal/config/` проходит.
- [ ] **Step 6:** `cmd/lansync/main.go`: разбор подкоманды через `flag.NewFlagSet`; `keygen` печатает 32 байта из `crypto/rand` в base64. `server` и `client` пока отвечают `not implemented` с кодом 2.
- [ ] **Step 7:** `go run ./cmd/lansync keygen | base64 -d | wc -c` печатает `32`.
- [ ] **Step 8:** Коммит `Add config loading and keygen`.

### Task 2: TLS из общего ключа

**Files:**
- Create: `internal/tlskey/tlskey.go`
- Test: `internal/tlskey/tlskey_test.go`

**Interfaces:**
- Produces:
  ```go
  func ServerConfig(key []byte) (*tls.Config, error)
  func ClientConfig(key []byte) (*tls.Config, error)
  ```

- [ ] **Step 1: Написать падающие тесты** (сервер на `tls.Listen("tcp", "127.0.0.1:0", …)`, эхо одного байта)
  - `TestSameKey`: клиент с тем же ключом получает байт обратно.
  - `TestWrongKey`: клиент с другим ключом; `Handshake()` на стороне сервера возвращает ошибку, клиент байт не получает.
  - `TestNoClientCert`: клиент с `tls.Config{InsecureSkipVerify: true}` без сертификата; рукопожатие сервера возвращает ошибку.
  - `TestTLS13Only`: клиент с `MaxVersion: tls.VersionTLS12` не соединяется.
  - `TestDeterministic`: два вызова `ServerConfig(k)` дают сертификаты с одинаковым публичным ключом.
- [ ] **Step 2:** `go test ./internal/tlskey/` падает.
- [ ] **Step 3:** Реализовать. Вывод ключа: `seed := hkdf.Key(sha256.New, key, nil, "lansync v1 ed25519", 32)`, `ed25519.NewKeyFromSeed(seed)`. Самоподписанный сертификат создаётся при вызове. Обе стороны: `MinVersion: tls.VersionTLS13`, проверка в `VerifyConnection` (он вызывается и при возобновлении сессии, `VerifyPeerCertificate` нет): `PeerCertificates[0].PublicKey` равен выведенному. Сервер: `ClientAuth: tls.RequireAnyClientCert`. Клиент: `InsecureSkipVerify: true`, потому что проверку цепочки заменяет сравнение ключа.
- [ ] **Step 4:** `go test ./internal/tlskey/` проходит.
- [ ] **Step 5:** Коммит `Derive mutual TLS identity from the shared key`.

### Task 3: Сканирование папки

**Files:**
- Create: `internal/tree/scan.go`
- Test: `internal/tree/scan_test.go`

**Interfaces:**
- Produces:
  ```go
  type Entry struct {
      Hash  string `json:"hash"`
      Size  int64  `json:"size"`
      Mtime int64  `json:"mtime"` // unix nanoseconds
  }
  type Index map[string]Entry // ключ: относительный путь через "/"
  var ErrChanged = errors.New("file changed")
  func Ignored(rel string) bool  // совпал любой компонент пути
  func SafeRel(rel string) bool
  func HashFile(path string) (Entry, error) // stat до и после чтения; расхождение → ErrChanged
  func Scan(root string, cache Index) (Index, error)
  ```

- [ ] **Step 1: Написать падающие тесты**

  `TestIgnored`: `true` для `.lansync/state.json`, `a/.DS_Store`, `~$doc.docx`, `.~lock.x.ods#`, `x.tmp`, `x.part`, `.x.swp`, `.stfolder`, `.stversions/a`, `.stignore`, `.syncthing.a.tmp`; `false` для `passwords.kdbx`, `passwords.kdbx.Ab12Cd`, `a/b.txt`.

  `TestSafeRel`: `true` для `a/b.txt`, `Документы/отчёт #1 100%.txt`; `false` для `""`, `/etc/passwd`, `../x`, `a/../../x`, `a/./b`, `a//b`, `a\b`, `.lansync/id`, строки с байтом NUL. Правило: `rel == path.Clean(rel)`, не абсолютный, не начинается с `..`, без `\` и NUL, не `Ignored`.

  `TestScan`:
  - вложенные файлы попадают с ключами через `/`;
  - файл нулевой длины имеет хэш `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`;
  - симлинк и игнорируемые файлы отсутствуют в результате;
  - запись кэша с теми же `Size` и `Mtime`, но `Hash: "cached"` возвращается как есть (файл не перечитывался);
  - после изменения mtime возвращается настоящий хэш.

  `TestScanMissingRoot`: несуществующий корень даёт ошибку, а не пустой индекс.

  `TestScanUnreadable` (пропустить при `os.Geteuid() == 0`): файл с правами `000` даёт ошибку всего сканирования.

- [ ] **Step 2:** `go test ./internal/tree/` падает.
- [ ] **Step 3:** Реализовать через `filepath.WalkDir`. Любая ошибка чтения, кроме «файл исчез во время обхода», прерывает сканирование.
- [ ] **Step 4:** `go test ./internal/tree/` проходит.
- [ ] **Step 5:** Коммит `Add folder scan with hash cache`.

### Task 4: Замена, удаление, версии

**Files:**
- Create: `internal/tree/replace.go`
- Test: `internal/tree/replace_test.go`

**Interfaces:**
- Consumes: `Entry`, `ErrChanged` из задачи 3.
- Produces:
  ```go
  func TempFile(root string) (*os.File, error) // в root/.lansync/tmp/
  func Replace(root, rel, tmp string, mtime int64, expect *Entry) error
  func Remove(root, rel string, expect *Entry) error
  func Rename(root, from, to string, expect *Entry) error // ошибка, если to существует
  ```
  `expect` описывает, что вызывающий считает лежащим на диске: `nil` значит «файла нет», иначе `Size` и `Mtime` должны совпасть с текущим `stat`. Несовпадение даёт `ErrChanged`, диск не меняется. При ошибке `tmp` остаётся, его удаляет вызывающий.

- [ ] **Step 1: Написать падающие тесты**
  - `TestReplaceNew`: `expect == nil`, файла нет; после вызова содержимое новое, mtime равен переданному, родительские каталоги созданы.
  - `TestReplaceExisting`: старое содержимое лежит единственным файлом в `.lansync/versions/<rel>/`.
  - `TestReplaceStale`: `expect` с чужим `Mtime` даёт `ErrChanged`, файл прежний.
  - `TestReplaceUnexpectedFile`: `expect == nil`, файл есть: `ErrChanged`.
  - `TestVersionsPruned`: 12 замен подряд оставляют 10 версий, две самые старые удалены.
  - `TestReplaceNeverMissing`: горутина в цикле делает `os.Stat` основного имени во время 200 замен и ни разу не получает `ErrNotExist`.
  - `TestRemove`: файл исчез, содержимое в версиях. `TestRemoveStale`: `ErrChanged`.
  - `TestRename`: успех; занятое имя назначения даёт ошибку и ничего не меняет.
- [ ] **Step 2:** `go test ./internal/tree/` падает.
- [ ] **Step 3:** Реализовать. В `Replace` прежняя версия сохраняется через `os.Link` на `.lansync/versions/<rel>/<UTC 20060102-150405.000000000>`, затем `os.Rename(tmp, target)`. Если `Link` не поддерживается, файл копируется. Так основное имя не пропадает: KeePassXC при исчезнувшем файле помечает базу изменённой (`DatabaseWidget.cpp:2254`).
- [ ] **Step 4:** `go test -race ./internal/tree/` проходит.
- [ ] **Step 5:** Коммит `Add atomic replace with kept versions`.

### Task 5: Сервер, чтение и маркер

**Files:**
- Create: `internal/proto/proto.go`, `internal/server/server.go`
- Test: `internal/server/read_test.go`

**Interfaces:**
- Consumes: `config.Config`, `tree.Index`, `tree.Scan`, `tree.SafeRel`, `tree.HashFile`.
- Produces:
  ```go
  // proto
  type IndexResponse struct {
      FolderID string     `json:"folder_id"`
      Seq      uint64     `json:"seq"`
      Files    tree.Index `json:"files"`
  }
  type WaitResponse struct{ Seq uint64 `json:"seq"` }
  const HeaderMtime = "X-Lansync-Mtime"  // unix nanoseconds, десятичное
  const HeaderHash  = "X-Lansync-Sha256"
  func ETag(hash string) string      // "\"" + hash + "\""
  func ParseETag(v string) string

  // server
  func Init(cfg *config.Config) error // создаёт .lansync/id (16 случайных байт в hex), существующий не трогает
  func New(cfg *config.Config, log *slog.Logger) (*Server, error) // сканирует папки с маркером
  func (s *Server) Handler() http.Handler
  func (s *Server) Rescan(folder string) error // при изменении индекса seq++ и пробуждение ожидающих
  ```
  Маршруты: `GET /v1/index?folder=F`, `GET /v1/file/{folder}/{path...}`. Коды: `404` неизвестная папка или файл, `400` путь не прошёл `SafeRel`, `503` папка без маркера.

- [ ] **Step 1: Написать падающие тесты** (сервер через `httptest.NewServer(s.Handler())`)
  - `TestInit`: создаёт id из 32 hex-символов; повторный вызов id не меняет.
  - `TestNoMarker`: без `Init` запрос индекса возвращает `503`.
  - `TestIndex`: ответ содержит `folder_id` из маркера и хэши файлов.
  - `TestGetFile`: тело, `ETag` с хэшем, `X-Lansync-Mtime`.
  - `TestGetMissing`: `404`. `TestUnknownFolder`: `404`.
  - `TestBadPath`: `/v1/file/docs/..%2Fsecret`, `/v1/file/docs/.lansync/id`, `/v1/file/docs/a%5Cb` возвращают `400`.
  - `TestOddNames`: файл `Документы/отчёт #1 100%.txt` и файл нулевой длины отдаются по экранированному URL.
  - `TestRescan`: правка файла на диске и `Rescan` увеличивают `seq` и меняют хэш в индексе; повторный `Rescan` без правок `seq` не меняет.
  - `TestGetAfterLocalEdit`: файл изменён на диске без `Rescan`; `ETag` ответа равен хэшу отданного тела.
  - `TestIndexSeesLocalEdit`: файл изменён на диске без явного `Rescan`; следующий запрос индекса возвращает новый хэш и больший `seq`.
- [ ] **Step 2:** `go test ./internal/server/` падает.
- [ ] **Step 3:** Реализовать. На папку: мьютекс, `tree.Index`, `seq`, канал пробуждения. Обработчик индекса перед ответом вызывает `Rescan`: правильность не должна зависеть от того, дошло ли событие наблюдателя, наблюдатель нужен только чтобы разбудить long-poll. Кэш индекса сохраняется в `.lansync/index.json`, чтобы после перезапуска не перечитывать все файлы. `GET` файла открывает его, сверяет `fstat` с записью индекса и при расхождении перехэширует.
- [ ] **Step 4:** `go test ./internal/server/` проходит.
- [ ] **Step 5:** Коммит `Add server read side and folder marker`.

### Task 6: Сервер, запись и long-poll

**Files:**
- Modify: `internal/server/server.go`
- Test: `internal/server/write_test.go`

**Interfaces:**
- Consumes: `tree.TempFile`, `tree.Replace`, `tree.Remove`.
- Produces: маршруты `PUT` и `DELETE /v1/file/{folder}/{path...}`, `GET /v1/wait?folder=F&seq=N`; поле `Server.WaitTimeout time.Duration` (по умолчанию 50 с).

  `PUT`: обязательны `X-Lansync-Sha256`, `X-Lansync-Mtime` и ровно одно из `If-Match: "<хэш>"` или `If-None-Match: *`. Коды: `200`; `412` при несовпадении (в ответе `ETag` текущей версии, если файл есть); `428` без условия; `400` при несовпадении хэша тела или отсутствии заголовков. `DELETE` требует `If-Match`; для отсутствующего файла `404`. `wait` отвечает, когда `seq` папки **не равен** `N`, либо по таймауту с текущим `seq`.

- [ ] **Step 1: Написать падающие тесты**
  - `TestPutNew`: `If-None-Match: *` даёт `200`, файл на диске с переданным mtime, `seq` вырос на 1.
  - `TestPutNewExists`: `412`, файл прежний.
  - `TestPutReplace`: верный `If-Match` даёт `200`, прежнее содержимое в версиях.
  - `TestPutStale`: чужой `If-Match` даёт `412` с `ETag` текущей версии, файл прежний.
  - `TestPutNoPrecondition`: `428`.
  - `TestPutHashMismatch`: `400`, файл прежний, `.lansync/tmp/` пуст.
  - `TestPutAborted`: тело через `io.Pipe`, закрытый с ошибкой после половины; файл прежний, `.lansync/tmp/` пуст.
  - `TestPutAfterLocalEdit`: файл изменён на диске без `Rescan`; `PUT` со старым `If-Match` даёт `412`.
  - `TestPutOddName`: `Документы/отчёт #1 100%.txt` записывается и читается.
  - `TestDelete`: `200`, файл в версиях. `TestDeleteStale`: `412`. `TestDeleteMissing`: `404`.
  - `TestWaitImmediate`: `seq` в запросе отличается от текущего (в том числе больше него): ответ сразу.
  - `TestWaitWakes`: запрос висит, `PUT` в другой горутине завершает его за 2 с.
  - `TestWaitTimeout`: при `WaitTimeout = 100 мс` ответ с тем же `seq`.
- [ ] **Step 2:** `go test ./internal/server/` падает.
- [ ] **Step 3:** Реализовать. Тело читается во временный файл с подсчётом хэша до взятия мьютекса папки. Под мьютексом: `stat` целевого файла, при расхождении с индексом перехэширование, проверка условия, `tree.Replace` с `expect` из свежего `stat`.
- [ ] **Step 4:** `go test -race ./internal/server/` проходит.
- [ ] **Step 5:** Коммит `Add conditional writes and long-poll`.

### Task 7: Таблица решений, имя копии, состояние

**Files:**
- Create: `internal/client/decide.go`, `internal/client/state.go`
- Test: `internal/client/decide_test.go`, `internal/client/state_test.go`

**Interfaces:**
- Produces:
  ```go
  type Action int
  const (Nothing Action = iota; Upload; DeleteRemote; Download; DeleteLocal; SetBase; Conflict)
  func Decide(l, b, s string) Action // "" = файла нет
  func ConflictName(rel, device string, t time.Time) string

  type State struct {
      Device   string            `json:"device"`
      FolderID string            `json:"folder_id"`
      Base     map[string]string `json:"base"`
      Cache    tree.Index        `json:"cache"`
  }
  func LoadState(root, device string) (*State, error) // нет файла или чужой Device → пустое состояние
  func (s *State) Save(root string) error             // root/.lansync/state.json, запись через rename
  ```

- [ ] **Step 1: Написать падающие тесты**

  `TestDecide`, все строки:

  | l | b | s | Действие |
  |---|---|---|---|
  | a | a | a | Nothing |
  | "" | "" | "" | Nothing |
  | x | a | a | Upload |
  | x | "" | "" | Upload |
  | "" | a | a | DeleteRemote |
  | a | a | y | Download |
  | "" | "" | y | Download |
  | a | a | "" | DeleteLocal |
  | x | a | x | SetBase |
  | x | "" | x | SetBase |
  | "" | a | "" | SetBase |
  | x | a | y | Conflict |
  | x | "" | y | Conflict |
  | "" | a | y | Download |
  | x | a | "" | Upload |

  `TestConflictName` при `t = 2026-12-04 15:30:00` локального времени:
  - `("db/passwords.kdbx", "mac")` → `db/passwords.conflict-mac-20261204-153000.kdbx`
  - `("notes", "mac")` → `notes.conflict-mac-20261204-153000`
  - `("a.tar.gz", "mac")` → `a.tar.conflict-mac-20261204-153000.gz`

  `TestState`: отсутствующий файл даёт пустое состояние с заданным `Device`; запись и чтение совпадают; файл с `Device: "other"` читается как пустое состояние.

- [ ] **Step 2:** `go test ./internal/client/` падает.
- [ ] **Step 3:** Реализовать.
- [ ] **Step 4:** `go test ./internal/client/` проходит.
- [ ] **Step 5:** Коммит `Add sync decision table and client state`.

### Task 8: Проход синхронизации

**Files:**
- Create: `internal/client/sync.go`
- Test: `internal/client/e2e_test.go`

**Interfaces:**
- Consumes: всё из задач 1–7.
- Produces:
  ```go
  type Event struct {
      Kind   string // "conflict" | "error"
      Folder string
      Path   string
      Err    error
  }
  var ErrFolderID = errors.New("server folder id changed")
  func New(cfg *config.Config, log *slog.Logger, notify func(Event)) (*Client, error)
  func (c *Client) SyncFolder(ctx context.Context, addr string, f config.Folder) (seq uint64, err error)
  func (c *Client) Wait(ctx context.Context, addr, folder string, seq uint64) (uint64, error)
  ```
  `SyncFolder` возвращает `seq` из индекса, с которого начался последний круг.

- [ ] **Step 1: Написать падающие тесты.** Вспомогательная функция поднимает `httptest.NewUnstartedServer(handler)` с `TLS = tlskey.ServerConfig(key)` и `StartTLS()`, создаёт клиентов `A` и `B` с собственными временными папками. Перехват запросов делается обёрткой над `Handler()`.
  - `TestUploadDownload`: файл из `A` после прохода `A` и прохода `B` лежит у `B` с тем же содержимым и mtime.
  - `TestAtomicSave`: `A` пишет временный файл и переименовывает поверх; у `B` новое содержимое, старое в `.lansync/versions/`.
  - `TestConflict`: `A` и `B` правят файл по-разному; `A` синхронизируется, затем `B`. У `B` под основным именем содержимое `A`, рядом `*.conflict-B-*` с содержимым `B`, пришло событие `conflict`. После прохода `A` копия есть и у `A`.
  - `TestDelete`: удаление у `A` убирает файл на сервере и у `B`; у `B` он в версиях.
  - `TestEditDuringDownload`: обёртка при `GET /v1/file/…` от `B` меняет локальный файл `B`. Итог: обе версии целы (серверная под основным именем, правка `B` в конфликтной копии).
  - `TestPutRace`: обёртка перед первым `PUT` от `A` меняет файл на сервере и вызывает `Rescan`. Итог: `A` получает `412`, делает второй круг, обе версии целы.
  - `TestDeletedLocallyChangedRemotely`: у `A` файл удалён, на сервере изменён: файл возвращается к `A`.
  - `TestChangedLocallyDeletedRemotely`: файл `A` снова появляется на сервере.
  - `TestFirstSyncSameFiles`: одинаковые файлы у клиента и сервера, состояния нет: ни одного `PUT` и `GET /v1/file`, база записана.
  - `TestFirstSyncDifferentFiles`: разные: конфликтная копия, ничего не потеряно.
  - `TestNoMarker`: сервер без `Init`: ошибка, локальные файлы целы.
  - `TestFolderIDChanged`: маркер на сервере заменён: `ErrFolderID`, ни одного изменяющего запроса.
  - `TestRootMissing`: папка `A` удалена после успешного прохода: ошибка, на сервер не ушло ни одного `DELETE`, файл на сервере цел.
  - `TestOddNames`: `Документы/отчёт #1 100%.txt` и файл нулевой длины доходят до `B`.
  - `TestCaseCollision`: на сервере `A.txt` и `a.txt`: клиент скачивает `A.txt`, по `a.txt` приходит событие `error`, на сервере оба файла целы.
  - `TestWrongKey`: клиент с другим ключом получает ошибку, сервер не видит ни одного HTTP-запроса.
- [ ] **Step 2:** `go test ./internal/client/` падает.
- [ ] **Step 3:** Реализовать `SyncFolder`:
  1. `LoadState`; `GET /v1/index`; пустой `FolderID` в состоянии принимает серверный, другой даёт `ErrFolderID`.
  2. `tree.Scan(root, state.Cache)`. Ошибка сканирования завершает проход.
  3. Для каждого пути из объединения трёх наборов, в отсортированном порядке: `Decide` и действие. Если два пути совпадают после `strings.ToLower`, второй по порядку пропускается с событием `error`.
  4. `Upload`: условие берётся из серверного хэша (`If-None-Match: *`, если файла на сервере нет). `412` помечает круг как неоконченный. `400` тоже: сервер сверил хэш тела с заголовком и отбросил файл, который менялся во время чтения. Это и есть проверка «до и после отправки» из спеки.
  5. `Download`: тело во временный файл, хэш сверяется с `ETag`, затем `tree.Replace` с `expect` из сканирования. `ErrChanged` помечает круг как неоконченный.
  6. `Conflict`: `tree.Rename` локального файла в `ConflictName`, событие `conflict`, затем `Download`. Круг неоконченный: копию нужно загрузить.
  7. `state.Save` в конце каждого круга, в том числе при ошибке.
  8. Неоконченный круг повторяется, не более 5 раз подряд; дальше ошибка.
- [ ] **Step 4:** `go test -race ./internal/client/` проходит.
- [ ] **Step 5:** Коммит `Add client sync pass`.

### Task 9: CLI сервера и разового прохода

**Files:**
- Modify: `cmd/lansync/main.go`

**Interfaces:**
- Consumes: `server.Init`, `server.New`, `(*Server).Handler`, `client.New`, `(*Client).SyncFolder`.
- Produces: `lansync server -c <файл> [-init]`; `lansync client -c <файл> -once -addr <host:port>` (один проход по всем папкам, код возврата 1 при ошибке). Флаг `-addr` временный: до задачи 11 правила сети не вычисляются.

- [ ] **Step 1:** Реализовать. `server` слушает каждый адрес из `listen` через `tls.Listen` и `http.Server.Serve`. Неудачный `bind` не завершает процесс: попытка повторяется каждые 10 с с записью в журнал (интерфейс WireGuard может подняться позже). Журнал через `slog` в stderr.
- [ ] **Step 2: Проверить вручную** в scratch-каталоге: два конфига с одним ключом, сервер на `127.0.0.1:7443`.

  ```bash
  lansync server -c srv.json -init && lansync server -c srv.json &
  echo one > client/a.txt && lansync client -c cli.json -once -addr 127.0.0.1:7443
  cat server/a.txt          # one
  echo two > server/a.txt && lansync client -c cli.json -once -addr 127.0.0.1:7443
  cat client/a.txt          # two
  ```
  Ожидание: оба `cat` печатают указанное, оба прохода завершаются с кодом 0.
- [ ] **Step 3:** С другим ключом в `cli.json` проход завершается с кодом 1 и сообщением об ошибке TLS.
- [ ] **Step 4:** Коммит `Wire server and one-shot client into the CLI`.

### Task 10: Наблюдатель за файлами

**Files:**
- Create: `internal/watch/watch_linux.go`, `internal/watch/watch_darwin.go`, `internal/watch/debounce.go`
- Test: `internal/watch/watch_test.go`, `internal/watch/debounce_test.go`

**Interfaces:**
- Produces:
  ```go
  func Watch(ctx context.Context, root string) (<-chan struct{}, error)
  func Debounce(ctx context.Context, in <-chan struct{}, d time.Duration) <-chan struct{}
  ```
  Канал `Watch` имеет буфер 1, отправка неблокирующая. События из `.lansync/` не передаются.

- [ ] **Step 1:** `go get github.com/fsnotify/fsnotify github.com/fsnotify/fsevents`.
- [ ] **Step 2: Написать падающие тесты**
  - `TestCreate`: новый файл даёт событие за 2 с.
  - `TestNewSubdir`: каталог создан после запуска, файл в нём даёт событие.
  - `TestRenameReplace`: временный файл, переименованный поверх существующего, даёт событие.
  - `TestInternalIgnored`: запись в `.lansync/tmp/x` не даёт события в течение 1 с.
  - `TestDebounce`: 5 сигналов с шагом 10 мс при `d = 100 мс` дают ровно один выходной, не раньше 100 мс после последнего входного.
- [ ] **Step 3:** `go test ./internal/watch/` падает.
- [ ] **Step 4:** Реализовать. Linux: `fsnotify`, watch на каждый каталог кроме `.lansync`, новый каталог добавляется по событию `Create`. macOS: `fsevents.EventStream` на корень с флагами `FileEvents | NoDefer` и `Latency` 200 мс, пути с компонентом `.lansync` отбрасываются.
- [ ] **Step 5:** `go test ./internal/watch/` проходит на macOS; `GOOS=linux go vet ./internal/watch/` без ошибок.
- [ ] **Step 6:** Собрать тесты для Linux: `GOOS=linux GOARCH=<архитектура сервера> go test -c -o /tmp/watch.test ./internal/watch`. Запуск `watch.test` на Linux-машине выполняет владелец в задаче 13.
- [ ] **Step 7:** Коммит `Add file watchers for Linux and macOS`.

### Task 11: Условия сети

**Files:**
- Create: `internal/netcond/netcond.go`, `internal/netcond/ssid_linux.go`, `internal/netcond/ssid_darwin.go`, `internal/netcond/events_linux.go`, `internal/netcond/events_darwin.go`
- Modify: `cmd/lansync/main.go`
- Test: `internal/netcond/netcond_test.go`

**Interfaces:**
- Consumes: `config.Rule`.
- Produces:
  ```go
  type Iface struct {
      Name         string
      PointToPoint bool
      Addrs        []netip.Addr
  }
  type Snapshot struct {
      SSID   string
      Ifaces []Iface // только поднятые, без loopback
  }
  func Pick(rules []config.Rule, s Snapshot) string // адрес первого подошедшего правила или ""
  func Probe() Snapshot
  func Events(ctx context.Context) (<-chan struct{}, error) // буфер 1
  ```
  CLI: `lansync client -c <файл> -check` печатает SSID, интерфейсы и выбранный адрес. Флаг `-addr` из задачи 9 удаляется, `-once` выбирает адрес через `Pick(cfg.Servers, Probe())` и при пустом результате завершается с кодом 0 и сообщением `no matching network`.

- [ ] **Step 1: Написать падающие тесты**

  `TestPick`:

  | Правила | Снимок | Результат |
  |---|---|---|
  | `{wifi:"Home",addr:A}` | SSID `Home` | A |
  | `{wifi:"Home",addr:A}` | SSID `Cafe` | "" |
  | `{wifi:"Home",addr:A}`, `{vpn:"10.8.0.0/24",addr:B}` | SSID `Cafe`, p2p-интерфейс с `10.8.0.5` | B |
  | `{vpn:"10.8.0.0/24",addr:B}` | обычный интерфейс с `10.8.0.5` | "" |
  | `{subnet:"10.8.0.0/24",addr:C}` | обычный интерфейс с `10.8.0.5` | C |
  | `{addr:D}` | пустой снимок | D |
  | `{wifi:"Home",addr:A}`, `{addr:D}` | SSID `Home` | A |
  | `{wifi:"Home",addr:A}` | SSID пустой | "" |

  `TestParseIw`: вывод `iw dev` со строкой `\t\tssid My Home WiFi` даёт `My Home WiFi`; вывод без строки `ssid` даёт `""`.

- [ ] **Step 2:** `go test ./internal/netcond/` падает.
- [ ] **Step 3:** Реализовать.
  - `Probe`: `net.Interfaces()` и `Addrs()`, флаг `net.FlagPointToPoint`.
  - SSID на Linux: `exec.Command("iw", "dev")` и разбор. Нет `iw`: пустая строка и одно предупреждение в журнал.
  - SSID на macOS: пустая строка и одно предупреждение, что правила `wifi` заработают с приложением для строки меню. Без разрешения на геолокацию система имя сети не отдаёт.
  - `Events` на Linux: сокет `AF_NETLINK`/`NETLINK_ROUTE` с группами `RTMGRP_LINK | RTMGRP_IPV4_IFADDR | RTMGRP_IPV6_IFADDR`. На macOS: сокет `AF_ROUTE`. Любое прочитанное сообщение даёт сигнал.
- [ ] **Step 4:** `go test ./internal/netcond/` проходит; `GOOS=linux go vet ./internal/netcond/` без ошибок.
- [ ] **Step 5:** `go run ./cmd/lansync client -c cli.json -check` на Mac печатает интерфейсы. При включении и выключении VPN результат выбора меняется.
- [ ] **Step 6:** Коммит `Add network rules and change events`.

### Task 12: Постоянный цикл клиента и сервера

**Files:**
- Create: `internal/client/run.go`
- Modify: `internal/server/server.go`, `cmd/lansync/main.go`
- Test: `internal/client/run_test.go`, `internal/server/run_test.go`

**Interfaces:**
- Consumes: `SyncFolder`, `Wait`, `netcond.Pick`, `netcond.Snapshot`, `watch.Debounce`, `(*Server).Rescan`.
- Produces:
  ```go
  type WatchFunc func(ctx context.Context, root string) (<-chan struct{}, error)

  // client
  type RunDeps struct {
      Probe     func() netcond.Snapshot
      NetEvents <-chan struct{}
      Watch     WatchFunc
  }
  func (c *Client) Run(ctx context.Context, d RunDeps) error

  // server
  func (s *Server) Run(ctx context.Context, watch func(ctx context.Context, root string) (<-chan struct{}, error)) error
  ```
  Паузы клиента задаются неэкспортируемыми переменными пакета, чтобы тесты могли их сократить: тишина 500 мс, повтор после ошибки от 5 с с удвоением до 60 с, страховочный проход 10 минут, пауза после события сети 1 с.

- [ ] **Step 1: Написать падающие тесты.** `Probe`, `NetEvents` и `Watch` подменяются; сервер настоящий, через TLS, с подсчётом принятых соединений.
  - `TestNoNetworkNoConnections`: снимок не подходит ни под одно правило; за 300 мс сервер не принял ни одного соединения.
  - `TestNetworkAppears`: после сигнала в `NetEvents` с подходящим снимком локальный файл появляется на сервере за 3 с.
  - `TestLocalEvent`: сигнал в канале наблюдателя приводит к загрузке за 3 с.
  - `TestRemoteChange`: правка на сервере и `Rescan` доходят до клиента за 3 с через long-poll.
  - `TestNetworkGone`: после сигнала с неподходящим снимком новых соединений нет в течение 500 мс.
  - `TestBackoff`: listener сервера закрыт, начальная пауза 200 мс; за 500 мс не более 3 попыток соединения.
  - `TestServerRestart`: обработчик за тем же listener подменяется новым `*Server` (`seq = 0`, маркер тот же); клиент продолжает получать правки.
  - `TestServerRunRescans` (пакет `server`): сигнал в подменённом канале наблюдателя после правки файла увеличивает `seq`.
- [ ] **Step 2:** `go test ./internal/client/ ./internal/server/` падает.
- [ ] **Step 3:** Реализовать.
  - `Client.Run`: внешний цикл выбирает адрес через `Pick`. Адреса нет: ждать `NetEvents` или `ctx`. Адрес есть: на каждую папку горутина, которая делает `SyncFolder`, затем ждёт первое из: событие наблюдателя после `Debounce`, ответ `Wait` с другим `seq`, страховочный таймер. Сигнал `NetEvents` отменяет контекст соединения, и внешний цикл выбирает адрес заново.
  - `Server.Run`: слушатели из задачи 9 переезжают сюда; на каждую папку `watch` с `Debounce` 500 мс и `Rescan`, плюс `Rescan` раз в 10 минут.
  - `cmd`: `lansync client -c <файл>` без `-once` запускает `Run` с `netcond.Probe`, `netcond.Events`, `watch.Watch`. Событие `conflict` пишется в журнал; на Linux при наличии `notify-send` дополнительно вызывается `notify-send "lansync: conflict" "<папка>/<путь>"`. `SIGINT` и `SIGTERM` отменяют контекст.
- [ ] **Step 4:** `go test -race ./...` проходит.
- [ ] **Step 5: Проверить вручную** на Mac с локальным сервером и правилом `{"addr": "127.0.0.1:7443"}`: правка файла в папке клиента появляется в папке сервера за 2 секунды, и обратно. `top` показывает 0.0% CPU у обоих процессов в покое.
- [ ] **Step 6:** Коммит `Add continuous client and server loops`.

### Task 13: Развёртывание и проверка с KeePassXC

**Files:**
- Create: `dist/systemd/lansync-server.service`, `dist/systemd/lansync-client.service`
- Modify: `README.md`

- [ ] **Step 1:** Юниты. Сервер системный: `After=network-online.target`, `ExecStart=/usr/local/bin/lansync server -c /etc/lansync/server.json`, `User=` задаёт владелец, `Restart=on-failure`. Клиент пользовательский: `ExecStart=%h/.local/bin/lansync client -c %h/.config/lansync/client.json`, `WantedBy=default.target`.
- [ ] **Step 2:** README на английском: назначение в двух предложениях; сборка (`go build ./cmd/lansync`, кросс-сборка для Linux); `keygen`; пример конфига сервера и клиента со всеми четырьмя видами правил; `server -init`; установка юнитов; настройки KeePassXC (атомарное сохранение оставить, «Automatically save non-data changes when locking database» выключить, «Automatically reload the database when modified externally» оставить); разбор конфликтной копии через «Database → Merge from database»; переезд с Syncthing по разделу спеки; известные ограничения из спеки. Прогнать self-check из no-ai-slop.
- [ ] **Step 3: Ручная проверка владельцем** (нужны Linux-сервер и Mac):
  1. На сервере запустить `watch.test` из задачи 10: все тесты проходят.
  2. Развернуть сервер и клиент на Mac, положить в папку копию базы KeePassXC.
  3. Добавить запись в KeePassXC на Mac: на сервере файл обновился за 2 секунды.
  4. Заменить файл на сервере другой версией при открытой и разблокированной базе на Mac: KeePassXC перечитывает её без диалога.
  5. Выключить VPN и Wi-Fi на Mac, изменить базу на Mac и подменить файл на сервере, включить сеть: рядом появилась `*.conflict-*.kdbx`, «Merge from database» собирает обе правки.
  6. В чужой сети: `lansync client -check` показывает пустой выбор, в журнале клиента нет попыток соединения.
- [ ] **Step 4:** Коммит `Add systemd units and README`.

---

## Не входит в этот план

- Приложение для строки меню macOS, включая чтение SSID через CoreWLAN. До него правила `wifi` на Mac не срабатывают; работают `vpn`, `subnet` и правило без условия.
- Android.
- Слияние конфликтов в один клик.
