# syntax=docker/dockerfile:1
FROM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/trimci ./cmd/trimci && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/trimci-server ./cmd/trimci-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/trimci /usr/local/bin/trimci
COPY --from=builder /out/trimci-server /usr/local/bin/trimci-server
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/trimci-server"]
