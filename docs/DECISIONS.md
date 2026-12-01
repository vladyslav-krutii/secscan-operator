# Рішення

Короткі записи: що вирішили, чому і що відкинули. Новіша фаза — нижче.
Якщо рішення пізніше змінюється, його позначаємо «замінено», а не видаляємо.

## Фаза 0 — каркас

### D0.1 Go 1.27, точний toolchain зафіксований у `go.mod`
`go 1.27` — версія мови; `toolchain go1.27.4` фіксує точний компілятор.
CI читає його через `setup-go` `go-version-file: go.mod`, тож локально й у
CI той самий компілятор. Новіший Go локально сам завантажить 1.27.4
(`GOTOOLCHAIN=auto`, за замовчуванням).

### D0.2 Шлях модуля = шлях на GitHub
`github.com/vladyslav-krutii/secscan-operator`, щоб працювало
`go install github.com/vladyslav-krutii/secscan-operator/cmd/secscan@latest`.

### D0.3 Структура
- `cmd/secscan` — бінарник CLI. Бінарник оператора буде `cmd/main.go`, як
  його генерує kubebuilder (Фаза 2).
- `pkg/secscan` — API-клієнт, **публічний** (`pkg/`), бо його можуть
  імпортувати інші інструменти.
- `internal/` — код, який інший модуль імпортувати не може (CLI, версія).
- `hack/` — допоміжні dev-програми (конвенція kubebuilder).

### D0.4 Каркас вручну зараз, kubebuilder — у Фазі 2
`kubebuilder init` відмовляється працювати в теці з наявним Go-кодом, а
Фазі 1 (клієнт + CLI) він не потрібен. У Фазі 2 kubebuilder запускається в
тимчасовій теці, а його файли (`cmd/main.go`, `config/`, `api/`,
`internal/controller/`, цілі Makefile) переносяться сюди — структура
лишається впізнавано «стандартною kubebuilder».

### D0.5 Makefile працює і на Windows
Розробка на Windows (PowerShell), CI — на Linux. Рецепти — звичайні команди
без `grep`/`awk`/`2>/dev/null`; `make help` — маленька Go-програма
(`hack/help`) замість звичного awk-однорядника. GNU make встановлено через
scoop.

### D0.6 golangci-lint v2 з вибраним набором лінтерів
Набір `standard` плюс лінтери, які ловлять реальні баги в такому коді:
`bodyclose`, `noctx` (HTTP-клієнт), `errorlint`, `gosec`. Версія зафіксована
(`v2.15.0`) у CI. Відкинуто: `enable-all` — шумно, і нові лінтери в новому
релізі ламали б збірку без зміни коду.

### D0.7 Мінімальний CI з першого дня
`test` (перевірка tidy, vet, тести з `-race`, build) і `lint`. Actions
закріплені за commit SHA (ті самі SHA, що в SecScan, де action спільний),
`permissions: contents: read` на рівні workflow, `persist-credentials: false`
у checkout. Сканери безпеки (gosec окремо, govulncheck, Trivy, Gitleaks),
goreleaser і e2e — у Фазі 6.

## Фаза 1 — API-клієнт і CLI

### D1.1 Як відрізнити «заблоковано політикою» від інших помилок
SecScan повертає **HTTP 400** і для SSRF-блоку, і для звичайної помилки
сканування (DNS не резолвиться, забагато редиректів). Єдиний публічний
сигнал — текст: кожне повідомлення `BlockedTargetError` у
`secscan/app/scanner.py` починається з `Blocked target:`. Клієнт перевіряє
цей префікс (`pkg/secscan/errors.go`, `blockedPrefix`).

Відкинуто: міняти SecScan (окремий статус-код чи поле `code`) — правило
«працюємо лише через публічний API, SecScan не чіпаємо». Ризик: якщо
SecScan змінить текст, блок стане `ErrInvalidTarget` — це *не* обхід
захисту (сканування все одно не відбулося), лише гірша діагностика. e2e у
Фазі 6 перевіряє цей контракт проти справжнього SecScan.

### D1.2 Типізовані помилки: sentinel + `*APIError`
`ErrBlockedByPolicy`, `ErrInvalidTarget`, `ErrRateLimited`, `ErrBusy`,
`ErrTargetTimeout`, `ErrUnavailable`, `ErrUnexpectedResponse`. Помилка з
відповіді — `*APIError` (статус, `detail`, `RetryAfter`), яка через `Unwrap`
«вміщує» sentinel. Виклик перевіряє `errors.Is(err, ErrBlockedByPolicy)`, а
за потреби дістає деталі через `errors.As`. Контролер у Фазі 3 буде
відображати їх у conditions.

