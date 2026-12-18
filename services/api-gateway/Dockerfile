FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY shared ./shared
COPY api-gateway ./api-gateway

WORKDIR /src/api-gateway
RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -o /out/gateway .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=builder /out/gateway /app/gateway
EXPOSE 8080
CMD ["./gateway"]
