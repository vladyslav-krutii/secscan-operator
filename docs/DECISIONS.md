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
