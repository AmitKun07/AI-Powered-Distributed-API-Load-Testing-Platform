FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY shared ./shared
COPY load-tester ./load-tester

WORKDIR /src/load-tester
RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -o /out/worker .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=builder /out/worker /app/worker
EXPOSE 9090
CMD ["./worker"]
