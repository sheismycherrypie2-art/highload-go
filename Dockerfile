FROM golang:1.24.5-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /go-service .
FROM scratch
COPY --from=builder /go-service /go-service
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/go-service"]
