# syntax=docker/dockerfile:1
FROM golang:1.24 AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/ ./cmd/
RUN go build -o /out/shop ./cmd/shop && \
    ./scripts/strip.sh /out/shop

FROM gcr.io/distroless/static
COPY --from=build /out/shop /shop
COPY --from=busybox:1.36 /bin/sh /bin/sh
ENV SHOP_PORT=8080 SHOP_MODE=live
EXPOSE 8080/tcp 9090
HEALTHCHECK CMD ["/shop", "health"]
ENTRYPOINT ["/shop"]

FROM build AS test
RUN go test ./...
