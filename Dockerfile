# syntax=docker/dockerfile:1

# Stage 1: Build static Go binary (Echo v4 + Huma v2 + Scalar + JWT + pgx/v5 + sqlc + embedded migrations)
FROM golang:alpine AS builder
WORKDIR /src
ENV GOTOOLCHAIN=auto
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY migrations/ ./migrations/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/c3-api ./cmd/api

# Stage 2: Minimal distroless runtime (~15MB total image, fast Railway Serverless cold-start)
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=builder /out/c3-api /app/c3-api

ENV APP_ENV=production \
    DB_AUTO_MIGRATE=true \
    DB_MIN_CONNS=0 \
    DB_MAX_CONNS=5 \
    DB_MAX_CONN_IDLE_TIME=2m

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/c3-api"]
