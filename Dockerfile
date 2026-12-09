FROM golang:1.26.12-alpine AS builder

WORKDIR /app

COPY src/go.mod src/go.sum ./

RUN go mod download

COPY src/. .

RUN CGO_ENABLED=0 go build -o codegen-api .

FROM alpine:latest

WORKDIR /app

RUN apk --no-cache add ca-certificates

COPY --from=builder /app/codegen-api .

EXPOSE 3060

CMD ["./codegen-api"]
