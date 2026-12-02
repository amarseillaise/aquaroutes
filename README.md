# aquaroutes

A Telegram bot for a delivery driver: a 1C "Накладная на перевозку" (transport invoice) PDF in — an optimal route PDF with QR codes, the pallet loading order and Yandex Maps links out. Specification (in Russian): [SPEC.md](SPEC.md).

Routes are built by the separate [all-maps](https://github.com/amarseillaise/all-maps-mcp) service; the requirements for it are in [docs/all-maps-api.md](docs/all-maps-api.md).

## Running

1. Clone all-maps next to this repository and fill in its `.env` (see the all-maps README).
2. `cp .env.example .env` and fill in `ALL_MAPS_DIR`, `ALLMAPS_TOKEN` (the same as `MAPS_MCP_HTTP_TOKEN` of all-maps), `TELEGRAM_TOKEN` and `TELEGRAM_ALLOWED_IDS`.
3. `docker compose up -d --build`

On first start an empty database is loaded with the seed data: 8604 fuel stations and the known unbranded points.

## Tests

```sh
go test ./...
go test -tags examples ./internal/...   # local data not in git: real invoices routes-examples/*.pdf and raw brand responses data/seed/raw/; fails without them
```
