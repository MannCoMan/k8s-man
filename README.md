# k8s-mas — многоагентная система обнаружения и безопасного автовосстановления инцидентов в Kubernetes

Прототип к ВКР «Проектирование многоагентной системы обнаружения, диагностики
и безопасного автовосстановления инцидентов информационной безопасности в
платформе оркестрации контейнеров в кластере на основе анализа телеметрии и
политик», кафедра КБ-14 РТУ МИРЭА, направление 09.04.02 «Информационные
системы и технологии», программа «Многоагентные интеллектуальные системы».

## Что это

Шесть Go-агентов обрабатывают поток телеметрии из Kubernetes:

```
K8s events ─┐                                   ┌─ Alert
Metrics    ─┼─► Observer ─► Correlator ─► Diagnostician ─► Policy ─► Executor ─► K8s API
Falco      ─┤                                   │                      │
Tetragon   ─┘                                   └─ Safety guard        └─ Rollback record
                                                                        │
                                                            ┌───────────┤
                                                            ▼           │
                                                        Supervisor/UI ──┘
                                                        (manual approve)
```

Поток объектов по шине NATS:
`Observation → Incident → Diagnosis → Decision → ActionResult`.

| Агент | Что делает |
|---|---|
| `observer` | Слушает K8s events API, принимает Falco/Tetragon по HTTP, публикует `Observation` |
| `correlator` | Группирует наблюдения по `(namespace, pod)` в скользящем окне 30 с, выпускает `Incident` |
| `diagnostician` | Правилами классифицирует инцидент: категория, severity, confidence, кандидаты на remediation |
| `policy-agent` | YAML-плейбук решает: auto / manual / ignore / block |
| `safety` (внутри policy) | Гард по blast-radius: protected namespaces, low-confidence, одна реплика |
| `executor` | Выполняет действие в кластере (quarantine, delete, cordon, scale, rollback), пишет rollback-record |
| `supervisor` | REST API + веб-дашборд на `:8080`, очередь ручного подтверждения |

## Быстрый старт

### Требования
- Go 1.22+
- Docker
- kind или minikube
- Helm 3
- kubectl
- `make`, `curl`

### Однострочный demo
```bash
make demo
# поднимет kind-кластер, соберёт и загрузит образы, развернёт chart,
# задеплоит первый сценарий
kubectl -n mas-system port-forward svc/supervisor 8080:8080
# открыть http://localhost:8080
```

### Пошагово
```bash
# 1. Сборка бинарников в ./bin/
make build

# 2. Сборка Docker-образов
make images

# 3. Тесты
make test
# PASS: bus, safety, diagnostician, policy

# 4. Создать kind-кластер
make kind-up
make kind-load      # загрузить образы внутрь kind

# 5. Развернуть систему
make helm-install

# 6. Запустить сценарий атаки
make scenario-1     # подозрительный исходящий трафик
make scenario-2     # уязвимый образ
make scenario-3     # попытка privilege escalation

# 7. Инъекция Falco-алерта вручную (если Falco не установлен)
./scripts/inject-falco-alert.sh suspicious-outbound

# 8. Остановить всё
make helm-uninstall
make kind-down
```

## Сценарии атак

**Сценарий 1 — подозрительный outbound.**
Pod постоянно обращается на внешний хост вне allow-list. Playbook правило
`auto-quarantine-exfiltration` срабатывает автоматически: создаётся
NetworkPolicy deny-all, pod изолируется, SRE видит инцидент в дашборде.

**Сценарий 2 — уязвимый образ.**
Deployment закреплён на `nginx:1.14.0` с известными CVE. Сообщение
`VulnerableImage` → категория `vulnerability` → правило
`auto-rollback-vulnerable` откатывает Deployment на предыдущую ревизию.

**Сценарий 3 — privilege escalation.**
Pod пытается вызвать setuid-системные вызовы. Falco отдаёт сигнал
`Non sudo setuid` → категория `abuse`, severity `critical` → правило
`manual-approve-deletion` ставит действие `delete-pod` в очередь ручного
подтверждения. Оператор видит его в UI и жмёт Approve или Reject.

## Архитектура

### Почему многоагентная, а не монолит

Пайплайн обработки инцидента распадается на этапы с разными требованиями:
сбор — I/O-bound, корреляция — stateful, диагностика — CPU-bound и
обновляемая, действие — требует привилегий. Разделение по агентам даёт:

