# SonarQube Service

## Обзор

**sonarqube-service** — внешний сервис-интеграция платформы workflow для управления качеством кода через SonarQube API. Сервис получает команды от workflow-движка через NATS (JetStream), выполняет операции управления группами, разрешениями и шаблонами в SonarQube и возвращает результаты обратно в движок.

## Назначение

- Создание групп пользователей в SonarQube
- Настройка глобальных разрешений для групп
- Управление шаблонами разрешений
- Полная инициализация окружения команды (DevOps-автоматизация)

## Архитектура

```
┌─────────────────┐     NATS      ┌───────────────────────┐    REST API    ┌──────────────┐
│  Workflow Engine │ ──────────>  │  sonarqube-service    │ ─────────────> │  SonarQube   │
│                  │ <──────────  │  (port 8082)          │                │  (port 9000) │
└─────────────────┘   responses   └───────────────────────┘                └──────────────┘
```

Сервис построен по архитектуре request-reply через NATS JetStream. При запуске регистрируется в workflow-движке и периодически отправляет heartbeat.

## Поддерживаемые операции

### init_team_environment

Полная инициализация окружения команды. Выполняет:
- Создание группы `sonar_<team_name>`
- Назначение глобальных прав `scan` и `provisioning`
- Создание шаблона разрешений с маской `<team_name>-.*`
- Назначение прав шаблона группе и служебным группам

**Входные переменные:**
| Параметр | Тип | Обязательность | Описание |
|---|---|---|---|
| `team_name` | string | Да | Имя команды |

**Выходные переменные:** `team_name`, `initialized: true`

### create_group

Создание группы пользователей SonarQube с префиксом `sonar_`.

**Входные переменные:**
| Параметр | Тип | Обязательность | Альтернативы |
|---|---|---|---|
| `name` | string | Да | `group_name`, `groupName` |
| `description` | string | Нет | Описание группы |

**Выходные переменные:** `group_name`, `group_id`, `created: true`

### set_global_permissions

Назначение глобальных разрешений группе.

**Входные переменные:**
| Параметр | Тип | Обязательность | Описание |
|---|---|---|---|
| `group_name` | string | Да | Имя группы |
| `permissions` | []string | Да | Список прав |

**Доступные права:** `admin`, `profileadmin`, `gateadmin`, `qualityprofileadmin`, `qualitygateadmin`, `provisioning`, `scanner`, `scan`

**Выходные переменные:** `group_name`, `permissions`, `applied: true`

### create_permission_template

Создание шаблона разрешений с маской проекта.

**Входные переменные:**
| Параметр | Тип | Обязательность | Описание |
|---|---|---|---|
| `name` | string | Да | Название шаблона |
| `description` | string | Нет | Описание |
| `project_key_pattern` | string | Нет | Маска ключей проектов (regex) |

**Выходные переменные:** `template_id`, `template_name`, `description`, `project_key_pattern`, `created: true`

### health_check

Диагностическая проверка состояния сервиса.

**Выходные переменные:** `status`, `service_name`, `sonarqube_connected`, `timestamp`

## Коды ошибок

| Код | Описание |
|---|---|
| `sonarqube_client_unavailable` | SonarQube-клиент не инициализирован (нет токена) |
| `invalid_input` | Отсутствует обязательный параметр |
| `sonarqube_api_error` | Ошибка при вызове SonarQube API |
| `unknown_operation` | Операция не распознана |

## Переменные окружения

| Переменная | Описание |
|---|---|
| `NATS_URL` | URL NATS-сервера |
| `ENGINE_URL` | URL workflow-движка |
| `SONARQUBE_URL` | Базовый URL SonarQube |
| `SONARQUBE_TOKEN` | Токен API (из переменной или файла) |

## HTTP-эндпойнты

| Путь | Метод | Описание |
|---|---|---|
| `/health` | GET | Health check с проверкой NATS и SonarQube |
| `/ready` | GET | Readiness check |
| `/live` | GET | Liveness check |
| `/info` | GET | Информация о сервисе |
| `/metrics` | GET | Prometheus-метрики |
| `/openapi.yaml` | GET | OpenAPI спецификация |

## Метрики Prometheus

- `sonarqube_service_workflow_commands_total` — счётчик команд по operation/status/error_code
- `sonarqube_service_workflow_command_duration_seconds` — время обработки команд
- `sonarqube_service_workflow_responses_total` — счётчик ответов
- `sonarqube_service_workflow_commands_in_flight` — количество команд в обработке
- `sonarqube_service_dependency_up` — статус зависимостей (NATS, SonarQube)

## Особенности

- **Аутентификация**: Basic Auth (токен как username, пустой пароль)
- **Алиасы операций**: `initteamenvironment` → `init_team_environment` и т.д.
- **Автоинициализация группы**: `init_team_environment` идемпотентна — пропускает уже существующие ресурсы
- **Трассировка**: OpenTelemetry с propagator в NATS-headers

## Развёртывание

См. [DEPLOYMENT.md](DEPLOYMENT.md)