### D1.3 Що повторюємо, а що ні
Повторюємо: 429, 503, 504 і «SecScan недоступний» (відмова з'єднання).
Не повторюємо: заблоковані й невалідні цілі (результат не зміниться), 5xx
крім 503/504 (баг сервера — повтор нічого не дасть), скасований context.

### D1.4 Backoff: експоненційний з «equal jitter», Retry-After має пріоритет
Затримки ≈ 1 с, 2 с, 4 с … до 30 с; кожна випадкова в межах [d/2, d], щоб
багато клієнтів, які впали одночасно, не повторювали одночасно. Якщо сервер
дав `Retry-After` довший за нашу затримку — чекаємо стільки, скільки просить
сервер. Якщо `Retry-After` довший за `Backoff.Max` (наприклад, 60 с при
вичерпаному ліміті) — клієнт **не блокується**, а одразу повертає помилку з
`RetryAfter`: оператор зробить `RequeueAfter`, і worker не простоює.

### D1.5 Клієнтський rate limiter: 10/хв, burst 1
`golang.org/x/time/rate`, токен кожні 6 с, burst 1 — збігається з лімітом
SecScan 10/хв на клієнта (moving window). Burst 1, а не 10: з burst 10
token bucket міг би за одне хвилинне вікно пропустити до 20 запитів і
нарватися на 429. Один `Client` (і один limiter) спільний для всіх цілей
оператора — у SecScan ліміт на IP, а всі запити оператора йдуть з одного
поду.

### D1.6 Захисні обмеження клієнта
- Тайм-аут однієї спроби 30 с (SecScan сам обмежує скан 10 с).
- Тіло відповіді читається максимум 1 MiB (`io.LimitReader`).
- Редиректи від API **не** виконуються: SecScan ніколи не редиректить, а
  чужий/зламаний endpoint не зможе «перекинути» оператор (наприклад, на
  `169.254.169.254`).
- Відповідь перевіряється: невідома оцінка чи score поза 0–100 = помилка.

### D1.7 Коди виходу CLI
`0` ок, `1` оцінка нижча за `--fail-below`, `2` помилка використання,
`3` ціль заблокована політикою SecScan, `4` сканування не вдалося. Окремий
код для «заблоковано» — щоб CI міг відрізнити «сайт поганий» від «ми
неправильно націлились». Результат друкується **до** перевірки порогу, тож
лог упалого CI-джоба показує, що саме не так.

### D1.8 SARIF без сторонньої бібліотеки
Мінімальні структури SARIF 2.1.0 вручну (`internal/cli/output.go`) —
менше залежностей у ланцюжку постачання. Відсутній заголовок = `error`,
кожна проблема наявного заголовка = `warning`, локація — URL, який
сканували (вихідного файлу немає).

### D1.9 cobra для CLI, логіка в `internal/cli`
cobra — стандарт де-факто (kubectl, helm, kubebuilder). `main.go` лише
з'єднує процес (аргументи, stdout/stderr, Ctrl+C, код виходу); команди
тестуються в тому самому процесі через `Execute(ctx, args, out, errOut)`.
`--timeout` — загальний бюджет команди, разом з повторами.

## Фаза 2 — CRD `HeaderScan`

### D2.1 Група `secscan.dev`: kubebuilder `--domain dev --group secscan`
API-група в kubebuilder = `<group>.<domain>`, тому `secscan` + `dev` дає
рівно `secscan.dev`. Ресурс — `headerscans.secscan.dev`, версія
`v1alpha1`: «alpha» чесно каже, що схема ще може змінитися.

### D2.2 kubebuilder згенеровано окремо і перенесено вибірково (виконання D0.4)
kubebuilder v4.16.0 встановлено через `go install …@v4.16.0` (бінарників
для Windows у релізах немає). Згенеровано в тимчасовій теці, перенесено:
`api/`, `cmd/main.go`, `config/`, `internal/controller/`, `PROJECT`,
`Dockerfile`, `.dockerignore`. **Не** перенесено: `.devcontainer`, їхні
GitHub workflows (є свій CI), `test/e2e` (своє e2e — у Фазі 6), `AGENTS.md`,
їхній `.golangci.yml`. Ліцензійний заголовок Apache замінено на MIT
(`hack/boilerplate.go.txt`), бо репо під MIT.

### D2.3 Інструменти генерації закріплені в `go.mod` (`tool`), а не в Makefile
Kubebuilder качає controller-gen і setup-envtest shell-скриптом з
`[ -f … ]` і `ln -sf` — на Windows це не працює, і версія фіксується лише
рядком у Makefile. Замість цього `go get -tool …`: версії
(`controller-gen v0.23.0`, `setup-envtest` з гілки `release-0.25`) лежать
у `go.mod`, хеші — у `go.sum`, запуск — `go tool controller-gen`. Плюс: Go
перевіряє хеші інструментів так само, як залежностей. Мінус: залежності
інструментів потрапляють у `go.mod` як `// indirect` — прийнятно.

### D2.4 controller-gen: явні шляхи пакетів
controller-gen v0.23 на Windows не розгортає шаблон `./...` («no Go files
in …»). Тому `paths="./api/v1alpha1" paths="./internal/controller"`. Нові
пакети з маркерами треба буде додати в Makefile.

### D2.5 Валідація на рівні API-сервера (OpenAPI + CEL), а не webhook
Усе, що можна перевірити без зовнішніх даних, перевіряє сам API-сервер:
- `url`: 1–2048 символів, `isURL`, схема лише http/https, обов'язковий
  хост, **без облікових даних** (`user:pass@`) — секрет у CR бачить кожен,
  хто має `get headerscans`.
- `interval`: формат Go duration, від 5m до 168h, default `1h`. Нижня
  межа захищає ліміт SecScan (10/хв): 50 цілей × раз на 5 хв = 10/хв.
- `minGrade`: enum A–F, default `B` (GitHub має B — поріг «добре, але не
  ідеально»).
- `status.score` 0–100, `status.grade` enum.

Webhook відкинуто: окремий сервер, сертифікати, відкритий порт, і він
потрібен лише для перевірок, які CEL не вміє.

**CRD навмисно НЕ блокує приватні IP.** Рішення «куди можна сканувати»
належить SecScan (його SSRF-guard резолвить DNS, перевіряє кожен редирект).
Копія цієї логіки в CEL була б неповною (DNS не резолвить) і давала б
хибне відчуття захисту. Оператор лише відображає відмову SecScan як
`BlockedByPolicy`.

### D2.6 RBAC контролера мінімальний уже зараз
Kubebuilder за замовчуванням дає контролеру `create/update/patch/delete`
на HeaderScan і `update` на `finalizers`. Контролеру Фази 3 потрібні лише
`get/list/watch` + запис `status`. Права на створення/видалення з'являться
у Фазі 4 (auto-discovery), де вони справді потрібні. Повний розбір кожного
дієслова — у Фазі 6.

### D2.7 `cmd/main.go` без webhook-сервера, JSON-логи за замовчуванням
Webhook-ів немає → не створюємо webhook-сервер і не відкриваємо порт 9443.
Логи `zap` у production-режимі (JSON), `--zap-devel` вмикає читабельні.
Метрики — HTTPS з authn/authz (як у kubebuilder), HTTP/2 вимкнено
(CVE-2023-44487, «Rapid Reset»).

### D2.8 Тести валідації — через envtest, на стандартному `testing`
Тести створюють об'єкти в справжньому kube-apiserver (envtest) і
перевіряють, що схема приймає/відхиляє. Ginkgo/Gomega з шаблону kubebuilder
відкинуто: один стиль тестів на весь репо (table-driven `testing`, як у
Фазі 1), менше «магії» для навчання. Якщо бінарників envtest немає, тест
**падає**, а не пропускається — пропущений тест у CI виглядає зеленим.

### D2.9 `interval` з `omitzero`
`metav1.Duration` — структура, і `omitempty` структури не пропускає. Go-клієнт
надсилав би `"0s"`, і default `1h` ніколи б не спрацював (кожен CR від
оператора падав би на правилі «≥ 5m»). Знайдено тестом
`TestDefaultsAreApplied`. `omitzero` (Go 1.24+) пропускає нульове значення.

### D2.10 Базові образи Dockerfile закріплені за digest уже зараз
`golang:1.27.4-bookworm@sha256:…` і
`gcr.io/distroless/static-debian12:nonroot@sha256:…`. Решта посилення
образу (read-only rootfs, SBOM, підпис) — Фаза 6.

## Фаза 3 — контролер

### D3.1 Розклад — `status.nextScanTime`, а не `lastScanTime + interval`
Контролер сканує, якщо `nextScanTime` минув або змінився spec
(`observedGeneration != generation`). Інакше — `RequeueAfter` на залишок.
Так один механізм обслуговує і звичайний інтервал, і короткі повтори після
тимчасових помилок (`nextScanTime = now + 30 с`). Перезапуск оператора не
спричиняє хвилі сканувань: кожен об'єкт просто знову чекає свого часу.

### D3.2 Що означає кожна умова
| Ситуація | Ready | Degraded | BlockedByPolicy | Повтор |
|---|---|---|---|---|
| оцінка ≥ minGrade | True | False | False | через `interval` |
| оцінка < minGrade | False | True | False | через `interval` |
| SSRF-блок SecScan | False | False | **True** | **ні**, доки не зміниться spec |
| невалідна ціль (DNS тощо) | False | True | False | через `interval` |
| 429 / 503 / 504 / SecScan недоступний | **Unknown** | True | False | `max(Retry-After, 30 с)`, не довше `interval` |

Усі три умови ставляться разом (`setConditions`), тож не суперечать одна
одній.

### D3.3 Заблоковану ціль не скануємо повторно
Повтор SSRF-блоку за таймером нічого не змінить, але кожна спроба — це
warning «blocked target» у логах SecScan і в лічильнику
`secscan_blocked_targets_total`, тобто фальшиві сигнали для SOC. Повторне
сканування — лише після зміни spec. Старі `grade/score` очищуються, бо
вони більше не описують дозволену ціль.

### D3.4 Тимчасова помилка SecScan → Ready=Unknown, а не False
Якщо SecScan лежить, ми **не знаємо**, які заголовки в цілі. `False`
підняв би хибні алерти «сайт поганий» для всіх цілей одночасно. Unknown —
стандартне значення Kubernetes для «невідомо». Остання вдала оцінка
лишається в `status.grade`.

### D3.5 Повтори: короткі в клієнті, довгі — через requeue
Оператор створює клієнт з `WithRetries(2, 1 с..10 с)`: максимум ~15 с
очікування всередині `Reconcile`. Довші паузи (`Retry-After: 60`) клієнт
не чекає, а повертає помилку; контролер ставить `RequeueAfter`. Worker не
блокується, Ctrl+C/SIGTERM не чекає хвилину. Мінімальна пауза 30 с
(`MinRetryDelay`) — захист від hot loop.

### D3.6 Events через новий API `events.k8s.io/v1`
`mgr.GetEventRecorder` (controller-runtime 0.25); старий
`GetEventRecorderFor` (core/v1 Events) позначений deprecated. RBAC:
`create`, `patch` на `events.k8s.io/events` — `patch` потрібен, бо
однакові події агрегуються в одну з лічильником.

### D3.7 `GenerationChangedPredicate`
Наш власний запис status спричиняє watch-подію. Без фільтра кожен запис
будив би контролер ще раз. `metadata.generation` змінюється лише при зміні
spec, тож предикат пропускає тільки справжні зміни від користувача;
розклад забезпечує `RequeueAfter`.

### D3.8 Status пишемо через `Patch` (merge), а не `Update`
`Update` надсилає весь об'єкт з `resourceVersion` і падає з Conflict, якщо
хтось змінив об'єкт під час сканування (а скан триває секунди).
`Status().Patch(..., client.MergeFrom(base))` надсилає лише різницю в
`status`. Інша помилка запису — повертається, і controller-runtime повторює
з експоненційним backoff.

### D3.9 Залежності, які можна підмінити в тестах
`Scanner` — інтерфейс (тести дають фейк), `Recorder` —
`events.EventRecorder` (тести — `FakeRecorder`), `Now` — функція (тести —
керований годинник). Тому тести детерміновані: «пройшло 20 хв» — це
`clock.Advance`, а не `time.Sleep`.

### D3.10 URL SecScan за замовчуванням
`--secscan-url=http://secscan.secscan.svc.cluster.local` — Service
`secscan` (порт 80) з `secscan/k8s/base/service.yaml`. Прапорці
`--secscan-rate-limit` (10) і `--secscan-timeout` (30 с).

## Фаза 4 — автовиявлення Ingress

### D4.1 Opt-in анотацією `secscan.dev/scan: "true"`
Скануються лише Ingress, де анотацію поставили явно, і лише значення
`"true"` (не `"yes"`, не `"1"`). Сканування — це вихідні запити до сайту;
власник Ingress має погодитися. Додаткові анотації:
`secscan.dev/interval` і `secscan.dev/min-grade` переносяться в spec;
їх перевіряє CRD (CEL), а помилка показується як Warning-подія на Ingress.

### D4.2 Один HeaderScan на хост; URL — корінь хоста
Для кожного різного `spec.rules[].host` — один HeaderScan на
`<scheme>://<host>/`. Схема `https`, якщо хост є в `spec.tls[].hosts`,
інакше `http`. Шляхи не скануємо окремо: заголовки безпеки зазвичай
однакові для всього хоста, а N шляхів × M хостів швидко з'їли б ліміт
SecScan. Хости-wildcard (`*.example.com`) і правила без хоста пропускаємо —
вони не називають конкретний сайт.

### D4.3 Ім'я HeaderScan: `<ingress>-<sha256(host)[:10 hex]>`
Детерміноване (той самий Ingress + хост = те саме ім'я, тож reconcile
ідемпотентний), завжди валідне (до 51 символу) і не розкриває хост в імені.
Хост зберігається в анотації `secscan.dev/host`. Мітка
`secscan.dev/ingress-uid` = UID Ingress (ім'я може мати 253 символи, а
значення мітки — лише 63).

### D4.4 Прибирання: ownerReference + явне видалення
- Ingress видалили → HeaderScan видаляє **garbage collector** Kubernetes
  через `ownerReferences` (контролер нічого не робить).
- Хост прибрали з Ingress або вимкнули анотацію → контролер видаляє
  «зайві» HeaderScan сам.

Видаляємо лише те, що (1) має нашу мітку **і** (2) чий controller-owner —
саме цей Ingress. Мітку може поставити будь-хто з правом редагувати
HeaderScan; ownerReference з UID підробити набагато важче.

### D4.5 Чужий HeaderScan ніколи не перезаписуємо
Якщо ім'я вже зайняте HeaderScan-ом, яким цей Ingress не керує, контролер
відмовляється (подія `HeaderScanFailed`), а не «усиновлює» його.
`controllerutil.SetControllerReference` сам цього **не** гарантує: він
відмовляє лише коли є *інший* controller-owner, а об'єкт без власника
спокійно забирає. Знайдено тестом `TestIngressDoesNotTakeOverForeignHeaderScan`.

### D4.6 Значення за замовчуванням пишемо явно
Без анотацій оператор ставить `interval: 1h`, `minGrade: B` (як default
CRD), а не залишає поля порожніми. Інакше API-сервер підставляв би default,
`CreateOrUpdate` щоразу бачив би «різницю» і робив зайвий Update. Тест
`TestIngressReconcileIsIdempotent` перевіряє, що повторний reconcile не
змінює `resourceVersion`.

### D4.7 Watch: Ingress (spec або анотації) + власні HeaderScan
- Зміна анотацій **не** збільшує `generation` Ingress, тому предикат —
  `GenerationChanged OR AnnotationChanged`.
- `Owns(&HeaderScan{})`: якщо хтось видалить чи змінить наш HeaderScan,
  контролер відновить його. Оновлення status (кожен скан) generation не
  змінюють і ігноруються.

### D4.8 Прапорець `--enable-ingress-discovery` (за замовчуванням увімкнено)
Можна вимкнути, і тоді операторові не потрібні права на Ingress і на
create/delete HeaderScan (у Фазі 6 це буде окремий шматок RBAC).

### D4.9 Ризик: хто може поставити анотацію
Будь-хто з правом редагувати Ingress у своєму namespace може змусити
оператор сканувати довільний хост, який він впише в Ingress. Обмеження:
- SecScan блокує внутрішні адреси (SSRF-guard) → `BlockedByPolicy`;
- інтервал ≥ 5 хв і спільний ліміт 10/хв → це не інструмент DoS;
- сканування — один GET без тіла, як звичайний браузер.

Глибше — у THREAT_MODEL.md (Фаза 7).

## Фаза 5 — спостережуваність

### D5.1 У лабі не було Grafana — додано мінімальний моніторинг
Завдання казало «підключити до наявної Grafana лаби», але в
k8s-attack-defense-lab її немає (лише ідея в `docs/NEXT.md`; Grafana є в
SecScan, але як docker-compose поза кластером). Рішення: у лабу додано
`make monitoring` — kube-prometheus-stack **94.2.2** (Prometheus Operator
v0.95.2, Prometheus, Grafana) у namespace `monitoring` з PSA
`restricted`, так само як там ставляться Kyverno і Falco (Helm, версія
чарту зафіксована, values у `cluster/monitoring/values.yaml`). Вимкнено
все, що потребує більше прав або не стосується проєкту: node-exporter
(hostNetwork/hostPID → PSA privileged), kube-state-metrics, правила й
дашборди кластера, Alertmanager (у локальній лабі нікому слати алерти).
Пароль Grafana генерує чарт (у Secret), у git його немає.

### D5.2 Метрики: `secscan_operator_*`, на наявному endpoint manager-а
Метрики реєструються в registry controller-runtime і віддаються тим самим
HTTPS `/metrics` (з TokenReview + SubjectAccessReview), що й вбудовані
`controller_runtime_*`. Префікс `secscan_operator_` відрізняє їх від
метрик самого SecScan (`secscan_*`), якщо обидва потраплять в один
Prometheus.

| Метрика | Тип | Мітки |
|---|---|---|
| `secscan_operator_headerscan_grade` | gauge (A=5 … F=1) | namespace, name, url |
| `secscan_operator_headerscan_min_grade` | gauge | namespace, name, url |
| `secscan_operator_headerscan_score` | gauge 0–100 | namespace, name, url |
| `secscan_operator_headerscan_blocked` | gauge 0/1 | namespace, name, url |
| `secscan_operator_headerscan_last_scan_timestamp_seconds` | gauge | namespace, name, url |
| `secscan_operator_headerscan_interval_seconds` | gauge | namespace, name, url |
| `secscan_operator_scans_total` | counter | result |
| `secscan_operator_scan_duration_seconds` | histogram | — |

### D5.3 Оцінка як число, а мінімум — окрема метрика
Prometheus зберігає лише числа. A=5 … F=1 дозволяє порівняння
`grade < min_grade` прямо в PromQL, без окремої метрики «порушено».
Grafana перетворює числа назад на літери (value mappings).

### D5.4 Gauge з status на кожному reconcile; видалення серій
- Gauges виставляються зі `status` при кожному reconcile, навіть коли
  сканування ще не настав час. Після рестарту оператора метрики
  відновлюються одразу, а не через годину.
- Видалений HeaderScan → `DeletePartialMatch` прибирає його серії. Змінений
  URL → стару серію з міткою `url` прибирає перед записом нової.
- `grade` і `score` **не** публікуються, доки ціль жодного разу не
  оцінено (наприклад, заблоковану). Відсутня серія ≠ 0: алерт «нижче
  мінімуму» не спрацьовує на відсутніх даних.
- Лічильник `scans_total` заздалегідь створює всі значення `result` з 0,
  щоб `rate()` і алерти працювали ще до першої помилки.
- Кардинальність: одна серія на HeaderScan на gauge. Прийнятно для сотень
  цілей; мітка `url` — бо в Grafana потрібна адреса, а не хеш-ім'я.

### D5.5 `honorLabels: true` у ServiceMonitor
Метрики мають мітку `namespace` (namespace HeaderScan). Без `honorLabels`
Prometheus перейменував би її на `exported_namespace` і підставив namespace
поду оператора. Так само робить kube-state-metrics. Ризик (ціль може
підробити мітки) прийнятний: це наш власний оператор.

### D5.6 TLS до `/metrics`: `insecureSkipVerify` (поки що)
Manager віддає самопідписаний сертифікат; Prometheus не перевіряє його, але
**токен перевіряється**: без права `get /metrics` метрики не прочитати.
Незахищеним лишається лише підміна endpoint-а для Prometheus.
Правильно — cert-manager і CA в ServiceMonitor; це додаткова залежність у
лабі, записано як можливе розширення.

### D5.7 Чотири алерти (PrometheusRule) з unit-тестами promtool
- `SecScanGradeBelowMinimum` (warning, 5 хв) — головний.
- `SecScanTargetBlocked` (info, 10 хв) — хтось просить сканувати
  внутрішню адресу; система працює як задумано, але це варто бачити.
- `SecScanScanStale` (warning) — останній скан давніший за
  `2 × interval + 15 хв`; заблоковані цілі виключено (їх навмисно не
  сканують повторно).
- `SecScanScansFailing` (warning) — > 5 невдалих сканів (429/503/недоступний)
  за 30 хв протягом 15 хв.

`make test-alerts` перевіряє правила (`promtool check rules`) і запускає
тести (`config/monitoring/tests/alerts_test.yaml`): алерт спрацьовує, коли
треба, і **мовчить**, коли не треба (оцінка A, ціль без оцінки,
заблокована ціль, «for» ще не минув). Promtool береться з офіційного
образу Prometheus, закріпленого за digest; той самий крок у CI.
PrometheusRule — єдине джерело правил; `hack/promrules` лише розгортає
його `spec` у звичайний файл правил для promtool.

### D5.8 Дашборд — JSON-файл у репо, ConfigMap через kustomize
`config/monitoring/dashboards/secscan-operator.json` — звичайний JSON
(його можна відредагувати в Grafana й вставити назад). Kustomize
`configMapGenerator` загортає його в ConfigMap з міткою
`grafana_dashboard: "1"`; sidecar Grafana сам підхоплює його з будь-якого
namespace (`searchNamespace: ALL`) у теку `SecScan`. Джерело даних —
змінна `${datasource}`, тож дашборд працює з будь-яким Prometheus.

### D5.9 `config/monitoring` окремо від `config/default`
ServiceMonitor і PrometheusRule — CRD Prometheus Operator; у кластері без
нього `kubectl apply -k config/default` упав би. Тому моніторинг —
окремий kustomize-набір, який застосовують після `make monitoring`.
ClusterRoleBinding дає ServiceAccount Prometheus лаби
(`monitoring/monitoring-prometheus`) право `get /metrics`.

### D5.10 Що перевірено живцем у Фазі 5, а що — у Фазі 6
Фаза 5 на живому kind-кластері лаби: стек моніторингу встановлюється під
PSA restricted, Prometheus завантажує правила, Grafana підхоплює дашборд
з ConfigMap. Збір метрик із **розгорнутого** оператора (ServiceMonitor →
HTTPS + токен) перевіряється у Фазі 6, де оператор уперше розгортається в
кластер (захищений образ, RBAC, NetworkPolicy) — інакше довелося б двічі
писати маніфести розгортання.

## Фаза 6 — безпека і ланцюжок постачання

### D6.1 Лабу відновлено штатними цілями, SecScan — його власною
Після перезапуску Docker у кластері були лише Calico і моніторинг.
Відновлено так, як це зробив би користувач: `make kyverno policies falco`
у лабі, `make k8s-deploy` у репо SecScan (його політика підпису пропустила
його підписаний образ). Жодних ручних `kubectl apply` в обхід цілей.

### D6.2 Доступ оператора до SecScan — окремий компонент у репо SecScan
У SecScan `default-deny-all` без жодного ingress-правила, тож оператор
отримував тайм-аут. Рішення — опційний компонент
`k8s/components/operator-access` + оверлей `kind-operator`: одна
NetworkPolicy, що впускає на 8000 лише поди контролера оператора
(namespace І мітки). SSRF-guard, rate limit, egress SecScan, PSA, Kyverno
не змінено — оператор лишається звичайним клієнтом публічного API.
Відкинуто: дозволити весь namespace оператора (ширше, ніж треба) або
змінити базу SecScan (зачепило б кожне розгортання).

Помилка, знайдена живцем: перша версія оверлею не мала `namespace:
secscan`, і NetworkPolicy компонента потрапила в `default`.

### D6.3 Egress до API-сервера — точна адреса ендпоінта, підставлена при деплої
NetworkPolicy бачить трафік після DNAT Service, тобто
`172.19.0.3:6443`, а не `10.96.0.1:443`. API-сервер — не под, мітками його
не вибрати. `hack/render-overlay.sh` читає EndpointSlice `kubernetes` і
підставляє `/32`; без рендеру apply падає (плейсхолдер `API_SERVER_CIDR`
не є CIDR) — це навмисно. Відкинуто: `0.0.0.0/0:6443` (будь-який хост на
6443), що простіше, але ширше.

### D6.4 Ingress на `/metrics` — лише поди Prometheus з namespace monitoring
namespaceSelector + podSelector в одному елементі (AND). Проби kubelet
правила не потребують: Calico завжди пускає трафік з вузла.

### D6.5 Підпис: keyless, ідентичність = `release.yml` на тегу `v*`
Ключа немає — нічого не вкрасти й не ротувати. Kyverno перевіряє регулярку
`^https://github\.com/vladyslav-krutii/secscan-operator/\.github/workflows/release\.yml@refs/tags/v<semver>(-rc.N)?$`
і issuer GitHub. Підпис CI з гілки, з PR чи з іншого репо (навіть SecScan)
не проходить — показано живцем. `verifyDigest: true`: лише за digest.
Політика охоплює **всі** образи в namespace (`glob: "*"`), не лише наш.

### D6.6 GoReleaser для всього релізу, образ через `dockers_v2`
Один інструмент: бінарники (manager + CLI для 6 платформ), архіви, Syft
SPDX SBOM на кожен архів, `checksums.txt`, мультиархітектурний образ
(buildx, без компілятора в образі — `Dockerfile.goreleaser` лише копіює
бінарник), SBOM-атестація buildx, `cosign sign` образу за digest і
`cosign sign-blob --bundle` для checksums. Workflow після публікації сам
робить `cosign verify` з тією ж ідентичністю, що й Kyverno.
Права workflow: `contents: write`, `packages: write`, `id-token: write`
лише в джобі релізу; на рівні workflow — `{}`.

Спершу `v0.1.0-rc.1` (пре-реліз: не рухає `latest`), щоб перевірити ланцюжок
без «справжньої» версії.

### D6.7 Публікацію робить лише CI
Локальний токен GitHub не має `write:packages` — і не повинен: образ, який
можна запушити з ноутбука, не можна відрізнити від підробленого. Тому
демо «непідписаний відхиляється» використовує образи, які вже існують:
локальну збірку того самого коду, непідписаний busybox і підписаний
*чужою* ідентичністю образ SecScan.

### D6.8 Сканери — ворота, а не звіти
`make security` = gitleaks (уся історія), govulncheck, gosec (SARIF у code
scanning), trivy fs (vuln, secret), trivy config на **відрендереному**
оверлеї lab і Dockerfile. Будь-яка знахідка валить CI. Прийняті —
лише з причиною: `.trivyignore.yaml` (KSV-0125) і `#nosec Gxxx -- reason`.
`//nolint:gosec` замінено на `#nosec`: standalone gosec розуміє лише його,
golangci-lint — обидва.

Сканувати відрендерений оверлей, а не сиру базу: база має плейсхолдери
(`:latest`, `API_SERVER_CIDR`), а в кластер іде саме оверлей.

### D6.9 govulncheck: 8 досяжних вразливостей → 0
Усі в транзитивних модулях (x/net, OpenTelemetry, gRPC), які тягнуть
client-go і controller-runtime. Виправлено підняттям цих модулів до
виправлених версій; тести (unit + envtest) пройшли.

### D6.10 CI-інструменти — бінарники з перевіркою SHA-256
trivy, gitleaks, kind ставляться `hack/install-ci-tools.sh` з
контрольними сумами в скрипті (як у лабі). Go-інструменти (gosec,
govulncheck) — `go run …@vX.Y.Z`: Go перевіряє їх через sumdb.

### D6.11 e2e у CI на kind з SecScan за закріпленим комітом
SecScan береться з його репо за конкретним SHA (не `main`): тест не
зламається від чужої зміни, а оновлення — явне. kindnet не застосовує
NetworkPolicy і в CI немає Kyverno — тому мережу й допуск перевірено
живцем у лабі (таблиця в SECURITY.md). Те, що перевіряє e2e: публічний URL
оцінено, приватний — `BlockedByPolicy`, Ingress → HeaderScan →
каскадне видалення (у Фазі 4 GC не було кому перевірити).

### D6.12 RBAC: прибрано зайве з шаблону kubebuilder
Leader election: без ConfigMap, Leases лише `get/create/update` —
перевірено живцем («Successfully acquired lease»). Без `finalizers`.
Кожне дієслово пояснено в docs/RBAC.md, список «не може» перевірено
`kubectl auth can-i`.

## Фаза 7 — документація системи

### D7.1 Одна діаграма системи — у README оператора, інші репо посилаються
Оператор — те, що з'єднує SecScan і лабу, тож діаграма всіх трьох (CI →
GHCR → Kyverno → поди, мережеві межі, моніторинг) живе в його README
(Mermaid: рендериться на GitHub, лежить у git як текст). SecScan і лаба
мають розділ «Part of a system» з однаковою таблицею і посиланням на неї —
без трьох копій діаграми, які розійдуться.

