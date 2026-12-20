FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src
COPY shared ./shared
COPY load-tester ./load-tester

WORKDIR /src/load-tester
RUN go mod download && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /out/worker .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget && adduser -D -u 10001 appuser
WORKDIR /app
COPY --from=builder --chown=appuser:appuser /out/worker /app/worker
USER appuser
EXPOSE 9090
CMD ["./worker"]
