# aquaroutes

A Telegram bot for a delivery driver: a 1C "Накладная на перевозку" (transport invoice) PDF in — an optimal route PDF with QR codes, the pallet loading order and Yandex Maps links out. Specification (in Russian): [SPEC.md](SPEC.md).

Routes are built by the separate [all-maps](https://github.com/amarseillaise/all-maps-mcp) service; the requirements for it are in [docs/all-maps-api.md](docs/all-maps-api.md).

## Running

1. Clone all-maps next to this repository and fill in its `.env` (see the all-maps README). aquaroutes needs the Yandex geocoder and Geosuggest there: `MAPS_MCP_GEOCODER=yandex_geocoder`, `YANDEX_GEOCODER_API_KEY` and `YANDEX_SUGGEST_API_KEY`.
2. `cp .env.example .env` and fill in `ALL_MAPS_DIR`, `ALLMAPS_TOKEN` (the same as `MAPS_MCP_HTTP_TOKEN` of all-maps), `TELEGRAM_TOKEN` and `TELEGRAM_ALLOWED_IDS`.
3. `docker compose up -d --build`

On first start an empty database is loaded with the seed data: 8604 fuel stations and the known unbranded points.

## Database

SQLite in the `aquaroutes_aquaroutes-data` volume, `/data/aquaroutes.db` in the container: stations, points entered by the driver or found by the geocoder, and jobs, which are also the route cache. There are no migrations: if the schema version changed, aquaroutes refuses to start, and the database is deleted. The next start loads the seed data into the new empty database.

```sh
docker compose rm -sf aquaroutes
docker volume rm aquaroutes_aquaroutes-data
docker compose up -d
```

Do not use `docker compose down -v`: it also deletes the all-maps volume with the daily Yandex quota counters.

## Tests

```sh
go test ./...
go test -tags examples ./internal/...   # local data not in git: real invoices routes-examples/*.pdf and raw brand responses data/seed/raw/; fails without them
```
