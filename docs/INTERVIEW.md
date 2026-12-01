# Підготовка до співбесіди: secscan-operator

Шпаргалка для співбесіди на DevSecOps-стажування. Історія на 3 хвилини,
найважчі знахідки (кожна з доказом: тест, коміт або CI-запуск), 20 запитань
з короткими відповідями, план живого демо і чесні обмеження. Деталі — у
[SECURITY.md](SECURITY.md), [THREAT_MODEL.md](THREAT_MODEL.md),
[RBAC.md](RBAC.md), [DECISIONS.md](DECISIONS.md).

## Історія проєкту за 3 хвилини

У мене три проєкти, які складаються в одну систему.
[SecScan](https://github.com/vladyslav-krutii/secscan) — API, що оцінює
HTTP security headers сайту від A до F, із захистом від SSRF і rate limit.
[k8s-attack-defense-lab](https://github.com/vladyslav-krutii/k8s-attack-defense-lab)
— kind-кластер з Calico, PSA, Kyverno і Falco, де я атакую й захищаю
застосунок. **secscan-operator** з'єднує їх: Kubernetes-оператор на Go, у
якому оцінка заголовків — це ресурс кластера.

Користувач пише `HeaderScan` з URL, інтервалом і мінімальною оцінкою — або
просто ставить анотацію `secscan.dev/scan: "true"` на свій Ingress.
Контролер періодично питає SecScan **лише через його публічний API**,
записує оцінку в status, ставить умови Ready / Degraded / BlockedByPolicy,
створює Events, віддає метрики в Prometheus, а Grafana показує дашборд і
алерт, коли оцінка падає нижче мінімуму.

Головна безпекова ідея: оператор — привілейований компонент, тож я
будував його як мішень. Він **сам нікуди не ходить** — egress NetworkPolicy
пускає лише до DNS, SecScan і API-сервера, тому CRD не перетворює його на
SSRF-проксі; приватні адреси відхиляє SecScan, а оператор лише чесно
показує `BlockedByPolicy` і не повторює. RBAC урізаний і кожне дієслово
пояснене. Образ distroless, read-only, PSA restricted. Реліз підписується
keyless через Cosign і GitHub OIDC, а Kyverno в кластері пропускає лише
образ, підписаний *саме моїм release-workflow на тегу* — я показав, що
навіть справжній підпис іншого мого репо (SecScan) відхиляється.

Усе перевіряється двічі: у CI на kind з Calico і Kyverno (ті самі скрипти,
що й у лабі) і живцем у лабі, з таблицею «що де перевірено».

## Найважчі знахідки

Кожна — з місцем, де вона описана, і тим, що її спіймало.

1. **`omitempty` не пропускає структури.** Поле `interval` типу
   `metav1.Duration` з `omitempty` Go-клієнт надсилав як `"0s"`, тож
   default `1h` у CRD ніколи не застосовувався, і кожен об'єкт, створений з
   коду, падав на CEL-правилі «≥ 5m». Спіймав envtest-тест
   `TestDefaultsAreApplied`, бо він ходить у справжній kube-apiserver.
   Виправлення: `omitzero` (Go 1.24+). *DECISIONS D2.9.*
2. **`SetControllerReference` «усиновлює» чужі об'єкти.** Він відмовляє,
   лише якщо в об'єкта вже є інший контролер. HeaderScan без власника,
   створений людиною, контролер Ingress забрав би і переписав. Тобто
   редагування Ingress давало перехоплення чужого ресурсу через збіг імені.
   Спіймав `TestIngressDoesNotTakeOverForeignHeaderScan`; тепер наявний
   об'єкт, яким не керуємо, не чіпаємо. *D4.5.*
3. **NetworkPolicy в неправильному namespace.** Оверлей SecScan додав
   компонент, а `namespace: secscan` діяв лише на ресурси бази — політика
   лягла в `default`. `kubectl apply` писав «created», а оператор отримував
   тайм-аут. Знайшов живцем через debug-контейнер і `kubectl get netpol -A`.
   *D6.2, LEARNING SecScan.*
4. **govulncheck: 8 досяжних вразливостей** у транзитивних модулях
   (x/net, OpenTelemetry, gRPC), які тягнуть client-go і controller-runtime.
   Не «є десь у go.sum», а «ваш код їх викликає», з трасою виклику.
   Підняв модулі, прогнав unit + envtest — 0. *D6.9.*
5. **«У мене працює» на Windows.** Файл правил для promtool я писав з
   правами `0600`; Docker Desktop на Windows права ігнорує, а в CI promtool
   у контейнері працює як `nobody` і не міг прочитати файл. *LEARNING
   Фаза 5.*
6. **Перевірка перевірки.** `kubectl auth can-i update headerscans.secscan.dev/finalizers`
   відповів `yes`, хоча такого права немає — kubectl неправильно розібрав
   запис. З `--subresource=finalizers` — правильне `no`. Тепер у мережевих
   тестах є позитивні контролі: «BLOCKED» рахується, лише якщо той самий
   зонд з дозволеного місця бачить «OPEN». *RBAC.md, `hack/e2e-network.sh`.*

## 20 запитань і короткі відповіді

1. **Що таке оператор?** CRD (новий тип об'єктів у Kubernetes) + контролер,
   що доводить фактичний стан до описаного. Тут: «ось URL і мінімальна
   оцінка» → status з оцінкою, умови, метрики.
2. **Що таке reconcile і чому level-triggered?** Функція, яку викликають з
   будь-якої причини; вона дивиться на поточний стан, а не на подію. Пропущена
   подія не ламає нічого — наступний виклик усе виправить.
3. **Як зробити періодичне сканування?** `RequeueAfter` + розклад у
   `status.nextScanTime`, щоб перезапуск оператора не скидав його і не
   запускав хвилю сканувань.
4. **Spec проти status, навіщо status subresource?** Spec пише користувач,
   status — контролер. Subresource розділяє їх в API і RBAC: право редагувати
   HeaderScan не дає права підробити оцінку.
5. **Де валідувати CR — CEL чи webhook?** CEL, якщо достатньо даних самого
   об'єкта: працює в API-сервері, без сертифікатів і окремого сервісу.
6. **Чому CRD не блокує приватні IP?** Рішення «куди можна» має бути в
   одному місці — у SecScan, який резолвить DNS і перевіряє кожен редирект.
   Копія в CEL була б неповною і давала б хибне відчуття безпеки.
7. **Як оператор не стає SSRF-проксі?** Він не робить запитів до цілей
   взагалі; egress-політика пускає лише DNS, SecScan і API-сервер — перевірено
   зондами з поду в CI на Calico і в лабі.
8. **Як поважаєте rate limit SecScan?** Один клієнт на весь оператор з
   token bucket 10/хв (burst 1), експоненційний backoff з jitter, `Retry-After`;
   довгі очікування — через requeue, а не блокуванням worker-а.
9. **Чому Ready=Unknown, коли SecScan недоступний?** Ми не знаємо стану
   цілі. False дав би хибні алерти по всіх цілях одночасно.
10. **Як оператор прибирає за собою?** ownerReferences → garbage collector
    при видаленні Ingress; при видаленні хоста/анотації — явне видалення
    «бажане мінус фактичне». Перевірено в e2e.
11. **Label чи ownerReference — як визначити «моє»?** Мітку ставить
    будь-хто з правом edit; ownerReference містить UID власника. Перевіряю
    обидва.
12. **Що може зламаний оператор?** Читати Ingress, створювати/видаляти
    HeaderScan, писати status. Не бачить Secrets, не створює поди, не має
    exec, мережею — лише DNS/SecScan/API. Матриця `can-i` у RBAC.md.
13. **Як обмежити egress до API-сервера NetworkPolicy?** ipBlock на IP
    ендпоінта після DNAT (`172.19.0.3:6443`, не `10.96.0.1:443`); API-сервер
    не под, мітками його не вибрати. IP підставляється при деплої.
14. **Що таке keyless signing?** Cosign обмінює OIDC-токен GitHub Actions у
    Fulcio на короткоживучий сертифікат з ідентичністю workflow і пише підпис
    у Rekor. Ключа немає — нічого вкрасти чи ротувати.
15. **Чому перевіряти ідентичність, а не лише наявність підпису?** Підписати
    може будь-хто з Actions. Важливо *хто*: мій `release.yml` на тегу `v*`.
    Справжній підпис SecScan у namespace оператора відхиляється.
16. **Чому за digest?** Тег змінюваний, digest — хеш вмісту. Kyverno з
    `verifyDigest: true` відхиляє образ за тегом.
17. **Які сканери і що кожен ловить?** gitleaks — секрети в історії;
    govulncheck — CVE на досяжних шляхах; gosec — небезпечні патерни Go;
    trivy — залежності, секрети, misconfig у відрендерених маніфестах, образ.
18. **Як захищено `/metrics`?** HTTPS, токен через TokenReview, право через
    SubjectAccessReview, плюс ingress-політика лише з подів Prometheus.
19. **Як тестуєте?** httptest для клієнта; envtest (справжній kube-apiserver)
    для CRD-валідації і контролерів з фейковим сканером і годинником;
    promtool для алертів; e2e на kind + Calico + Kyverno; ті самі скрипти —
    у лабі.
20. **Як переконатися, що реліз справжній?**
    `cosign verify ghcr.io/vladyslav-krutii/secscan-operator:<версія>
    --certificate-identity-regexp '…/release\.yml@refs/tags/v' --certificate-oidc-issuer
    https://token.actions.githubusercontent.com`. Workflow сам робить це
    перед завершенням.

## Живе демо (5 хвилин)

Кластер лаби вже піднятий (`make cluster kyverno policies falco monitoring`
у лабі, SecScan з `kind-operator` оверлеєм, оператор — `make deploy-lab`).

1. `kubectl get hs -A` — оцінки, мінімуми, Ready.
2. `kubectl apply` HeaderScan для `http://10.0.0.1` → за кілька секунд
   `BlockedByPolicy=True` з причиною від SecScan; `kubectl describe` —
   Warning-подія.
3. Анотувати Ingress → з'являється HeaderScan; видалити Ingress → зникає.
4. `bash hack/e2e-admission.sh` — підписаний ADMITTED, непідписаний /
   чужий підпис / за тегом DENIED з причинами Kyverno.
5. `bash hack/e2e-network.sh` — egress і ingress таблицею.
6. `make grafana` → дашборд «SecScan operator»: таблиця цілей, firing-алерт
   на example.com (оцінка F при мінімумі B).
7. `cosign verify` релізного образу з ноутбука.

## Чесно про обмеження (якщо спитають «що не так»)

- Оператор → SecScan — звичайний HTTP усередині кластера; Prometheus
  скрейпить з `insecureSkipVerify` (токен перевіряється). Виправлення —
  TLS/mesh і cert-manager.
- «Prometheus» для NetworkPolicy — це мітка поду в namespace monitoring.
- Оператор читає всі Ingress і може створювати HeaderScan у будь-якому
  namespace; анотацією можна змусити сканувати довільний **публічний**
  хост (приватні відсікає SecScan, частоту — ліміти).
- Корінь довіри релізу — право пушити теги `v*` у репо.
- Допуск залежить від доступності Rekor/Fulcio/GHCR (fail closed).
- У CI немає справжнього Prometheus; матриця `can-i` і спрацювання алертів
  перевірені лише в лабі (з датою в SECURITY.md).
- Один репліка; leader election готовий, але HA не перевірявся.
