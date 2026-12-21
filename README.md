# Локальный отказоустойчивый контур мониторинга для Uptime Kuma

Локальный отказоустойчивый контур мониторинга для Uptime Kuma представляет собой двухуровневую инфраструктуру: продакшн-сервис **Uptime Kuma** с отказоустойчивым хранилищем **MariaDB Galera (3 ноды)** за балансировщиком **HAProxy** и полноценный контур наблюдаемости (**Prometheus**, **Grafana**, **cAdvisor**, **mysqld-exporter ×3**, **blackbox-exporter**, **node_exporter хоста macOS**). Управление жизненным циклом, конфигурацией и развертыванием автоматизировано через **Dagger Go SDK**; весь стенд поднимается одной командой `make deploy-all` с валидацией всех систем.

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
   - **MariaDB 11.4 (Galera), 3 ноды — `mariadb-node1/2/3`:** отказоустойчивое мульти-мастер хранилище. Каждая нода имеет собственный персистентный том `mariadb_nodeN_data`, общую конфигурацию репликации `configs/mariadb/galera.cnf` и healthcheck по флагам wsrep (`--galera_online --galera_ready`). Первичный bootstrap кластера выполняется однократно (маркер в `scripts/galera-entrypoint.sh`), схема и пользователи инициализируются через `configs/mariadb/init.sql` на node1. `stop_grace_period: 60s` гарантирует корректный уход ноды из кластера.
   - **HAProxy (кастомный образ из `configs/haproxy`):** TCP-балансировщик на :3306 со схемой single-writer — `node1` основной, `node2/3` в резерве (`backup`). Здоровье нод проверяется внешним скриптом `check-galera.sh` по готовности Galera; при падении writer'а соединения переключаются на backup-ноду без потери сервиса.
   - **Uptime Kuma 2.5.9:** сервис мониторинга, подключенный к БД строго через HAProxy (конфиг `configs/uptime-kuma/db-config.json`, hostname=`haproxy`). Запускается только после прохождения healthcheck балансировщика.
2. **Слой наблюдаемости (`docker-compose.monitoring.yml`):**
   - **Prometheus 2.54.1:** сборщик метрик (jobs: `mariadb` — 3 цели per-node, `cadvisor`, `blackbox-kuma-ping`, `node-exporter` — хост macOS).
   - **Grafana 11.2.0:** визуализация состояния контура. Автоматически настраивается Dagger-модулем через REST API (Data Source + дашборд `kuma-monitoring`, 17 панелей: здоровье Kuma, состояние и кворум Galera, подключения БД, ресурсы контейнеров и хоста).
   - **mysqld-exporter 0.15.1 ×3:** отдельные экспортёры для каждой ноды Galera (`configs/mysqld-exporter/node{1,2,3}.cnf`).
   - **blackbox-exporter 0.25.0:** HTTP-пробы доступности интерфейса Uptime Kuma (`probe_success`).
   - **cAdvisor 0.49.1:** сбор телеметрии ресурсов контейнеров (CPU, RAM Working Set, Disk I/O).
3. **Метрики хоста macOS:**
   - **node_exporter** запускается нативным бинарником с хоста (не в контейнере): Docker Desktop выполняет контейнеры в Linux-VM, и контейнерные экспортёры видят ресурсы VM, а не Mac. Prometheus скрейпит хост через `host.docker.internal:9100`. Жизненный цикл экспортёра привязан к командам Makefile: `scripts/host-metrics-up.sh` стартует его автоматически как prerequisite `deploy-monitoring`/`deploy-all`, `scripts/host-metrics-down.sh` останавливает при `down`/`clean`.

---

## 2. Системные требования и зависимости

Стенд протестирован и поддерживается на **macOS** (Apple Silicon / Intel).

### Необходимое ПО:
- **Docker Engine** `24.0+` или **Docker Desktop** `4.25+` (с поддержкой Docker Compose v2). Доступен сокет: /var/run/docker.sock.

