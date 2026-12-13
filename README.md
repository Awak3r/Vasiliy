# Vasiliy

Голосовой ассистент на ESP32-S3. Прошивка основана на [XiaoZhi](https://github.com/78/xiaozhi-esp32). Серверная часть написана на Go.

## Возможности

- Передача аудио Opus и управляющих сообщений через WebSocket.
- Распознавание речи, потоковая генерация ответа, синтез речи.
- Хранение пользовательских предпочтений с ограниченной очередью фоновых задач.
- OTA-обновления с проверкой RSA-PSS/SHA-256 и поддержкой HTTP Range.

## Архитектура

```mermaid
flowchart TD
    D[ESP32-S3] <-->|WebSocket / Opus| V[Go voice]
    V --> A[STT / VAD]
    V <-->|HTTP / NDJSON| R[Go robot]
    R <-->|stdio| C[Codex app-server]
    R --> M[JSON-профиль]
    V --> T[TTS]
    D <-->|HTTPS / HTTP Range| O[OTA]
```

| Каталог | Назначение |
|---|---|
| [server/voice](server/voice) | WebSocket, обработка аудио, OTA |
| [server/robot](server/robot) | HTTP API, потоковые ответы, память |
| [server/ota](server/ota) | OTA-сервис |
| [main](main) | Прошивка XiaoZhi |

## Запуск

Инструкция по запуску текстового backend и локального тестового стенда: [server/robot/README.md](server/robot/README.md).

Проверка текстового API и отдельного OTA-сервиса:

```sh
(cd server/robot && go test ./...)
(cd server/ota && go test ./...)
```

Для голосового сервера нужны зависимости CGO и настроенные STT/TTS-компоненты. Полный голосовой стенд требует дополнительной настройки.

## Исходный проект

[Документация XiaoZhi](README.upstream.md) · [Лицензия](LICENSE)
