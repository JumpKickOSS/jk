# relay

Webhook delivery: events come in through the gateway, are matched to subscriptions, and are
signed and sent, retried with backoff while a subscriber fails.

| Path | What |
|---|---|
| `services/gateway` | Go: the HTTP intake (`POST /events`), validates events |
| `services/delivery` | Go: retry with exponential backoff, payload signatures |
| `packages/routing` | TypeScript: which subscriptions a topic goes to |
| `packages/format` | TypeScript: durations and sizes for people |
| `apps/console` | TypeScript: the operator console's delivery summary |

## Checks

Every member has its own:

    cd services/gateway && go vet ./... && go test ./...
    cd services/delivery && go vet ./... && go test ./...
    cd packages/routing && npm run typecheck && npm test
    cd packages/format && npm run typecheck && npm test
    cd apps/console && npm run typecheck && npm test