- **Dagger CLI** v1.0.0-beta.25+ ([Инструкция по установке](https://docs.dagger.io/install)). Движок автоматизации развертывания.

- **Git** 2.40+ (протестировано на 2.54+). Критически необходим: Dagger использует Git для вычисления контекста репозитория, исключения файлов по .gitignore, разрешения зависимостей модулей и кэширования пайплайнов.

- **Go (Golang)** 1.22+ (протестировано на go1.26.0). Необходим для компиляции и работы с модулем Dagger Go SDK (.dagger/modules/Monitoring_Project-dev).

- **Homebrew** + `brew install node_exporter`. Нужен для метрик хоста macOS; бинарник ищется через `brew --prefix node_exporter`.

---

## 3. Структура проекта

```text
.
├── configs
│   ├── blackbox
│   │   └── blackbox.yml               # Конфигурация HTTP-проб Blackbox
│   ├── grafana
│   │   └── dashboards
│   │       └── dashboard.json         # Дашборд kuma-monitoring 
│   ├── haproxy
│   │   ├── Dockerfile                 # Сборка HAProxy со скриптом внешней проверки
│   │   ├── check-galera.sh            # Health-check готовности Galera для HAProxy
│   │   └── haproxy.cfg                # TCP single-writer: node1 writer, node2/3 backup
│   ├── mariadb
│   │   ├── galera.cnf                 # Конфигурация репликации wsrep для всех нод
│   │   ├── galera-healthcheck.cnf     # Учетные данные healthcheck-скрипта нод
│   │   └── init.sql                   # Скрипт инициализации пользователей MariaDB
│   ├── mysqld-exporter
│   │   └── node{1,2,3}.cnf            # Учетные данные экспортера per-node
│   ├── prometheus
│   │   └── prometheus.yml             # Конфиг скрапинга и таргетированных интервалов
│   └── uptime-kuma
│       └── db-config.json             # Настройки подключения Kuma к MariaDB (через HAProxy)
├── scripts
│   ├── chaos-test.sh                  # Автоматический Chaos Testing (kuma | node1..3 | cluster)
│   ├── galera-entrypoint.sh           # Однократный bootstrap первичного кластера Galera
│   ├── host-metrics-up.sh             # Старт node_exporter хоста macOS 
│   └── host-metrics-down.sh           # Остановка node_exporter хоста
├── .dagger                            # Go SDK Dagger-модуль
├── dagger.lock                        # Файл блокировки зависимостей
├── dagger.toml                        # Манифест модуля
├── docker-compose.app.yml             # Сервисы: 3× MariaDB Galera + HAProxy + Uptime Kuma
├── docker-compose.monitoring.yml      # Сервисы: Prometheus, Grafana, Exporters
├── Makefile                           # Основной интерфейс команд управления
└── README.md                          # Данная инструкция
```
---

## 4. Подготовка окружения

1. **Создание файла переменных окружения (`.env`):**
   ```bash
   cp .env.example .env
   ```

2. **Установка node_exporter для метрик хоста macOS:**
   ```bash
   brew install node_exporter
   ```

3. **Проверка прав на запуск скриптов:**
   ```bash
   chmod +x scripts/*.sh
   ```
4. **Наличие директории `.git` (ВАЖНО!):** Dagger определяет корень проекта по директории `.git`. Без неё команды Dagger не работают.
   - При клонировании репозитория (`git clone <url-репозитория>`) директория `.git` создаётся автоматически — ничего делать не нужно.
   - При распаковке архива (без `.git`) инициализируйте репозиторий вручную:
   ```bash
   git init
   ```
---

## 5. Пошаговый запуск

Вся оркестрация развертывания выполняется Dagger-модулем на Go. Доступны два способа управления: через шорткаты `Makefile` или прямые вызовы Dagger CLI.

Список доступных команд можно посмотреть:
```bash
make
#или
make help
```
Вывод:
```
Использование: make [команда]

Доступные команды:
  help                 Показать эту справку
  deploy-app           Запуск базы данных MariaDB и Uptime Kuma
  deploy-monitoring    Запуск Prometheus, Grafana и экспортеров
  configure-grafana    Настройка Prometheus Data Source и дашборда в Grafana
  deploy-all           Полный цикл: приложение + мониторинг + Grafana + финальная валидация всех систем
  down                 Остановить и удалить все контейнеры (с сохранением данных)
  clean                Полная очистка: удалить контейнеры, volumes (сброс БД) и сеть
```

### Вариант А: Быстрый запуск (`deploy-all`)

Команда выполняет последовательный подъем всей платформы (включая старт хостового node_exporter) и **валидирует готовность всех систем**: целевые цели Prometheus up, Kuma отвечает HTTP 200/302, Grafana исправна, дашборд импортирован.
```bash
make deploy-all
```

---

### Вариант Б: Поэтапный запуск через Dagger CLI

Если вы хотите выполнить шаги раздельно:

#### Шаг 1: Подъем слоя приложения (Galera + HAProxy + Kuma)
```bash
dagger call deploy-app \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"
```
*(Или шорткат `make deploy-app`)*
Dagger поднимает ноды Galera в правильном порядке (bootstrap первой → подключение остальных → healthy HAProxy) и запускает `uptime-kuma` только после того, как балансировщик перейдет в статус `healthy`. Если данные томов уже существуют, выполняется recovery-процедура (wsrep-recover → выбор ноды с максимальным seqno → bootstrap), а не пересоздание кластера.

#### Шаг 2: Подъем контура мониторинга
```bash
dagger call deploy-monitoring \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"
```
*(Или шорткат `make deploy-monitoring`)*
Поднимаются сервисы сбора телеметрии и дашбордов; перед этим автоматически стартует хостовый node_exporter.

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

### Назначение обязательных аргументов Dagger CLI

Команды Dagger в проекте выполняются с передачей трех обязательных флагов:

```bash
dagger call <команда> \
  --socket=/var/run/docker.sock \
  --host-dir="$PWD" \
  --cache-bust="$(date +%s)"

```
### Значения ключей:

#### `--socket=/var/run/docker.sock` - Обязательный параметр
* Пробрасывает UNIX-сокет хостового демона Docker внутрь изолированного сборочного контейнера Dagger Engine.
* **Архитектурное ограничение Dagger:** В Dagger Go SDK директива `+defaultPath` для типа `*dagger.Socket` заблокирована на уровне безопасности. Путь к сокету обязан передаваться явно в командной строке.

#### `--host-dir="$PWD"`

* Передает текущую рабочую директорию проекта с хоста в виде структуры `*dagger.Directory`.
* Предоставляет модулю доступ к манифестам, каталогам конфигураций и скриптам проекта. Без этого контекста Dagger не сможет смонтировать конфиги и запустить compose-файлы.

#### `--cache-bust="$(date +%s)"`

* Передает динамическое строковое значение текущего Unix-таймштампа в аргумент метода.
* Если входные файлы не менялись, Dagger считает результат неизменным и пропускает выполнение шагов. Чтобы Dagger не возвращал моментальный закэшированный статус, а гарантированно выполнял реальное развертывание и опрос API при каждом запуске `make`, переменная кэш-бастинга принудительно меняет хэш задачи.


---

## 6. Доступ к сервисам и учетные данные

После завершения развертывания в браузере доступны следующие сервисы:

| Сервис | URL | Учетные данные | Описание |
| :--- | :--- | :--- | :--- |
| **Grafana** | [http://localhost:3000](http://localhost:3000) | По дефолту: `admin` / `admin` | Главный дашборд здоровья и метрик |
| **Uptime Kuma** | [http://localhost:3001](http://localhost:3001) | Создаются при первом входе | Панель мониторинга веб-сервисов |
| **Prometheus** | [http://localhost:9090](http://localhost:9090) | Без авторизации | Сбор метрик, статус таргетов (`/targets`) |
| **cAdvisor** | [http://localhost:8080](http://localhost:8080) | Без авторизации | Метрики контейнеров cgroups |
| **blackbox-exporter** | [http://localhost:9115](http://localhost:9115) | Внутренний | Пробы доступности сервисов |
| **node_exporter (хост)** | [http://localhost:9100/metrics](http://localhost:9100/metrics) | Внутренний | Метрики macOS (CPU, RAM) |
| **HAProxy, mysqld-exporter** | только внутри `monitoring-net` | Внутренние | Порты на хост не публикуются |

---

## 7. Проверка работоспособности компонентов

Зайти в веб-интерфейс Grafana - http://localhost:3000 под admin:admin.
В интерфейсе отображается состояние Uptime Kuma, каждой ноды Galera и кворума кластера, а также информация о ресурсах контейнеров и хоста.

Для быстрой верификации контура из терминала выполните диагностические команды:

1. **Проверка статуса контейнеров Docker:**
   ```bash
   docker ps --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"
   ```
   *Критерий:* все 12 контейнеров стенда (3 ноды MariaDB, HAProxy, Uptime Kuma, Prometheus, Grafana, cAdvisor, blackbox, 3× mysqld-exporter) должны иметь статус `Up` (для нод и HAProxy — `Up ... (healthy)`).

2. **Проверка здоровья кластера Galera (через метрики):**
   ```bash
   curl -s http://localhost:9090/api/v1/query \
     --data-urlencode 'query=sum(mysql_up{job="mariadb"})' | jq -r '.data.result[0].value[1]'
   ```
   *Критерий:* возвращает `3` — все ноды доступны экспортёрам.

3. **Проверка таргетов Prometheus:**
   ```bash
   curl -s http://localhost:9090/api/v1/targets | jq -r '.data.activeTargets[] | "\(.labels.instance) [\(.labels.job)]: \(.health)"'
   ```
   *Критерий:* 6 целей (`mariadb-node1/2/3`, `cadvisor:8080`, `http://uptime-kuma:3001`, `macos-host`), все в статусе `up`.

4. **Проверка композитного здоровья нод (как на дашборде):**
   ```bash
   curl -s -G http://localhost:9090/api/v1/query \
     --data-urlencode 'query=sum(mysql_up{job="mariadb"} * mysql_global_status_wsrep_ready{job="mariadb"} * (mysql_global_status_wsrep_local_state{job="mariadb"} == bool 4) * mysql_global_status_wsrep_cluster_status{job="mariadb"})' \
     | jq -r '.data.result[0].value[1]'
   ```
   *Критерий:* возвращает `3` — все ноды Synced в компоненте Primary (панель «Galera Quorum»).

---

## 8. Автоматический Chaos Testing

Скрипт `scripts/chaos-test.sh` демонстрирует отказоустойчивость стенда: фиксацию аварии в Grafana и восстановление сервиса. Без аргументов (или с `-h/--help`) скрипт печатает справку.

### Сценарии:

| Сценарий | Что моделирует | Ожидаемое поведение |
| :--- | :--- | :--- |
| `kuma` | Отказ Uptime Kuma | Фаза 1: внезапный крах процесса (SIGKILL из namespace хоста VM) → контейнер поднимается **сам** по restart-policy (проверяется рост `RestartCount`). Фаза 2: `docker pause` → `probe_success=0` («Все Плохо» в Grafana) → `unpause` → восстановление |
| `node1` / `node2` / `node3` | Отказ одной ноды Galera | `docker stop` → `mysql_up{instance}=0`, «Galera Quorum» 3→2, плашка ноды → PROBLEM; сервис Kuma **жив** за счёт failover HAProxy на backup → `docker start` → возврат в кворум (3) |
| `cluster` | Потеря кворума (все 3 ноды) | `docker stop` всех нод → Healthy Nodes=0 → `make deploy-app` → recovery-ветка (wsrep-recover → bootstrap по max seqno) → 3/3 Synced |

### Запуск:
```bash
./scripts/chaos-test.sh node2
# Пауза на визуальный контроль аварии в Grafana (по умолчанию 30 с):
PAUSE_SECONDS=10 ./scripts/chaos-test.sh cluster
```

После фиксации каждой аварии скрипт выдерживает паузу (`PAUSE_SECONDS`) — в это время на http://localhost:3000 видны красные статусы плашек и провалы графиков, затем восстанавливает сервис и проверяет возврат метрик.

---

## 9. Остановка и очистка

- **Стандартная остановка контейнеров (с сохранением данных в volumes):**
  ```bash
  make down
  ```
  При следующем `make deploy-app`/`make deploy-all` кластер Galera поднимается через recovery-процедуру по существующим данным (bootstrap с ноды, имеющей максимальный seqno); данные Kuma сохраняются.

- **Полная очистка стенда (удаление контейнеров, томов БД и сети):**
  ```bash
  make clean
  ```
  *Внимание:* `clean` удаляет volumes — база будет создана заново с нуля.

Обе команды дополнительно останавливают хостовый node_exporter.

---

## 10. Диагностика и устранение неполадок

- **Ошибка `cannot set default path for Socket` в Dagger:**
  *Причина:* Политика безопасности Dagger запрещает задавать дефолтный путь сокета хоста внутри кода Go SDK.
  *Решение:* Передавайте сокет явно: `--socket=/var/run/docker.sock`. В `Makefile` это уже настроено по умолчанию.

- **На графиках Grafana отображается "No data" сразу после развертывания:**
  *Причина:* Функциям скорости `rate()` и `irate()` требуется минимум 2 точки сбора для расчета производной.
  *Решение:* Подождите 10–15 секунд после запуска; метод `deploy-all` уже содержит автоматическую задержку перед конфигурацией дашборда.

- **`brew services list` показывает node_exporter в статусе `none`:**
  *Это нормально.* Экспортёр запускается как фоновый процесс скриптом `scripts/host-metrics-up.sh` (nohup + pid-файл `.node_exporter.pid`, лог `/tmp/monitoring-node_exporter.log`), а не как launchd-сервис. Проверить его живость: `curl -s localhost:9100/metrics | head -3`.

- **Galera не поднимается после остановки всех нод:**
  *Причина:* кластер потерял кворум и требует bootstrap с самой последней по seqno ноды.
  *Решение:* `make deploy-app` — Dagger сам выполнит recovery (wsrep-recover по всем томам → выбор max seqno → bootstrap → подключение остальных нод).

- Не пугайтесь, первый деплой приложения может быть долгим около 5 минут (сборка образа HAProxy + bootstrap Galera).
- Если возникает ошибка, связанная с тем что порт занят, дефолтный порт можно изменить в `.env` файле.
