# disk-monitor

Пассивный монитор дисковой активности для Windows (только чтение телеметрии, без изменения файлов и процессов).

Компиляция выполняется внутри Linux Docker-контейнера (кросс-компиляция Go под `windows/amd64`, `CGO_ENABLED=0`), поэтому установка Go или Windows SDK на хост-систему не требуется. Готовый автономный `./dist/disk-monitor.exe` запускается напрямую в Windows без Docker.

## Возможности (Этап 2)

- **Топология дисков (read-only):** сопоставление логических томов Windows (`C:`, `D:`, ...) с физическими дисками (`PhysicalDrive0`, `PhysicalDrive1`, ...) через `IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS` и `IOCTL_STORAGE_GET_DEVICE_NUMBER`.
- **Пассивный сбор дискового I/O через ETW:** выделенная real-time системная ETW-сессия `DiskMonitorETW` (не конфликтует с `NT Kernel Logger` / Монитором ресурсов Windows), сбор операций чтения и записи (количество операций и байты), привязка к процессу (`PID` + имя исполняемого файла, с безопасным fallback на `<unknown>`), физическому диску и логическому тому.
- **Фильтрация:** возможность ограничить мониторинг конкретным физическим диском (`-disk`) и/или списком логических томов (`-volumes`).

---

## Сборка `.exe` через Docker

Из корневой директории проекта в PowerShell:

```powershell
powershell -ExecutionPolicy Bypass -File .\build.ps1
```

*(Если в PowerShell разрешён запуск локальных скриптов, достаточно `.\build.ps1`.)*

Дополнительные варианты:

```powershell
# Сборка с указанием версии и пересборкой Docker-образа (например, после изменения Dockerfile или go.mod)
powershell -ExecutionPolicy Bypass -File .\build.ps1 -Version "0.2.0" -RebuildImage

# Запуск напрямую через Docker Compose (без скрипта)
docker compose build builder
docker compose run --rm builder
```

Готовый файл выгружается в `.\dist\disk-monitor.exe`.

---

## Запуск в Windows

> **Важно (права доступа для ETW):**  
> Чтение системных ETW-событий ядра (`EVENT_TRACE_SYSTEM_LOGGER_MODE`) в Windows требует **запуска PowerShell / Терминала от имени администратора** (либо членства учётной записи в группе `Performance Log Users` и прав запуска системного логгера).  
> Если запустить без прав администратора, программа выведет карту дисков и понятное сообщение об ошибке прав доступа без аварийного завершения.  
> Режим просмотра только топологии (`-topology-only`) работает без запуска ETW.

### Примеры запуска

```powershell
# Базовый запуск: карта дисков + 12 секунд живого сбора по всем дискам
.\dist\disk-monitor.exe

# Задать длительность сбора (например, 15 секунд)
.\dist\disk-monitor.exe -duration 15s

# Фильтр по физическому диску
.\dist\disk-monitor.exe -disk PhysicalDrive0 -duration 12s

# Фильтр по конкретным логическим томам на выбранном физическом диске
.\dist\disk-monitor.exe -disk PhysicalDrive0 -volumes C:,D: -duration 12s

# Только вывести карту «Физический диск -> Логические диски» без запуска ETW
.\dist\disk-monitor.exe -topology-only
```

Нажатие `Ctrl+C` в любой момент досрочно останавливает сбор, корректно закрывает ETW-сессию `DiskMonitorETW` и выводит накопленную статистику.

---

## Полная очистка артефактов Docker этого проекта

Чтобы удалить контейнеры, сеть, локальные кеш-тома (`go-mod-cache`, `go-build-cache`), образ `disk-monitor-builder:latest` и неиспользуемый build-кэш этого проекта **без затрагивания чужих контейнеров, образов и томов на ПК**, выполните в корне проекта одну команду в PowerShell:

```powershell
docker compose down --rmi all --volumes --remove-orphans; docker image rm -f disk-monitor-builder:latest 2>$null; docker builder prune -f
```

*(Примечание: `docker compose down --rmi all --volumes --remove-orphans` удаляет только ресурсы данного `docker-compose.yml`, а `docker builder prune -f` очищает неиспользуемый BuildKit build-кэш и не трогает контейнеры, тегированные образы и тома других проектов.)*
