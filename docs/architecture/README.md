# Архитектура

## Общая картина

```
┌─────────────────────────────────────────────────────────────────────┐
│                           Kubernetes кластер                        │
│                                                                     │
│  ┌───────────┐   ┌──────────┐   ┌─────────────┐   ┌─────────────┐ │
│  │ API       │   │ kubelet  │   │ Falco /     │   │ trivy-op.   │ │
│  │ events    │   │ metrics  │   │ Tetragon    │   │ CVE reports │ │
│  └─────┬─────┘   └────┬─────┘   └──────┬──────┘   └──────┬──────┘ │
│        │              │                │                 │        │
│        ▼              ▼                ▼                 ▼        │
│     ┌─────────────────────────────────────────────────────┐       │
│     │                     Observer                        │       │
│     │  (watch events API + HTTP sink for Falco webhooks)  │       │
│     └──────────────────────┬──────────────────────────────┘       │
│                            │ Observation                          │
│                            ▼                                      │
│     ┌─────────────────────────────────────────────────────┐       │
│     │                    NATS bus                         │       │
│     │    mas.observations / .incidents / .diagnoses /     │       │
│     │             .decisions / .actions                   │       │
│     └───┬─────────┬───────────────┬──────────────┬────────┘       │
│         │         │               │              │                 │
│  observations   incidents      diagnoses     decisions             │
│         │         │               │              │                 │
│         ▼         ▼               ▼              ▼                 │
│     ┌────────┐ ┌──────────┐ ┌──────────┐ ┌──────────┐             │
│     │ Corre- │ │Diagnost- │ │ Policy   │ │ Executor │             │
│     │ lator  │ │ ician    │ │ agent    │ │          │             │
│     │ (sliding│ │ (rules) │ │(playbook │ │(k8s API) │             │
│     │ window)│ │          │ │ +safety) │ │          │             │
│     └────────┘ └──────────┘ └──────────┘ └────┬─────┘             │
│                                               │                    │
│                                               ▼                    │
│                                   ┌──────────────────┐             │
│                                   │ Supervisor UI    │             │
│                                   │ (:8080 REST+HTML)│             │
│                                   │ manual approvals │             │
│                                   └──────────────────┘             │
└─────────────────────────────────────────────────────────────────────┘
```

## Принципы

**Один объект — одна тема.** Каждый этап пайплайна читает из одного subject
и пишет в другой. Никаких shared mutable state между агентами — только
события на шине. Это даёт воспроизводимость и возможность прогнать один
и тот же инцидент ещё раз, подменив только один агент.

**Agent = process.** В production каждый агент — отдельный Deployment с
минимально необходимым RBAC. Для демо и unit-тестов можно поднять всё
в одном процессе через `supervisor --embedded` с MemBus.

**Right-sized для K8s.** Correlator stateful, но состояние — in-memory
sliding window, не нужен внешний store. При падении восстанавливается
из новых событий за один window (30 с по умолчанию). Это осознанный
компромисс: потеря ~30 с истории при крэше против сложности внешнего
хранилища.

## Потоки данных

### Observation
Сырое наблюдение. Источник — один из четырёх: K8s events API,
Prometheus-метрики, audit log, runtime tools (Falco/Tetragon).
Обязательные поля: `id`, `timestamp`, `source`, `kind`, `target`.

### Incident
Группа наблюдений с одним `target` (namespace/kind/name), накопленных
за окно ≥ 30 с. Correlator закрывает инцидент, когда окно прошло без
новых наблюдений на этот target.

### Diagnosis
Результат работы `Diagnostician.analyse()`. Включает:
- `severity` ∈ {low, medium, high, critical}
- `confidence` ∈ [0, 1]
- `category` — строка из фиксированного набора (exfiltration, abuse,
  vulnerability, misconfig, unclassified)
- `candidates` — упорядоченный список `ActionProposal`

### Decision
Вердикт policy agent. `mode` ∈ {auto, manual, ignore, block}.
Auto — executor выполнит; manual — попадёт в очередь на подтверждение;
ignore — ничего не делать; block — safety guard запретил (например,
действие в `kube-system`).

### ActionResult
Итог работы executor. Содержит `success`, `message`, опционально
`RollbackInfo` — данные для отката.

## Безопасность

### Blast-radius guard
`internal/safety/safety.go`. Отдельный компонент, который policy
консультирует перед каждым решением. Три проверки:

1. **Protected namespaces.** `kube-system`, `kube-public`, `mas-system` —
   блокируем любые action кроме `alert`/`none`.
2. **Confidence threshold.** Если `confidence < 0.7` и действие
   деструктивное — понижаем до `manual`.
3. **Replica check.** Если target — Deployment с `replicas ≤ 1` и
   action — disruptive (`delete-pod`, `scale-down`, `rollback-deployment`,
   `cordon-node`) — понижаем до `manual`.

### Rollback
Executor перед мутацией сохраняет исходник в аннотации
`mas.mirea.ru/previous-template`. Cupervisor может запросить откат через
API `/api/rollback/{incident_id}` (запланировано в следующей итерации).

### RBAC
Отдельные ServiceAccount для observer и executor. Observer — read-only
(`get`, `list`, `watch` на events/pods/nodes/namespaces). Executor —
только то, что реально нужно: pods, nodes, deployments, networkpolicies.
Никаких secrets, serviceaccounts, rbac, cluster-admin.

## Расширение

### Новый источник наблюдений
Реализовать агент, который пишет `model.Observation` на
`bus.SubjectObservations`. Всё. Остальной пайплайн не меняется.

### Новое правило диагностики
Добавить элемент в `DefaultRules()` в
`internal/diagnostician/diagnostician.go`. Минимум: `Name`, `Match`,
`Category`, `Severity`, `Confidence`. Опционально `Actions`, `Evidence`.
Unit-тест в том же пакете.

### ML-классификатор вместо правил
Заменить `Diagnostician.analyse()` на вызов внешней модели. Интерфейс
неизменен: `(*Incident) -> Diagnosis`. Диагностик — один из агентов,
его можно передеплоить независимо.

### Новое действие (ActionKind)
1. Константа в `model.ActionKind`.
2. Case в `executor.apply()`.
3. Классификация в `safety.disruptive()` / `hasSideEffects()`.
4. (Опционально) `ReversibleIn`, если действие обратимое.
