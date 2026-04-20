# Демонстрация

Три сценария показывают ключевые возможности системы: автоматическую
изоляцию, автоматический откат, и подтверждение человеком критических
действий.

## Подготовка

```bash
# 1. Поднять кластер и развернуть систему
make kind-up
make kind-load
make helm-install

# 2. Открыть дашборд (в отдельном терминале)
kubectl -n mas-system port-forward svc/supervisor 8080:8080
# → http://localhost:8080
```

Дашборд показывает четыре блока:
- KPI сверху (счётчики наблюдений, инцидентов, решений, действий, pending)
- Инциденты слева с цветной полосой по severity
- Pending подтверждения справа сверху с кнопками Approve / Reject
- История решений справа снизу

## Сценарий 1 — auto quarantine

```bash
make scenario-1
# Запускает 2 pod-а suspicious-outbound в ns/mas-demo

# Инъекция Falco-алерта (реальный Falco даёт то же самое)
POD=$(kubectl -n mas-demo get po -l app=suspicious-outbound -o jsonpath='{.items[0].metadata.name}')
kubectl -n mas-system port-forward svc/runtime-sink 8081:8081 &
./scripts/inject-falco-alert.sh suspicious-outbound $POD
```

Что происходит в дашборде:
1. Через 1-2 сек — observation в счётчике
2. Через 30 сек (окно correlator) — incident появляется в левой колонке
3. Почти сразу после — diagnosis: category=exfiltration, severity=high, conf=0.85
4. Следом decision: mode=auto, policy=auto-quarantine-exfiltration,
   action=quarantine-pod
5. И action: success, "deny-all NetworkPolicy applied"

Проверка:
```bash
kubectl -n mas-demo get networkpolicy
# NAME                        POD-SELECTOR                         AGE
# quarantine-<pod-name>       mas.mirea.ru/quarantine-of=<pod>    5s

kubectl -n mas-demo exec $POD -- wget -T 3 -q -O- http://example.invalid/beacon
# Timeout (сеть закрыта)
```

## Сценарий 2 — auto rollback

```bash
# Сначала задеплоим "хорошую" версию
kubectl -n mas-demo create deployment legacy-app --image=nginx:1.25.3
kubectl -n mas-demo wait --for=condition=available deploy/legacy-app --timeout=60s

# Теперь "ломаем" — подменяем на старый уязвимый образ
make scenario-2

# Инъекция наблюдения от trivy-operator (эмуляция)
./scripts/inject-falco-alert.sh vulnerable-image
```

Что происходит:
1. Incident открывается с observation от trivy
2. Diagnosis: category=vulnerability, severity=high, conf=0.75
3. Decision: mode=auto, policy=auto-rollback-vulnerable
4. Executor: rollback-deployment → Deployment возвращается на nginx:1.25.3
5. В аннотациях Deployment появляется `mas.mirea.ru/previous-template` —
   для возможного отката самой remediation

Проверка:
```bash
kubectl -n mas-demo get deploy legacy-app -o jsonpath='{.spec.template.spec.containers[0].image}'
# nginx:1.25.3   ← откат сработал
```

## Сценарий 3 — human-in-the-loop

```bash
make scenario-3

POD=$(kubectl -n mas-demo get po -l app=privesc-app -o jsonpath='{.items[0].metadata.name}')
./scripts/inject-falco-alert.sh privilege-escalation $POD
```

Что происходит:
1. Incident → Diagnosis: category=abuse, severity=critical, conf=0.9
2. Decision: mode=**manual**, policy=manual-approve-deletion,
   action=delete-pod
3. В дашборде во второй колонке появляется блок Pending с кнопками
   «подтвердить» и «отклонить»
4. Executor ничего не делает, пока нет approver

Клик «подтвердить»:
- UI POST-ит `/api/approve` с incident_id
- Supervisor помечает Decision.ApproverID и перепубликует его
- Executor выполняет delete-pod → Deployment controller создаёт
  новую реплику

Клик «отклонить»:
- Перепубликуется Decision с mode=ignore, reason="rejected by <user>"
- Executor ничего не делает
- Incident остаётся в истории для аудита

## Безопасность в действии

### Попытка действия в kube-system
```bash
# Инъекция алерта с target в kube-system
curl -X POST http://localhost:8081/falco -H 'Content-Type: application/json' -d '{
  "time": "'$(date -u +%Y-%m-%dT%H:%M:%SZ)'",
  "rule": "PrivilegeEscalation",
  "priority": "Critical",
  "output": "setuid in kube-system",
  "output_fields": {
    "k8s.ns.name": "kube-system",
    "k8s.pod.name": "kube-proxy-xxx",
    "container.name": "kube-proxy"
  }
}'
```

Результат: Decision.mode = **block**, policy=manual-approve-deletion,
reason="matched: manual-approve-deletion", но safety guard заблокировал
действие. В логах executor: ничего не происходит. В UI — incident
остаётся видимым, но без pending approval.

### Низкая confidence
Если confidence < 0.7 на destructive action, guard автоматически
переводит в manual — критичное действие не уйдёт в auto даже если
playbook говорит auto.

## Остановка

```bash
make helm-uninstall
make kind-down
```