### D7.2 THREAT_MODEL у тому ж форматі, що в SecScan і лабі
STRIDE за межами довіри, у кожного контролю — «де» і «чим перевірено»
(назва тесту, скрипт, CI-джоб або «лише в лабі»). Межі, які належать
іншим репо (SSRF-guard SecScan, контролі кластера), лише посилаються на
їхні моделі загроз — без дублювання.

### D7.3 Прийняті ризики — явно, з тим, що їх виправило б
Plain HTTP оператор → SecScan, `insecureSkipVerify` для метрик,
«Prometheus» за міткою поду, оператор бачить усі Ingress, корінь довіри —
право пушити теги, залежність допуску від Rekor/GHCR.

### D7.4 CI e2e на кластері лаби (доповнення до D6.11)
Після Фази 6 e2e переведено з голого kind на `make cluster kyverno` з
репо лаби за закріпленим SHA: Calico застосовує NetworkPolicy, Kyverno —
справжню політику підпису. Мережеві й admission-перевірки
(`hack/e2e-network.sh`, `hack/e2e-admission.sh`) тепер ідуть і в CI, і в
лабі; у лабі лишилися тільки справжній Prometheus/Grafana, матриця
`can-i` і спрацювання алертів.

### D7.5 INTERVIEW українською, як у SecScan і лабі
Історія, найважчі знахідки з доказами, 20 запитань, демо, обмеження.

### D7.6 Фінальний реліз v0.1.0 — лише коли все зелене
Опубліковано після того, як зелені CI всіх трьох репо (оператор
`844bbef` з e2e на Calico + Kyverno, SecScan `f559f5a` разом з Docs links,
лаба `a62acce`). Release-workflow сам перевірив підписи образу й
checksums; незалежно перевірено з ноутбука (`cosign verify`,
`cosign verify-blob`, хеш архіву в підписаних checksums, анонімний pull,
`latest` = `0.1.0`). Лабу закріплено на digest `f756d0…` (`config/overlays/lab`),
передеплоєно `make deploy-lab`, усі 19 перевірок `hack/e2e*.sh` пройшли
живцем на фінальному образі.
