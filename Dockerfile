FROM golang:1.26-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /nao-pad .

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 appuser

COPY --from=builder /nao-pad /usr/local/bin/nao-pad

USER appuser
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/nao-pad"]
