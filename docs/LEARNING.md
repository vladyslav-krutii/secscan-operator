# Журнал навчання

Для кожної фази — поняття Go і Kubernetes, які використано, простими
словами, з посиланням на файл і рядок, де це видно. Читай файл поруч із
поясненням.

## Фаза 0 — каркас

### Go-модуль (`go.mod`)
**Модуль** — одна версійована одиниця Go-коду, як Python-пакет зі своїм
`pyproject.toml`. `go.mod` дає йому ім'я та версію Go:

- `module github.com/vladyslav-krutii/secscan-operator` — префікс шляху
  імпорту кожного пакета в репо.
- `go 1.27` — версія мови, під яку написаний код.
- `toolchain go1.27.4` — точний компілятор (як закріпити базовий
  Docker-образ за digest, тільки для компілятора).

`go.sum` — хеш кожної залежності, як lockfile з контрольними сумами. Якщо
код залежності зміниться, хеш не збіжеться і збірка впаде — захист ланцюжка
постачання безкоштовно (з'явився у Фазі 1 разом з cobra).

Документація: <https://go.dev/doc/modules/gomod-ref>, <https://go.dev/doc/toolchain>

### Пакети й теки
У Go **одна тека = один пакет**. `internal/version/` — це пакет `version`;
імпортується за шляхом `github.com/vladyslav-krutii/secscan-operator/internal/version`.

- `package main` + `func main()` = виконуваний файл (`cmd/secscan/main.go`).
- `internal/` перевіряє компілятор: імпортувати його може лише код цього
  модуля. `pkg/` — лише домовленість «публічне, можна імпортувати».

### Експортовані й неекспортовані імена
Ім'я з **великої літери** — експортоване (публічне): `version.String`,
`version.Version`. З малої — приватне для пакета. Ключових слів
`public`/`private` немає. Див. `internal/version/version.go`.

### Змінні під час збірки (`-ldflags -X`)
`internal/version/version.go:12` оголошує `var Version = "dev"`. Ціль
`build` у Makefile перезаписує її під час лінкування:
`-X github.com/.../internal/version.Version=v0.1.0`. Бінарник знає свою
версію без згенерованого файлу. Працює лише для змінних типу `string`.

### Тести: `_test.go` і table-driven тести
Файли `*_test.go` компілює тільки `go test`. Тест — це
`func TestXxx(t *testing.T)`. `internal/version/version_test.go` — типовий
**table-driven test**: слайс анонімних структур (кейси), цикл і
`t.Run(name, ...)`, щоб кожен кейс був іменованим підтестом
(`go test -run TestString/release ./internal/version`). `t.Cleanup`
відновлює глобальні змінні після тесту — як teardown фікстури в pytest.

Документація: <https://go.dev/wiki/TableDrivenTests>

### `strings.Cut` і обробка помилок (`hack/help/main.go`)
`before, after, found := strings.Cut(s, ":")` — функція в Go може
повертати кілька значень. Помилки — теж значення: `f, err := os.Open(...)`,
потім `if err != nil { ... }`. Винятків немає. `defer f.Close()` виконається,
коли функція завершиться — як блок `with` у Python.

### golangci-lint (`.golangci.yml`)
Один інструмент, що запускає багато лінтерів. Важливі для проєкту:
`bodyclose` (забув `resp.Body.Close()` → «витікають» з'єднання), `noctx`
(HTTP-запит без `context` → його не скасуєш), `errorlint` (порівнювати
помилки через `errors.Is`, а не `==`), `gosec` (запахи безпеки).

### Питання зі співбесіди
- *Навіщо комітити `go.sum`?* Він фіксує точний вміст (хеш) кожної
  залежності; збірки відтворювані, підмінений модуль буде відхилено.
- *`internal/` чи `pkg/`?* `internal/` перевіряє компілятор; `pkg/` — лише
  домовленість для коду, який можна імпортувати.
- *Як Go-бінарник знає свою версію?* `-ldflags "-X pkg.Var=value"` під час
  лінкування.

## Фаза 1 — API-клієнт `pkg/secscan` і CLI `secscan`

### Структури і JSON-теги (`pkg/secscan/types.go`)
`struct` — набір полів, як `dataclass`. Тег `` `json:"status_code"` ``
каже `encoding/json`, як поле називається в JSON. Поля `Value` і `Advice`
мають тип `*string` (вказівник, рядок 19): JSON `null` стає `nil`. Звичайний
`string` не відрізнив би «відсутнє» від «порожнього рядка».

### Методи і отримувач (`types.go:27`)
`func (r *ScanResult) MissingHeaders() []string` — метод на типі
`ScanResult`. `r` — «receiver», як `self` у Python. `*ScanResult` —
отримувач-вказівник: метод не копіює всю структуру.

### Власний тип і константи (`pkg/secscan/grade.go`)
`type Grade string` (рядок 10) — новий тип на основі `string`. Компілятор
не дасть випадково передати будь-який рядок туди, де очікують `Grade`.
`map[Grade]int` (рядок 22) — словник, щоб порівнювати оцінки.
`AtLeast` (рядок 41) «fail closed»: невідома оцінка ніколи не проходить
поріг — краще впасти, ніж пропустити.

### Помилки: sentinel, обгортання, `errors.Is` / `errors.As` (`pkg/secscan/errors.go`)
- **Sentinel** — помилка-змінна, з якою порівнюють: `ErrBlockedByPolicy`
  (рядок 18).
- `fmt.Errorf("...: %w", err)` **обгортає** помилку: додає контекст, але
  зберігає оригінал усередині (як `raise ... from exc`).
- `errors.Is(err, ErrBlockedByPolicy)` шукає sentinel у всьому ланцюжку
  обгорток. Тому `==` не підходить — лінтер `errorlint` це ловить.
- `*APIError` — власний тип помилки з полями (статус, `Detail`,
  `RetryAfter`). Метод `Unwrap()` (рядок 55) відкриває всередині sentinel —
  тож працюють і `errors.Is(err, ErrBusy)`, і
  `errors.As(err, &apiErr)` (дістати саму структуру; `client.go:177`).
- Будь-який тип з методом `Error() string` — це помилка. Це **інтерфейс**
  `error`: у Go тип реалізує інтерфейс автоматично, без `implements`.

Документація: <https://go.dev/blog/go1.13-errors>

### Functional options (`pkg/secscan/client.go:79`)
`type Option func(*Client)` — опція є функцією, яка налаштовує клієнт.
`New(baseURL, WithRateLimit(0), WithUserAgent("x"))` (рядок 120): спершу
безпечні значення за замовчуванням, потім опції по черзі. Так у Go роблять
«іменовані необов'язкові аргументи», яких у мові немає. `opts ...Option` —
variadic-параметр (як `*args`).

### `context.Context` — скасування й дедлайни
`ctx` передається першим аргументом у все, що може чекати: `Scan`
(рядок 157), `limiter.Wait(ctx)`, `http.NewRequestWithContext` (рядок 195).
Коли контекст скасовано (Ctrl+C, тайм-аут, контролер зупиняється), усе
припиняється одразу. `sleep` (рядок 278) чекає через `select` на два канали:
таймер або `ctx.Done()` — що настане першим. Без context цикл повторів
не можна було б перервати.

У CLI `signal.NotifyContext` (`cmd/secscan/main.go:18`) перетворює Ctrl+C
на скасування контексту, а `context.WithTimeout` у `internal/cli/scan.go`
дає команді загальний бюджет часу.

Документація: <https://go.dev/blog/context>

### HTTP-клієнт без витоків (`client.go:191`)
- `defer resp.Body.Close()` (рядок 209) — тіло відповіді треба закрити,
  інакше з'єднання не повернеться в пул (лінтер `bodyclose`).
- `io.LimitReader` (рядок 211) — читаємо не більше 1 MiB: зловмисний чи
  зламаний сервер не вичерпає пам'ять.
- `CheckRedirect` (рядок 135) повертає `http.ErrUseLastResponse` — редирект
  не виконується. Захист від SSRF у самому клієнті.

### Повтори з backoff (`client.go:162`)
`for attempt := 0; ; attempt++` — нескінченний цикл з лічильником; виходимо
через `return`. Для 429/503/504 чекаємо `Backoff.delay(attempt)`
(рядок 52): 1 с, 2 с, 4 с… з випадковим jitter (рядок 64). `Retry-After`
від сервера має пріоритет (рядок 177). Чому не «повторювати одразу»: це
DoS на власний сервіс, саме від цього захищає ліміт SecScan.

### Rate limiter — token bucket (`client.go:93`)
`rate.NewLimiter(rate.Every(6*time.Second), 1)`: «відро» на 1 токен, новий
токен кожні 6 с. `limiter.Wait(ctx)` блокує, доки токена немає. Так клієнт
сам ніколи не перевищить 10 запитів/хв.

### Конкурентність: `atomic` у тестах
httptest-сервер обробляє запити в окремих goroutine, тому лічильник
викликів у тестах — `atomic.Int32` (`client_test.go:102`): звичайний `int`
дав би data race. CI запускає тести з `-race`, який такі гонки знаходить.

### Тести з `httptest` (`pkg/secscan/client_test.go`)
`httptest.NewServer(handler)` піднімає справжній HTTP-сервер на випадковому
порту — клієнт ходить по мережі, але до фейкового SecScan. `newTestClient`
(рядок 33) — помічник; `t.Helper()` каже: при падінні показуй рядок у
тесті, а не в помічнику. `t.Cleanup(srv.Close)` — сервер зупиниться після
тесту. Перевіряємо поведінку, а не реалізацію: «скільки разів сервер
викликали», «який sentinel повернувся», «чи не пішли за редиректом на
169.254.169.254».

### cobra (`internal/cli/`)
- `cobra.Command` — команда з `Use`, `Args` (`cobra.ExactArgs(1)`),
  прапорцями й `RunE` (функція, що повертає помилку).
- `PreRunE` (`scan.go:37`) перевіряє прапорці **до** мережевого виклику:
  друкарська помилка → код 2, а не «сканування впало».
- `SilenceUsage` (`root.go:65`) — не друкувати довідку після кожної
  помилки виконання.
- Код виходу: `RunE` повертає `*exitError` з кодом, `Execute` (`root.go:95`)
  дістає його через `errors.As` (рядок 106). `main` викликає `os.Exit(code)`
  — лише в одному місці, бо `os.Exit` не виконує `defer`.
- `text/tabwriter` (`output.go:20`) вирівнює колонки таблиці.

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make verify
docker run -d --name secscan -p 127.0.0.1:8000:8000 secscan:local
make build
.\bin\secscan.exe scan https://github.com --fail-below B   # exit 0
.\bin\secscan.exe scan http://10.0.0.1                      # exit 3, BlockedByPolicy
.\bin\secscan.exe scan https://example.com -o sarif
docker rm -f secscan
```
`$LASTEXITCODE` у PowerShell показує код виходу останньої команди.

### Питання зі співбесіди
- *Чому `errors.Is`, а не `==`?* Помилку могли обгорнути через `%w`;
  `errors.Is` проходить увесь ланцюжок обгорток.
- *Як клієнт поважає rate limit сервера?* Token bucket на клієнті (10/хв,
  burst 1) + експоненційний backoff з jitter на 429/503/504 + `Retry-After`.
  Якщо сервер просить чекати довше за 30 с — повертаємо помилку і даємо
  контролеру зробити requeue, замість блокувати worker.
- *Що буде, якщо SecScan заблокував ціль?* `ErrBlockedByPolicy`, без
  повторів і без обходу. CLI виходить з кодом 3, оператор поставить
  condition `BlockedByPolicy`.
- *Навіщо `context` у кожній функції, що чекає?* Щоб скасування (Ctrl+C,
  тайм-аут, зупинка контролера) зупиняло роботу одразу, а не після всіх
  повторів.
- *Чому клієнт не йде за редиректами?* API ніколи не редиректить; редирект
  від підробленого endpoint міг би спрямувати запит на внутрішню адресу
  (SSRF з боку оператора).
- *Як тестувати HTTP-клієнт без мережі?* `httptest.NewServer` — справжній
  сервер на localhost з потрібними відповідями.

## Фаза 2 — CRD `HeaderScan` (kubebuilder)

### Що таке CRD і оператор — аналогія
Kubernetes — це база даних об'єктів (Pod, Service, Ingress) плюс
**контролери**, які доводять реальність до описаного стану. **CRD**
(CustomResourceDefinition) додає в цю базу *новий тип* об'єктів — у нас
`HeaderScan`. Після встановлення CRD працюють `kubectl get headerscans`,
RBAC, `kubectl explain` — як для вбудованих типів. **Оператор** = CRD +
контролер, що розуміє цей тип. Аналогія: CRD — нова форма-бланк у
держустанові, контролер — працівник, який обробляє заповнені бланки.

Документація: <https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/>

### Spec і Status
- `spec` — **що хоче користувач** (URL, інтервал, мінімальна оцінка).
  Пише людина або GitOps.
- `status` — **що побачив контролер** (оцінка, бал, умови). Пише лише
  оператор.

`+kubebuilder:subresource:status` (`api/v1alpha1/headerscan_types.go:132`)
робить status окремим під-ресурсом `/status`: звичайний `update` змінює
тільки spec, а status — тільки `update headerscans/status`. Тому в RBAC це
два різні права, і користувач з правом редагувати HeaderScan **не може
підробити оцінку A**. Це перевіряє тест
`TestStatusCannotBeSetThroughMainResource` (`api/v1alpha1/validation_test.go:162`).

### Маркери `+kubebuilder:...` → YAML
Коментарі-маркери в Go-коді — вхід для генератора **controller-gen**:
- `make generate` пише `zz_generated.deepcopy.go` (методи копіювання);
- `make manifests` пише CRD (`config/crd/bases/secscan.dev_headerscans.yaml`)
  і ClusterRole (`config/rbac/role.yaml`).

Згенеровані файли не редагують руками: змінюють маркер і перегенеровують.
CI перевіряє, що згенеровані файли актуальні (`git diff --exit-code`).

### Валідація: OpenAPI-схема + CEL
API-сервер відхиляє невалідний об'єкт **до того**, як його побачить
контролер. Два рівні:
1. **OpenAPI-схема** — прості правила: `Enum=A;B;C;D;F` (рядок 21),
   `MinLength`, `MaxLength`, `Pattern`, `Minimum`/`Maximum`, `default`.
2. **CEL** (Common Expression Language) — `XValidation:rule=...` (рядки
   34–37 і 47): маленькі вирази, які обчислює API-сервер. Наприклад
   `isURL(self)`, `url(self).getScheme() in ['http','https']`,
   `duration(self) >= duration('5m')`. `self` — значення поля.

Це та сама мова CEL, що в Kyverno `ValidatingPolicy` у лабі і в
Kubernetes `ValidatingAdmissionPolicy` — одна навичка на три місця.

Чому `!isURL(self) || ...` (рядок 35): якщо рядок не URL, функція `url()`
впаде з помилкою; так правило пропускає цей випадок, а про невалідний URL
повідомляє перше правило — користувач бачить зрозуміле повідомлення.

`Type=string` (рядок 45) потрібен, бо `metav1.Duration` — Go-структура, і
controller-gen без підказки не знає, що в JSON це рядок `"1h"`.

Документація: <https://kubernetes.io/docs/reference/using-api/cel/>,
<https://book.kubebuilder.io/reference/markers/crd-validation>

### Conditions — стандартний спосіб показати стан
`Conditions []metav1.Condition` з `+listType=map` і `+listMapKey=type`
(рядок 99): список, де кожен `type` зустрічається один раз (Ready,
Degraded, BlockedByPolicy). У кожної умови є `status` (True/False/Unknown),
`reason` (CamelCase, для машин), `message` (для людей) і
`lastTransitionTime`. Константи типів і причин — рядки 109–128. Так роблять
вбудовані ресурси (`kubectl describe deployment` → Conditions), тож
`kubectl wait --for=condition=Ready hs/github` працюватиме «з коробки».

### `omitempty` vs `omitzero` — баг, який знайшов тест
`json:"interval,omitempty"` **не** пропускає структуру, навіть порожню.
`metav1.Duration{}` серіалізувався як `"0s"`, API-сервер бачив явне
значення, default `1h` не застосовувався, а CEL-правило «≥ 5m» відхиляло
об'єкт. `omitzero` (рядок 53, Go 1.24+) пропускає нульове значення будь-
якого типу. Урок: тест проти справжнього API-сервера ловить те, чого
unit-тест Go-структури ніколи б не побачив.

`Score *int32` (рядок 74) — вказівник з тієї ж причини, що й у Фазі 1:
0 — справжній бал, `nil` — «ще не сканували».

### Scheme і DeepCopy
- **Scheme** (`cmd/main.go:35`) — словник «Go-тип ↔ apiVersion/kind».
  `AddToScheme` (рядки 40–41) реєструє вбудовані типи і наш HeaderScan.
  Без цього клієнт не знав би, як перетворити JSON з API на
  `*HeaderScan`. `+groupName=secscan.dev` (`api/v1alpha1/groupversion_info.go:9`)
  задає групу.
- **DeepCopy** (`api/v1alpha1/zz_generated.deepcopy.go:38`): об'єкти з
  кешу контролера спільні; змінювати їх напряму не можна, тільки копію.
  controller-gen пише ці методи за нас, а `DeepCopyObject` робить
  HeaderScan `runtime.Object` — інтерфейсом, який вимагає вся бібліотека.

### Printer columns і short name
`+kubebuilder:printcolumn` (рядки 134–140) — колонки `kubectl get hs`:
URL, Grade, Score, Min, Ready, Last Scan, Age. JSONPath
`.status.conditions[?(@.type=="Ready")].status` дістає статус умови Ready.
`shortName=hs` (рядок 133) дає `kubectl get hs`.

### RBAC-маркери
`+kubebuilder:rbac:...` (`internal/controller/headerscan_controller.go:31-32`)
→ `config/rbac/role.yaml`. Лише `get/list/watch` на HeaderScan і
`get/update/patch` на `headerscans/status`. Найменші привілеї з першого
дня: зламаний контролер не зможе видаляти чужі HeaderScan.

### Manager (`cmd/main.go`)
`ctrl.NewManager` (рядок 86) — «серце» controller-runtime: спільний кеш
(informers), клієнт, метрики, health-проби, leader election. Контролери
реєструються в ньому (`SetupWithManager`; `For(&HeaderScan{})` означає
«буди мене при зміні HeaderScan»). `SetupSignalHandler` (рядок 118)
скасовує context на SIGTERM, коли Kubernetes зупиняє под.

### envtest — справжній API-сервер у тестах
`internal/testenv/testenv.go:71` запускає **справжні** бінарники
kube-apiserver і etcd (їх завантажує `make setup-envtest`) і встановлює CRD
з `config/crd/bases` (рядок 87). Немає kubelet і контролерів — поди не
запускаються, але валідація, defaults і `/status` працюють як у кластері.
`TestMain` (`api/v1alpha1/validation_test.go:30`) запускає його **один
раз** на пакет.

`apierrors.IsInvalid(err)` (рядок 116) перевіряє, що API-сервер відповів
422 Invalid. Тест з `unstructured` (рядок 127) надсилає «сирий» JSON, як
`kubectl` з YAML з помилкою, бо через Go-тип рядок `"1 hour"` у Duration не
передати.

### Інструменти через `go tool` (Go 1.24+)
Блок `tool (...)` у `go.mod` (рядок 114) фіксує версії controller-gen і
setup-envtest; хеші — у `go.sum`. `go tool controller-gen ...` збирає і
запускає саме цю версію. Без глобальних встановлень і «у мене працює».

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make test                     # unit + envtest (перший раз качає ~100 МБ)
go test ./api/... -run TestInvalidSpecsAreRejected -v
make generate manifests       # не має змінити жодного файлу
git status --short
Select-String -Path config\crd\bases\secscan.dev_headerscans.yaml -Pattern "rule:"
```

### Питання зі співбесіди
- *Чим spec відрізняється від status і навіщо status subresource?* Spec —
  бажаний стан від користувача, status — спостережений стан від
  контролера. Subresource розділяє їх на рівні API і RBAC: право змінити
  spec не дає права змінити status.
- *Де валідувати CR: CEL чи webhook?* CEL, коли достатньо даних самого
  об'єкта: працює в API-сервері, без окремого сервісу, сертифікатів і
  точки відмови. Webhook — коли потрібні зовнішні дані або мутація.
- *Чому CRD не блокує приватні IP?* Рішення про SSRF має бути в одному
  місці — в SecScan, який резолвить DNS і перевіряє кожен редирект. Копія
  в CEL була б неповною і давала б хибне відчуття безпеки.
- *Що таке conditions і чому не просто поле `phase`?* Кілька незалежних
  аспектів (Ready, Degraded, BlockedByPolicy), кожен з причиною, текстом і
  часом переходу. Так радять Kubernetes API conventions, і це працює з
  `kubectl wait`.
- *Навіщо DeepCopy?* Об'єкти з кешу спільні між goroutine; змінювати
  можна лише глибоку копію, інакше зіпсуєш кеш для всіх.
- *Що таке envtest?* Справжні kube-apiserver + etcd без kubelet —
  інтеграційні тести CRD і контролерів без кластера.

## Фаза 3 — контролер (reconcile loop)

### Reconcile — аналогія з термостатом
Термостат не пам'ятає, *чому* в кімнаті холодно. Він щоразу дивиться на
поточну температуру і бажану, і діє. Так само `Reconcile`
(`internal/controller/headerscan_controller.go:72`): його викликають з
будь-якої причини (створили об'єкт, змінили, сплив таймер, оператор
перезапустився), а він просто дивиться на об'єкт і вирішує, що робити. Це
називається **level-triggered** (за станом), на відміну від
**edge-triggered** (за подією). Перевага: пропущена подія нічого не
ламає — наступний виклик усе виправить.

Крок за кроком:
1. `r.Get` (рядок 76) читає об'єкт з кешу. Якщо його видалили —
   `client.IgnoreNotFound` (рядок 78): не помилка, просто нічого робити.
2. Чи змінився spec? `observedGeneration != generation` (рядок 82).
3. Якщо ціль заблокована і spec той самий — нічого (рядок 88).
4. Якщо час ще не настав — `RequeueAfter` на залишок (рядок 91).
5. Сканування з тайм-аутом (рядок 100), запис статусу (рядок 109).

### `ctrl.Result` — як контролер планує майбутнє
- `ctrl.Result{RequeueAfter: time.Hour}` — «поклич мене через годину».
  Так працює періодичне сканування без cron.
- `return ctrl.Result{}, err` (рядок 115) — помилка: controller-runtime сам
  повторить з експоненційним backoff (5 мс, 10 мс … до ~16 хв).
- `ctrl.Result{}` без помилки — «нічого не плануй» (заблокована ціль).

### generation і observedGeneration
`metadata.generation` збільшує **API-сервер** при кожній зміні `spec`
(зміни status і metadata його не чіпають). Контролер записує в
`status.observedGeneration`, для якої версії spec він порахував статус.
Різні числа = «spec змінився, статус застарів». Стандартний патерн
Kubernetes: `kubectl get deploy -o yaml` показує те саме.

### Чому DeepCopy + Patch (рядки 98 і 109)
Об'єкт з кешу informer-а спільний для всіх goroutine — його не можна
змінювати. `hs` отримано через `Get` (копія), а `base := hs.DeepCopy()`
запам'ятовує стан «до». `client.MergeFrom(base)` обчислює різницю, і на
сервер іде лише змінена частина status. На відміну від `Update`, немає
конфлікту, якщо користувач у цю мить редагував spec.

### Conditions і `meta.SetStatusCondition` (рядки 202–218)
`meta.SetStatusCondition` додає або оновлює умову за `type` і змінює
`lastTransitionTime` **лише** коли змінився `status` (True → False).
Тому «з якого часу Degraded?» має правдиву відповідь; це перевіряє
`TestLastTransitionTimeOnlyChangesOnFlip` (тест, рядок 300). Три стани:
`True`, `False`, `Unknown` — останній для «SecScan недоступний, не знаємо»
(рядок 165).

### Events (рядок 226)
`Recorder.Eventf(obj, related, type, reason, action, note)` створює об'єкт
Event, видимий у `kubectl describe hs github` і `kubectl get events`.
`Normal` — усе гаразд, `Warning` — щось не так. Однакові події API-сервер
агрегує (лічильник замість дублів). RBAC — `events.k8s.io` `create;patch`
(рядок 63).

### Інтерфейси в Go — для тестів (рядок 44)
```go
type Scanner interface {
    Scan(ctx context.Context, target string) (*secscan.ScanResult, error)
}
```
`*secscan.Client` має такий метод, тож **автоматично** реалізує інтерфейс
(без `implements`). У тестах `fakeScanner` (`suite_test.go:39`) теж його
реалізує. Правило Go: «приймай інтерфейси, повертай структури», і
інтерфейс оголошує той, хто його *використовує* (контролер), а не той, хто
реалізує.

`Now func() time.Time` (рядок 55) — функція як поле структури. У проді
`nil` → `time.Now`, у тестах `fakeClock.Now` (`suite_test.go:68`): «минула
година» — це `clock.Advance(time.Hour)`, тест триває мілісекунди.

### `sync.Mutex` у фейках (`suite_test.go:48`)
У `TestManagerEndToEnd` контролер викликає фейк зі своєї goroutine, а тест
читає лічильник зі своєї. `mu.Lock()` / `defer mu.Unlock()` не дає їм
одночасно писати й читати (data race). `go test -race` у CI це перевіряє.

### Predicate (рядок 274)
`GenerationChangedPredicate` пропускає Update-події лише якщо змінився
`generation`. Наш власний запис status теж створює подію Update — без
фільтра контролер будив би себе сам після кожного запису.

### Manager у тесті (`manager_test.go:23`)
Тест запускає справжній manager у goroutine (`go func() { done <- mgr.Start(ctx) }()`,
рядок 60) і чекає через `eventually` (рядок 84), бо контролер працює
асинхронно. `cancel()` зупиняє manager, `<-done` чекає, поки він справді
завершиться. Це перевіряє «склейку»: watch → черга → Reconcile → HTTP →
status, без ручного виклику Reconcile.

### Захист SecScan від оператора
- Один `secscan.Client` на весь оператор (`cmd/main.go:113`) = один rate
  limiter (10/хв) на всі HeaderScan.
- Короткі повтори в клієнті (`WithRetries(2, …)`, рядок 116), довгі — через
  `RequeueAfter`.
- Мінімум 30 с між спробами після помилки, `interval` ≥ 5 хв у CRD.
- Заблокована ціль не повторюється (`TestReconcileBlockedByPolicy`, тест
  рядок 160).

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make test
go test ./internal/controller/ -run TestReconcileBlockedByPolicy -v
go test ./internal/controller/ -run TestManagerEndToEnd -v
```

### Питання зі співбесіди
- *Що таке level-triggered reconcile?* Контролер щоразу порівнює бажаний і
  фактичний стан, а не реагує на конкретну подію. Пропущена подія не
  страшна; функція має бути ідемпотентною.
- *Як зробити періодичну дію в операторі?* `RequeueAfter`, а розклад
  зберігати в status (`nextScanTime`), щоб пережити перезапуск.
- *Чим `RequeueAfter` відрізняється від повернення помилки?* Помилка —
  backoff з workqueue і лічильник помилок у метриках; `RequeueAfter` —
  заплановане повернення, не помилка.
- *Навіщо `observedGeneration`?* Щоб розрізнити «статус актуальний» і
  «spec змінили, контролер ще не обробив». Використовується в
  `kubectl rollout status` і `kubectl wait`.
- *Чому Ready=Unknown, коли SecScan недоступний?* Немає даних про ціль;
  False дав би хибні алерти по всіх цілях одночасно.
- *Чому не сканувати заблоковану ціль повторно?* Результат не зміниться, а
  кожна спроба — хибний сигнал безпеки в логах і метриках SecScan.
- *Update чи Patch для status?* Patch з MergeFrom — лише різниця, без
  конфлікту версій при паралельному редагуванні spec.

## Фаза 4 — автовиявлення Ingress

### Ідея
Замість того щоб писати HeaderScan вручну, власник застосунку ставить на
свій Ingress анотацію `secscan.dev/scan: "true"` (рядок 39 у
`internal/controller/ingress_controller.go`), і оператор сам створює
HeaderScan на кожен хост. Аналогія: cert-manager так само дивиться на
Ingress з анотацією і сам створює Certificate.

### Два контролери, один manager
`IngressReconciler` стежить за Ingress і **створює** HeaderScan.
`HeaderScanReconciler` (Фаза 3) стежить за HeaderScan і **сканує**. Вони не
викликають один одного напряму — спілкуються через API-сервер: перший
пише об'єкт, другий отримує watch-подію. Кожен контролер робить одну
річ — так їх легко тестувати окремо. `cmd/main.go:135` реєструє другий
контролер, якщо не вимкнено `--enable-ingress-discovery`.

### Reconcile = «бажане мінус фактичне»
`Reconcile` рахує **бажаний** набір імен (`desired`), потім:
1. для кожного бажаного — `CreateOrUpdate` (рядок 161);
2. усе наше, чого немає в бажаному, — видалити (`deleteLeftovers`, рядок 219).

Це той самий принцип, що в Deployment → ReplicaSet → Pod, і в
`kubectl apply --prune`.

### `controllerutil.CreateOrUpdate` (рядок 161)
Отримує об'єкт (або бере порожній), викликає твою функцію-«мутатор», яка
виставляє поля, і робить `Create`, якщо об'єкта немає, або `Update`, лише
якщо щось змінилося. Повертає, що сталося (`Created`, `Updated`,
`Unchanged`). Функція, передана як аргумент і яка змінює `hs` ззовні, — це
**замикання** (closure): вона бачить змінні `ing`, `t`, `hs` з
навколишньої функції.

### ownerReferences і garbage collector
`SetControllerReference(ing, hs, scheme)` (рядок 170) записує в
`hs.metadata.ownerReferences` посилання на Ingress (kind, name, **UID**,
`controller: true`). Коли Ingress видаляють, garbage collector Kubernetes
сам видаляє всі об'єкти, що на нього посилаються (каскадне видалення).
Тому при видаленні Ingress контролер нічого не робить (рядок 74).

У envtest garbage collector-а немає (немає kube-controller-manager), тому
тест перевіряє наявність ownerReference, а не саме видалення — його
перевірить e2e на kind у Фазі 6.

Документація: <https://kubernetes.io/docs/concepts/architecture/garbage-collection/>

### Баг безпеки, знайдений тестом (рядок 167)
`SetControllerReference` відмовляє, лише якщо в об'єкта **вже є інший**
контролер-власник. HeaderScan, створений людиною (власника немає),
він «усиновив» би, а `CreateOrUpdate` переписав би його spec. Тобто
користувач з правом редагувати Ingress міг би перехопити чужий HeaderScan,
вгадавши ім'я. Виправлення: якщо об'єкт уже існує
(`ResourceVersion != ""`) і ним керує не цей Ingress — відмова. Тест
`TestIngressDoesNotTakeOverForeignHeaderScan` (`ingress_controller_test.go:201`).

Так само при видаленні (рядок 233): не довіряємо лише мітці (її може
поставити будь-хто), перевіряємо `metav1.IsControlledBy`.

### Детерміновані імена й хеш (рядок 143)
`sha256.Sum256([]byte(host))` (рядок 144) повертає масив `[32]byte`;
`sum[:5]` — **зріз** (slice) перших 5 байтів, `hex.EncodeToString` робить
з них 10 hex-символів. Те саме введення — те саме ім'я, тому повторний
reconcile знаходить той самий об'єкт, а не створює новий. Хеш також
гарантує валідне ім'я навіть для дивних хостів.

### Map як множина
`seen := map[string]bool{}` (рядок 114 і далі) — у Go немає типу set;
`map[string]bool` з `if seen[h]` — стандартний прийом (відсутній ключ дає
`false`). `slices.SortFunc` впорядковує результат, щоб порядок не залежав
від порядку в Ingress.

### Кілька помилок: `errors.Join` (рядки 96, 242)
Якщо один хост не вдався (погана анотація), інші все одно обробляються, а
всі помилки повертаються разом через `errors.Join`. controller-runtime
повторить reconcile з backoff.

### Predicates для Ingress (рядок 257)
Зміна анотації **не** збільшує `metadata.generation` (generation росте
лише від spec). Тому `predicate.Or(GenerationChangedPredicate{},
AnnotationChangedPredicate{})`: реагуємо на зміну хостів/TLS **або**
анотацій. `Owns(&HeaderScan{})` (рядок 264) — якщо хтось видалить наш
HeaderScan, Ingress буде reconciled і HeaderScan відновиться.

### RBAC (рядки 60–61)
Додано `get/list/watch` на `networking.k8s.io/ingresses` і
`create/update/patch/delete` на `headerscans`. Це ширше, ніж у Фазі 3, — і
саме тому автовиявлення можна вимкнути прапорцем; у Фазі 6 права
розділимо.

### Тест і `-count=3`
`go test -count=3` запускає тести тричі в одному процесі — так ловлять
«плаваючі» тести. Перший прогін знайшов, що імена контролерів реєструються
глобально; тестовий manager отримав `SkipNameValidation`
(`manager_test.go:50`).

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make test
go test ./internal/controller/ -run "TestIngress" -v
go test ./internal/controller/ -count=3
```

### Питання зі співбесіди
- *Як оператор прибирає за собою?* ownerReferences → garbage collector при
  видаленні власника; для «власник живий, але ресурс уже не потрібен» —
  явне видалення в reconcile (desired − actual).
- *Чим label відрізняється від ownerReference для визначення «моє»?*
  Мітку може поставити будь-хто з правом edit; ownerReference містить UID
  власника. Безпечно — перевіряти обидва.
- *Що таке adoption і чому він небезпечний?* Контролер «забирає» існуючий
  об'єкт без власника. Без перевірки це дає перехопити чужий ресурс через
  збіг імені.
- *Чому зміна анотації не запускає контролер з GenerationChangedPredicate?*
  generation росте лише від зміни spec; анотації — metadata.
- *Як зробити reconcile ідемпотентним?* Детерміновані імена, явні значення
  полів (без покладання на server-side defaults), `CreateOrUpdate`, що пише
  лише при реальній різниці.

## Фаза 5 — метрики, алерти, дашборд

### Як це складається разом — аналогія
Оператор — це термометр з табло (`/metrics`): він лише **показує** числа.
Prometheus — черговий, який кожні 30 с переписує показники в журнал
(pull-модель: Prometheus сам ходить по метрики). Правила алертів — інструкція
черговому «якщо X довше 5 хв — підніми тривогу». Grafana — екран, що малює
журнал графіками. ServiceMonitor — записка черговому «ось адреса термометра».

### Типи метрик (`internal/controller/metrics.go`)
- **Gauge** — значення, що ходить вгору-вниз: оцінка, бал, «заблоковано»
  (рядок 42). Як спідометр.
- **Counter** — тільки росте: `scans_total` (рядок 72). Цікаве не значення,
  а швидкість: `rate(scans_total[5m])`. Як одометр.
- **Histogram** — розподіл тривалостей по «кошиках» (`Buckets`, рядок 81).
  З нього `histogram_quantile(0.95, …)` дає p95 затримки.

`*Vec` — та сама метрика з мітками (labels): `GaugeVec` з
`namespace/name/url` — окрема серія на кожен HeaderScan.

### Реєстрація і `init()` (рядок 85)
`func init()` виконується автоматично при завантаженні пакета, до `main`.
`metrics.Registry.MustRegister` додає наші метрики в registry
controller-runtime — тому вони з'являються на тому самому `/metrics`, що й
вбудовані `controller_runtime_reconcile_total` тощо. `Must…` — панікує при
помилці (дублікат імені): краще впасти при старті, ніж тихо не мати метрик.
Рядок 92 заздалегідь створює всі значення `result` з нулем.

### Чому оцінка — число (рядок 97)
Prometheus зберігає лише числа (float64). A=5 … F=1 дає порівняння
`grade < min_grade` прямо в запиті. Grafana перетворює числа назад на
літери (value mappings у дашборді).

### Життєвий цикл серій
- Gauges виставляються **зі status** при кожному reconcile
  (`headerscan_controller.go:96,100,128`) — після рестарту оператора
  метрики одразу правильні, без нового сканування.
- `DeletePartialMatch` (рядок 123) прибирає всі серії HeaderScan, коли його
  видалили (`headerscan_controller.go:82`) або змінили URL — інакше Grafana
  вічно показувала б «привид».
- Немає оцінки → немає серії (рядок 152). Відсутні дані ≠ 0, тож алерт не
  спрацює на заблокованій цілі.

### Тести метрик (`metrics_test.go`)
Метрики — глобальні змінні, спільні для всіх тестів у процесі. Тому тест
шукає саме серію свого HeaderScan: `g.Collect(ch)` (рядок 26) віддає всі
серії в канал, тест фільтрує за мітками. Для лічильників —
`testutil.ToFloat64` до і після (рядок 48): перевіряємо **приріст**, а не
абсолютне значення.

### PromQL у правилах (`config/monitoring/prometheus-rules.yaml`)
- `a < on (namespace, name, url) b` (рядок 20) — порівняти дві метрики,
  зіставляючи серії лише за цими мітками (vector matching).
- `for: 5m` (рядок 24) — умова має триматися 5 хв, перш ніж алерт стане
  `firing` (до того він `pending`). Захист від разових «стрибків».
- `unless` (рядок 58) — «окрім тих, що є праворуч»: застарілі, **окрім**
  заблокованих.
- `increase(counter[30m])` — на скільки виріс лічильник за 30 хв.

### Unit-тести алертів: `promtool test rules`
`config/monitoring/tests/alerts_test.yaml` задає вхідні серії
(`'2x10'` = значення 2 десять кроків, `'0+1x60'` = 0,1,2,…) і очікує, які
алерти будуть firing на певній хвилині — з точними мітками й текстом.
Тести перевіряють і «мовчання»: оцінка A, ціль без оцінки, заблокована
ціль, `for` ще не минув. `make test-alerts` запускає promtool з образу
Prometheus, закріпленого за digest (та сама команда в CI).

`hack/promrules` розгортає `spec` PrometheusRule у звичайний файл правил:
джерело правди одне, promtool не знає про Kubernetes-обгортку.

### ServiceMonitor і RBAC до `/metrics`
`config/monitoring/servicemonitor.yaml`: Prometheus Operator перетворює
його на scrape-конфіг. Endpoint метрик захищений: Prometheus надсилає свій
ServiceAccount-токен, manager перевіряє його (TokenReview) і питає RBAC
(SubjectAccessReview «чи можна get /metrics»). Тому потрібен
ClusterRoleBinding (`metrics-reader-binding.yaml`). `honorLabels: true`
(рядок 31) зберігає нашу мітку `namespace` (інакше стала б
`exported_namespace`). `insecureSkipVerify` (рядок 26) — компроміс,
пояснений у D5.6.

### Дашборд як код
Дашборд — JSON у репо. Kustomize `configMapGenerator`
(`config/monitoring/kustomization.yaml:19`) загортає його в ConfigMap з
міткою `grafana_dashboard: "1"` (рядок 26). Sidecar-контейнер біля
Grafana стежить за такими ConfigMap у всіх namespace і сам завантажує
дашборд — без ручного імпорту і без кліків. Змінна `${datasource}` робить
дашборд незалежним від конкретного Prometheus.

### Моніторинг у лабі (`k8s-attack-defense-lab/cluster/monitoring/`)
kube-prometheus-stack = Prometheus Operator + Prometheus + Grafana одним
Helm-чартом. Встановлюється `make monitoring` у namespace з PSA
`restricted`. Вимкнено node-exporter: йому потрібні `hostNetwork`,
`hostPID`, `hostPath` — це рівень `privileged`, а лаба побудована саме
для того, щоб такого не було.

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make test
make test-alerts                      # потрібен Docker Desktop
kubectl kustomize config/monitoring   # ServiceMonitor, PrometheusRule, RBAC, ConfigMap
```
У лабі (Kali): `make cluster monitoring`, потім
`kubectl apply -k <шлях до secscan-operator>/config/monitoring` і
`make grafana` → http://localhost:3000, тека SecScan.

### Питання зі співбесіди
- *Counter чи gauge для кількості сканувань?* Counter (тільки росте),
  а аналізують `rate()`/`increase()`; після рестарту процесу counter
  скидається, і `rate` це коректно обробляє.
- *Що таке кардинальність і чому мітка `url` прийнятна?* Кількість серій =
  добуток значень міток. Одна серія на HeaderScan — сотні, не мільйони.
  Ніколи не кладіть у мітки необмежені значення (ID запиту, IP клієнта).
- *Як тестувати алерти?* `promtool test rules`: синтетичні серії + очікувані
  алерти; перевіряти і спрацювання, і мовчання.
- *Навіщо `for:` в алерті?* Щоб короткий стрибок не будив людину вночі.
- *Як захищено `/metrics`?* HTTPS + bearer token; manager робить
  TokenReview і SubjectAccessReview; доступ — лише з ClusterRole на
  non-resource URL `/metrics`.
- *Чому відсутня серія краща за 0 для «ще не оцінено»?* 0 означав би
  «оцінка нижча за F» і запустив би алерт; відсутні дані порівняння просто
  не дають.

### Урок з CI: права файлу і контейнер
Перший CI-прогін Фази 5 упав: `promtool` не зміг прочитати
`bin/alerts.rules.yaml` («permission denied»). Файл створювався з правами
`0600` (читати може лише власник — користувач CI-раннера), а promtool у
контейнері працює від користувача `nobody`. На Windows Docker Desktop
права файлів не перевіряє, тому локально все проходило. Виправлення —
`0644` у `hack/promrules/main.go`: правила не секретні. Урок: «у мене
працює» на Windows не доводить, що працює на Linux; саме тому CI на
Linux запускає ті самі команди.

## Фаза 6 — безпека розгортання і ланцюжок постачання

### Шари захисту — аналогія з банком
- **PSA restricted** — охорона на вході в будівлю: не пустить «в робі»
  (root, привілеї, хост-доступ), хоч би хто ти був.
- **Kyverno + підпис** — перевірка посвідчення: пройде лише той, у кого
  документ видав *конкретний* відділ (наш `release.yml`), а не просто
  «якийсь справжній документ».
- **RBAC** — ключі від конкретних кімнат, а не майстер-ключ.
- **NetworkPolicy** — коридори: з кабінету оператора можна пройти лише до
  DNS, SecScan і API-сервера.
- **Сканери в CI** — рентген багажу перед тим, як щось занесуть.

### Під (`config/manager/manager.yaml`)
- `runAsNonRoot`, `runAsUser: 65532` — distroless «nonroot».
- `readOnlyRootFilesystem: true` — процес не може записати файл, отже не
  може й залишити бекдор. Сертифікат метрик controller-runtime тримає в
  пам'яті (перевірено в коді `metrics/server`), тож це не заважає.
- `allowPrivilegeEscalation: false`, `capabilities: drop: [ALL]`,
  `seccompProfile: RuntimeDefault` — це вимоги PSA restricted.

### NetworkPolicy: default deny + три дозволи (`config/network-policy/`)
1. `default-deny-all` з `podSelector: {}` і обома типами — все заборонено.
2. Ingress `:8443` лише з подів Prometheus у namespace monitoring.
3. Egress: kube-dns `:53`, поди SecScan `:8000`, API-сервер `:6443`.

**Дві тонкощі, які легко пропустити:**
- *Порт після DNAT.* Под ходить на Service `secscan:80`, але політика бачить
  уже под `:8000`. Те саме з API: не `10.96.0.1:443`, а `172.19.0.3:6443`.
  Тому `hack/render-overlay.sh` підставляє реальний IP ендпоінта.
- *AND проти OR.* `namespaceSelector` і `podSelector` в **одному** елементі
  `from`/`to` — обидві умови разом. У двох елементах — будь-яка з них.

Перевірка зсередини поду без shell: `kubectl debug --profile=restricted
--image=busybox` додає **ефемерний контейнер**, що ділить мережевий
namespace поду, — і NetworkPolicy діють на нього так само.

### Помилка kustomize, знайдена живцем
`namespace: secscan` у `base/kustomization.yaml` діє лише на ресурси
*бази*. Компонент, підключений в оверлеї, свою NetworkPolicy поклав у
`default`. `kubectl apply` чесно писав «created», а доступу не було.
Урок: після деплою перевіряти результат (`kubectl get netpol -A`), а не
вихід команди.

### RBAC (docs/RBAC.md)
- ClusterRole — права в усіх namespace; Role — лише в одному (leader
  election живе в namespace оператора).
- `headerscans/status` — окремий **підресурс** з окремим правом.
- `kubectl auth can-i <verb> <resource> --as=system:serviceaccount:<ns>:<sa>`
  — перевірка «від імені» ServiceAccount. Підступ: `headerscans.secscan.dev/finalizers`
  kubectl розібрав неправильно і сказав `yes`; з `--subresource=finalizers`
  — правильне `no`. Перевіряй перевірку.

### Ланцюжок постачання: keyless-підпис (Sigstore)
1. Тег `v*` запускає `.github/workflows/release.yml`.
2. GitHub видає workflow OIDC-токен («я — release.yml репо X на тегу Y»).
3. Cosign обмінює його у **Fulcio** на короткоживучий сертифікат з цією
   ідентичністю й підписує digest образу.
4. Підпис записується в **Rekor** — публічний журнал прозорості.
5. Kyverno перед допуском поду перевіряє: підпис дійсний, сертифікат від
   Fulcio, ідентичність відповідає регулярці, запис є в Rekor.

Приватного ключа немає взагалі. Довіра — не «у кого ключ», а «хто підписав
і хто за це поручився». Тому образ SecScan, **справжньо** підписаний, але
іншим workflow, відхиляється (`expected SAN value to match regex …`).

`verifyDigest: true` — лише за digest: тег можна пересунути на інший
вміст, digest — ні.

### GoReleaser (`.goreleaser.yaml`)
`builds` (manager + CLI), `archives`, `sboms` (Syft → SPDX JSON),
`checksum`, `signs` (cosign sign-blob checksums), `dockers_v2` (buildx,
amd64+arm64, SBOM-атестація), `docker_signs` (cosign sign за digest).
`goreleaser release --snapshot --clean --skip=sign,publish` — пробний
прогін локально, нічого не публікує.

### Сканери і що кожен ловить
| Інструмент | Що шукає |
|---|---|
| gitleaks | секрети в **усій історії** git, не лише в поточних файлах |
| govulncheck | відомі CVE, і лише ті, що на **досяжному** шляху виклику |
| gosec | небезпечні патерни в Go (G304 шлях з змінної, G404 слабкий rand…) |
| trivy fs | вразливі залежності, секрети у файлах |
| trivy config | misconfig у маніфестах і Dockerfile (KSV-…, DS-…) |
| trivy image | CVE в пакетах образу |

govulncheck на старті фази знайшов 8 досяжних вразливостей у транзитивних
модулях — виправлено оновленням (`go get module@latest`, потім тести).

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
make security        # потрібні trivy і gitleaks (scoop install trivy gitleaks)
cosign verify ghcr.io/vladyslav-krutii/secscan-operator:0.1.0-rc.1 `
  --certificate-identity-regexp '^https://github\.com/vladyslav-krutii/secscan-operator/\.github/workflows/release\.yml@refs/tags/v' `
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```
У лабі (Kali, з кореня репо оператора): `make deploy-lab`, потім
`KUBE_CONTEXT=kind-k8s-lab bash hack/e2e.sh`.

### Питання зі співбесіди
- *Що таке keyless signing і що тоді «довірене»?* Ідентичність підписанта
  в сертифікаті Fulcio (workflow + ref) і OIDC-issuer, плюс запис у Rekor.
  Ключа, який можна вкрасти, немає.
- *Чому перевіряти ідентичність, а не просто «є підпис»?* Підписати може
  будь-хто з GitHub Actions. Важливо, *який* workflow якого репо — інакше
  чужий підписаний образ пройде.
- *Чому за digest?* Тег змінюваний; digest — хеш вмісту.
- *Як обмежити egress до API-сервера NetworkPolicy?* ipBlock на IP
  ендпоінта (після DNAT) і порт 6443; мітками API-сервер не вибрати.
- *Чому сканувати відрендерені маніфести?* У кластер іде оверлей, а не база
  з плейсхолдерами; інакше сканер бачить не те, що працює.
- *Що робить compromised оператор?* Читає Ingress, створює/видаляє
  HeaderScan, пише status. Не бачить Secrets, не створює поди, мережею —
  лише DNS/SecScan/API.
- *Чим `--dry-run=server` корисний для перевірки політик?* Запит проходить
  усю admission-ланку (включно з webhook-ами), але нічого не створюється.

## Фаза 7 — документація як частина системи

### Модель загроз (docs/THREAT_MODEL.md)
**STRIDE** — шість типів загроз: **S**poofing (підробка), **T**ampering
(зміна), **R**epudiation (заперечення дій, немає сліду), **I**nformation
disclosure (витік), **D**enial of service, **E**levation of privilege.
Межа довіри (trust boundary) — місце, де дані переходять від менш
довіреного до більш довіреного: користувач → API, оператор → SecScan,
CI → реєстр → кластер. Для кожної загрози — контроль, де він у коді і
**чим перевірено**. Контроль без перевірки — лише обіцянка.

Ключова думка цього проєкту: оператор — **привілейований** компонент
(дивиться всі namespace, сам пише об'єкти, перетворює ввід користувача на
мережеві запити). Тому три головні ризики: зловживання RBAC, SSRF через
CRD і ланцюжок постачання.

### Mermaid-діаграми
Діаграма — це текст у README (```` ```mermaid ````), GitHub малює її
сам. Перевага над картинкою: вона в git, її видно в diff, вона не
застаріває непомітно.

### Позитивний контроль у тестах безпеки
`hack/e2e-network.sh` спершу перевіряє, що зонд **уміє** побачити OPEN
(до тестового сервера з дозволеного місця, в інтернет з поду без
політики). Лише тоді BLOCKED з поду оператора щось доводить — інакше
«заблоковано» могло б означати «зонд зламаний».

### Як перевірити
```powershell
cd C:\Users\vkryt\Cybersecurity\secscan-operator
wsl -d kali-linux -e bash -lc 'cd /mnt/c/Users/vkryt/Cybersecurity/secscan-operator && export KUBE_CONTEXT=kind-k8s-lab && bash hack/e2e.sh && bash hack/e2e-network.sh && bash hack/e2e-admission.sh'
```

### Питання зі співбесіди
- *Що таке trust boundary?* Місце, де змінюється рівень довіри до даних;
  там потрібна перевірка.
- *Чому для кожного контролю «чим перевірено»?* Бо контроль, який ніхто не
  перевіряє, тихо ламається при наступній зміні.
- *Що таке прийнятий ризик?* Відома слабкість, яку свідомо лишили з
  причиною і планом, як її закрити, — а не забута.
