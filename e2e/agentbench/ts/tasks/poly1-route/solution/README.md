# shop

A small orders service: `server/` is the Go API (`shopd`) and its command-line client (`shopctl`),
`web/` is the TypeScript client the storefront uses.

## Running

    cp .env.example .env
    cd server && go run ./cmd/shopd

The server reads its settings from the environment:

| Variable | Default | What |
|---|---|---|
| `SHOP_ADDR` | `:8080` | address the API listens on |
| `SHOP_REQUEST_TIMEOUT_MS` | `5000` | how long a request may take, server and clients |
| `SHOP_CURRENCY` | `USD` | the currency of every price |

The web client reads `SHOP_API_URL` (default `http://localhost:8080`) and `SHOP_REQUEST_TIMEOUT_MS`.

## API

    curl localhost:8080/api/health
    curl localhost:8080/api/v2/orders
    curl localhost:8080/api/v2/orders/1
    curl -X POST localhost:8080/api/v2/orders -d '{"customer":"ada","items":[{"sku":"tea","qty":2,"unit_cents":450}]}'
    curl -X POST localhost:8080/api/v2/orders/1/cancel

## Checks

    cd server && go test ./...
    cd web && npm run typecheck && npm test