- независимую горизонтальную масштабируемость каждого этапа;
- жёсткий scope RBAC (только executor умеет удалять pod-ы; observer —
  read-only; диагностик вообще не видит cluster API);
- возможность заменить реализацию одного агента без перекомпиляции
  остальных (диагностик на ML вместо правил, policy на OPA и т.д.);
- изоляцию отказов: крэш correlator не ломает executor.

### Безопасность

1. **Blast-radius guard.** Прежде чем executor выполнит действие,
   policy agent консультируется с `safety.Guard`:
   - действия в protected namespaces (`kube-system`, `kube-public`)
     блокируются;
   - при confidence < 0.7 деструктивные действия переводятся в manual;
   - при `replicas ≤ 1` scale-down / delete-pod переводятся в manual.
2. **Rollback-record.** Перед каждой мутацией executor сохраняет
   исходный манифест в аннотации `mas.mirea.ru/previous-template`.
3. **RBAC минимальных прав.** Observer — read-only; executor —
   только pods / nodes / deployments / networkpolicies, без secrets и RBAC.
4. **Human-in-the-loop.** Критические действия по умолчанию требуют
   подтверждения в UI.

### Расширение playbook

Файл `deploy/policies/default-playbook.yaml`:

```yaml
rules:
  - name: "custom-rule-name"
    category: "exfiltration"          # или "*" для любой
    min_severity: "high"               # low|medium|high|critical
    min_confidence: 0.8                # 0.0..1.0
    mode: "auto"                       # auto|manual|ignore
    allowed_kinds: ["quarantine-pod"]  # в порядке приоритета
    blocked_kinds: ["delete-pod"]      # никогда не выбирать
```

Правила применяются сверху вниз; первое совпавшее — берётся.

### Добавление нового типа действий

1. Константа в `internal/model/model.go` (`ActionKind`).
2. Handler в `internal/remediation/executor.go` → `apply()`.
3. Оценка в `internal/safety/safety.go` → `disruptive()` / `hasSideEffects()`.
4. Тест в `safety_test.go`.

### Добавление нового правила диагностики

1. Добавить `Rule` в `DefaultRules()` в
   `internal/diagnostician/diagnostician.go`. Поля: `Name`, `Match`,
   `Category`, `Severity`, `Confidence`, `Evidence`, `Actions`.
2. Тест в `diagnostician_test.go`.

## Структура репозитория

```
k8s-mas/
├── cmd/                      entrypoints: supervisor, observer, correlator,
│                             diagnostician, policy-agent, executor
├── internal/
│   ├── agent/                базовый lifecycle, typed subscribe
│   ├── bus/                  Bus interface + MemBus + NatsBus
│   ├── config/               YAML + env loading
│   ├── correlator/           sliding-window grouping
│   ├── diagnostician/        rule-based classifier
│   ├── k8s/                  client creation (in-cluster / kubeconfig)
│   ├── model/                Observation, Incident, Diagnosis, Decision, ActionResult
│   ├── policy/               playbook loader + Decide()
│   ├── remediation/          executor: quarantine, delete, cordon, scale, rollback
│   ├── safety/               blast-radius guard
│   ├── telemetry/            events observer + Falco HTTP sink
│   └── ui/                   HTTP API + embedded HTML dashboard
├── deploy/
│   ├── helm/k8s-mas/         chart (Chart, values, deployments, services, rbac, cm)
│   ├── kind/kind-config.yaml
│   ├── policies/             default-playbook.yaml
│   └── scenarios/            01..03.yaml — demo attack deployments
├── scripts/
│   └── inject-falco-alert.sh чтобы тестировать без Falco
├── test/                     integration / e2e (TODO)
├── docs/                     architecture / operations / demo notes
├── ci/                       GitHub Actions workflow
├── Dockerfile                multi-stage, один файл на все бинарники
├── Makefile                  build, test, images, kind, helm, demo
├── go.mod
└── README.md                 ← этот файл
```

## Тесты

```bash
go test ./...
# ok internal/bus
# ok internal/diagnostician      (5 тестов)
# ok internal/policy             (5 тестов)
# ok internal/safety             (6 тестов)
```

Покрыта основная логика: корректность классификации, порядок применения
правил playbook, downgrade через safety guard, обработка пустых кандидатов.

## Лицензия

MIT. См. `LICENSE`.
