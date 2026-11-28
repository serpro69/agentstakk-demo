# relay

A small webhook relay. Producers POST events to it, and it forwards each event to every configured subscriber.

This is the demo project for [Agentstakk](https://github.com/serpro69/agentstakk). Its history after the initial commit was produced in a recorded Agentstakk session.

## Run

```bash
RELAY_SUBSCRIBERS=http://localhost:9001/hook,http://localhost:9002/hook go run .
curl -X POST localhost:8080/events -d '{"type":"order.created","payload":{"order":42}}'
```

| Variable | Default | Meaning |
|---|---|---|
| `RELAY_ADDR` | `:8080` | Listen address |
| `RELAY_SUBSCRIBERS` | (none) | Comma-separated subscriber URLs |
| `RELAY_WORKERS` | `4` | Concurrent delivery workers |
| `RELAY_QUEUE_SIZE` | `1024` | Events buffered before the API returns 503 |

## API

- `POST /events` with `{"type": "...", "payload": {...}}` returns `202 {"id": "..."}`.
  - Returns `400` for invalid input.
  - Returns `503` when the queue is full.
- `GET /healthz` returns `200`.

Each subscriber receives the event as JSON: `{"id", "type", "payload"}`. A failed delivery is logged and dropped. There are no retries.

## Test

```bash
go test -race ./...
```
