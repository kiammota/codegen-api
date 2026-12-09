FROM golang:1.21-alpine3.20

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build -o codegen-api .

FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/codegen-api .

EXPOSE 8080

CMD ["./codegen-api"]
