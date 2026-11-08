# Локальный отказоустойчивый контур мониторинга для Uptime Kuma

Проект представляет собой двухуровневую инфраструктуру: продакшн-сервис **Uptime Kuma** с базой данных **MariaDB** и полноценный контур наблюдаемости (**Prometheus**, **Grafana**, **cAdvisor**, **mysqld-exporter**, **blackbox-exporter**). Управление жизненным циклом, конфигурацией и развертыванием автоматизировано через **Dagger Go SDK**.

---

## Содержание
1. [Архитектура решения](#1-архитектура-решения)
2. [Системные требования и зависимости](#2-системные-требования-и-зависимости)
3. [Структура проекта](#3-структура-проекта)
4. [Подготовка окружения](#4-подготовка-окружения)
5. [Пошаговый запуск](#5-пошаговый-запуск)
   - [Вариант А: Быстрый запуск «в одну команду»](#вариант-а-быстрый-запуск-deploy-all)
   - [Вариант Б: Поэтапный запуск через Dagger CLI](#вариант-б-поэтапный-запуск-через-dagger-cli)
6. [Доступ к сервисам и учетные данные](#6-доступ-к-сервисам-и-учетные-данные)
7. [Проверка работоспособности компонентов](#7-проверка-работоспособности-компонентов)
8. [Автоматический Chaos Testing](#8-автоматический-chaos-testing)
9. [Остановка и очистка](#9-остановка-и-очистка)
10. [Диагностика и устранение неполадок](#10-диагностика-и-устранение-неполадок)

---

## 1. Архитектура решения

Стенд разделен на два изолированных слоя `docker-compose`, объединенных общей внешней сетью `monitoring-net`:

1. **Слой приложения (`docker-compose.app.yml`):**
   - **MariaDB 11.4:** Хранилище данных с персистентным томом `mariadb_data`. Инициализирует пользователя и схему базы данных Kuma через скрипт `configs/mariadb/init.sql`. Имеет встроенный `healthcheck`.
   - **Uptime Kuma 2.5.9:** Сервис мониторинга, подключенный к MariaDB через конфиг `configs/uptime-kuma/db-config.json`. Запускается строго после успешного прохождения проверки здоровья СУБД (`condition: service_healthy`).
2. **Слой наблюдаемости (`docker-compose.monitoring.yml`):**
   - **Prometheus 2.54.1:** Сборщик метрик. Конфигурация оптимизирована для быстрого обнаружения сбоев (`scrape_interval: 1s` для СУБД).
   - **Grafana 11.2.0:** Визуализация состояния контура. Автоматически настраивается Dagger-модулем через REST API.
   - **mysqld-exporter 0.15.1:** Экспорт метрик MariaDB (`mysql_up`, сетевая активность, пулы соединений).
   - **blackbox-exporter 0.25.0:** HTTP-пробы доступности интерфейса Uptime Kuma (`probe_success`, задержка ответа).
   - **cAdvisor 0.49.1:** Сбор телеметрии ресурсов контейнеров (CPU, RAM Working Set, Disk I/O).

---

## 2. Системные требования и зависимости

Стенд протестирован и поддерживается на **macOS** (Apple Silicon / Intel), **Linux** (Ubuntu 22.04+) и **Windows 10/11** (WSL2 + Docker Desktop).

### Необходимое ПО:
- **Docker Engine** `24.0+` или **Docker Desktop** `4.25+` (с поддержкой Docker Compose v2).
- **Dagger CLI** `v0.12+` ([Инструкция по установке](https://docs.dagger.io/install)).
- **GNU Make** и утилиты: `bash`, `curl`, `jq`.
- Доступный Unix-сокет Docker: `/var/run/docker.sock`.

---

## 3. Структура проекта

```text
.
├── configs
│   ├── blackbox
│   │   └── blackbox.yml               # Конфигурация HTTP-проб Blackbox
│   ├── grafana
│   │   └── dashboards
│   │       └── dashboard.json         # Экспортированный дашборд состояния системы
│   ├── mariadb
│   │   └── init.sql                   # Скрипт инициализации пользователей MariaDB
│   ├── mysqld-exporter
│   │   └── .my.cnf                    # Учетные данные экспортера для доступа к MariaDB
│   ├── prometheus
│   │   └── prometheus.yml             # Конфиг скрапинга и таргетированных интервалов
│   └── uptime-kuma
│       └── db-config.json             # Настройки подключения Kuma к MariaDB
├── scripts
│   └── chaos-test.sh                  # Автоматический скрипт Chaos Testing
├── .dagger                            # Go SDK Dagger-модуль
├── docker-compose.app.yml             # Сервисы: MariaDB + Uptime Kuma
├── docker-compose.monitoring.yml      # Сервисы: Prometheus, Grafana, Exporters
├── Makefile                           # Основной интерфейс команд управления
├── .env.example                       # Шаблон переменных окружения
└── README.md                          # Данная инструкция
```

---

## 4. Подготовка окружения

1. **Клонирование репозитория и переход в проект:**
   ```bash
   git clone <URL_РЕПОЗИТОРИЯ>
   cd Monitoring_Project
   ```

2. **Создание файла переменных окружения (`.env`):**
   Скопируйте шаблон и при необходимости измените секреты:
   ```bash
   cp .env.example .env
   ```
   *Содержимое `.env` по умолчанию:*
   ```env
   # MariaDB
   MARIADB_ROOT_PASSWORD=root_secure_password
   MARIADB_DATABASE=uptime_kuma
   MARIADB_USER=kuma_user
   MARIADB_PASSWORD=kuma_secure_password

   # Uptime Kuma
   UPTIME_KUMA_PORT=3001

   # Grafana
   GF_SECURITY_ADMIN_PASSWORD=admin
   ```

3. **Проверка прав на запуск скриптов:**
   ```bash
   chmod +x scripts/chaos-test.sh
   ```

---

## 5. Пошаговый запуск

Вся оркестрация развертывания выполняется Dagger-модулем на Go. Доступны два способа управления: через шорткаты `Makefile` или прямые вызовы Dagger CLI.

### Вариант А: Быстрый запуск (`deploy-all`)

Команда выполняет последовательный подъем всей платформы, предотвращает race conditions и валидирует готовность:
```bash
make deploy-all
```
*Что произойдет:*
1. Создастся внешняя сеть `monitoring-net`.
2. Запустится и дождется готовности СУБД MariaDB, после чего поднимется Uptime Kuma.
3. Развернется стек Prometheus, Grafana, Exporters и cAdvisor.
4. Выдержится пауза 15 секунд для накопления начальных метрик в Prometheus TSDB.
5. Dagger подключится к API Grafana, зарегистрирует Prometheus Data Source и зальет дашборд.

---

### Вариант Б: Поэтапный запуск через Dagger CLI

Если вы хотите выполнить шаги раздельно в соответствии с требованиями ТЗ:

#### Шаг 1: Подъем слоя приложения и базы данных
```bash
dagger call deploy-app \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"
```
*(Или шорткат `make deploy-app`)*  
Dagger гарантирует, что контейнер `uptime-kuma` будет запущен только после того, как `mariadb` перейдет в статус `healthy`.

#### Шаг 2: Подъем контура мониторинга
```bash
dagger call deploy-monitoring \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"
```
*(Или шорткат `make deploy-monitoring`)*  
Поднимаются сервисы сбора телеметрии и дашбордов.

#### Шаг 3: Автоматическая настройка Grafana через API
```bash
dagger call configure-grafana \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"
```
*(Или шорткат `make configure-grafana`)*  
Dagger ожидает доступности эндпоинта `/api/health`, создает Data Source `prometheus` и выполняет POST-запрос с содержимым `dashboard.json`.

---

## 6. Доступ к сервисам и учетные данные

После завершения развертывания в браузере доступны следующие сервисы:

| Сервис | URL | Учетные данные | Описание |
| :--- | :--- | :--- | :--- |
| **Grafana** | [http://localhost:3000](http://localhost:3000) | `admin` / `admin` | Главный дашборд здоровья и метрик |
| **Uptime Kuma** | [http://localhost:3001](http://localhost:3001) | Создаются при первом входе | Панель мониторинга веб-сервисов |
| **Prometheus** | [http://localhost:9090](http://localhost:9090) | Без авторизации | Сбор метрик, статус таргетов (`/targets`) |
| **cAdvisor** | [http://localhost:8080](http://localhost:8080) | Без авторизации | Метрики контейнеров cgroups |
| **mysqld-exporter** | [http://localhost:9104/metrics](http://localhost:9104/metrics) | Внутренний | Метрики базы данных |
| **blackbox-exporter**| [http://localhost:9115](http://localhost:9115) | Внутренний | Пробы доступности сервисов |

---

## 7. Проверка работоспособности компонентов

Для быстрой верификации контура из терминала выполните диагностические команды:

1. **Проверка статуса контейнеров Docker:**
   ```bash
   docker ps --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"
   ```
   *Критерий:* все 7 контейнеров должны иметь статус `Up`, у контейнера `mariadb` должно быть `(healthy)`.

2. **Проверка подключения Uptime Kuma к MariaDB:**
   ```bash
   docker logs uptime-kuma --tail 30 | grep -i "connected"
   ```
   *Критерий:* в логах присутствует запись об успешном подключении к базе данных MariaDB.

3. **Проверка таргетов Prometheus:**
   ```bash
   curl -s http://localhost:9090/api/v1/targets | jq -r '.data.activeTargets[] | "\(.labels.job): \(.health)"'
   ```
   *Критерий:* для всех джоб (`mariadb`, `uptime-kuma`, `cadvisor`, `prometheus`) статус должен быть равен `up`.

4. **Проверка отдачи метрик Grafana API:**
   ```bash
   curl -s -u admin:admin \
     "http://localhost:3000/api/datasources/proxy/uid/prometheus/api/v1/query?query=mysql_up" \
     | jq -r '.data.result[0].value[1]'
   ```
   *Критерий:* команда возвращает значение `1`.

---

## 8. Автоматический Chaos Testing

В проект встроен автоматический сценарий валидации отказоустойчивости, полностью закрывающий требования ТЗ:
1. Валидирует исходный статус сервиса в Grafana (`UP`).
2. Останавливает контейнер (`docker stop mariadb`).
3. Контролирует фиксацию аварии через Grafana API (смена статуса на **DOWN**, плашка «Все Плохо»).
4. Выдерживает 30-секундную паузу для визуального контроля в веб-интерфейсе Grafana.
5. Восстанавливает сервис (`docker start mariadb`).
6. Проверяет возврат дашборда Grafana в нормальное состояние (**UP**).

### Запуск Chaos Test:

Через Makefile:
```bash
make chaos-test
```

Либо прямым вызовом скрипта:
```bash
./scripts/chaos-test.sh mariadb
```
*(Скрипт также поддерживает тестирование Uptime Kuma: `./scripts/chaos-test.sh uptime-kuma`)*.

---

## 9. Остановка и очистка

- **Стандартная остановка контейнеров (с сохранением данных в volumes):**
  ```bash
  make down
  ```

- **Полная очистка стенда (удаление контейнеров, томов БД и сети):**
  ```bash
  make clean
  ```

- **Атомарная выгрузка изменений дашборда из Grafana в репозиторий:**
  Если вы вносили правки в панели через веб-интерфейс, сохраните их обратно в файл:
  ```bash
  make export-dashboard
  ```

---

## 10. Диагностика и устранение неполадок

- **Ошибка `cannot set default path for Socket` в Dagger:**  
  *Причина:* Политика безопасности Dagger запрещает задавать дефолтный путь сокета хоста внутри кода Go SDK.  
  *Решение:* Передавайте сокет явно: `--socket=/var/run/docker.sock`. В `Makefile` это уже настроено по умолчанию.

- **На графиках Grafana отображается "No data" сразу после развертывания:**  
  *Причина:* Функциям скорости `rate()` и `irate()` требуется минимум 2 точки сбора для расчета производной.  
  *Решение:* Подождите 10–15 секунд после запуска; метод `deploy-all` уже содержит автоматическую задержку перед конфигурацией дашборда.

- **Сброс пароля администратора Grafana вручную:**  
  Если пароль из `.env` не подошел к существующему тому:
  ```bash
  docker exec -it grafana grafana-cli admin reset-admin-password admin
  ```