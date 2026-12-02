# aquaroutes

Telegram-бот водителя: PDF «Накладной на перевозку» из 1С → оптимальный маршрут (PDF с QR-кодами), порядок погрузки и ссылки на Яндекс.Карты. Спецификация — [SPEC.md](SPEC.md).

Маршрут строит отдельный сервис [all-maps](https://github.com/amarseillaise/all-maps-mcp); требования к нему — [docs/all-maps-api.md](docs/all-maps-api.md).

## Запуск

1. Склонировать all-maps рядом и заполнить его `.env` (README all-maps).
2. `cp .env.example .env` и заполнить: `ALL_MAPS_DIR`, `ALLMAPS_TOKEN` (тот же, что `MAPS_MCP_HTTP_TOKEN` у all-maps), `TELEGRAM_TOKEN`, `TELEGRAM_ALLOWED_IDS`.
3. `docker compose up -d --build`

При первом запуске в пустую базу загружаются стартовые данные: 8604 АЗС и справочник ручных точек.

## Тесты

```sh
go test ./...
go test -tags examples ./internal/...   # реальные накладные routes-examples/*.pdf — в git их нет, без них набор падает
```
