# aquaroutes: one static binary with the seed data and fonts embedded.
# Secrets come from .env at run time and are never in the image. The database lives in the /data volume.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /aquaroutes ./cmd/aquaroutes && mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /aquaroutes /aquaroutes
# A named volume takes the directory owner from the image on first mount.
COPY --from=build --chown=nonroot:nonroot /data /data
VOLUME /data
ENTRYPOINT ["/aquaroutes"]
