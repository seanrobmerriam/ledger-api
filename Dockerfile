# syntax=docker/dockerfile:1
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The SQLite driver is pure Go, so the binary is fully static.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ledgerd ./cmd/ledgerd
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /ledgerd /ledgerd
# The data directory belongs to the nonroot user so SQLite can write there,
# and a named volume mounted on it inherits that ownership.
COPY --from=build --chown=65532:65532 /data /data
WORKDIR /data
ENV LEDGER_ADDR=:8080 LEDGER_DB=/data/ledger.db
EXPOSE 8080
ENTRYPOINT ["/ledgerd"]
