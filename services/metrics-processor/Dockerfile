FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY shared ./shared
COPY metrics-processor ./metrics-processor

WORKDIR /src/metrics-processor
RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -o /out/metrics-processor .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=builder /out/metrics-processor /app/metrics-processor
EXPOSE 9091
CMD ["./metrics-processor"]
