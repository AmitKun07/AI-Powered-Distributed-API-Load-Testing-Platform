FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src
COPY shared ./shared
COPY metrics-processor ./metrics-processor

WORKDIR /src/metrics-processor
RUN go mod download && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /out/metrics-processor .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget && adduser -D -u 10001 appuser
WORKDIR /app
COPY --from=builder --chown=appuser:appuser /out/metrics-processor /app/metrics-processor
USER appuser
EXPOSE 9091
CMD ["./metrics-processor"]
