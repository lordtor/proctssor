# API Reference: sonarqube-service

## Обзор

sonarqube-service взаимодействует с workflow-движком через NATS-сообщения. Все команды отправляются через subject `wf.cmd.service.sonarqube-service.<operation>`, ответы возвращаются в `wf.resp.<instance_id>`.

## Формат сообщений NATS

### WorkflowCommand (входящее сообщение)

```json
{
  \"command_id\": \"uuid\",
  \"instance_id\": \"workflow-instance-uuid\",
  \"token_id\": \"token-uuid\",
  \"node_id\": \"node-id\",
  \"command_type\": \"service_task\",
  \"service_name\": \"sonarqube-service\",
  \"operation\": \"init_team_environment\",
  \"input_variables\": {
    \"team_name\": \"platform-team\"
  }
}
```

### ServiceResponse (исходящее сообщение)

```json
{
  \"command_id\": \"uuid\",
  \"instance_id\": \"workflow-instance-uuid\",
  \"token_id\": \"token-uuid\",
  \"node_id\": \"node-id\",
  \"status\": \"success\",
  \"output_variables\": {
    \"team_name\": \"platform-team\",
    \"initialized\": true
  },
  \"processed_at\": \"2026-04-15T12:00:00Z\"
}
```

## Коды статусов

| Статус | Описание |
|---|---|
| `success` | Операция выполнена успешно |
| `error` | Ошибка при выполнении |
| `timeout` | Превышен таймаут (30 сек) |

## Операции

### init_team_environment

Создаёт полное окружение команды в SonarQube.

**Subject:** `wf.cmd.service.sonarqube-service.init_team_environment`

**Input:**
```json
{
  \"team_name\": \"string (обязательно)\"
}
```

**Output:**
```json
{
  \"team_name\": \"string\",
  \"initialized\": true
}
```

**Коды ошибок:**
- `invalid_input` — отсутствует team_name
- `sonarqube_api_error` — ошибка API SonarQube

**Особенности:** Идемпотентна — пропускает уже существующие группы и шаблоны

---

### create_group

Создаёт группу пользователей в SonarQube.

**Subject:** `wf.cmd.service.sonarqube-service.create_group`

**Input:**
```json
{
  \"name\": \"string (обязательно)\",
  \"description\": \"string (опционально)\"
}
```

Поддерживает альтернативные имена: `group_name`, `groupName`

**Output:**
```json
{
  \"group_name\": \"string\",
  \"group_id\": \"string\",
  \"created\": true
}
```

**Коды ошибок:**
- `invalid_input` — отсутствует name
- `sonarqube_api_error` — группа уже существует или ошибка API

---

### set_global_permissions

Назначает глобальные разрешения группе.

**Subject:** `wf.cmd.service.sonarqube-service.set_global_permissions`

**Input:**
```json
{
  \"group_name\": \"string (обязательно)\",
  \"permissions\": [\"string\"] (обязательно)
}
```

**Доступные значения permissions:**
- `admin` — Administer System
- `profileadmin` — Administer Quality Profiles
- `gateadmin` — Administer Quality Gates
- `qualityprofileadmin` — Administer Quality Profiles
- `qualitygateadmin` — Administer Quality Gates
- `provisioning` — Provision Projects
- `scanner` — Execute Analysis
- `scan` — Execute Analysis

**Output:**
```json
{
  \"group_name\": \"string\",
  \"permissions\": [\"array\"],
  \"applied\": true
}
```

---

### create_permission_template

Создаёт шаблон разрешений.

**Subject:** `wf.cmd.service.sonarqube-service.create_permission_template`

**Input:**
```json
{
  \"name\": \"string (обязательно)\",
  \"description\": \"string (опционально)\",
  \"project_key_pattern\": \"string (опционально)\"
}
```

Поддерживает альтернативные имена: `template_name`, `templateName`, `projectKeyPattern`

**Output:**
```json
{
  \"template_id\": \"string\",
  \"template_name\": \"string\",
  \"description\": \"string\",
  \"project_key_pattern\": \"string\",
  \"created\": true
}
```

---

### health_check

Проверка работоспособности сервиса.

**Subject:** `wf.cmd.service.sonarqube-service.health_check`

**Input:** пустой объект `{}`

**Output:**
```json
{
  \"status\": \"healthy\",
  \"service_name\": \"sonarqube-service\",
  \"sonarqube_connected\": true,
  \"timestamp\": 1713182400
}
```

## Пример использования в BPMN

```xml
<serviceTask id=\"InitSonarQube\" name=\"Initialize SonarQube Team\">
  <ioSpecification>
    <dataInput id=\"initInput\" name=\"input\"/>
    <inputSet>
      <dataInputRef>initInput</dataInputRef>
    </inputSet>
    <outputSet>
      <dataOutputRef>initOutput</dataOutputRef>
    </outputSet>
  </ioSpecification>
  <dataInputAssociation>
    <assignment>
      <to>initInput</to>
      <from>${ 'team_name': team }</from>
    </assignment>
  </dataInputAssociation>
  <bpmn:extensionElements>
    < workflow:service name=\"sonarqube-service\" operation=\"init_team_environment\"/>
  </bpmn:extensionElements>
</serviceTask>
```

## Операция set_global_permissions с несколькими правами

```xml
<serviceTask id=\"SetSonarPermissions\" name=\"Set SonarQube Permissions\">
  <bpmn:extensionElements>
    < workflow:service name=\"sonarqube-service\" operation=\"set_global_permissions\"/>
  </bpmn:extensionElements>
  <dataInputAssociation>
    <assignment>
      <to>initInput</to>
      <from>${ 'group_name': 'sonar_platform-team', 'permissions': ['scan', 'provisioning'] }</from>
    </assignment>
  </dataInputAssociation>
</serviceTask>
```