# aquaroutes: один статический бинарник, стартовые данные и шрифты встроены.
# Секреты — из .env при запуске, в образе их нет. База — в томе /data.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /aquaroutes ./cmd/aquaroutes && mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /aquaroutes /aquaroutes
# Именованный том при первом подключении наследует владельца каталога из образа.
COPY --from=build --chown=nonroot:nonroot /data /data
VOLUME /data
ENTRYPOINT ["/aquaroutes"]
