FROM golang:1.26-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /email-sandbox ./cmd/server/

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app

WORKDIR /app

RUN mkdir -p /app/data && chown app:app /app/data

COPY --from=builder /email-sandbox ./email-sandbox
COPY --chown=app:app web/ ./web/

ENV HTTP_ADDR=":8080" \
    SMTP_ADDR="0.0.0.0:1025" \
    IMAP_ADDR="0.0.0.0:1143" \
    WEB_DIR="/app/web"

VOLUME ["/app/data"]

USER app

EXPOSE 8080 1025 1143

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/health >/dev/null 2>&1 || exit 1

CMD ["./email-sandbox"]
