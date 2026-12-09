FROM golang:1.26.12-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build -o codegen-api .

FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/codegen-api .

EXPOSE 3060

CMD ["./codegen-api"]
