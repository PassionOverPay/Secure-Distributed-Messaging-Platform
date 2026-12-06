# RabbitMQ and Redis integration prototype

This prototype demonstrates a development-only event path. It does not implement application messaging or persist event payloads in PostgreSQL.

## Start RabbitMQ and Redis

The Compose file is [deployments/compose.yml](../../deployments/compose.yml). It uses the local credentials in `.env.local`:

```sh
docker compose --env-file .env.local -f deployments/compose.yml up -d --wait
```

For a new checkout, copy `.env.example` to `.env.local` and replace the local RabbitMQ and Redis password values before starting Compose. The API and worker can construct localhost connection URLs from `RABBITMQ_USER`, `RABBITMQ_PASSWORD`, and `REDIS_PASSWORD`; explicit `RABBITMQ_URL` and `REDIS_URL` values override those defaults.

Seed and verify the predefined Redis test key:

```sh
docker compose --env-file .env.local -f deployments/compose.yml exec -T redis sh -c 'REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli SET prototype:redis-check redis-ok'
docker compose --env-file .env.local -f deployments/compose.yml exec -T redis sh -c 'REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli GET prototype:redis-check'
```

The expected GET result is `redis-ok`. Use only non-sensitive test values because the worker logs the retrieved value.

## Start the API and worker

In the first terminal, from the repository root:

```sh
cd backend
go run ./cmd/api
```

In a second terminal:

```sh
cd backend
go run ./cmd/worker
```

Both processes load `.env.local` (or `.env`) without overriding values already present in the process environment. The API listens on `127.0.0.1:8080` by default; change `API_PORT` to use another port.

## Publish a test event

From another terminal:

```sh
curl -i -X POST http://127.0.0.1:8080/dev/events \
  -H "Content-Type: application/json" \
  -d '{"id":"demo-1","message":"hello from the prototype"}'
```

A successful request returns `202 Accepted`. The worker logs the event fields and Redis lookup result. RabbitMQ's management UI is available at `http://localhost:15672` using the local credentials.

## Acknowledgements and failures

The API publishes to the durable `dev.events` queue with persistent delivery and publisher confirms. It returns acceptance only after RabbitMQ confirms the publish. The worker uses manual acknowledgements and acknowledges a delivery only after the event is decoded and the Redis lookup completes. A missing Redis key is logged as `<missing>` and counts as a successful lookup; other Redis errors cause a negative acknowledgement with requeue. Malformed events are rejected without requeue.

If RabbitMQ disconnects, the worker reconnects with bounded exponential backoff; unacknowledged messages remain eligible for redelivery. The API returns `503 Service Unavailable` when it cannot publish. Redelivery is at-least-once, so duplicate processing is possible. This prototype does not implement a dead-letter queue or deduplication.
