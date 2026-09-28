# syntax=docker/dockerfile:1

# ---- build stage -----------------------------------------------------------
# The builder is pinned to the module's go directive (go 1.27.1 in go.mod);
# a 1.22-era base cannot compile this module — several pinned dependencies
# (x/crypto v0.57.0, x/net v0.59.0, pgx v5.11.0) require go >= 1.26.
FROM golang:1.27.1-alpine AS build
WORKDIR /src

# Cache the module downloads before copying the source so dependency layers
# survive source-only edits.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/nabard-community .

# ---- runtime stage ----------------------------------------------------------
FROM alpine:3.22

# ca-certificates: the crawler and the Metis translation client speak HTTPS.
# tzdata: correct wall-clock time for logs and timestamps.
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H -u 10001 app

WORKDIR /app
COPY --from=build /out/nabard-community /app/nabard-community

USER app
EXPOSE 8086
ENTRYPOINT ["/app/nabard-community"]
