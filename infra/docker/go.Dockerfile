# syntax=docker/dockerfile:1.7
# Go plane image: gateway, retrieval, orchestrator, control-api, gate-runner,
# and rollout-controller binaries. Compose/k8s select the binary via command.

FROM golang:1.24-alpine AS build

WORKDIR /src

COPY go.mod ./
COPY internal internal
COPY serving serving
COPY control control

RUN mkdir -p /out \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/ ./serving/cmd/... ./control/cmd/...

FROM alpine:3.20

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S app \
    && adduser -S app -G app \
    && mkdir -p /app/bin /app/eval /data \
    && chown -R app:app /app /data

WORKDIR /app

COPY --from=build /out/ /app/bin/
COPY eval/golden /app/eval/golden

ENV EVAL_GOLDEN_DIR=/app/eval/golden

USER app

EXPOSE 8080 8081 8082 8083

CMD ["/app/bin/gateway"]
