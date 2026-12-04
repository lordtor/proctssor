# Руководство по развёртыванию sonarqube-service

## Требования

- Go 1.21+
- NATS Server с JetStream
- SonarQube 9+
- Docker (для контейнерного развёртывания)

## Сборка

```bash
# Локальная сборка
cd services/processor/platform-workflow/sonarqube-service
go build -o sonarqube-service ./cmd/server

# Docker-сборка
docker build -t sonarqube-service:latest -f sonarqube-service/Dockerfile .
```

## Конфигурация

### config.yaml

```yaml
server:
  host: 0.0.0.0
  port: 8082

nats:
  url: nats://localhost:4222
  timeout: 30s
  subscriber:
    subject_prefix: wf.cmd.service.sonarqube-service
    queue_group: sonarqube-service

sonarqube:
  url: http://localhost:9000
  token: your-sonar-token
  token_file: /run/secrets/sonarqube_token
  verify_tls: true

registry:
  engine_url: http://engine:8080
  heartbeat_interval: 30s
  timeout: 10s

service:
  name: sonarqube-service
  type: external
  endpoint: http://sonarqube-service:8082
```

### Переменные окружения

| Переменная | Описание | Приоритет |
|---|---|---|
| `SONARQUBE_URL` | Базовый URL SonarQube | Переопределяет config |
| `SONARQUBE_TOKEN` | API токен | Переопределяет config |
| `SONARQUBE_TOKEN_FILE` | Путь к файлу с токеном | Альтернатива токену |
| `NATS_URL` | NATS URL | Переопределяет config |
| `SERVER_PORT` | HTTP port | Переопределяет config (8082) |

## Docker Compose

```yaml
sonarqube-service:
  build:
    context: .
    dockerfile: sonarqube-service/Dockerfile
  container_name: sonarqube-service
  environment:
    - NATS_URL=nats://nats:4222
    - ENGINE_URL=http://engine:8080
    - SONARQUBE_URL=http://sonarqube:9000
    - SONARQUBE_TOKEN=sqa_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
    - SERVER_HOST=0.0.0.0
    - SERVER_PORT=8082
    - NATS_SUBJECT_PREFIX=wf.cmd.service.sonarqube-service
    - NATS_QUEUE_GROUP=sonarqube-service
  ports:
    - 8082:8082
  depends_on:
    nats:
      condition: service_healthy
    engine:
      condition: service_healthy
  networks:
    - bpmn-network
  healthcheck:
    test: [CMD, wget, --no-verbose, --tries=1, --spider, http://localhost:8082/health]
    interval: 10s
    timeout: 5s
    retries: 5
```

## Получение токена SonarQube

1. Войдите в SonarQube как администратор
2. Перейдите в Administration → Security → Users
3. Нажмите Create Token
4. Скопируйте токен (начинается с `sq`)

## Проверка работоспособности

```bash
# Health check
curl http://localhost:8082/health

# Ответ
{
  \"status\": \"healthy\",
  \"uptime\": 3600
}

# Readiness check
curl http://localhost:8082/ready

# Метрики Prometheus
curl http://localhost:8082/metrics
```

## Устранение неполадок

### SonarQube клиент недоступен

```
ERROR: sonarqube client unavailable: no token configured
```

**Решение**: Установите SONARQUBE_TOKEN или SONARQUBE_TOKEN_FILE

### Ошибка API SonarQube

```
ERROR: sonarqube api error: 401 Unauthorized
```

**Решение**: Проверьте валидность токена, проверьте права токена в SonarQube

### NATS timeout

```
WARN: failed to connect to NATS: dial tcp: i/o timeout
```

**Решение**: Проверьте доступность NATS-сервера и URL в конфигурации

### Группа уже существует

```
ERROR: sonarqube api error: 400 There is already a group with this name
```

**Решение**: Операция не идемпотентна. Используйте init_team_environment для безопасной инициализации